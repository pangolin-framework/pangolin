// Package paging defines panGOlin's unified, zero-dependency Application Query
// Contract for bounded offset and keyset-cursor pagination, allowlisted sorting,
// scope/filter-bound cursor codecs, and explicit DTO projection helpers.
//
// This package intentionally imports only the Go standard library (no SQL,
// HTTP, runtime, security, or module dependencies). persistence/database
// exposes dialect-neutral SQL primitives without importing this package, and
// transport/http parses query parameters into these contracts.
package paging

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

const (
	// DefaultLimit is the page size applied when PageRequest.Limit is 0.
	DefaultLimit = 50
	// DefaultMaxLimit is the default inclusive upper bound on PageRequest.Limit.
	DefaultMaxLimit = 100
	// DefaultMaxOffset is the default inclusive upper bound on PageRequest.Offset.
	DefaultMaxOffset = 10000
	// DefaultMaxCursorLength bounds raw encoded cursor strings before decoding.
	DefaultMaxCursorLength = 512
	// DefaultMaxSorts bounds the number of sort clauses allowed per request.
	DefaultMaxSorts = 8
)

var (
	// ErrInvalid is the root sentinel for all paging validation and cursor errors.
	ErrInvalid = errors.New("PAGING_INVALID")
	// ErrLimitOutOfRange reports a limit outside [1, MaxLimit] (after defaulting 0).
	ErrLimitOutOfRange = errors.New("PAGING_LIMIT_OUT_OF_RANGE")
	// ErrOffsetOutOfRange reports an offset outside [0, MaxOffset].
	ErrOffsetOutOfRange = errors.New("PAGING_OFFSET_OUT_OF_RANGE")
	// ErrModeConflict reports mutually exclusive offset/cursor usage or a disabled mode.
	ErrModeConflict = errors.New("PAGING_MODE_CONFLICT")
	// ErrCursorInvalid reports a malformed, oversized, expired, or wrongly signed cursor.
	ErrCursorInvalid = errors.New("PAGING_CURSOR_INVALID")
	// ErrCursorMismatch reports a cursor replayed under a different scope, principal, or filter binding.
	ErrCursorMismatch = errors.New("PAGING_CURSOR_MISMATCH")
	// ErrDisallowedSort reports an empty, duplicate, excessive, or non-allowlisted sort field.
	ErrDisallowedSort = errors.New("PAGING_DISALLOWED_SORT")
)

// SortDirection identifies ascending or descending ordering.
type SortDirection string

const (
	SortAsc  SortDirection = "asc"
	SortDesc SortDirection = "desc"
)

// SortField requests ordering on one logical field name.
type SortField struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc,omitempty"`
}

// PageRequest captures caller-supplied pagination and sorting parameters.
// Limit == 0 requests Config.DefaultLimit. Offset and Cursor are mutually exclusive.
type PageRequest struct {
	Limit  int         `json:"limit,omitempty"`
	Offset int         `json:"offset,omitempty"`
	Cursor string      `json:"cursor,omitempty"`
	Sorts  []SortField `json:"sorts,omitempty"`
}

