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

// Valid reports whether p is PrioridadeAusente or a recognized syslog priority level.
func (p PriorityLevel) Valid() bool {
	return p >= PrioridadeAusente && p <= Debug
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
	switch p {
	case PrioridadeAusente:
		return "missing priority"
	case Emerg:
		return "emerg"
	case Alert:
		return "alert"
	case Crit:
		return "crit"
	case Err:
		return "err"
	case Warning:
		return "warning"
	case Notice:
		return "notice"
	case Info:
		return "info"
	case Debug:
		return "debug"
	default:
		return fmt.Sprintf("unknown priority level: %d", p)
	}
}

// ParsePriorityLevel parses a syslog numeric code ("0".."7") or level name into a PriorityLevel.
func ParsePriorityLevel(s string) (PriorityLevel, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if code, err := strconv.Atoi(s); err == nil {
		return FromSyslogCode(code)
	}
	switch s {
	case "emerg", "panic":
		return Emerg, nil
	case "alert":
		return Alert, nil
	case "crit":
		return Crit, nil
	case "err", "error":
		return Err, nil
	case "warning", "warn":
		return Warning, nil
	case "notice":
		return Notice, nil
	case "info":
		return Info, nil
	case "debug":
		return Debug, nil
	default:
		return PriorityLevel(-1), ErrPriorityLevelNotFound
	}
}

// FromSyslogCode converts a numeric syslog severity code (0..7) into a PriorityLevel.
func FromSyslogCode(code int) (PriorityLevel, error) {
	if code < 0 || code > 7 {
		return PriorityLevel(-1), ErrPriorityLevelNotFound
	}
	return Emerg + PriorityLevel(code), nil
}
