package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func readEditableFile(path string) ([]byte, bool, fs.FileMode, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, false, 0o644, nil
	}
	if err != nil {
		return nil, false, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, 0, fmt.Errorf("target is not a regular file")
	}
	if info.Size() > maxEditableFileBytes {
		return nil, false, 0, fmt.Errorf("refusing to edit %s: file exceeds the %d byte editable-file limit", filepath.Base(path), maxEditableFileBytes)
	}

	file, openedInfo, err := openCheckedRegularFile(path, info)
	if err != nil {
		return nil, false, 0, err
	}
	defer file.Close()
	if openedInfo.Size() > maxEditableFileBytes {
		return nil, false, 0, fmt.Errorf("refusing to edit %s: file exceeds the %d byte editable-file limit", filepath.Base(path), maxEditableFileBytes)
	}
	contents, err := io.ReadAll(io.LimitReader(file, int64(maxEditableFileBytes)+1))
	if err != nil {
		return nil, false, 0, err
	}
	if len(contents) > maxEditableFileBytes {
		return nil, false, 0, fmt.Errorf("refusing to edit %s: file exceeds the %d byte editable-file limit", filepath.Base(path), maxEditableFileBytes)
	}
	return contents, true, openedInfo.Mode().Perm(), nil
}

func openCheckedRegularFile(path string, expected fs.FileInfo) (*os.File, fs.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if !opened.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, fmt.Errorf("target is not a regular file")
	}
	if expected == nil || !os.SameFile(expected, opened) {
		_ = file.Close()
		return nil, nil, fmt.Errorf("file changed while it was being opened")
	}
	return file, opened, nil
}

func (w *Workspace) readFile(raw json.RawMessage) (string, error) {
	var in struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := decodeToolInput(raw, &in, "path"); err != nil {
		return "", err
	}
	if err := w.contextErr(); err != nil {
		return "", fmt.Errorf("read file cancelled: %w", err)
	}
	p, err := w.resolve(in.Path, false)
	if err != nil {
		return "", err
	}
	if err := w.contextObservePath(p); err != nil {
		return "", err
	}
	pathInfo, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if !pathInfo.Mode().IsRegular() {
		return "", fmt.Errorf("read_file only supports regular files")
	}
	file, _, err := openCheckedRegularFile(p, pathInfo)
	if err != nil {
		return "", err
	}
	defer file.Close()
	const probeSize = 8192
	reader := bufio.NewReaderSize(file, probeSize)
	probe, probeErr := reader.Peek(probeSize)
	if probeErr != nil && !errors.Is(probeErr, io.EOF) {
		return "", fmt.Errorf("read file: %w", probeErr)
	}
	if binarySample(probe) {
		return fmt.Sprintf("[binary file; %d bytes; use a binary-aware tool to inspect it]", pathInfo.Size()), nil
	}
	off := in.Offset
	if off == 0 {
		off = 1
	}
	if off < 1 {
		return "", fmt.Errorf("offset must be at least 1")
	}
	limit := in.Limit
	if limit == 0 {
		limit = 200
	}
	if limit < 1 {
		return "", fmt.Errorf("limit must be positive")
	}
	limit = min(limit, maxReadLines)
	var out strings.Builder
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, probeSize), maxLineBytes)
	lineNumber, shown, scannedBytes := 0, 0, 0
	more := false
	for scanner.Scan() {
		if err := w.contextErr(); err != nil {
			return "", fmt.Errorf("read file cancelled: %w", err)
		}
		if binarySample(scanner.Bytes()) {
			return fmt.Sprintf("[binary file; %d bytes; use a binary-aware tool to inspect it]", pathInfo.Size()), nil
		}
		lineNumber++
		scannedBytes += len(scanner.Bytes()) + 1
		if scannedBytes > maxSearchBytes || shown == limit {
			more = true
			break
		}
		if lineNumber >= off {
			var digits [20]byte
			number := strconv.AppendInt(digits[:0], int64(lineNumber), 10)
			padding := max(0, 6-len(number))
			if out.Len()+padding+len(number)+len(scanner.Bytes())+2 > maxToolOutput {
				more = true
				break
			}
			out.WriteString("      "[:padding])
			out.Write(number)
			out.WriteByte('\t')
			out.Write(scanner.Bytes())
			out.WriteByte('\n')
			shown++
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read file lines: %w", err)
	}
	start, end := 0, 0
	if shown > 0 {
		start, end = off, off+shown-1
	}
	fmt.Fprintf(&out, "[lines %d-%d; truncated=%t]", start, end, more)
	return out.String(), nil
}

