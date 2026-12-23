package logio_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/FranciscoHonorat/logpipe/internal/logio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type errReader struct {
	data []byte
	err  error
	done bool
}

func (r *errReader) Read(p []byte) (int, error) {
	if !r.done && len(r.data) > 0 {
		r.done = true
		n := copy(p, r.data)
		return n, r.err
	}
	return 0, r.err
}

func TestSanitizeUTF8(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
		want  string
	}{
		{
			name:  "nil slice",
			input: nil,
			want:  "",
		},
		{
			name:  "empty non-nil slice",
			input: []byte{},
			want:  "",
		},
		{
			name:  "valid ASCII and UTF-8",
			input: []byte("serviço iniciado: ação ok"),
			want:  "serviço iniciado: ação ok",
		},
		{
			name:  "invalid UTF-8 bytes replaced with U+FFFD",
			input: []byte{'o', 'k', ' ', 0xff, 0xfe, ' ', 'e', 'n', 'd'},
			want:  "ok \uFFFD end",
		},
		{
			name:  "truncated 2-byte UTF-8 sequence at EOF",
			input: []byte{'a', 0xc3},
			want:  "a\uFFFD",
		},
		{
			name:  "truncated 3-byte UTF-8 sequence at EOF",
			input: []byte{'b', 0xe2, 0x82},
			want:  "b\uFFFD",
		},
		{
			name:  "embedded NUL byte remains valid UTF-8",
			input: []byte{'a', 0x00, 'b'},
			want:  "a\x00b",
		},
		{
			name:  "ANSI escape bytes remain valid UTF-8",
			input: []byte{0x1b, '[', '3', '3', 'm', 'W', 'A', 'R', 'N'},
			want:  "\x1b[33mWARN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := logio.SanitizeUTF8(tt.input)
			assert.True(t, utf8.ValidString(got))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseLocalTime(t *testing.T) {
	const layout = "2006-01-02 15:04:05"

	sp, err := time.LoadLocation("America/Sao_Paulo")
	require.NoError(t, err)
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	require.NoError(t, err)
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	require.NoError(t, err)

	tests := []struct {
		name    string
		value   string
		loc     *time.Location
		want    time.Time
		wantErr bool
	}{
		{
			name:  "America/Sao_Paulo UTC-3 converts to UTC",
			value: "2026-10-08 09:05:42",
			loc:   sp,
			want:  time.Date(2026, 10, 8, 12, 5, 42, 0, time.UTC),
		},
		{
			name:  "Asia/Tokyo UTC+9 crosses day boundary backwards to UTC",
			value: "2026-10-08 02:15:00",
			loc:   tokyo,
			want:  time.Date(2026, 10, 7, 17, 15, 0, 0, time.UTC),
		},
		{
			name:  "Asia/Kolkata fractional UTC+05:30 offset",
			value: "2026-10-08 06:00:00",
			loc:   kolkata,
			want:  time.Date(2026, 10, 8, 0, 30, 0, 0, time.UTC),
		},
		{
			name:  "America/New_York summer DST (EDT UTC-4)",
			value: "2026-07-15 10:00:00",
			loc:   ny,
			want:  time.Date(2026, 7, 15, 14, 0, 0, 0, time.UTC),
		},
		{
			name:  "America/New_York winter standard (EST UTC-5)",
			value: "2026-01-15 10:00:00",
			loc:   ny,
			want:  time.Date(2026, 1, 15, 15, 0, 0, 0, time.UTC),
		},
		{
			name:    "empty timestamp fails",
			value:   "",
			loc:     time.UTC,
			wantErr: true,
		},
		{
			name:    "invalid timestamp fails",
			value:   "not-a-timestamp",
			loc:     time.UTC,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := logio.ParseLocalTime(layout, tt.value, tt.loc)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, time.UTC, got.Location())
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("nil location falls back to time.Local and returns UTC", func(t *testing.T) {
		got, err := logio.ParseLocalTime(layout, "2026-10-08 09:05:42", nil)
		require.NoError(t, err)
		assert.Equal(t, time.UTC, got.Location())
		expected, err := time.ParseInLocation(layout, "2026-10-08 09:05:42", time.Local)
		require.NoError(t, err)
		assert.Equal(t, expected.UTC(), got)
	})
}

func TestScanLines(t *testing.T) {
	t.Run("reads LF, CRLF, blank lines, embedded CR, and final line without newline", func(t *testing.T) {
		input := "first\n\nsecond\r\nmid\rcr\nthird"
		var gotLines []string
		var gotNums []int

		err := logio.ScanLines(context.Background(), strings.NewReader(input), func(lineNum int, line []byte) error {
			gotNums = append(gotNums, lineNum)
			gotLines = append(gotLines, string(line))
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, []int{1, 2, 3, 4, 5}, gotNums)
		assert.Equal(t, []string{"first", "", "second", "mid\rcr", "third"}, gotLines)
	})

	t.Run("handles empty reader without calling callback", func(t *testing.T) {
		called := false
		err := logio.ScanLines(context.Background(), strings.NewReader(""), func(int, []byte) error {
			called = true
			return nil
		})
		require.NoError(t, err)
		assert.False(t, called)
	})

	t.Run("handles lines larger than 64KB bufio.Scanner limit", func(t *testing.T) {
		huge := strings.Repeat("a", 128*1024)
		var got string

		err := logio.ScanLines(context.Background(), strings.NewReader(huge+"\n"), func(_ int, line []byte) error {
			got = string(line)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, len(huge), len(got))
	})

	t.Run("returns immediately if context is already canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		called := false
		err := logio.ScanLines(ctx, strings.NewReader("one\ntwo\n"), func(int, []byte) error {
			called = true
			return nil
		})
		assert.ErrorIs(t, err, context.Canceled)
		assert.False(t, called)
	})

	t.Run("stops on context cancellation mid-stream", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		count := 0

		err := logio.ScanLines(ctx, strings.NewReader("one\ntwo\nthree\n"), func(int, []byte) error {
			count++
			cancel()
			return nil
		})
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, count)
	})

	t.Run("propagates callback error", func(t *testing.T) {
		sentinel := errors.New("stop here")
		err := logio.ScanLines(context.Background(), strings.NewReader("one\ntwo\n"), func(int, []byte) error {
			return sentinel
		})
		assert.ErrorIs(t, err, sentinel)
	})

	t.Run("propagates underlying reader I/O error immediately", func(t *testing.T) {
		readErr := errors.New("i/o failure")
		called := false

		err := logio.ScanLines(context.Background(), &errReader{err: readErr}, func(int, []byte) error {
			called = true
			return nil
		})
		assert.ErrorIs(t, err, readErr)
		assert.False(t, called)
	})

	t.Run("delivers partial data then returns reader I/O error", func(t *testing.T) {
		readErr := errors.New("truncated stream")
		var got []string

		err := logio.ScanLines(context.Background(), &errReader{data: []byte("partial"), err: readErr}, func(_ int, line []byte) error {
			got = append(got, string(line))
			return nil
		})
		assert.ErrorIs(t, err, readErr)
		assert.Equal(t, []string{"partial"}, got)
	})
}

func TestDefaultHost(t *testing.T) {
	assert.Equal(t, "custom-host", logio.DefaultHost("custom-host"))
	assert.NotEmpty(t, logio.DefaultHost(""))
}

func BenchmarkSanitizeUTF8(b *testing.B) {
	valid := []byte("2026-10-08 09:05:42 upgrade sudo:amd64 1.9.17p2-1ubuntu3.1 1.9.17p2-1ubuntu3.2")
	invalid := []byte{'m', 's', 'g', ' ', 0xff, 0xfe, ' ', 'e', 'n', 'd'}

	b.Run("valid", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = logio.SanitizeUTF8(valid)
		}
	})

	b.Run("invalid", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = logio.SanitizeUTF8(invalid)
		}
	})
}

func BenchmarkScanLines(b *testing.B) {
	payload := strings.Repeat("2026-10-08 09:05:42 status installed sudo:amd64 1.9.17p2-1ubuntu3.2\n", 100)
	ctx := context.Background()

	b.ReportAllocs()
	for b.Loop() {
		if err := logio.ScanLines(ctx, strings.NewReader(payload), func(int, []byte) error {
			return nil
		}); err != nil {
			b.Fatal(err)
		}
	}
}
