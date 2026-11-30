package std

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/diff"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/hash"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/ripgrep"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
)

// View reads a text file from the sandbox filesystem, records its SHA-256
// content hash in the FileTracker (emitting a SourceExternal change if a
// previously tracked file was modified outside the agent), and returns the
// requested line range with 1-based line numbers.
func (s *Std) View(ctx context.Context, req ViewRequest) (*ViewResult, error) {
	if strings.TrimSpace(req.Path) == "" {
		return nil, fmt.Errorf("%w: path is required", ErrInvalidArgument)
	}

	normPath := s.normalizePath(req.Path)
	if normPath == "." {
		return nil, fmt.Errorf("%w: path must refer to a file", ErrInvalidArgument)
	}

	file, err := s.sandbox.FS().OpenFile(ctx, normPath, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return nil, err
	}

	reader := bufio.NewReaderSize(file, 512)

	prefix, err := reader.Peek(512)
	if err != nil && err != io.EOF {
		return nil, err
	}

	mediaInfo, isMedia := media.Detect(normPath, prefix)
	res := &ViewResult{Path: normPath}
	var data []byte

	if isMedia {
		data, err = readMedia(reader, mediaInfo.Modality, info.Size())
		if err != nil {
			return nil, err
		}
		res.Hash = hash.SHA256Hex(data)

		res.Media = &ViewMedia{
			Modality: mediaInfo.Modality,
			MIMEType: mediaInfo.MIMEType,
			ByteSize: int64(len(data)),
			Data:     data,
		}
		if mediaInfo.Modality == media.ModalityPDF {
			res.Media.Pages, err = media.ParsePages(req.Pages)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidArgument, err)
			}
		}
	} else if err := readTextPage(ctx, reader, req, res); err != nil {
		return nil, err
	}

	if prevHash, ok := s.tracker.LastHash(normPath); ok && prevHash != "" && prevHash != res.Hash {
		if prevContent, hasPriorChange := s.tracker.LastContent(normPath); hasPriorChange {
			var add, del int

			if !isMedia {
				if _, err := file.Seek(0, io.SeekStart); err != nil {
					return nil, err
				}

				data, err = io.ReadAll(file)
				if err != nil {
					return nil, err
				}

				if hash.SHA256Hex(data) != res.Hash {
					return nil, fmt.Errorf("%w: %s", ErrFileModified, normPath)
				}
				add, del = diff.Stats(string(prevContent), string(data))
			}

			change := FileChange{
				FileChange: api.FileChange{
					Path:       normPath,
					Source:     api.SourceExternal,
					Tool:       "external",
					Kind:       api.KindModified,
					BeforeHash: prevHash,
					AfterHash:  res.Hash,
					Additions:  add,
					Deletions:  del,
					Timestamp:  time.Now().UTC(),
				},
				BeforeContent: prevContent,
				AfterContent:  data,
				IsBinary:      isMedia,
			}
			if err := s.tracker.RecordChange(ctx, &change); err != nil {
				return nil, err
			}
		}
	}

	if err := s.tracker.RecordRead(ctx, normPath, res.Hash); err != nil {
		return nil, err
	}

	return res, nil
}

func readMedia(r io.Reader, modality media.Modality, size int64) ([]byte, error) {
	if err := media.CheckSize(modality, size); err != nil {
		return nil, err
	}

	data, err := io.ReadAll(io.LimitReader(r, media.MaxBytesForModality(modality)+1))
	if err != nil {
		return nil, err
	}

	if err := media.CheckSize(modality, int64(len(data))); err != nil {
		return nil, err
	}

	return data, nil
}