func binarySample(sample []byte) bool {
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	if utf8.Valid(sample) {
		return false
	}
	lastRune := len(sample) - 1
	for lastRune >= 0 && !utf8.RuneStart(sample[lastRune]) {
		lastRune--
	}
	return lastRune < 0 || utf8.FullRune(sample[lastRune:]) || !utf8.Valid(sample[:lastRune])
}

func (w *Workspace) walk(start string, fn fs.WalkDirFunc) error {
	return w.walkSkipping(start, fn, nil)
}

func (w *Workspace) walkSkipping(start string, fn fs.WalkDirFunc, onSkip func(string)) error {
	return w.walkSkippingBounded(start, maxWalkEntries, fn, onSkip)
}

func (w *Workspace) walkSkippingBounded(start string, maxEntries int, fn fs.WalkDirFunc, onSkip func(string)) error {
	if err := w.contextErr(); err != nil {
		return err
	}
	entry, err := os.Lstat(start)
	if err != nil {
		return err
	}
	rootEntry := fs.FileInfoToDirEntry(entry)
	if err := fn(start, rootEntry, nil); err != nil {
		return err
	}
	if !rootEntry.IsDir() {
		return nil
	}
	visited := 0
	var visit func(string) error
	visit = func(directory string) error {
		if err := w.contextErr(); err != nil {
			return err
		}
		handle, err := os.Open(directory)
		if err != nil {
			return err
		}
		defer handle.Close()
		for {
			if err := w.contextErr(); err != nil {
				return err
			}
			entries, readErr := handle.ReadDir(128)
			for _, entry := range entries {
				if err := w.contextErr(); err != nil {
					return err
				}
				visited++
				if visited > maxEntries {
					return errWalkBounded
				}
				path := filepath.Join(directory, entry.Name())
				if entry.IsDir() && (strings.EqualFold(entry.Name(), ".git") || dependencyDirectory(entry.Name())) {
					if onSkip != nil && !strings.EqualFold(entry.Name(), ".git") {
						onSkip(path)
					}
					continue
				}
				protected := false
				for _, protectedPath := range w.protected {
					if entry.IsDir() && withinFold(protectedPath, path) {
						protected = true
						break
					}
				}
				if protected || entry.Type()&os.ModeSymlink != 0 {
					continue
				}
				if err := fn(path, entry, nil); err != nil {
					if errors.Is(err, fs.SkipDir) && entry.IsDir() {
						continue
					}
					return err
				}
				if entry.IsDir() {
					if err := visit(path); err != nil {
						return err
					}
				}
			}
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			if readErr != nil {
				return readErr
			}
		}
	}
	return visit(start)
}

func (w *Workspace) listFiles(raw json.RawMessage) (string, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decodeToolInput(raw, &in); err != nil {
		return "", err
	}
	p, err := w.resolve(in.Path, false)
	if err != nil {
		return "", err
	}
	if err := w.contextObservePath(p); err != nil {
		return "", err
	}
	var items []string
	var skipped []string
	bytesUsed := 0
	truncated := false
	errListStop := errors.New("list bounded")
	err = w.walkSkipping(p, func(path string, d fs.DirEntry, _ error) error {
		if path == p {
			return nil
		}
		rel, _ := filepath.Rel(w.root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			rel += "/"
		}
		items = append(items, rel)
		bytesUsed += len(rel) + 3
		if len(items) >= maxListEntries || bytesUsed >= maxListBytes {
			truncated = true
			return errListStop
		}
		return nil
	}, func(path string) {
		rel, _ := filepath.Rel(w.root, path)
		skipped = append(skipped, filepath.ToSlash(rel)+"/")
	})
	if errors.Is(err, errWalkBounded) {
		truncated = true
	} else if err != nil && !errors.Is(err, errListStop) {
		return "", err
	}
	encoded, kept := encodeListItems(items, listBytesBudget)
	truncated = truncated || kept < len(items)
	var notes []string
	if len(skipped) > 0 {
		const maxSkipped = 8
		if len(skipped) > maxSkipped {
			skipped = append(skipped[:maxSkipped], fmt.Sprintf("and %d more", len(skipped)-maxSkipped))
		}
		notes = append(notes, "[skipped dependency directories: "+strings.Join(skipped, ", ")+"]")
	}
	if truncated {
		notes = append(notes, fmt.Sprintf("[truncated after %d entries; list a subdirectory for the rest]", kept))
	}
	items = items[:kept]
	for _, note := range notes {
		withNote := append(items, note)
		updated, _ := json.Marshal(withNote)
		if len(updated) <= maxListBytes {
			items = withNote
			encoded = updated
		}
	}
	return capText(string(encoded)), nil
}

