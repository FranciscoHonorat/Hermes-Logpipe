// Package event defines the canonical normalized JSONL event contract emitted by Logpipe producers.
package event

import "errors"

var (
	// ErrPriorityLevelNotFound indicates a syslog priority string or numeric code is unrecognized.
	ErrPriorityLevelNotFound = errors.New("priority level not found")
	// ErrMissingTime indicates an event does not carry a timestamp.
	ErrMissingTime = errors.New("event time is required")
	// ErrInvalidTime indicates an event timestamp is not valid RFC 3339.
	ErrInvalidTime = errors.New("invalid event time")
	// ErrInvalidSource indicates an event source is outside the supported producer set.
	ErrInvalidSource = errors.New("invalid event source")
	// ErrInvalidPriority indicates an event priority is outside the valid PriorityLevel range.
	ErrInvalidPriority = errors.New("invalid event priority")
	// ErrInconsistentPriority indicates priority and level fields disagree in serialized input.
	ErrInconsistentPriority = errors.New("priority and level do not match")
)