func readTextPage(ctx context.Context, src io.Reader, req ViewRequest, res *ViewResult) error {
	digest := sha256.New()
	reader := bufio.NewReader(io.TeeReader(src, digest))

	offset := req.Offset
	if offset <= 0 {
		offset = 1
	}

	limit := req.Limit
	if limit <= 0 {
		limit = DefaultViewLimit
	} else if limit > MaxViewLimit {
		limit = MaxViewLimit
	}

	var selected []string
	var line []byte
	var contentBytes int
	var pageFull, partial bool

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		part, err := reader.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull && err != io.EOF {
			return err
		}

		if bytes.IndexByte(part, 0) >= 0 {
			return fmt.Errorf("%w: %s", ErrBinaryFile, res.Path)
		}

		if len(part) == 0 && !partial {
			break
		}

		number := res.TotalLines + 1

		keep := number >= offset && !pageFull && len(selected) < limit
		if keep {
			part = bytes.TrimSuffix(part, []byte{'\n'})
			line = append(line, part[:min(len(part), MaxViewLineBytes+2-len(line))]...)
		}

		partial = err == bufio.ErrBufferFull
		if partial {
			continue
		}

		res.TotalLines++

		if keep {
			if err == nil {
				line = bytes.TrimSuffix(line, []byte{'\r'})
			}

			text, truncated := strutils.TruncateLine(string(line), MaxViewLineBytes, " ... [line truncated]")
			if len(selected) > 0 && contentBytes+len(text)+1 > MaxViewBytes {
				pageFull = true
			} else {
				if len(selected) > 0 {
					contentBytes++
				}
				contentBytes += len(text)
				selected = append(selected, text)
				res.Truncated = res.Truncated || truncated
			}
			line = line[:0]
		}

		if err == io.EOF {
			break
		}
	}

	res.Hash = hex.EncodeToString(digest.Sum(nil))

	if len(selected) == 0 {
		return nil
	}

	res.StartLine = offset
	res.EndLine = offset + len(selected) - 1
	res.Truncated = res.Truncated || res.EndLine < res.TotalLines
	res.Content = strings.Join(selected, "\n")

	width := len(strconv.Itoa(res.EndLine))
	var numbered strings.Builder

	for i, line := range selected {
		if i > 0 {
			numbered.WriteByte('\n')
		}
		fmt.Fprintf(&numbered, "%*d\t%s", width, offset+i, line)
	}
	res.Numbered = numbered.String()

	return nil
}

// List enumerates directory entries within the sandbox filesystem.
func (s *Std) List(ctx context.Context, req ListRequest) (*ListResult, error) {
	ignored, err := compileGlobs(req.Ignore)
	if err != nil {
		return nil, err
	}

	basePath := s.normalizePath(req.Path)

	info, err := s.sandbox.FS().Stat(ctx, basePath)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("%w: %s is not a directory", ErrInvalidArgument, basePath)
	}

	res := &ListResult{
		Path:    basePath,
		Entries: []ListEntry{},
	}

	limit := req.Limit
	if limit <= 0 {
		limit = DefaultListLimit
	} else if limit > MaxListLimit {
		limit = MaxListLimit
	}
	var totalBytes int

	var walk func(currDir string, depth int) error
	walk = func(currDir string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}

		dirEntries, err := s.sandbox.FS().ReadDir(ctx, currDir)
		if err != nil {
			return err
		}

		for _, de := range dirEntries {
			name := de.Name()
			if !req.IncludeHidden && strings.HasPrefix(name, ".") {
				continue
			}

			entryPath := name
			if currDir != "." {
				entryPath = path.Join(currDir, name)
			}

			relToBase := entryPath
			if basePath != "." {
				relToBase = strings.TrimPrefix(entryPath, basePath+"/")
			}

			if ignored.matches(name, relToBase, entryPath) {
				continue
			}

			entryBytes := len(entryPath) + len(name) + 48
			if len(res.Entries) >= limit || (len(res.Entries) > 0 && totalBytes+entryBytes > MaxListBytes) {
				res.Truncated = true
				return nil
			}

			fi, err := de.Info()
			if err != nil {
				return err
			}

			res.Entries = append(res.Entries, ListEntry{
				Path:    entryPath,
				Name:    name,
				IsDir:   de.IsDir(),
				Size:    fi.Size(),
				Mode:    fi.Mode(),
				ModTime: fi.ModTime().UTC(),
			})
			totalBytes += entryBytes

			if de.IsDir() && req.Recursive {
				if req.MaxDepth <= 0 || depth < req.MaxDepth {
					if err := walk(entryPath, depth+1); err != nil {
						return err
					}

					if res.Truncated {
						return nil
					}
				}
			}
		}

		return nil
	}

	if err := walk(basePath, 1); err != nil {
		return nil, err
	}

	return res, nil
}