// PageResult is the canonical generic paginated response envelope.
// Items is always encoded as a JSON array (never null) when built with BuildPage/SlicePage/MapPage.
type PageResult[T any] struct {
	Items      []T    `json:"items"`
	Total      int64  `json:"total"`
	Limit      int    `json:"limit"`
	Offset     int    `json:"offset"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

// Config declares bounds and sort allowlists for normalizing a PageRequest.
// The zero value is safe and applies DefaultLimit=50, MaxLimit=100,
// MaxOffset=10000, MaxCursorLength=512, MaxSorts=8, and denies all caller sorts.
type Config struct {
	DefaultLimit    int
	MaxLimit        int
	MaxOffset       int
	DisallowCursor  bool
	DisallowOffset  bool
	MaxCursorLength int
	AllowedSorts    []string
	DefaultSorts    []SortField
	MaxSorts        int
}

// NormalizedRequest holds validated, bounded paging and sort parameters ready
// for a repository or store adapter.
type NormalizedRequest struct {
	Limit  int
	Offset int
	Cursor string
	Sorts  []SortField
}

// FetchLimit returns Limit + 1 (clamped to math.MaxInt) so repositories can
// detect HasMore without a separate probe query.
func (n NormalizedRequest) FetchLimit() int {
	if n.Limit >= math.MaxInt {
		return math.MaxInt
	}
	return n.Limit + 1
}

// UsingCursor reports whether this request continues from a keyset cursor.
func (n NormalizedRequest) UsingCursor() bool {
	return n.Cursor != ""
}

func (c Config) effective() (defaultLimit, maxLimit, maxOffset, maxCursorLen, maxSorts int, allowed map[string]struct{}, err error) {
	if c.DefaultLimit < 0 || c.MaxLimit < 0 || c.MaxOffset < 0 || c.MaxCursorLength < 0 || c.MaxSorts < 0 {
		return 0, 0, 0, 0, 0, nil, fmt.Errorf("%w: negative paging config bound", ErrInvalid)
	}
	maxLimit = c.MaxLimit
	if maxLimit == 0 {
		maxLimit = DefaultMaxLimit
	}
	defaultLimit = c.DefaultLimit
	if defaultLimit == 0 {
		defaultLimit = min(DefaultLimit, maxLimit)
	}
	if defaultLimit > maxLimit {
		return 0, 0, 0, 0, 0, nil, fmt.Errorf("%w: default limit %d exceeds max limit %d", ErrInvalid, defaultLimit, maxLimit)
	}
	maxOffset = c.MaxOffset
	if maxOffset == 0 {
		maxOffset = DefaultMaxOffset
	}
	maxCursorLen = c.MaxCursorLength
	if maxCursorLen == 0 {
		maxCursorLen = DefaultMaxCursorLength
	}
	maxSorts = c.MaxSorts
	if maxSorts == 0 {
		maxSorts = DefaultMaxSorts
	}
	if len(c.AllowedSorts) > 0 {
		allowed = make(map[string]struct{}, len(c.AllowedSorts))
		for _, f := range c.AllowedSorts {
			trimmed := strings.TrimSpace(f)
			if trimmed == "" || trimmed != f {
				return 0, 0, 0, 0, 0, nil, fmt.Errorf("%w: %w: invalid allowlisted sort %q", ErrInvalid, ErrDisallowedSort, f)
			}
			allowed[trimmed] = struct{}{}
		}
	}
	if len(c.DefaultSorts) > 0 {
		if len(c.DefaultSorts) > maxSorts {
			return 0, 0, 0, 0, 0, nil, fmt.Errorf("%w: %w: default sorts exceed max %d", ErrInvalid, ErrDisallowedSort, maxSorts)
		}
		if err := validateSorts(c.DefaultSorts, allowed, true); err != nil {
			return 0, 0, 0, 0, 0, nil, err
		}
	}
	return defaultLimit, maxLimit, maxOffset, maxCursorLen, maxSorts, allowed, nil
}

func validateSorts(sorts []SortField, allowed map[string]struct{}, allowEmptyAllowlist bool) error {
	seen := make(map[string]struct{}, len(sorts))
	for _, s := range sorts {
		if s.Field == "" || strings.TrimSpace(s.Field) != s.Field || containsControl(s.Field) {
			return fmt.Errorf("%w: %w: invalid sort field %q", ErrInvalid, ErrDisallowedSort, s.Field)
		}
		if _, dup := seen[s.Field]; dup {
			return fmt.Errorf("%w: %w: duplicate sort field %q", ErrInvalid, ErrDisallowedSort, s.Field)
		}
		seen[s.Field] = struct{}{}
		if !allowEmptyAllowlist {
			if _, ok := allowed[s.Field]; !ok {
				return fmt.Errorf("%w: %w: sort field %q is not allowed", ErrInvalid, ErrDisallowedSort, s.Field)
			}
		} else if len(allowed) > 0 {
			if _, ok := allowed[s.Field]; !ok {
				return fmt.Errorf("%w: %w: default sort field %q is not in allowlist", ErrInvalid, ErrDisallowedSort, s.Field)
			}
		}
	}
	return nil
}

func containsControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// Normalize validates cfg and req and returns a bounded NormalizedRequest.
// Errors always wrap ErrInvalid plus a specific sentinel (e.g. ErrLimitOutOfRange).
func (c Config) Normalize(req PageRequest) (NormalizedRequest, error) {
	defaultLimit, maxLimit, maxOffset, maxCursorLen, maxSorts, allowed, err := c.effective()
	if err != nil {
		return NormalizedRequest{}, err
	}
	limit := req.Limit
	if limit == 0 {
		limit = defaultLimit
	}
	if limit < 0 || limit > maxLimit {
		return NormalizedRequest{}, fmt.Errorf("%w: %w: limit %d outside [1, %d]", ErrInvalid, ErrLimitOutOfRange, req.Limit, maxLimit)
	}
	if req.Offset < 0 || req.Offset > maxOffset {
		return NormalizedRequest{}, fmt.Errorf("%w: %w: offset %d outside [0, %d]", ErrInvalid, ErrOffsetOutOfRange, req.Offset, maxOffset)
	}
	if req.Offset > 0 && c.DisallowOffset {
		return NormalizedRequest{}, fmt.Errorf("%w: %w: offset pagination is disabled", ErrInvalid, ErrModeConflict)
	}
	cursor := req.Cursor
	if cursor != "" {
		if strings.TrimSpace(cursor) != cursor || containsControl(cursor) {
			return NormalizedRequest{}, fmt.Errorf("%w: %w: cursor contains invalid whitespace or control chars", ErrInvalid, ErrCursorInvalid)
		}
		if len(cursor) > maxCursorLen {
			return NormalizedRequest{}, fmt.Errorf("%w: %w: cursor length %d exceeds %d", ErrInvalid, ErrCursorInvalid, len(cursor), maxCursorLen)
		}
		if c.DisallowCursor {
			return NormalizedRequest{}, fmt.Errorf("%w: %w: cursor pagination is disabled", ErrInvalid, ErrModeConflict)
		}
		if req.Offset > 0 {
			return NormalizedRequest{}, fmt.Errorf("%w: %w: offset and cursor are mutually exclusive", ErrInvalid, ErrModeConflict)
		}
	}
	var sorts []SortField
	if len(req.Sorts) > 0 {
		if len(req.Sorts) > maxSorts {
			return NormalizedRequest{}, fmt.Errorf("%w: %w: sort count %d exceeds %d", ErrInvalid, ErrDisallowedSort, len(req.Sorts), maxSorts)
		}
		if err := validateSorts(req.Sorts, allowed, false); err != nil {
			return NormalizedRequest{}, err
		}
		sorts = slices.Clone(req.Sorts)
	} else if len(c.DefaultSorts) > 0 {
		sorts = slices.Clone(c.DefaultSorts)
	}
	return NormalizedRequest{
		Limit:  limit,
		Offset: req.Offset,
		Cursor: cursor,
		Sorts:  sorts,
	}, nil
}
