package media

import (
	"bufio"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/hash"
	coremime "github.com/masterkeysrd/tasksmith/internal/core/mime"
)

const (
	indexFile  = "index.jsonl"
	tempPrefix = ".tmp-write-"

	// namedPerm marks agent-produced files read-only so an editor does not
	// rewrite them in place; reads are verified against the hash regardless.
	namedPerm fs.FileMode = 0o444
	blobPerm  fs.FileMode = 0o644

	// sniffBytes is how much of a file header is read to identify its type.
	sniffBytes = 4096

	defaultListLimit = 100
	maxListLimit     = 500
)

// ErrCorrupt reports that a stored file no longer matches its content hash,
// for example because it was edited or replaced outside TaskSmith.
var ErrCorrupt = errs.E(errs.Internal, "media: stored file does not match its hash")

// Entry describes one file in the store and where it came from.
type Entry struct {
	SHA256     string    `json:"sha256"`
	File       string    `json:"file"`
	MIMEType   string    `json:"mime_type,omitempty"`
	ByteSize   int64     `json:"byte_size"`
	Source     string    `json:"source,omitempty"`
	MessageID  string    `json:"message_id,omitempty"`
	ToolCallID string    `json:"tool_call_id,omitempty"`
	Tool       string    `json:"tool,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// PutHint carries what [Store.PutNamed] needs to name and describe a file.
type PutHint struct {
	// Kind, when set, names the file "<kind>-<date>-<time>-<hash><ext>".
	// Without it the file keeps its bare SHA-256 name.
	Kind     string
	MIMEType string
	// At is the creation time used in the name; zero means now.
	At         time.Time
	Source     string
	MessageID  string
	ToolCallID string
	Tool       string
}

// Listed is an index entry together with whether its file is still present.
type Listed struct {
	Entry
	Missing bool
}

// ListOptions filters and pages [Store.List]. Results are newest first.
type ListOptions struct {
	// Source keeps only entries recorded with this source.
	Source string
	// Kind keeps only entries of this modality ("image", "pdf", "audio", "video").
	Kind string
	// Limit caps the page size; zero uses the default.
	Limit int
	// Cursor continues after the NextCursor of a previous page.
	Cursor string
}

// ListPage is one page of [Store.List] results.
type ListPage struct {
	Entries    []Listed
	NextCursor string
}

// Store manages immutable media files under <session-dir>/media. Every file is
// identified by the SHA-256 of its content and found through index.jsonl, which
// maps each hash to the file's name. Files without an index line, such as those
// written before the index existed, are added to it when the store is first
// used and keep their names.
type Store struct {
	dir string

	mu      sync.Mutex
	entries map[string]*list.Element
	order   list.List
	size    int
	limit   int

	idxMu  sync.Mutex
	loaded bool
	index  map[string]Entry
	files  map[string]string
}

type cachedBlob struct {
	digest string
	data   []byte
}

// NewStore returns a Store rooted at dir (typically <session-dir>/media).
func NewStore(dir string) (*Store, error) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return nil, errors.New("media: store directory is required")
	}

	return &Store{dir: clean, entries: make(map[string]*list.Element), limit: 16 << 20}, nil
}

// Dir returns the backing directory path on disk.
func (s *Store) Dir() string {
	return s.dir
}

// Put stores data under its bare SHA-256 name unless the content is already
// present, returning the lowercase hex digest and byte size.
func (s *Store) Put(ctx context.Context, data []byte) (string, int64, error) {
	entry, err := s.PutNamed(ctx, data, PutHint{})
	if err != nil {
		return "", 0, err
	}

	return entry.SHA256, entry.ByteSize, nil
}

// PutNamed stores data and records it in the index. Content already in the
// store keeps its original name and provenance; a file that was removed or
// altered since is written again under that name.
func (s *Store) PutNamed(ctx context.Context, data []byte, hint PutHint) (Entry, error) {
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}

	sha := hash.SHA256Hex(data)

	s.idxMu.Lock()
	defer s.idxMu.Unlock()

	if err := s.load(); err != nil {
		return Entry{}, err
	}

	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return Entry{}, fmt.Errorf("media: create store dir: %w", err)
	}

	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return Entry{}, err
	}

	defer func() { _ = root.Close() }()

	if known, ok := s.index[sha]; ok {
		if err := ensureFile(root, known.File, data); err != nil {
			return Entry{}, err
		}

		return known, nil
	}

	entry := s.newEntry(sha, data, hint)
	if err := ensureFile(root, entry.File, data); err != nil {
		return Entry{}, err
	}

	if err := appendIndex(root, entry); err != nil {
		return Entry{}, err
	}

	s.remember(entry)

	return entry, nil
}

// Read retrieves the bytes stored for sha256Hex and verifies them against the
// hash, so a file edited outside TaskSmith is reported instead of served.
func (s *Store) Read(sha256Hex string) ([]byte, error) {
	if !hash.IsValidSHA256(sha256Hex) {
		return nil, fmt.Errorf("media: invalid sha256 %q", sha256Hex)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if entry := s.entries[sha256Hex]; entry != nil {
		s.order.MoveToFront(entry)

		return slices.Clone(entry.Value.(cachedBlob).data), nil
	}

	entry, ok, err := s.lookup(sha256Hex)
	if err != nil {
		return nil, err
	}

	if !ok {
		return nil, fmt.Errorf("media: read blob %s: %w", sha256Hex, fs.ErrNotExist)
	}

	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, err
	}

	defer func() { _ = root.Close() }()

	data, err := root.ReadFile(entry.File)
	if err != nil {
		return nil, fmt.Errorf("media: read blob %s: %w", sha256Hex, err)
	}

	if hash.SHA256Hex(data) != sha256Hex {
		return nil, fmt.Errorf("media: read blob %s (%s): %w", sha256Hex, entry.File, ErrCorrupt)
	}

	if len(data) <= s.limit {
		for s.size+len(data) > s.limit {
			old := s.order.Remove(s.order.Back()).(cachedBlob)
			delete(s.entries, old.digest)
			s.size -= len(old.data)
		}

		s.entries[sha256Hex] = s.order.PushFront(cachedBlob{sha256Hex, slices.Clone(data)})
		s.size += len(data)
	}

	return data, nil
}

// Exists reports whether sha256Hex is indexed and its file is present.
func (s *Store) Exists(sha256Hex string) bool {
	entry, ok := s.Lookup(sha256Hex)
	if !ok {
		return false
	}

	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return false
	}

	defer func() { _ = root.Close() }()

	info, err := root.Stat(entry.File)

	return err == nil && info.Mode().IsRegular()
}

// Lookup returns the index entry for sha256Hex.
func (s *Store) Lookup(sha256Hex string) (Entry, bool) {
	entry, ok, err := s.lookup(sha256Hex)

	return entry, ok && err == nil
}

// Path returns where the file for sha256Hex lives on disk.
func (s *Store) Path(sha256Hex string) (string, bool) {
	entry, ok := s.Lookup(sha256Hex)
	if !ok {
		return "", false
	}

	return filepath.Join(s.dir, entry.File), true
}

// List returns indexed files newest first, one page at a time.
func (s *Store) List(opts ListOptions) (ListPage, error) {
	cursorAt, cursorSHA, err := parseCursor(opts.Cursor)
	if err != nil {
		return ListPage{}, err
	}

	matched, err := s.matching(opts)
	if err != nil {
		return ListPage{}, err
	}

	slices.SortFunc(matched, func(a, b Entry) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}

		return strings.Compare(b.SHA256, a.SHA256)
	})

	if opts.Cursor != "" {
		matched = slices.DeleteFunc(matched, func(e Entry) bool {
			if !e.CreatedAt.Equal(cursorAt) {
				return e.CreatedAt.After(cursorAt)
			}

			return e.SHA256 >= cursorSHA
		})
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}

	limit = min(limit, maxListLimit)

	var next string

	if len(matched) > limit {
		last := matched[limit-1]
		next = strconv.FormatInt(last.CreatedAt.UnixNano(), 10) + "." + last.SHA256
		matched = matched[:limit]
	}

	return ListPage{Entries: s.withPresence(matched), NextCursor: next}, nil
}

// LinkAllFrom hardlinks every indexed file from srcDir into s.dir in O(1),
// falling back to copying if the source and destination reside on different
// filesystems, and records them in this store's index. Missing srcDir is a
// no-op.
func (s *Store) LinkAllFrom(srcDir string) error {
	source := &Store{dir: filepath.Clean(srcDir)}

	source.idxMu.Lock()
	err := source.load()
	srcEntries := slices.Collect(maps.Values(source.index))
	source.idxMu.Unlock()

	if err != nil {
		return fmt.Errorf("media: read source media dir: %w", err)
	}

	slices.SortFunc(srcEntries, func(a, b Entry) int { return a.CreatedAt.Compare(b.CreatedAt) })

	s.idxMu.Lock()
	defer s.idxMu.Unlock()

	if err := s.load(); err != nil {
		return err
	}

	var (
		linked     []Entry
		createdDir bool
	)

	for _, entry := range srcEntries {
		if _, known := s.index[entry.SHA256]; known {
			continue
		}

		if owner, taken := s.files[entry.File]; taken && owner != entry.SHA256 {
			continue
		}

		srcPath := filepath.Join(srcDir, entry.File)

		info, err := os.Lstat(srcPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}

		if !createdDir {
			if err := os.MkdirAll(s.dir, 0o755); err != nil {
				return fmt.Errorf("media: create fork media dir: %w", err)
			}

			createdDir = true
		}

		dstPath := filepath.Join(s.dir, entry.File)
		if _, err := os.Lstat(dstPath); err != nil {
			if err := fsutils.LinkOrCopy(srcPath, dstPath, info.Mode().Perm()); err != nil {
				return fmt.Errorf("media: link blob %s: %w", entry.File, err)
			}
		}

		linked = append(linked, entry)
	}

	if len(linked) == 0 {
		return nil
	}

	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}

	defer func() { _ = root.Close() }()

	if err := appendIndex(root, linked...); err != nil {
		return err
	}

	for _, entry := range linked {
		s.remember(entry)
	}

	return nil
}

func (s *Store) lookup(sha256Hex string) (Entry, bool, error) {
	if !hash.IsValidSHA256(sha256Hex) {
		return Entry{}, false, nil
	}

	s.idxMu.Lock()
	defer s.idxMu.Unlock()

	if err := s.load(); err != nil {
		return Entry{}, false, err
	}

	entry, ok := s.index[sha256Hex]

	return entry, ok, nil
}

func (s *Store) matching(opts ListOptions) ([]Entry, error) {
	s.idxMu.Lock()
	defer s.idxMu.Unlock()

	if err := s.load(); err != nil {
		return nil, err
	}

	var out []Entry

	for _, entry := range s.index {
		if opts.Source != "" && entry.Source != opts.Source {
			continue
		}

		if opts.Kind != "" {
			if mod, _ := ModalityForMIME(entry.MIMEType); string(mod) != opts.Kind {
				continue
			}
		}

		out = append(out, entry)
	}

	return out, nil
}

func (s *Store) withPresence(entries []Entry) []Listed {
	out := make([]Listed, len(entries))

	root, err := os.OpenRoot(s.dir)
	if err == nil {
		defer func() { _ = root.Close() }()
	}

	for i, entry := range entries {
		out[i] = Listed{Entry: entry, Missing: true}

		if root == nil {
			continue
		}

		if info, err := root.Stat(entry.File); err == nil && info.Mode().IsRegular() {
			out[i].Missing = false
		}
	}

	return out
}

// newEntry builds the index entry for data, choosing its file name. The caller
// holds idxMu.
func (s *Store) newEntry(sha string, data []byte, hint PutHint) Entry {
	mimeType := coremime.CanonicalWithParams(hint.MIMEType)
	if mimeType == "" {
		mimeType, _, _ = coremime.Detect("", data[:min(len(data), sniffBytes)])
	}

	at := hint.At
	if at.IsZero() {
		at = time.Now()
	}

	return Entry{
		SHA256:     sha,
		File:       s.fileName(sha, hint.Kind, mimeType, at),
		MIMEType:   mimeType,
		ByteSize:   int64(len(data)),
		Source:     hint.Source,
		MessageID:  hint.MessageID,
		ToolCallID: hint.ToolCallID,
		Tool:       hint.Tool,
		CreatedAt:  at.UTC(),
	}
}

// fileName returns "<kind>-<date>-<time>-<hash><ext>", or the bare hash when
// there is no kind. The hash prefix grows if another file already uses the
// shorter name.
func (s *Store) fileName(sha, kind, mimeType string, at time.Time) string {
	kind = sanitizeKind(kind)
	if kind == "" {
		return sha
	}

	prefix := kind + "-" + at.Format("20060102-150405") + "-"
	ext := coremime.Extension(mimeType)

	for _, n := range []int{8, 12, 16} {
		name := prefix + sha[:n] + ext
		if owner, taken := s.files[name]; !taken || owner == sha {
			return name
		}
	}

	return prefix + sha + ext
}

func (s *Store) remember(entry Entry) {
	s.index[entry.SHA256] = entry
	s.files[entry.File] = entry.SHA256
}

// load reads index.jsonl and adds an entry for every regular file in the store
// that the index does not mention. The caller holds idxMu.
func (s *Store) load() error {
	if s.loaded {
		return nil
	}

	s.index = make(map[string]Entry)
	s.files = make(map[string]string)

	root, err := os.OpenRoot(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		s.loaded = true

		return nil
	}

	if err != nil {
		return fmt.Errorf("media: open store: %w", err)
	}

	defer func() { _ = root.Close() }()

	if err := s.readIndex(root); err != nil {
		return err
	}

	if err := s.reconcile(root); err != nil {
		return err
	}

	s.loaded = true

	return nil
}

func (s *Store) readIndex(root *os.Root) error {
	f, err := root.Open(indexFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("media: open index: %w", err)
	}

	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)

	for scanner.Scan() {
		var entry Entry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}

		if !hash.IsValidSHA256(entry.SHA256) || !validFileName(entry.File) {
			continue
		}

		if _, known := s.index[entry.SHA256]; known {
			continue
		}

		if _, taken := s.files[entry.File]; taken {
			continue
		}

		s.remember(entry)
	}

	if err := scanner.Err(); err != nil {
		return fmt.Errorf("media: read index: %w", err)
	}

	return nil
}

func (s *Store) reconcile(root *os.Root) error {
	dirEntries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return fmt.Errorf("media: read store dir: %w", err)
	}

	var added []Entry

	for _, dirEntry := range dirEntries {
		name := dirEntry.Name()
		if !dirEntry.Type().IsRegular() || !validFileName(name) {
			continue
		}

		if _, indexed := s.files[name]; indexed {
			continue
		}

		entry, ok := orphanEntry(root, dirEntry)
		if !ok {
			continue
		}

		if _, known := s.index[entry.SHA256]; known {
			continue
		}

		s.remember(entry)
		added = append(added, entry)
	}

	if len(added) == 0 {
		return nil
	}

	slices.SortFunc(added, func(a, b Entry) int { return a.CreatedAt.Compare(b.CreatedAt) })

	return appendIndex(root, added...)
}

// orphanEntry describes a store file the index does not mention. Its hash is
// its name when the name is a digest and is computed from its content otherwise.
func orphanEntry(root *os.Root, dirEntry fs.DirEntry) (Entry, bool) {
	name := dirEntry.Name()

	info, err := dirEntry.Info()
	if err != nil {
		return Entry{}, false
	}

	sha := name

	if !hash.IsValidSHA256(name) {
		data, err := root.ReadFile(name)
		if err != nil {
			return Entry{}, false
		}

		sha = hash.SHA256Hex(data)
	}

	mimeType, _, _ := coremime.Detect("", sniff(root, name))

	return Entry{
		SHA256:    sha,
		File:      name,
		MIMEType:  mimeType,
		ByteSize:  info.Size(),
		CreatedAt: info.ModTime().UTC(),
	}, true
}

func sniff(root *os.Root, name string) []byte {
	f, err := root.Open(name)
	if err != nil {
		return nil
	}

	defer func() { _ = f.Close() }()

	header := make([]byte, sniffBytes)

	n, err := io.ReadFull(f, header)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil
	}

	return header[:n]
}

// ensureFile writes data to name unless a regular file of the right size is
// already there. Names that are not a bare hash are written read-only.
func ensureFile(root *os.Root, name string, data []byte) error {
	if info, err := root.Lstat(name); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(data)) {
		return nil
	}

	perm := namedPerm
	if hash.IsValidSHA256(name) {
		perm = blobPerm
	}

	if err := fsutils.WriteFileAtomicInRoot(root, name, data, perm); err != nil {
		return fmt.Errorf("media: write blob: %w", err)
	}

	return nil
}

func appendIndex(root *os.Root, entries ...Entry) error {
	var lines []byte

	for _, entry := range entries {
		line, err := json.Marshal(entry)
		if err != nil {
			return fmt.Errorf("media: encode index entry: %w", err)
		}

		lines = append(append(lines, line...), '\n')
	}

	f, err := root.OpenFile(indexFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("media: open index: %w", err)
	}

	if _, err := f.Write(lines); err != nil {
		_ = f.Close()

		return fmt.Errorf("media: append index: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("media: close index: %w", err)
	}

	return nil
}

func validFileName(name string) bool {
	return name != "" &&
		name != "." &&
		name != ".." &&
		name != indexFile &&
		!strings.HasPrefix(name, tempPrefix) &&
		!strings.ContainsAny(name, `/\`)
}

// sanitizeKind lowercases kind and keeps only letters and digits, so a name
// never carries separators or odd characters from untrusted input.
func sanitizeKind(kind string) string {
	var b strings.Builder

	for _, r := range strings.ToLower(kind) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}

	return b.String()
}

func parseCursor(cursor string) (time.Time, string, error) {
	if cursor == "" {
		return time.Time{}, "", nil
	}

	nanos, sha, ok := strings.Cut(cursor, ".")
	if !ok || !hash.IsValidSHA256(sha) {
		return time.Time{}, "", errs.E(errs.Invalid, api.ErrCodeBadRequest, "media: invalid cursor")
	}

	n, err := strconv.ParseInt(nanos, 10, 64)
	if err != nil {
		return time.Time{}, "", errs.E(errs.Invalid, api.ErrCodeBadRequest, "media: invalid cursor")
	}

	return time.Unix(0, n).UTC(), sha, nil
}