// Glob walks the sandbox filesystem starting from req.Path and returns all file
// paths matching req.Pattern (including ** multi-directory wildcards).
// It skips .git and .bare directories by default.
func (s *Std) Glob(ctx context.Context, req GlobRequest) (*GlobResult, error) {
	rawPattern := strings.TrimSpace(req.Pattern)
	if rawPattern == "" {
		return nil, fmt.Errorf("%w: glob pattern is required", ErrInvalidArgument)
	}

	ignored, err := compileGlobs(req.Ignore)
	if err != nil {
		return nil, err
	}

	normPattern := strings.TrimPrefix(rawPattern, "./")
	if !strings.Contains(normPattern, "/") {
		normPattern = "**/" + normPattern
	}

	g, err := fsutils.Compile(normPattern)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	}

	var dirGlob *fsutils.Glob
	if !strings.HasSuffix(normPattern, "/*") && !strings.HasSuffix(normPattern, "**") {
		dirGlob, _ = fsutils.Compile(strings.TrimSuffix(normPattern, "/") + "/**")
	}

	basePath := s.normalizePath(req.Path)

	info, err := s.sandbox.FS().Stat(ctx, basePath)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("%w: %s is not a directory", ErrInvalidArgument, basePath)
	}

	res := &GlobResult{
		Pattern: rawPattern,
		Path:    basePath,
		Matches: []string{},
	}

	limit := req.Limit
	if limit <= 0 {
		limit = DefaultGlobLimit
	} else if limit > MaxGlobLimit {
		limit = MaxGlobLimit
	}
	var totalBytes int

	includeHidden := req.IncludeHidden || patternTargetsHidden(rawPattern)

	if s.rg != nil && s.rg.IsAvailable(ctx) && !filepath.IsAbs(basePath) {
		rawMatches, err := s.rg.Glob(ctx, basePath, normPattern, ripgrep.GlobOptions{
			IncludeHidden: includeHidden,
			Ignore:        req.Ignore,
		})
		if err == nil {
			for _, entryPath := range rawMatches {
				relToBase := entryPath
				if basePath != "." {
					relToBase = strings.TrimPrefix(entryPath, basePath+"/")
				}

				if ignored.matches(path.Base(entryPath), relToBase, entryPath) {
					continue
				}

				if !includeHidden && hasDotSegment(relToBase) && !patternTargetsHidden(rawPattern) {
					continue
				}

				matched := g.Match(relToBase) ||
					(dirGlob != nil && dirGlob.Match(relToBase)) ||
					(basePath != "." && (g.Match(entryPath) || (dirGlob != nil && dirGlob.Match(entryPath))))
				if matched {
					entryBytes := len(entryPath) + 4
					if len(res.Matches) >= limit || (len(res.Matches) > 0 && totalBytes+entryBytes > MaxGlobBytes) {
						res.Truncated = true
						break
					}
					res.Matches = append(res.Matches, entryPath)
					totalBytes += entryBytes
				}
			}
			sort.Strings(res.Matches)

			return res, nil
		}
	}

	var walk func(currDir string) error
	walk = func(currDir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}

		dirEntries, err := s.sandbox.FS().ReadDir(ctx, currDir)
		if err != nil {
			return err
		}

		for _, de := range dirEntries {
			name := de.Name()
			if name == ".git" || name == ".bare" {
				continue
			}

			if !includeHidden && strings.HasPrefix(name, ".") {
				continue
			}

			entryPath := name
			if currDir != "." {
				entryPath = path.Join(currDir, name)
			}

			relToBase := entryPath
			if basePath != "." {
				relToBase = strings.TrimPrefix(entryPath, basePath+"/")
			}

			if ignored.matches(name, relToBase, entryPath) {
				continue
			}

			if de.IsDir() {
				if err := walk(entryPath); err != nil {
					return err
				}

				if res.Truncated {
					return nil
				}

				continue
			}

			matched := g.Match(relToBase) || (dirGlob != nil && dirGlob.Match(relToBase))
			if !matched && basePath != "." {
				matched = g.Match(entryPath) || (dirGlob != nil && dirGlob.Match(entryPath))
			}

			if matched {
				entryBytes := len(entryPath) + 4
				if len(res.Matches) >= limit || (len(res.Matches) > 0 && totalBytes+entryBytes > MaxGlobBytes) {
					res.Truncated = true
					return nil
				}
				res.Matches = append(res.Matches, entryPath)
				totalBytes += entryBytes
			}
		}

		return nil
	}

	if err := walk(basePath); err != nil {
		return nil, err
	}

	sort.Strings(res.Matches)

	return res, nil
}

