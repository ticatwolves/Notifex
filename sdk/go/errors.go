package notifex

import (
	"fmt"
	"time"
)

// Error codes callers commonly branch on (docs/03 §Error codes).
const (
	CodeValidationFailed      = "validation_failed"
	CodeUnauthenticated       = "unauthenticated"
	CodeForbidden             = "forbidden"
	CodeWorkflowNotFound      = "workflow_not_found"
	CodeWorkflowNotActive     = "workflow_not_active"
	CodeWorkflowNotExposed    = "workflow_not_exposed"
	CodeIdempotencyConflict   = "idempotency_conflict"
	CodeScheduleHorizon       = "schedule_horizon_exceeded"
	CodeNotFound              = "not_found"
	CodeConflict              = "conflict"
	CodePayloadExpired        = "payload_expired"
	CodeRateLimited           = "rate_limited"
	CodePlatformSMSDailyLimit = "platform_sms_daily_limit"
	CodeUnavailable           = "unavailable"
)

// Error is an error answer from the API. Use errors.As to get it.
type Error struct {
	StatusCode int
	Code       string
	Message    string
	RequestID  string
	// RetryAfter is the wait the API asked for (Retry-After header), when given.
	RetryAfter time.Duration
	// RetryAt is when a per-notification limit resets (retry_after in the body).
	RetryAt *time.Time
	Details []Problem
}

// Problem locates one issue in a template (template_invalid).
type Problem struct {
	Field, Message string
	Line, Column   int
}

func (e *Error) Error() string {
	s := fmt.Sprintf("notifex: %d %s: %s", e.StatusCode, e.Code, e.Message)
	if e.RequestID != "" {
		s += " (request " + e.RequestID + ")"
	}
	return s
}