func encodeListItems(items []string, limit int) (json.RawMessage, int) {
	encoded, _ := json.Marshal(items)
	if len(encoded) <= limit {
		return encoded, len(items)
	}
	low, high := 0, len(items)
	for low < high {
		middle := (low + high + 1) / 2
		candidate, _ := json.Marshal(items[:middle])
		if len(candidate) <= limit {
			low = middle
		} else {
			high = middle - 1
		}
	}
	encoded, _ = json.Marshal(items[:low])
	return encoded, low
}

func dependencyDirectory(name string) bool {
	switch strings.ToLower(name) {
	case "node_modules", "bower_components", "vendor", ".venv", "venv", "__pycache__", ".mypy_cache", ".pytest_cache", ".ruff_cache", ".tox", ".gradle", ".next", ".nuxt", ".parcel-cache", "pods", ".cargo", "target":
		return true
	}
	return false
}

func (w *Workspace) searchFiles(raw json.RawMessage) (string, error) {
	var in struct {
		Query, Path, Glob string
		Regex             bool `json:"regex"`
		MaxResults        int  `json:"max_results"`
	}
	if err := decodeToolInput(raw, &in, "query"); err != nil {
		return "", err
	}
	if in.Query == "" {
		return "", fmt.Errorf("query must not be empty")
	}
	var pattern *regexp.Regexp
	if in.Regex {
		var err error
		pattern, err = regexp.Compile(in.Query)
		if err != nil {
			return "", fmt.Errorf("invalid search regular expression: %w", err)
		}
	}
	p, err := w.resolve(in.Path, false)
	if err != nil {
		return "", err
	}
	if err := w.contextObservePath(p); err != nil {
		return "", err
	}
	started := time.Now()
	scanCtx, cancel := context.WithTimeout(w.ctx, maxSearchTime)
	defer cancel()
	if in.MaxResults == 0 {
		in.MaxResults = 100
	}
	if in.MaxResults < 1 {
		return "", fmt.Errorf("max_results must be positive")
	}
	search := fileSearch{
		reader: bufio.NewReaderSize(nil, 64<<10), query: []byte(in.Query),
		pattern: pattern, limit: min(in.MaxResults, maxSearchHits),
	}
	filesScanned := 0
	lastDir := ""
	contextSkipped := map[string]struct{}{}
	errStop := errors.New("bounded")
	stopReason := ""
	err = w.walkSkippingBounded(p, maxSearchEntries, func(path string, d fs.DirEntry, _ error) error {
		if err := w.contextErr(); err != nil {
			return err
		}
		if scanCtx.Err() != nil {
			stopReason = fmt.Sprintf("time limit (%s)", maxSearchTime)
			return errStop
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, _ := filepath.Rel(w.root, path)
		rel = filepath.ToSlash(rel)
		if in.Glob != "" {
			ok, e := filepath.Match(in.Glob, rel)
			if e == nil && !ok && !strings.Contains(in.Glob, "/") {
				ok, e = filepath.Match(in.Glob, filepath.Base(rel))
			}
			if e != nil {
				return e
			}
			if !ok {
				return nil
			}
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if dir := filepath.Dir(path); dir != lastDir {
			if err := w.contextObservePath(path); err != nil {
				contextSkipped[dir] = struct{}{}
			} else {
				lastDir = dir
			}
		}
		filesScanned++
		file, _, e := openCheckedRegularFile(path, info)
		if e != nil {
			return e
		}
		reason, e := w.searchFile(scanCtx, file, rel, &search)
		closeErr := file.Close()
		if e != nil {
			return e
		}
		if closeErr != nil {
			return closeErr
		}
		if reason != "" {
			stopReason = reason
			return errStop
		}
		return nil
	}, nil)
	if errors.Is(err, errWalkBounded) {
		stopReason = fmt.Sprintf("workspace walk limit (%d entries)", maxSearchEntries)
	} else if err != nil && !errors.Is(err, errStop) {
		return "", err
	}
	out := &search.out
	if stopReason != "" || search.longLines > 0 {
		fmt.Fprintf(out, "[truncated search: %d results from %d files after %s", search.hits, filesScanned, time.Since(started).Round(time.Millisecond))
		if stopReason != "" {
			fmt.Fprintf(out, "; stopped at the %s", stopReason)
		}
		if search.longLines > 0 {
			fmt.Fprintf(out, "; %d lines longer than %d KiB were not searched", search.longLines, maxLineBytes>>10)
		}
		out.WriteString("]\n")
	}
	if len(contextSkipped) > 0 {
		fmt.Fprintf(out, "[project context warning: %d directories were not recorded as project context; scoped AGENTS.md instructions may be missing]\n", len(contextSkipped))
	}
	return capText(out.String()), nil
}

type fileSearch struct {
	reader                 *bufio.Reader
	query, spill           []byte
	pattern                *regexp.Regexp
	limit, hits, longLines int
	out                    strings.Builder
}

func (w *Workspace) searchFile(ctx context.Context, file io.Reader, rel string, s *fileSearch) (string, error) {
	s.reader.Reset(file)
	s.spill = s.spill[:0]
	lineNumber := 1
	overflow := false
	for {
		if ctx.Err() != nil {
			if err := w.contextErr(); err != nil {
				return "", err
			}
			return fmt.Sprintf("time limit (%s)", maxSearchTime), nil
		}
		line, readErr := s.reader.ReadSlice('\n')
		if bytes.IndexByte(line, 0) >= 0 {
			return "", nil
		}
		overflow = overflow || len(s.spill)+len(line) > maxLineBytes
		if readErr == bufio.ErrBufferFull {
			if !overflow {
				s.spill = append(s.spill, line...)
			}
			continue
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", readErr
		}
		if overflow {
			s.longLines++
		} else if len(line)+len(s.spill) > 0 {
			if len(s.spill) > 0 {
				s.spill = append(s.spill, line...)
				line = s.spill
			}
			line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
			if matchLine(line, s.query, s.pattern) {
				if reason := s.addHit(rel, lineNumber, line); reason != "" {
					return reason, nil
				}
			}
		}
		lineNumber++
		s.spill = s.spill[:0]
		overflow = false
		if readErr != nil {
			return "", nil
		}
	}
}

func matchLine(line, query []byte, pattern *regexp.Regexp) bool {
	if pattern != nil {
		return pattern.Match(line)
	}
	return bytes.Contains(line, query)
}

func (s *fileSearch) addHit(rel string, lineNumber int, line []byte) string {
	if s.hits >= s.limit {
		return fmt.Sprintf("result limit (max_results=%d)", s.limit)
	}
	if len(line) > 16<<10 {
		line = []byte(truncateUTF8Text(string(line), 16<<10, true))
	}
	var digits [20]byte
	number := strconv.AppendInt(digits[:0], int64(lineNumber), 10)
	const hitBudget = maxToolOutput - (1 << 10)
	if s.out.Len()+len(rel)+len(number)+len(line)+3 > hitBudget {
		return fmt.Sprintf("output limit (%d KiB)", maxToolOutput>>10)
	}
	s.out.WriteString(rel)
	s.out.WriteByte(':')
	s.out.Write(number)
	s.out.WriteByte(':')
	s.out.Write(line)
	s.out.WriteByte('\n')
	s.hits++
	return ""
}