// Grep searches text files under req.Path for lines matching req.Pattern.
func (s *Std) Grep(ctx context.Context, req GrepRequest) (*GrepResult, error) {
	if req.Pattern == "" {
		return nil, fmt.Errorf("%w: grep pattern is required", ErrInvalidArgument)
	}
	var include *fsutils.Glob

	if req.Include != "" {
		var err error

		include, err = fsutils.Compile(strings.TrimSpace(req.Include))
		if err != nil {
			return nil, fmt.Errorf("%w: invalid glob pattern %q: %v", ErrInvalidArgument, req.Include, err)
		}
	}

	expr := req.Pattern
	if req.CaseInsensitive && !strings.HasPrefix(expr, "(?i)") {
		expr = "(?i)" + expr
	}

	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid regex pattern %q: %v", ErrInvalidArgument, req.Pattern, err)
	}

	basePath := s.normalizePath(req.Path)

	info, err := s.sandbox.FS().Stat(ctx, basePath)
	if err != nil {
		return nil, err
	}

	res := &GrepResult{
		Pattern: req.Pattern,
		Matches: []GrepMatch{},
	}

	limit := req.Limit
	if limit <= 0 {
		limit = DefaultGrepLimit
	} else if limit > MaxGrepLimit {
		limit = MaxGrepLimit
	}

	if !info.IsDir() && info.Size() > ripgrep.MaxFileBytes {
		return res, nil
	}

	setMatches := func(matches []ripgrep.Match, truncated bool) {
		res.Truncated = truncated
		for _, m := range matches {
			res.Matches = append(res.Matches, GrepMatch{
				Path:   m.Path,
				Line:   m.Line,
				Column: m.Column,
				Text:   m.Content,
				Before: m.Before,
				After:  m.After,
			})
		}
	}
	if !filepath.IsAbs(basePath) && s.rg.IsAvailable(ctx) {
		matches, truncated, err := s.rg.Search(ctx, basePath, req.Pattern, ripgrep.SearchOptions{
			Include:         include,
			CaseInsensitive: req.CaseInsensitive,
			IncludeHidden:   req.IncludeHidden,
			ContextLines:    req.ContextLines,
			Limit:           limit,
		})
		if err != nil {
			return nil, err
		}
		setMatches(matches, truncated)

		return res, nil
	}
	collector := ripgrep.NewCollector(limit, req.ContextLines)

	searchFile := func(filePath, relToBase string) error {
		if include != nil && !include.Match(path.Base(filePath)) && !include.Match(relToBase) &&
			!include.Match(filePath) {
			return nil
		}

		file, err := s.sandbox.FS().OpenFile(ctx, filePath, os.O_RDONLY, 0)
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()

		info, err := file.Stat()
		if err != nil {
			return err
		}

		if info.Size() > ripgrep.MaxFileBytes {
			return nil
		}

		reader := bufio.NewReaderSize(io.LimitReader(file, ripgrep.MaxFileBytes), binarySniffLen)

		prefix, err := reader.Peek(binarySniffLen)
		if err != nil && err != io.EOF {
			return err
		}

		if isBinaryContent(prefix) {
			return nil
		}

		for number := 1; ; number++ {
			if err := ctx.Err(); err != nil {
				return err
			}

			line, err := reader.ReadString('\n')
			if err != nil && err != io.EOF {
				return err
			}

			if len(line) == 0 {
				return nil
			}

			if err == nil {
				line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			}

			col := 0
			if loc := re.FindStringIndex(line); loc != nil {
				col = loc[0] + 1
			}

			if collector.Line(filePath, number, col, line) {
				return nil
			}
		}
	}

	if !info.IsDir() {
		if err := searchFile(basePath, path.Base(basePath)); err != nil {
			return nil, err
		}
		setMatches(collector.Matches, collector.Truncated)

		return res, nil
	}

	var walk func(currDir string) error
	walk = func(currDir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}

		dirEntries, err := s.sandbox.FS().ReadDir(ctx, currDir)
		if err != nil {
			return err
		}

		for _, de := range dirEntries {
			name := de.Name()
			if name == ".git" || name == ".bare" {
				continue
			}

			if !req.IncludeHidden && strings.HasPrefix(name, ".") {
				continue
			}

			entryPath := name
			if currDir != "." {
				entryPath = path.Join(currDir, name)
			}

			relToBase := entryPath
			if basePath != "." {
				relToBase = strings.TrimPrefix(entryPath, basePath+"/")
			}

			if de.IsDir() {
				if err := walk(entryPath); err != nil {
					return err
				}

				if collector.Truncated {
					return nil
				}

				continue
			}

			if err := searchFile(entryPath, relToBase); err != nil {
				return err
			}

			if collector.Truncated {
				return nil
			}
		}

		return nil
	}

	if err := walk(basePath); err != nil {
		return nil, err
	}

	setMatches(collector.Matches, collector.Truncated)

	return res, nil
}

