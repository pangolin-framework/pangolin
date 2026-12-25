// Package ratelimit provides multi-dimensional layered rate limiting
// (fixed window, sliding window, token bucket, tenant-timezone calendar window)
// and three-dimensional atomic pre-deduction login brute-force throttling.
package ratelimit

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

var (
	// ErrInvalid indicates invalid rule, policy, or subject configuration.
	ErrInvalid = errors.New("RATELIMIT_INVALID")
	// ErrRateLimited indicates the request exceeded an active rate limit rule.
	ErrRateLimited error = rateLimitError{code: "RATE_LIMIT_EXCEEDED", status: http.StatusTooManyRequests}
	// ErrLoginThrottled indicates login attempts are currently throttled.
	ErrLoginThrottled error = rateLimitError{code: "LOGIN_THROTTLED", status: http.StatusTooManyRequests}
	// ErrBackendUnavailable indicates the rate-limit store failed under FailClosed mode.
	ErrBackendUnavailable error = rateLimitError{code: "RATE_LIMIT_UNAVAILABLE", status: http.StatusServiceUnavailable}
)

type rateLimitError struct {
	code   string
	status int
}

func (e rateLimitError) Error() string   { return e.code }
func (e rateLimitError) Code() string    { return e.code }
func (e rateLimitError) HTTPStatus() int { return e.status }

// Algorithm identifies a rate limiting algorithm.
type Algorithm string

const (
	FixedWindow   Algorithm = "fixed_window"
	SlidingWindow Algorithm = "sliding_window"
	TokenBucket   Algorithm = "token_bucket"
	CalendarDay   Algorithm = "calendar_day"
	CalendarMonth Algorithm = "calendar_month"
)

// Dimension identifies the aggregation scope of a Rule.
type Dimension string

const (
	DimensionGlobal       Dimension = "global"
	DimensionEdition      Dimension = "edition"
	DimensionTenant       Dimension = "tenant"
	DimensionOrganization Dimension = "organization"
	DimensionScope        Dimension = "scope"
	DimensionUser         Dimension = "user"
	DimensionIP           Dimension = "ip"
)

// FailureMode controls behavior when the underlying Store returns an error.
type FailureMode string

const (
	FailClosed FailureMode = "fail_closed"
	FailOpen   FailureMode = "fail_open"
)

// Rule defines one rate limit constraint along a Dimension.
type Rule struct {
	Name      string
	Dimension Dimension
	Algorithm Algorithm
	Limit     int64
	Window    time.Duration
	Burst     int64  // TokenBucket capacity; defaults to Limit when <= 0.
	Cost      int64  // Cost per request; defaults to 1 when <= 0.
	Edition   string // Optional match filter when Dimension == DimensionEdition.
	ScopeKind string // Optional match filter when Dimension == DimensionScope.
}

// Validate checks that a Rule is well-formed.
func (r Rule) Validate() error {
	if strings.TrimSpace(r.Name) != r.Name || r.Name == "" || r.Limit <= 0 {
		return ErrInvalid
	}
	switch r.Dimension {
	case DimensionGlobal, DimensionEdition, DimensionTenant, DimensionOrganization, DimensionScope, DimensionUser, DimensionIP:
	default:
		return ErrInvalid
	}
	switch r.Algorithm {
	case FixedWindow, SlidingWindow, TokenBucket:
		if r.Window <= 0 {
			return ErrInvalid
		}
	case CalendarDay, CalendarMonth:
	default:
		return ErrInvalid
	}
	if r.Cost < 0 || r.Burst < 0 {
		return ErrInvalid
	}
	if r.Algorithm == TokenBucket {
		if r.effectiveCost() > r.effectiveBurst() {
			return ErrInvalid
		}
	} else if r.effectiveCost() > r.Limit {
		return ErrInvalid
	}
	return nil
}

func (r Rule) effectiveCost() int64 {
	if r.Cost <= 0 {
		return 1
	}
	return r.Cost
}

func (r Rule) effectiveBurst() int64 {
	if r.Burst <= 0 {
		return r.Limit
	}
	return r.Burst
}

// Subject describes the caller context evaluated against rate limit rules.
type Subject struct {
	Endpoint       string
	Edition        string
	TenantID       string
	OrganizationID string
	ScopeKind      string
	ScopeID        string
	UserID         string
	ClientIP       string
	Location       *time.Location // Tenant timezone for CalendarDay / CalendarMonth; defaults to UTC.
}

// Decision captures the evaluation outcome for a single request.
type Decision struct {
	Allowed    bool
	Rule       string
	Limit      int64
	Remaining  int64
	ResetAt    time.Time
	RetryAfter time.Duration
}

// Store is the atomic counter backend implemented by MemoryStore and
// platform/cache/redis Lua scripts.
type Store interface {
	AllowFixedWindow(ctx context.Context, key string, limit, cost int64, window time.Duration, now time.Time) (Decision, error)
	AllowSlidingWindow(ctx context.Context, key string, limit, cost int64, window time.Duration, now time.Time) (Decision, error)
	AllowTokenBucket(ctx context.Context, key string, limit, burst, cost int64, refillWindow time.Duration, now time.Time) (Decision, error)
	AllowCalendarWindow(ctx context.Context, key string, limit, cost int64, windowEnd, now time.Time) (Decision, error)
}

// CalendarWindowBounds computes the local calendar period label and exact UTC
// end timestamp for CalendarDay or CalendarMonth in loc (handling DST).
func CalendarWindowBounds(alg Algorithm, loc *time.Location, now time.Time) (label string, end time.Time, err error) {
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	switch alg {
	case CalendarDay:
		y, m, d := local.Date()
		nextDay := time.Date(y, m, d+1, 0, 0, 0, 0, loc)
		return local.Format("2006-01-02"), nextDay.UTC(), nil
	case CalendarMonth:
		y, m, _ := local.Date()
		nextMonth := time.Date(y, m+1, 1, 0, 0, 0, 0, loc)
		return local.Format("2006-01"), nextMonth.UTC(), nil
	default:
		return "", time.Time{}, ErrInvalid
	}
}
