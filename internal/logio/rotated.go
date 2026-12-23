package logio

import (
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type rotatedEntry struct {
	path string
	rank int
	gzip bool
}

// ResolveRotatedFiles returns existing log files matching basePath and its logrotate siblings
// (.1, .2.gz, ...) ordered chronologically from oldest to newest.
func ResolveRotatedFiles(basePath string) ([]string, error) {
	clean := filepath.Clean(basePath)
	base := filepath.Base(clean)
	if strings.TrimSpace(basePath) == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return nil, fmt.Errorf("resolve rotated files %q: %w", basePath, os.ErrInvalid)
	}

	if strings.HasSuffix(clean, ".gz") {
		return resolveSingleGzip(clean)
	}

	matched, err := collectRotatedEntries(filepath.Dir(clean), base)
	if err != nil {
		return nil, err
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("resolve rotated files %q: %w", clean, os.ErrNotExist)
	}

	sortRotatedEntries(matched)

	paths := make([]string, len(matched))
	for i, m := range matched {
		paths[i] = m.path
	}
	return paths, nil
}

func resolveSingleGzip(clean string) ([]string, error) {
	info, err := os.Stat(clean)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("resolve rotated files %q: %w", clean, os.ErrNotExist)
	}
	return []string{clean}, nil
}

func collectRotatedEntries(dir, base string) ([]rotatedEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var matched []rotatedEntry
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		rank, isGzip, ok := parseRotationName(base, entry.Name())
		if !ok {
			continue
		}
		matched = append(matched, rotatedEntry{
			path: filepath.Join(dir, entry.Name()),
			rank: rank,
			gzip: isGzip,
		})
	}
	return matched, nil
}

// sortRotatedEntries orders entries chronologically: higher rotation numbers are older and come first.
func sortRotatedEntries(entries []rotatedEntry) {
	slices.SortFunc(entries, func(a, b rotatedEntry) int {
		return cmp.Or(
			cmp.Compare(b.rank, a.rank),
			cmp.Compare(gzipOrder(a.gzip), gzipOrder(b.gzip)),
		)
	})
}

func gzipOrder(isGzip bool) int {
	if isGzip {
		return 0
	}
	return 1
}

func parseRotationName(base, name string) (rank int, isGzip bool, ok bool) {
	if name == base {
		return 0, false, true
	}
	if name == base+".gz" {
		return 0, true, true
	}

	rest, found := strings.CutPrefix(name, base+".")
	if !found {
		return 0, false, false
	}

	rest, isGzip = strings.CutSuffix(rest, ".gz")
	n, err := strconv.Atoi(rest)
	if err != nil || n <= 0 || strconv.Itoa(n) != rest {
		return 0, false, false
	}
	return n, isGzip, true
}

type gzipReadCloser struct {
	gz *gzip.Reader
	f  *os.File
}

func (g *gzipReadCloser) Read(p []byte) (int, error) {
	return g.gz.Read(p)
}

func (g *gzipReadCloser) Close() error {
	return errors.Join(g.gz.Close(), g.f.Close())
}

// OpenFile opens a plain or gzip-compressed (.gz) log file for reading.
func OpenFile(path string) (io.ReadCloser, error) {
	clean := filepath.Clean(path)
	// #nosec G304 -- log file paths are explicitly configured by the caller or resolved from basePath.
	f, err := os.Open(clean)
	if err != nil {
		return nil, err
	}

	if !strings.HasSuffix(clean, ".gz") {
		return f, nil
	}

	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return &gzipReadCloser{gz: gz, f: f}, nil
}

// ForEachRotated resolves basePath and its rotated siblings chronologically, opening and closing
// each file deterministically before passing its reader to fn.
func ForEachRotated(ctx context.Context, basePath string, fn func(path string, r io.Reader) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	paths, err := ResolveRotatedFiles(basePath)
	if err != nil {
		return err
	}

	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := processFile(path, fn); err != nil {
			return err
		}
	}
	return nil
}

func processFile(path string, fn func(path string, r io.Reader) error) error {
	rc, err := OpenFile(path)
	if err != nil {
		return err
	}
	fnErr := fn(path, rc)
	closeErr := rc.Close()
	if fnErr != nil {
		return fnErr
	}
	return closeErr
}