// Write creates a new file or overwrites an existing file within the sandbox.
// When overwriting an existing file and !req.Force, Write enforces
// Read-Before-Overwrite (ErrFileNotRead) and Compare-And-Swap (ErrFileModified).
func (s *Std) Write(ctx context.Context, req WriteRequest) (*WriteResult, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if strings.TrimSpace(req.Path) == "" {
		return nil, fmt.Errorf("%w: path is required", ErrInvalidArgument)
	}

	normPath := s.normalizePath(req.Path)
	if normPath == "." {
		return nil, fmt.Errorf("%w: path must refer to a file", ErrInvalidArgument)
	}

	var (
		diskBytes []byte
		diskHash  string
		exists    bool
		fileMode  fs.FileMode = 0o644
	)

	existingInfo, statErr := s.sandbox.FS().Stat(ctx, normPath)
	if statErr == nil {
		if existingInfo.IsDir() {
			return nil, fmt.Errorf("%w: %s is a directory", ErrInvalidArgument, normPath)
		}

		fileMode = existingInfo.Mode().Perm()
		if fileMode == 0 {
			fileMode = 0o644
		}
	}

	readBytes, err := s.sandbox.FS().ReadFile(ctx, normPath)
	switch {
	case err == nil:
		exists = true
		diskBytes = readBytes

		diskHash = hash.SHA256Hex(diskBytes)
		if !req.Force {
			if err := s.verifyCAS(normPath, diskHash, req.ExpectedHash); err != nil {
				return nil, err
			}
		}
	case errors.Is(err, os.ErrNotExist), errors.Is(err, fs.ErrNotExist):
		exists = false

		if !req.Force && req.ExpectedHash != "" {
			return nil, fmt.Errorf(
				"%w: %s (expected %s, file does not exist)",
				ErrFileModified,
				normPath,
				req.ExpectedHash,
			)
		}
	default:
		return nil, err
	}

	if req.Mode != 0 {
		fileMode = req.Mode
	}

	afterBytes := []byte(req.Content)
	afterHash := hash.SHA256Hex(afterBytes)

	beforeStr := string(diskBytes)
	var unifiedDiff string

	var add, del int
	if prev := req.Prepared; prev != nil && prev.Path == normPath &&
		prev.BeforeHash == diskHash && prev.AfterHash == afterHash {
		unifiedDiff, add, del = prev.Diff, prev.Additions, prev.Deletions
	} else {
		unifiedDiff, add, del = diff.UnifiedWithStats("a/"+normPath, "b/"+normPath, beforeStr, req.Content)
	}

	if !req.DryRun {
		parent := path.Dir(normPath)
		if parent != "." && parent != "" {
			if err := s.sandbox.FS().MkdirAll(ctx, parent, 0o755); err != nil {
				return nil, err
			}
		}

		if err := s.sandbox.FS().WriteFile(ctx, normPath, afterBytes, fileMode); err != nil {
			return nil, err
		}

		kind := api.KindCreated
		if exists {
			kind = api.KindModified
		}

		change := FileChange{
			FileChange: api.FileChange{
				Path:       normPath,
				Source:     api.SourceAgent,
				Tool:       "write",
				Kind:       kind,
				BeforeHash: diskHash,
				AfterHash:  afterHash,
				Additions:  add,
				Deletions:  del,
				Timestamp:  time.Now().UTC(),
			},
			BeforeContent: diskBytes,
			AfterContent:  afterBytes,
			IsBinary:      isBinaryContent(afterBytes),
		}
		if err := s.tracker.RecordChange(ctx, &change); err != nil {
			return nil, err
		}
		s.logger.Debug("wrote file",
			log.String("path", normPath),
			log.String("kind", string(kind)),
			log.Int("bytes", len(afterBytes)),
		)
	}

	return &WriteResult{
		Path:         normPath,
		Created:      !exists,
		BytesWritten: len(afterBytes),
		Additions:    add,
		Deletions:    del,
		Diff:         unifiedDiff,
		BeforeHash:   diskHash,
		AfterHash:    afterHash,
		DryRun:       req.DryRun,
	}, nil
}

