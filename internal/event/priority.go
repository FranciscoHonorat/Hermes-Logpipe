package event

import (
	"fmt"
	"strconv"
	"strings"
)

type PriorityLevel int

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

func ParsePriorityLevel(s string) (PriorityLevel, error) {
	s = strings.TrimSpace(s)
	s = strings.ToLower(s)
	parseLevel, err := strconv.Atoi(s)
	if err != nil {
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
	switch parseLevel {
	case 0:
		return Emerg, nil
	case 1:
		return Alert, nil
	case 2:
		return Crit, nil
	case 3:
		return Err, nil
	case 4:
		return Warning, nil
	case 5:
		return Notice, nil
	case 6:
		return Info, nil
	case 7:
		return Debug, nil
	default:
		return PriorityLevel(-1), ErrPriorityLevelNotFound
	}
}
