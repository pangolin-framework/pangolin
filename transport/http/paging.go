package http

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/application/paging"
)

// ParsePageRequestRaw strictly extracts limit, offset, cursor, and sort query
// parameters into a paging.PageRequest without applying Config bounds.
// Explicit non-positive limit, negative offset, duplicate scalar parameters,
// malformed integers, or invalid sort expressions return a 400 ProblemError
// wrapping ErrValidation and the specific paging.Err* sentinel.
func ParsePageRequestRaw(r *http.Request) (paging.PageRequest, error) {
	if r == nil || r.URL == nil {
		return paging.PageRequest{}, nil
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return paging.PageRequest{}, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation)
	}
	return parsePageValues(q)
}

func parsePageValues(q url.Values) (paging.PageRequest, error) {
	var req paging.PageRequest

	if vals, ok := q["limit"]; ok {
		if len(vals) != 1 {
			return paging.PageRequest{}, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, paging.ErrLimitOutOfRange))
		}
		raw := strings.TrimSpace(vals[0])
		if raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				return paging.PageRequest{}, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, paging.ErrLimitOutOfRange))
			}
			req.Limit = n
		}
	}

	if vals, ok := q["offset"]; ok {
		if len(vals) != 1 {
			return paging.PageRequest{}, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, paging.ErrOffsetOutOfRange))
		}
		raw := strings.TrimSpace(vals[0])
		if raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				return paging.PageRequest{}, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, paging.ErrOffsetOutOfRange))
			}
			req.Offset = n
		}
	}

	if vals, ok := q["cursor"]; ok {
		if len(vals) != 1 {
			return paging.PageRequest{}, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, paging.ErrCursorInvalid))
		}
		raw := vals[0]
		if raw != "" {
			if strings.TrimSpace(raw) != raw {
				return paging.PageRequest{}, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, paging.ErrCursorInvalid))
			}
			req.Cursor = raw
		}
	}

	if vals, ok := q["sort"]; ok {
		seen := map[string]struct{}{}
		for _, raw := range vals {
			if raw == "" {
				continue
			}
			parsed, err := paging.ParseSortExpr(raw)
			if err != nil {
				return paging.PageRequest{}, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, err))
			}
			for _, sf := range parsed {
				if _, dup := seen[sf.Field]; dup {
					return paging.PageRequest{}, NewProblemError(
						http.StatusBadRequest,
						"MALFORMED_REQUEST",
						fmt.Errorf("%w: %w: %w: duplicate sort %q", ErrValidation, paging.ErrInvalid, paging.ErrDisallowedSort, sf.Field),
					)
				}
				seen[sf.Field] = struct{}{}
				req.Sorts = append(req.Sorts, sf)
			}
		}
	}

	return req, nil
}

// ParsePageRequest extracts limit, offset, cursor, and sort query parameters
// from r and normalizes them against cfg. Validation failures return a 400
// *ProblemError wrapping both ErrValidation and the underlying paging.Err*.
func ParsePageRequest(r *http.Request, cfg paging.Config) (paging.NormalizedRequest, error) {
	raw, err := ParsePageRequestRaw(r)
	if err != nil {
		return paging.NormalizedRequest{}, err
	}
	norm, err := cfg.Normalize(raw)
	if err != nil {
		return paging.NormalizedRequest{}, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, err))
	}
	return norm, nil
}