// Edit replaces text in an existing file in the sandbox, enforcing
// Read-Before-Overwrite and Compare-And-Swap unless req.Force is true.
func (s *Std) Edit(ctx context.Context, req EditRequest) (*EditResult, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if strings.TrimSpace(req.Path) == "" {
		return nil, fmt.Errorf("%w: path is required", ErrInvalidArgument)
	}

	if req.OldText == "" {
		return nil, fmt.Errorf("%w: old_text must not be empty", ErrInvalidArgument)
	}

	normPath := s.normalizePath(req.Path)
	if normPath == "." {
		return nil, fmt.Errorf("%w: path must refer to a file", ErrInvalidArgument)
	}

	diskBytes, err := s.sandbox.FS().ReadFile(ctx, normPath)
	if err != nil {
		return nil, err
	}

	if isBinaryContent(diskBytes) {
		return nil, fmt.Errorf("%w: %s", ErrBinaryFile, normPath)
	}

	diskHash := hash.SHA256Hex(diskBytes)
	if !req.Force {
		if err := s.verifyCAS(normPath, diskHash, req.ExpectedHash); err != nil {
			return nil, err
		}
	}

	beforeStr := string(diskBytes)

	afterStr, replacements, err := smartReplace(beforeStr, req.OldText, req.NewText, req.ReplaceAll)
	if errors.Is(err, ErrAmbiguousEdit) {
		return nil, fmt.Errorf("%w: %s (%d matches)", err, normPath, replacements)
	}

	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, normPath)
	}

	afterBytes := []byte(afterStr)
	afterHash := hash.SHA256Hex(afterBytes)
	var unifiedDiff string

	var add, del int
	if prev := req.Prepared; prev != nil && prev.Path == normPath &&
		prev.BeforeHash == diskHash && prev.AfterHash == afterHash {
		unifiedDiff, add, del = prev.Diff, prev.Additions, prev.Deletions
	} else {
		unifiedDiff, add, del = diff.UnifiedWithStats("a/"+normPath, "b/"+normPath, beforeStr, afterStr)
	}

	if !req.DryRun {
		fileMode := fs.FileMode(0o644)

		if info, statErr := s.sandbox.FS().Stat(ctx, normPath); statErr == nil {
			if perm := info.Mode().Perm(); perm != 0 {
				fileMode = perm
			}
		}

		if err := s.sandbox.FS().WriteFile(ctx, normPath, afterBytes, fileMode); err != nil {
			return nil, err
		}

		change := FileChange{
			FileChange: api.FileChange{
				Path:       normPath,
				Source:     api.SourceAgent,
				Tool:       "edit",
				Kind:       api.KindModified,
				BeforeHash: diskHash,
				AfterHash:  afterHash,
				Additions:  add,
				Deletions:  del,
				Timestamp:  time.Now().UTC(),
			},
			BeforeContent: diskBytes,
			AfterContent:  afterBytes,
		}
		if err := s.tracker.RecordChange(ctx, &change); err != nil {
			return nil, err
		}
		s.logger.Debug("edited file",
			log.String("path", normPath),
			log.Int("replacements", replacements),
		)
	}

	return &EditResult{
		Path:         normPath,
		Replacements: replacements,
		Additions:    add,
		Deletions:    del,
		Diff:         unifiedDiff,
		BeforeHash:   diskHash,
		AfterHash:    afterHash,
		DryRun:       req.DryRun,
	}, nil
}

