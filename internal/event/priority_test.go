package event_test

import (
	"fmt"
	"testing"

	"github.com/FranciscoHonorat/logpipe/internal/event"
	"github.com/stretchr/testify/assert"
)

func TestPriority(t *testing.T) {
	t.Run("String returns canonical lowercase name for each level", func(t *testing.T) {
		tests := []struct {
			level event.PriorityLevel
			want  string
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
			t.Run(tt.want, func(t *testing.T) {
				assert.Equal(t, tt.want, tt.level.String())
			})
		}
	})

	t.Run("ParsePriorityLevel accepts numeric codes, canonical names, and aliases", func(t *testing.T) {
		tests := []struct {
			input   string
			want    event.PriorityLevel
			wantErr error
		}{
			{"0", event.Emerg, nil},
			{"1", event.Alert, nil},
			{"2", event.Crit, nil},
			{"3", event.Err, nil},
			{"4", event.Warning, nil},
			{"5", event.Notice, nil},
			{"6", event.Info, nil},
			{"7", event.Debug, nil},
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
			{"4 ", event.Warning, nil},
			{"WARNING", event.Warning, nil},
			{"warn\n", event.Warning, nil},
			{"unknown", event.PriorityLevel(-1), event.ErrPriorityLevelNotFound},
			{"8", event.PriorityLevel(-1), event.ErrPriorityLevelNotFound},
			{"", event.PriorityLevel(-1), event.ErrPriorityLevelNotFound},
			{"-1", event.PriorityLevel(-1), event.ErrPriorityLevelNotFound},
		}
		for _, tt := range tests {
			t.Run(fmt.Sprintf("%q", tt.input), func(t *testing.T) {
				got, err := event.ParsePriorityLevel(tt.input)
				assert.Equal(t, tt.want, got)
				assert.ErrorIs(t, err, tt.wantErr)
			})
		}
	})

	t.Run("zero value must not be Emerg (missing PRIORITY is not an emergency)", func(t *testing.T) {
		var zeroValue event.PriorityLevel
		assert.NotEqual(t, event.Emerg, zeroValue)
		assert.False(t, zeroValue.IsSet())
		assert.True(t, zeroValue.Valid())
		_, ok := zeroValue.SyslogCode()
		assert.False(t, ok)
	})

	t.Run("SyslogCode maps Emerg..Debug to 0..7 and rejects invalid levels", func(t *testing.T) {
		tests := []struct {
			level event.PriorityLevel
			code  int
			ok    bool
			valid bool
		}{
			{event.PrioridadeAusente, 0, false, true},
			{event.Emerg, 0, true, true},
			{event.Alert, 1, true, true},
			{event.Crit, 2, true, true},
			{event.Err, 3, true, true},
			{event.Warning, 4, true, true},
			{event.Notice, 5, true, true},
			{event.Info, 6, true, true},
			{event.Debug, 7, true, true},
			{event.PriorityLevel(-1), 0, false, false},
			{event.PriorityLevel(9), 0, false, false},
		}

		for _, tt := range tests {
			code, ok := tt.level.SyslogCode()
			assert.Equal(t, tt.code, code)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.ok, tt.level.IsSet())
			assert.Equal(t, tt.valid, tt.level.Valid())
		}
	})

	t.Run("FromSyslogCode maps 0..7 and rejects out-of-range codes", func(t *testing.T) {
		tests := []struct {
			code    int
			want    event.PriorityLevel
			wantErr error
		}{
			{0, event.Emerg, nil},
			{1, event.Alert, nil},
			{2, event.Crit, nil},
			{3, event.Err, nil},
			{4, event.Warning, nil},
			{5, event.Notice, nil},
			{6, event.Info, nil},
			{7, event.Debug, nil},
			{-1, event.PriorityLevel(-1), event.ErrPriorityLevelNotFound},
			{8, event.PriorityLevel(-1), event.ErrPriorityLevelNotFound},
		}

		for _, tt := range tests {
			got, err := event.FromSyslogCode(tt.code)
			assert.Equal(t, tt.want, got)
			assert.ErrorIs(t, err, tt.wantErr)
		}
	})
}
