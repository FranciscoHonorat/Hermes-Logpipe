package event

import (
	"fmt"
	"strconv"
	"strings"
)

// PriorityLevel represents a syslog severity level where the zero value means absent.
type PriorityLevel int

// Syslog severity levels offset by 1 so the zero value (PrioridadeAusente) is never Emerg.
const (
	PrioridadeAusente PriorityLevel = iota
	Emerg
	Alert
	Crit
	Err
	Warning
	Notice
	Info
	Debug
)

const (
	minSyslogCode = 0
	maxSyslogCode = int(Debug - Emerg)
)

var priorityNames = [...]string{
	Emerg:   "emerg",
	Alert:   "alert",
	Crit:    "crit",
	Err:     "err",
	Warning: "warning",
	Notice:  "notice",
	Info:    "info",
	Debug:   "debug",
}

var priorityAliases = map[string]PriorityLevel{
	"panic": Emerg,
	"error": Err,
	"warn":  Warning,
}

// Valid reports whether p is PrioridadeAusente or a recognized syslog priority level.
func (p PriorityLevel) Valid() bool {
	return p == PrioridadeAusente || p.IsSet()
}

// IsSet reports whether p represents an explicit syslog priority level (Emerg through Debug).
func (p PriorityLevel) IsSet() bool {
	return p >= Emerg && p <= Debug
}

// SyslogCode returns the numeric syslog severity code (0..7) and true when p is set.
func (p PriorityLevel) SyslogCode() (int, bool) {
	if !p.IsSet() {
		return 0, false
	}
	return int(p - Emerg), true
}

// String returns the canonical lowercase name of the priority level.
func (p PriorityLevel) String() string {
	if p == PrioridadeAusente {
		return "missing priority"
	}
	if p.IsSet() {
		return priorityNames[p]
	}
	return fmt.Sprintf("unknown priority level: %d", p)
}

// ParsePriorityLevel parses a syslog numeric code ("0".."7") or level name into a PriorityLevel.
func ParsePriorityLevel(s string) (PriorityLevel, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if code, err := strconv.Atoi(s); err == nil {
		return FromSyslogCode(code)
	}
	for p := Emerg; p <= Debug; p++ {
		if priorityNames[p] == s {
			return p, nil
		}
	}
	if p, ok := priorityAliases[s]; ok {
		return p, nil
	}
	return PriorityLevel(-1), ErrPriorityLevelNotFound
}

// FromSyslogCode converts a numeric syslog severity code (0..7) into a PriorityLevel.
func FromSyslogCode(code int) (PriorityLevel, error) {
	if code < minSyslogCode || code > maxSyslogCode {
		return PriorityLevel(-1), ErrPriorityLevelNotFound
	}
	return Emerg + PriorityLevel(code), nil
}