// Remove deletes an existing file from the sandbox filesystem, enforcing
// Read-Before-Overwrite and Compare-And-Swap unless req.Force is true.
func (s *Std) Remove(ctx context.Context, req RemoveRequest) (*RemoveResult, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if strings.TrimSpace(req.Path) == "" {
		return nil, fmt.Errorf("%w: path is required", ErrInvalidArgument)
	}

	normPath := s.normalizePath(req.Path)
	if normPath == "." {
		return nil, fmt.Errorf("%w: path must refer to a file", ErrInvalidArgument)
	}

	diskBytes, err := s.sandbox.FS().ReadFile(ctx, normPath)
	if err != nil {
		return nil, err
	}

	diskHash := hash.SHA256Hex(diskBytes)
	if !req.Force {
		if err := s.verifyCAS(normPath, diskHash, req.ExpectedHash); err != nil {
			return nil, err
		}
	}

	isBin := isBinaryContent(diskBytes)
	var (
		unifiedDiff string
		del         int
	)

	if !isBin {
		beforeStr := string(diskBytes)
		unifiedDiff, _, del = diff.UnifiedWithStats("a/"+normPath, "b/"+normPath, beforeStr, "")
	}

	if !req.DryRun {
		if err := s.sandbox.FS().Remove(ctx, normPath); err != nil {
			return nil, err
		}

		change := FileChange{
			FileChange: api.FileChange{
				Path:       normPath,
				Source:     api.SourceAgent,
				Tool:       "remove",
				Kind:       api.KindDeleted,
				BeforeHash: diskHash,
				AfterHash:  "",
				Additions:  0,
				Deletions:  del,
				Timestamp:  time.Now().UTC(),
			},
			BeforeContent: diskBytes,
			AfterContent:  nil,
			IsBinary:      isBin,
		}
		if err := s.tracker.RecordChange(ctx, &change); err != nil {
			return nil, err
		}
		s.logger.Debug("removed file", log.String("path", normPath))
	}

	return &RemoveResult{
		Path:       normPath,
		Deletions:  del,
		Diff:       unifiedDiff,
		BeforeHash: diskHash,
		DryRun:     req.DryRun,
	}, nil
}

