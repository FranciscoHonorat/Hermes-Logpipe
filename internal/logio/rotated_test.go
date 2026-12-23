package logio_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/FranciscoHonorat/logpipe/internal/logio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeGzipFile(t *testing.T, path, content string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, err := gz.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
}

func TestResolveRotatedFiles(t *testing.T) {
	t.Run("orders rotated plain and gzip files chronologically oldest first", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "dpkg.log")

		require.NoError(t, os.WriteFile(base, []byte("current\n"), 0o600))
		require.NoError(t, os.WriteFile(base+".1", []byte("prev1\n"), 0o600))
		writeGzipFile(t, base+".2.gz", "prev2\n")
		writeGzipFile(t, base+".10.gz", "prev10\n")
		// Unrelated files and directories must be ignored.
		for _, ignored := range []string{
			base + ".bak",
			base + ".0",
			base + ".01",
			base + ".-1",
			base + ".+1",
			base + ".abc",
			base + ".1.gz.tmp",
			base + "2",
			filepath.Join(dir, "other.log"),
		} {
			require.NoError(t, os.WriteFile(ignored, []byte("ignore\n"), 0o600))
		}
		require.NoError(t, os.Mkdir(base+".3", 0o700))

		files, err := logio.ResolveRotatedFiles(base)
		require.NoError(t, err)

		assert.Equal(t, []string{
			base + ".10.gz",
			base + ".2.gz",
			base + ".1",
			base,
		}, files)
	})

	t.Run("resolves single current file without rotations", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "dpkg.log")
		require.NoError(t, os.WriteFile(base, []byte("only-current\n"), 0o600))

		files, err := logio.ResolveRotatedFiles(base)
		require.NoError(t, err)
		assert.Equal(t, []string{base}, files)
	})

	t.Run("resolves rotated files even when current log file does not yet exist", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "dpkg.log")
		writeGzipFile(t, base+".2.gz", "two\n")
		require.NoError(t, os.WriteFile(base+".1", []byte("one\n"), 0o600))

		files, err := logio.ResolveRotatedFiles(base)
		require.NoError(t, err)
		assert.Equal(t, []string{base + ".2.gz", base + ".1"}, files)
	})

	t.Run("orders gzip before plain when same rotation rank coexists", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "history.log")

		writeGzipFile(t, base+".1.gz", "gz1\n")
		require.NoError(t, os.WriteFile(base+".1", []byte("plain1\n"), 0o600))
		writeGzipFile(t, base+".gz", "gz0\n")
		require.NoError(t, os.WriteFile(base, []byte("plain0\n"), 0o600))

		files, err := logio.ResolveRotatedFiles(base)
		require.NoError(t, err)
		assert.Equal(t, []string{
			base + ".1.gz",
			base + ".1",
			base + ".gz",
			base,
		}, files)
	})

	t.Run("supports explicit .gz path directly", func(t *testing.T) {
		dir := t.TempDir()
		gzPath := filepath.Join(dir, "history.log.1.gz")
		writeGzipFile(t, gzPath, "compressed\n")

		files, err := logio.ResolveRotatedFiles(gzPath)
		require.NoError(t, err)
		assert.Equal(t, []string{gzPath}, files)
	})

	t.Run("unhappy paths", func(t *testing.T) {
		dir := t.TempDir()
		gzDir := filepath.Join(dir, "fake.log.gz")
		require.NoError(t, os.Mkdir(gzDir, 0o700))

		cases := []struct {
			name    string
			path    string
			wantErr error
		}{
			{
				name:    "empty path",
				path:    "",
				wantErr: os.ErrInvalid,
			},
			{
				name:    "whitespace-only path",
				path:    "   ",
				wantErr: os.ErrInvalid,
			},
			{
				name:    "root directory path",
				path:    "/",
				wantErr: os.ErrInvalid,
			},
			{
				name:    "parent directory path",
				path:    "..",
				wantErr: os.ErrInvalid,
			},
			{
				name:    "missing explicit .gz file",
				path:    filepath.Join(dir, "missing.log.1.gz"),
				wantErr: os.ErrNotExist,
			},
			{
				name:    "directory ending with .gz",
				path:    gzDir,
				wantErr: os.ErrNotExist,
			},
			{
				name:    "missing parent directory",
				path:    filepath.Join(dir, "nonexistent", "dpkg.log"),
				wantErr: os.ErrNotExist,
			},
			{
				name:    "no matching files in existing directory",
				path:    filepath.Join(dir, "missing.log"),
				wantErr: os.ErrNotExist,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := logio.ResolveRotatedFiles(tc.path)
				assert.ErrorIs(t, err, tc.wantErr)
			})
		}
	})
}

