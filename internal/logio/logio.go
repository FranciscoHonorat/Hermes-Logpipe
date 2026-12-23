// Package logio provides shared streaming, UTF-8 sanitization, timezone conversion,
// and rotated/compressed file reading utilities for Logpipe producers.
package logio

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// ParseErrorFunc is called when a malformed log record is skipped during streaming.
type ParseErrorFunc func(lineNum int, raw string, err error)

// SanitizeUTF8 converts b into a valid UTF-8 string, replacing invalid byte sequences with U+FFFD.
func SanitizeUTF8(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

// ParseLocalTime parses value using layout in loc (defaulting to time.Local when nil) and returns UTC.
func ParseLocalTime(layout, value string, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.Local
	}
	ts, err := time.ParseInLocation(layout, value, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse local time %q: %w", value, err)
	}
	return ts.UTC(), nil
}

// DefaultHost returns host when non-empty, or falls back to the OS hostname.
func DefaultHost(host string) string {
	if host != "" {
		return host
	}
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return h
}

// ScanLines streams lines of arbitrary length from r, invoking fn with 1-based line numbers
// and line bytes stripped of trailing LF/CRLF. It stops early on context cancellation or fn error.
func ScanLines(ctx context.Context, r io.Reader, fn func(lineNum int, line []byte) error) error {
	br := bufio.NewReader(r)
	lineNum := 0

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			lineNum++
			trimmed := bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
			if cbErr := fn(lineNum, trimmed); cbErr != nil {
				return cbErr
			}
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}