// SyncExternalChanges inspects all paths currently tracked in the FileTracker
// against the sandbox filesystem. Any tracked file whose on-disk SHA-256 hash
// differs from its last recorded hash—or that has been deleted on disk—is
// recorded as a SourceExternal change.
func (s *Std) SyncExternalChanges(ctx context.Context) ([]FileChange, error) {
	paths := s.tracker.TrackedPaths()
	var changes []FileChange

	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return changes, err
		}

		lastHash, ok := s.tracker.LastHash(p)
		if !ok || lastHash == "" {
			continue
		}
		prevContent, hasPrevContent := s.tracker.LastContent(p)

		diskBytes, err := s.sandbox.FS().ReadFile(ctx, p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrNotExist) {
				isBin := isBinaryContent(prevContent)

				var del int
				if !isBin {
					_, del = diff.Stats(string(prevContent), "")
				}

				change := FileChange{
					FileChange: api.FileChange{
						Path:       p,
						Source:     api.SourceExternal,
						Tool:       "external",
						Kind:       api.KindDeleted,
						BeforeHash: lastHash,
						AfterHash:  "",
						Additions:  0,
						Deletions:  del,
						Timestamp:  time.Now().UTC(),
					},
					BeforeContent: prevContent,
					IsBinary:      isBin,
				}
				if recErr := s.tracker.RecordChange(ctx, &change); recErr != nil {
					return changes, recErr
				}
				changes = append(changes, change)

				continue
			}

			return changes, err
		}

		diskHash := hash.SHA256Hex(diskBytes)
		if diskHash != lastHash {
			isBin := isBinaryContent(prevContent) || isBinaryContent(diskBytes)

			var add, del int
			if !isBin {
				add, del = diff.Stats(string(prevContent), string(diskBytes))
			}
			kind := api.KindModified
			beforeHash := lastHash

			if !hasPrevContent {
				kind = api.KindCreated
				beforeHash = ""
			}

			change := FileChange{
				FileChange: api.FileChange{
					Path:       p,
					Source:     api.SourceExternal,
					Tool:       "external",
					Kind:       kind,
					BeforeHash: beforeHash,
					AfterHash:  diskHash,
					Additions:  add,
					Deletions:  del,
					Timestamp:  time.Now().UTC(),
				},
				BeforeContent: prevContent,
				AfterContent:  diskBytes,
				IsBinary:      isBin,
			}
			if recErr := s.tracker.RecordChange(ctx, &change); recErr != nil {
				return changes, recErr
			}
			changes = append(changes, change)
		}
	}

	return changes, nil
}

func (s *Std) verifyCAS(normPath, diskHash, expectedHash string) error {
	if expectedHash != "" {
		if diskHash != expectedHash {
			return fmt.Errorf("%w: %s (expected %s, found %s)", ErrFileModified, normPath, expectedHash, diskHash)
		}

		return nil
	}

	lastHash, ok := s.tracker.LastHash(normPath)
	if !ok || lastHash == "" {
		return fmt.Errorf("%w: %s", ErrFileNotRead, normPath)
	}

	if lastHash != diskHash {
		return fmt.Errorf("%w: %s (expected %s, found %s)", ErrFileModified, normPath, lastHash, diskHash)
	}

	return nil
}

type globSet []*fsutils.Glob

func compileGlobs(patterns []string) (globSet, error) {
	var compiled globSet

	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}

		g, err := fsutils.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid glob pattern %q: %v", ErrInvalidArgument, pat, err)
		}
		compiled = append(compiled, g)
	}

	return compiled, nil
}

func (set globSet) matches(paths ...string) bool {
	for _, g := range set {
		if slices.ContainsFunc(paths, g.Match) {
			return true
		}
	}

	return false
}

func patternTargetsHidden(pattern string) bool {
	norm := strings.TrimPrefix(strings.TrimSpace(pattern), "./")
	for seg := range strings.SplitSeq(norm, "/") {
		if strings.HasPrefix(seg, ".") && seg != "." && seg != ".." {
			return true
		}
	}

	return false
}

func hasDotSegment(p string) bool {
	for part := range strings.SplitSeq(p, "/") {
		if strings.HasPrefix(part, ".") && part != "." && part != ".." {
			return true
		}
	}

	return false
}
