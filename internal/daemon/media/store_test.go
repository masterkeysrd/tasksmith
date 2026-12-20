package media_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/hash"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
)

var (
	pngHeader  = []byte("\x89PNG\r\n\x1a\n")
	jpegHeader = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	generated  = time.Date(2026, 12, 19, 18, 32, 8, 0, time.UTC)
)

func png(payload string) []byte {
	return append(append([]byte{}, pngHeader...), payload...)
}

func newStore(t *testing.T) *media.Store {
	t.Helper()

	store, err := media.NewStore(filepath.Join(t.TempDir(), "media"))
	if err != nil {
		t.Fatal(err)
	}

	return store
}

func readIndexLines(t *testing.T, dir string) []media.Entry {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(dir, "index.jsonl"))
	if err != nil {
		t.Fatal(err)
	}

	var entries []media.Entry

	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		var entry media.Entry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("index line %q: %v", line, err)
		}

		entries = append(entries, entry)
	}

	return entries
}

func TestPutNamedNamesFilesAfterKindTimeAndHash(t *testing.T) {
	store := newStore(t)
	data := png("logo")
	sha := hash.SHA256Hex(data)

	entry, err := store.PutNamed(t.Context(), data, media.PutHint{
		Kind:       "image",
		MIMEType:   "image/png",
		At:         generated,
		Source:     "generated",
		MessageID:  "msg-1",
		Tool:       "browser__screenshot",
		ToolCallID: "call-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	wantFile := "image-20261219-183208-" + sha[:8] + ".png"
	if entry.File != wantFile || entry.SHA256 != sha || entry.ByteSize != int64(len(data)) {
		t.Fatalf("entry = %+v, want file %q", entry, wantFile)
	}

	if entry.Source != "generated" || entry.MessageID != "msg-1" || entry.Tool != "browser__screenshot" ||
		entry.ToolCallID != "call-1" || !entry.CreatedAt.Equal(generated) {
		t.Fatalf("provenance lost: %+v", entry)
	}

	got, err := os.ReadFile(filepath.Join(store.Dir(), wantFile))
	if err != nil || string(got) != string(data) {
		t.Fatalf("file = %q, %v", got, err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(store.Dir(), wantFile))
		if err != nil || info.Mode().Perm() != 0o444 {
			t.Fatalf("mode = %v, %v; named files are read-only", info.Mode(), err)
		}
	}

	if lines := readIndexLines(t, store.Dir()); len(lines) != 1 || lines[0].File != wantFile {
		t.Fatalf("index = %+v", lines)
	}

	if path, ok := store.Path(sha); !ok || path != filepath.Join(store.Dir(), wantFile) {
		t.Fatalf("Path = %q, %v", path, ok)
	}
}

func TestPutNamedSanitizesKindAndFallsBackToBareHash(t *testing.T) {
	store := newStore(t)

	unsafe, err := store.PutNamed(t.Context(), png("a"), media.PutHint{
		Kind: "../Im/age!", MIMEType: "image/png", At: generated,
	})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(unsafe.File, "image-") || strings.ContainsAny(unsafe.File, `/\`) {
		t.Fatalf("file %q was not sanitized", unsafe.File)
	}

	bare, err := store.PutNamed(t.Context(), png("b"), media.PutHint{Kind: "///"})
	if err != nil {
		t.Fatal(err)
	}

	if bare.File != bare.SHA256 {
		t.Fatalf("file = %q, want the bare hash when the kind has nothing usable", bare.File)
	}
}

func TestPutNamedDeduplicatesAndKeepsFirstName(t *testing.T) {
	store := newStore(t)
	data := png("same")

	first, err := store.PutNamed(t.Context(), data, media.PutHint{Kind: "image", MIMEType: "image/png", At: generated})
	if err != nil {
		t.Fatal(err)
	}

	later := generated.Add(time.Hour)

	second, err := store.PutNamed(t.Context(), data, media.PutHint{Kind: "image", MIMEType: "image/png", At: later})
	if err != nil {
		t.Fatal(err)
	}

	sha, size, err := store.Put(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}

	if second != first || sha != first.SHA256 || size != first.ByteSize {
		t.Fatalf("dedupe broke: first=%+v second=%+v put=(%s, %d)", first, second, sha, size)
	}

	if lines := readIndexLines(t, store.Dir()); len(lines) != 1 {
		t.Fatalf("index has %d lines, want 1", len(lines))
	}
}

func TestPutNamedRestoresAMissingFileUnderItsName(t *testing.T) {
	store := newStore(t)
	data := png("moved")

	entry, err := store.PutNamed(t.Context(), data, media.PutHint{Kind: "image", MIMEType: "image/png", At: generated})
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(filepath.Join(store.Dir(), entry.File)); err != nil {
		t.Fatal(err)
	}

	if store.Exists(entry.SHA256) {
		t.Fatal("Exists = true for a deleted file")
	}

	if _, err := store.Read(entry.SHA256); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Read error = %v, want not-exist", err)
	}

	again, err := store.PutNamed(t.Context(), data, media.PutHint{Kind: "image", MIMEType: "image/png"})
	if err != nil || again.File != entry.File {
		t.Fatalf("PutNamed = %+v, %v; want the original name %q", again, err, entry.File)
	}

	if got, err := store.Read(entry.SHA256); err != nil || string(got) != string(data) {
		t.Fatalf("Read after restore = %q, %v", got, err)
	}
}

func TestReadRejectsAFileChangedOutsideTheStore(t *testing.T) {
	store := newStore(t)

	entry, err := store.PutNamed(t.Context(), png("original"), media.PutHint{
		Kind: "image", MIMEType: "image/png", At: generated,
	})
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(store.Dir(), entry.File)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, png("edited!!"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Read(entry.SHA256); !errors.Is(err, media.ErrCorrupt) {
		t.Fatalf("Read error = %v, want ErrCorrupt", err)
	}
}

func TestStoreIndexesExistingFilesWithoutRenamingThem(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "media")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	bare := png("written before the index existed")
	bareSHA := hash.SHA256Hex(bare)
	hand := append(append([]byte{}, jpegHeader...), "dropped in by hand"...)

	if err := os.WriteFile(filepath.Join(dir, bareSHA), bare, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "holiday.jpg"), hand, 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := media.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	entry, ok := store.Lookup(bareSHA)
	if !ok || entry.File != bareSHA || entry.MIMEType != "image/png" || entry.ByteSize != int64(len(bare)) {
		t.Fatalf("bare entry = %+v, %v", entry, ok)
	}

	handEntry, ok := store.Lookup(hash.SHA256Hex(hand))
	if !ok || handEntry.File != "holiday.jpg" || handEntry.MIMEType != "image/jpeg" {
		t.Fatalf("hand-placed entry = %+v, %v", handEntry, ok)
	}

	if got, err := store.Read(bareSHA); err != nil || string(got) != string(bare) {
		t.Fatalf("Read = %q, %v", got, err)
	}

	if _, err := os.Stat(filepath.Join(dir, bareSHA)); err != nil {
		t.Fatalf("existing file was renamed: %v", err)
	}

	if lines := readIndexLines(t, dir); len(lines) != 2 {
		t.Fatalf("index has %d lines, want 2: %+v", len(lines), lines)
	}
}

func TestStoreReloadsItsIndex(t *testing.T) {
	store := newStore(t)

	entry, err := store.PutNamed(t.Context(), png("persist"), media.PutHint{
		Kind: "image", MIMEType: "image/png", At: generated, Source: "tool",
	})
	if err != nil {
		t.Fatal(err)
	}

	reopened, err := media.NewStore(store.Dir())
	if err != nil {
		t.Fatal(err)
	}

	got, ok := reopened.Lookup(entry.SHA256)
	if !ok || got != entry {
		t.Fatalf("reopened entry = %+v, %v; want %+v", got, ok, entry)
	}

	if lines := readIndexLines(t, store.Dir()); len(lines) != 1 {
		t.Fatalf("reopening rewrote the index: %d lines", len(lines))
	}
}

func TestStoreIgnoresUnsafeIndexLines(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "media")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	sha := hash.SHA256Hex([]byte("x"))
	lines := strings.Join([]string{
		"not json",
		`{"sha256":"` + sha + `","file":"../escape.png"}`,
		`{"sha256":"` + sha + `","file":"sub/dir.png"}`,
		`{"sha256":"` + sha + `","file":"index.jsonl"}`,
		`{"sha256":"short","file":"a.png"}`,
	}, "\n")

	if err := os.WriteFile(filepath.Join(dir, "index.jsonl"), []byte(lines+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := media.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := store.Lookup(sha); ok {
		t.Fatal("an unsafe index line produced an entry")
	}
}

func TestListFiltersOrdersAndPages(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()

	put := func(data []byte, hint media.PutHint) media.Entry {
		t.Helper()

		entry, err := store.PutNamed(ctx, data, hint)
		if err != nil {
			t.Fatal(err)
		}

		return entry
	}

	oldest := put(png("1"), media.PutHint{Kind: "image", MIMEType: "image/png", At: generated, Source: "generated"})
	middle := put(png("2"), media.PutHint{
		Kind: "image", MIMEType: "image/png", At: generated.Add(time.Minute), Source: "tool",
	})
	newest := put(png("3"), media.PutHint{
		Kind: "image", MIMEType: "image/png", At: generated.Add(2 * time.Minute), Source: "generated",
	})
	pdf := put([]byte("%PDF-1.7\n%%EOF"), media.PutHint{
		Kind: "document", MIMEType: "application/pdf", At: generated.Add(3 * time.Minute), Source: "tool",
	})

	all, err := store.List(media.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{pdf.SHA256, newest.SHA256, middle.SHA256, oldest.SHA256}
	if got := listedSHAs(all); !equal(got, want) {
		t.Fatalf("order = %v, want newest first %v", got, want)
	}

	bySource, _ := store.List(media.ListOptions{Source: "generated"})
	if got := listedSHAs(bySource); !equal(got, []string{newest.SHA256, oldest.SHA256}) {
		t.Fatalf("source filter = %v", got)
	}

	byKind, _ := store.List(media.ListOptions{Kind: "pdf"})
	if got := listedSHAs(byKind); !equal(got, []string{pdf.SHA256}) {
		t.Fatalf("kind filter = %v", got)
	}

	first, err := store.List(media.ListOptions{Limit: 3})
	if err != nil || first.NextCursor == "" || len(first.Entries) != 3 {
		t.Fatalf("first page = %+v, %v", first, err)
	}

	second, err := store.List(media.ListOptions{Limit: 3, Cursor: first.NextCursor})
	if err != nil || second.NextCursor != "" {
		t.Fatalf("second page = %+v, %v", second, err)
	}

	if got := append(listedSHAs(first), listedSHAs(second)...); !equal(got, want) {
		t.Fatalf("paged = %v, want %v", got, want)
	}

	if _, err := store.List(media.ListOptions{Cursor: "garbage"}); err == nil {
		t.Fatal("invalid cursor was accepted")
	}
}

func TestListFlagsMissingFiles(t *testing.T) {
	store := newStore(t)

	entry, err := store.PutNamed(t.Context(), png("gone"), media.PutHint{Kind: "image", MIMEType: "image/png"})
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(filepath.Join(store.Dir(), entry.File)); err != nil {
		t.Fatal(err)
	}

	page, err := store.List(media.ListOptions{})
	if err != nil || len(page.Entries) != 1 || !page.Entries[0].Missing {
		t.Fatalf("page = %+v, %v; want the entry flagged missing", page, err)
	}
}

func TestLinkAllFromCarriesFilesAndIndex(t *testing.T) {
	src := newStore(t)

	named, err := src.PutNamed(t.Context(), png("named"), media.PutHint{
		Kind: "image", MIMEType: "image/png", At: generated, Source: "generated",
	})
	if err != nil {
		t.Fatal(err)
	}

	bareSHA, _, err := src.Put(t.Context(), png("bare"))
	if err != nil {
		t.Fatal(err)
	}

	dst := newStore(t)
	if err := dst.LinkAllFrom(src.Dir()); err != nil {
		t.Fatal(err)
	}

	got, ok := dst.Lookup(named.SHA256)
	if !ok || got != named {
		t.Fatalf("forked entry = %+v, %v; want %+v", got, ok, named)
	}

	for _, name := range []string{named.File, bareSHA} {
		srcInfo, err := os.Stat(filepath.Join(src.Dir(), name))
		if err != nil {
			t.Fatal(err)
		}

		dstInfo, err := os.Stat(filepath.Join(dst.Dir(), name))
		if err != nil || !os.SameFile(srcInfo, dstInfo) {
			t.Fatalf("%s was not hardlinked into the fork: %v", name, err)
		}
	}

	if data, err := dst.Read(named.SHA256); err != nil || string(data) != string(png("named")) {
		t.Fatalf("Read in fork = %q, %v", data, err)
	}

	reopened, err := media.NewStore(dst.Dir())
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := reopened.Lookup(named.SHA256); !ok {
		t.Fatal("the fork's index did not persist")
	}

	if err := dst.LinkAllFrom(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatalf("a missing source directory must be a no-op: %v", err)
	}
}

func TestPutNamedHonorsCancellation(t *testing.T) {
	store := newStore(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := store.PutNamed(ctx, png("x"), media.PutHint{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("PutNamed error = %v, want context.Canceled", err)
	}
}

func listedSHAs(page media.ListPage) []string {
	out := make([]string, len(page.Entries))
	for i, listed := range page.Entries {
		out[i] = listed.SHA256
	}

	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}
