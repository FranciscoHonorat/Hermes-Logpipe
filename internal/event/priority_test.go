package event_test

import (
	"testing"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/stretchr/testify/assert"
)

func TestPriority(t *testing.T) {
	t.Run("should return the correct priority value for each level", func(t *testing.T) {
		tests := []struct {
			level    event.PriorityLevel
			expected string
		}{
			{event.PrioridadeAusente, "missing priority"},
			{event.Emerg, "emerg"},
			{event.Alert, "alert"},
			{event.Crit, "crit"},
			{event.Err, "err"},
			{event.Warning, "warning"},
			{event.Notice, "notice"},
			{event.Info, "info"},
			{event.Debug, "debug"},
			{event.PriorityLevel(100), "unknown priority level: 100"},
		}
		for _, tt := range tests {
			t.Run(tt.expected, func(t *testing.T) {
				assert.Equal(t, tt.expected, tt.level.String())
			})
		}
	})

	t.Run("Parse priority level", func(t *testing.T) {
		tests := []struct {
			level       string
			expected    event.PriorityLevel
			expectedErr error
		}{
			{"0", event.Emerg, nil},
			{"1", event.Alert, nil},
			{"2", event.Crit, nil},
			{"3", event.Err, nil},
			{"4", event.Warning, nil},
			{"5", event.Notice, nil},
			{"6", event.Info, nil},
			{"7", event.Debug, nil},
			{"unknown", event.PriorityLevel(-1), event.ErrPriorityLevelNotFound},
			{"emerg", event.Emerg, nil},
			{"alert", event.Alert, nil},
			{"crit", event.Crit, nil},
			{"err", event.Err, nil},
			{"warning", event.Warning, nil},
			{"notice", event.Notice, nil},
			{"info", event.Info, nil},
			{"debug", event.Debug, nil},
			{"panic", event.Emerg, nil},
			{"error", event.Err, nil},
			{"warn", event.Warning, nil},
			{"8", event.PriorityLevel(-1), event.ErrPriorityLevelNotFound},
			{"", event.PriorityLevel(-1), event.ErrPriorityLevelNotFound},
			{"-1", event.PriorityLevel(-1), event.ErrPriorityLevelNotFound},
			{"4 ", event.Warning, nil},
			{"WARNING", event.Warning, nil},
			{"warn\n", event.Warning, nil},
		}
		for _, tt := range tests {
			t.Run(tt.expected.String(), func(t *testing.T) {
				actual, err := event.ParsePriorityLevel(tt.level)
				assert.Equal(t, tt.expected.String(), actual.String())
				assert.Equal(t, tt.expectedErr, err)
			})
		}
	})

	t.Run("zero value must not be Emerg (missing PRIORITY is not an emergency)", func(t *testing.T) {
		var zeroValue event.PriorityLevel
		assert.NotEqual(t, event.Emerg, zeroValue)
	})
}