func TestOpenFile(t *testing.T) {
	t.Run("opens plain and gzip files transparently", func(t *testing.T) {
		dir := t.TempDir()
		plain := filepath.Join(dir, "plain.log")
		gz := filepath.Join(dir, "archived.log.1.gz")

		require.NoError(t, os.WriteFile(plain, []byte("plain-content"), 0o600))
		writeGzipFile(t, gz, "gzip-content")

		rc1, err := logio.OpenFile(plain)
		require.NoError(t, err)
		b1, err := io.ReadAll(rc1)
		require.NoError(t, err)
		require.NoError(t, rc1.Close())
		assert.Equal(t, "plain-content", string(b1))

		rc2, err := logio.OpenFile(gz)
		require.NoError(t, err)
		b2, err := io.ReadAll(rc2)
		require.NoError(t, err)
		require.NoError(t, rc2.Close())
		assert.Equal(t, "gzip-content", string(b2))
	})

	t.Run("returns error for empty 0-byte .gz file", func(t *testing.T) {
		dir := t.TempDir()
		emptyGz := filepath.Join(dir, "empty.log.1.gz")
		require.NoError(t, os.WriteFile(emptyGz, nil, 0o600))

		_, err := logio.OpenFile(emptyGz)
		assert.ErrorIs(t, err, io.EOF)
	})

	t.Run("returns error for missing file", func(t *testing.T) {
		_, err := logio.OpenFile(filepath.Join(t.TempDir(), "missing.log"))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}

func TestForEachRotated(t *testing.T) {
	t.Run("streams mixed gzip and plain rotated files in chronological order with exact paths", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "dpkg.log")

		writeGzipFile(t, base+".2.gz", "month-2\n")
		require.NoError(t, os.WriteFile(base+".1", []byte("month-1\n"), 0o600))
		require.NoError(t, os.WriteFile(base, []byte("current\n"), 0o600))

		var paths, contents []string
		err := logio.ForEachRotated(context.Background(), base, func(path string, r io.Reader) error {
			b, err := io.ReadAll(r)
			if err != nil {
				return err
			}
			paths = append(paths, path)
			contents = append(contents, string(b))
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, []string{base + ".2.gz", base + ".1", base}, paths)
		assert.Equal(t, []string{"month-2\n", "month-1\n", "current\n"}, contents)
	})

	t.Run("returns os.ErrNotExist when basePath has no files", func(t *testing.T) {
		err := logio.ForEachRotated(context.Background(), filepath.Join(t.TempDir(), "missing.log"), func(_ string, _ io.Reader) error {
			return nil
		})
		assert.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("returns error on corrupt gzip file", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "dpkg.log")
		require.NoError(t, os.WriteFile(base+".1.gz", []byte("not-gzip-data"), 0o600))

		err := logio.ForEachRotated(context.Background(), base, func(_ string, _ io.Reader) error {
			return nil
		})
		assert.Error(t, err)
	})

	t.Run("propagates callback error", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "dpkg.log")
		require.NoError(t, os.WriteFile(base, []byte("line\n"), 0o600))

		sentinel := errors.New("consumer failed")
		err := logio.ForEachRotated(context.Background(), base, func(_ string, _ io.Reader) error {
			return sentinel
		})
		assert.ErrorIs(t, err, sentinel)
	})

	t.Run("returns immediately when context is already canceled", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "dpkg.log")
		require.NoError(t, os.WriteFile(base, []byte("line\n"), 0o600))

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		called := false
		err := logio.ForEachRotated(ctx, base, func(_ string, _ io.Reader) error {
			called = true
			return nil
		})
		assert.ErrorIs(t, err, context.Canceled)
		assert.False(t, called)
	})

	t.Run("respects context cancellation between files", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "dpkg.log")
		require.NoError(t, os.WriteFile(base+".1", []byte("old\n"), 0o600))
		require.NoError(t, os.WriteFile(base, []byte("new\n"), 0o600))

		ctx, cancel := context.WithCancel(context.Background())
		seen := 0
		err := logio.ForEachRotated(ctx, base, func(_ string, _ io.Reader) error {
			seen++
			cancel()
			return nil
		})
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, seen)
	})
}
