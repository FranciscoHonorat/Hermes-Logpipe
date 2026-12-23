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

func TestSanitizeUTF8(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
		want  string
	}{
		{
			name:  "empty",
			input: nil,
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
	t.Run("reads LF, CRLF, and final line without trailing newline", func(t *testing.T) {
		input := "first\nsecond\r\nthird"
		var gotLines []string
		var gotNums []int

		err := logio.ScanLines(context.Background(), strings.NewReader(input), func(lineNum int, line []byte) error {
			gotNums = append(gotNums, lineNum)
			gotLines = append(gotLines, string(line))
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, []int{1, 2, 3}, gotNums)
		assert.Equal(t, []string{"first", "second", "third"}, gotLines)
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

	t.Run("stops on context cancellation", func(t *testing.T) {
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
}

func TestDefaultHost(t *testing.T) {
	assert.Equal(t, "custom-host", logio.DefaultHost("custom-host"))
	assert.NotEmpty(t, logio.DefaultHost(""))
}
