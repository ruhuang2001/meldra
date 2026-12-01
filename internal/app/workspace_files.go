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
	var probe [8192]byte
	probeN, probeErr := file.Read(probe[:])
	if probeErr != nil && !errors.Is(probeErr, io.EOF) {
		return "", fmt.Errorf("read file: %w", probeErr)
	}
	if binarySample(probe[:probeN]) {
		return fmt.Sprintf("[binary file; %d bytes; use a binary-aware tool to inspect it]", pathInfo.Size()), nil
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("rewind file: %w", err)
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
	if limit > maxReadLines {
		limit = maxReadLines
	}
	var out strings.Builder
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), maxLineBytes)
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
		if scannedBytes > maxSearchBytes {
			more = true
			break
		}
		if lineNumber > off+limit-1 {
			more = true
			break
		}
		if lineNumber >= off {
			line := fmt.Sprintf("%6d\t%s\n", lineNumber, scanner.Text())
			if out.Len()+len(line) > maxToolOutput {
				more = true
				break
			}
			out.WriteString(line)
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
				if entry.IsDir() && (strings.EqualFold(entry.Name(), ".git") || (dependencyDirectory(entry.Name()) && !withinFold(path, start))) {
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
		notes = append(notes, fmt.Sprintf("[truncated after %d entries; list a subdirectory for the rest]", min(kept, len(items))))
	}
	for _, note := range notes {
		encoded = appendListNote(encoded, note, maxListBytes)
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

func appendListNote(encoded json.RawMessage, note string, limit int) json.RawMessage {
	if len(encoded) <= 2 {
		return encoded
	}
	var items []string
	if err := json.Unmarshal(encoded, &items); err != nil {
		return encoded
	}
	updated, err := json.Marshal(append(items, note))
	if err != nil || len(updated) > limit {
		return encoded
	}
	return updated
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
	max := in.MaxResults
	if max == 0 {
		max = 100
	}
	if max < 1 {
		return "", fmt.Errorf("max_results must be positive")
	}
	if max > maxSearchHits {
		max = maxSearchHits
	}
	var out strings.Builder
	hits := 0
	filesScanned := 0
	query := []byte(in.Query)
	scanBuffer := make([]byte, 64<<10)
	var line []byte
	var limits []string
	longLines := 0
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
		if err := w.contextObservePath(path); err != nil {
			contextSkipped[filepath.Dir(path)] = struct{}{}
		}
		filesScanned++
		file, _, e := openCheckedRegularFile(path, info)
		if e != nil {
			return e
		}
		reason, e := w.searchFile(scanCtx, file, rel, query, pattern, max, scanBuffer, line, &hits, &longLines, &out)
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
	if scanCtx.Err() != nil && w.ctx.Err() == nil {
		stopReason = fmt.Sprintf("time limit (%s)", maxSearchTime)
	}
	if errors.Is(err, errWalkBounded) {
		limits = append(limits, fmt.Sprintf("workspace walk limit (%d entries)", maxSearchEntries))
	} else if err != nil && !errors.Is(err, errStop) {
		return "", err
	}
	if stopReason != "" {
		limits = append(limits, stopReason)
	}
	if len(limits) > 0 || longLines > 0 || len(contextSkipped) > 0 {
		fmt.Fprintf(&out, "[truncated search: %d results from %d files after %s", hits, filesScanned, time.Since(started).Round(time.Millisecond))
		if len(limits) > 0 {
			fmt.Fprintf(&out, "; stopped at the %s", strings.Join(limits, " and "))
		}
		if longLines > 0 {
			fmt.Fprintf(&out, "; %d lines longer than %d KiB were not searched", longLines, maxLineBytes>>10)
		}
		if len(contextSkipped) > 0 {
			fmt.Fprintf(&out, "; %d directories were not recorded as project context, so a scoped AGENTS.md below them may be missing until read_project_context lists the affected paths", len(contextSkipped))
		}
		out.WriteString("]\n")
	}
	return capText(out.String()), nil
}

func (w *Workspace) searchFile(ctx context.Context, file io.Reader, rel string, query []byte, pattern *regexp.Regexp, limit int, scratch, line []byte, hits, longLines *int, out *strings.Builder) (reason string, err error) {
	reader := bufio.NewReaderSize(file, len(scratch))
	lineStart := 1
	overflow, longLine := false, false
	for {
		if err := w.contextErr(); err != nil {
			return "", err
		}
		if ctx.Err() != nil {
			return fmt.Sprintf("time limit (%s)", maxSearchTime), nil
		}
		chunk, readErr := reader.ReadSlice('\n')
		if len(chunk) > 0 && bytes.IndexByte(chunk, 0) >= 0 {
			return "", nil
		}
		if !overflow && len(line)+len(chunk) > maxLineBytes {
			overflow, longLine = true, true
			line = line[:0]
		}
		if !overflow {
			line = append(line, chunk...)
		}
		if readErr == bufio.ErrBufferFull {
			continue
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", readErr
		}
		if n := len(line); n > 0 && line[n-1] == '\n' {
			line = line[:n-1]
		}
		if n := len(line); n > 0 && line[n-1] == '\r' {
			line = line[:n-1]
		}
		if longLine {
			*longLines++
		}
		if !overflow && (len(chunk) > 0 || len(line) > 0) && matchLine(line, query, pattern) {
			writeHit(out, rel, lineStart, line)
			*hits++
			if *hits >= limit {
				return fmt.Sprintf("result limit (max_results=%d)", limit), nil
			}
			if out.Len() >= maxToolOutput-1<<10 {
				return fmt.Sprintf("output limit (%d KiB)", maxToolOutput>>10), nil
			}
		}
		lineStart++
		line = line[:0]
		overflow, longLine = false, false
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

func writeHit(out *strings.Builder, rel string, lineNumber int, line []byte) {
	if len(line) > 16<<10 {
		line = []byte(truncateUTF8Text(string(line), 16<<10, true))
	}
	fmt.Fprintf(out, "%s:%d:%s\n", rel, lineNumber, line)
}
