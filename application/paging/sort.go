package paging

import (
	"fmt"
	"strings"
)

// ParseSortExpr parses a comma-separated sort expression such as
// "-created_at,id", "created_at:desc,id:asc", or "+name".
// Empty raw input returns nil, nil. Empty terms, mixed prefix+suffix syntax
// (e.g. "-name:asc"), invalid directions, control characters, and duplicate
// fields fail closed with ErrInvalid wrapping ErrDisallowedSort.
func ParseSortExpr(raw string) ([]SortField, error) {
	if raw == "" {
		return nil, nil
	}
	if containsControl(raw) {
		return nil, fmt.Errorf("%w: %w: sort expression contains control characters", ErrInvalid, ErrDisallowedSort)
	}
	parts := strings.Split(raw, ",")
	out := make([]SortField, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		term := strings.TrimSpace(part)
		if term == "" {
			return nil, fmt.Errorf("%w: %w: empty sort term", ErrInvalid, ErrDisallowedSort)
		}
		hasPrefix := term[0] == '-' || term[0] == '+'
		desc := false
		if hasPrefix {
			desc = term[0] == '-'
			term = term[1:]
		}
		if term == "" {
			return nil, fmt.Errorf("%w: %w: empty sort field", ErrInvalid, ErrDisallowedSort)
		}
		field := term
		if idx := strings.IndexByte(term, ':'); idx >= 0 {
			if hasPrefix {
				return nil, fmt.Errorf("%w: %w: sort term cannot combine prefix and direction suffix", ErrInvalid, ErrDisallowedSort)
			}
			field = strings.TrimSpace(term[:idx])
			dirRaw := strings.ToLower(strings.TrimSpace(term[idx+1:]))
			if strings.ContainsRune(term[idx+1:], ':') {
				return nil, fmt.Errorf("%w: %w: malformed sort direction in %q", ErrInvalid, ErrDisallowedSort, part)
			}
			switch SortDirection(dirRaw) {
			case SortAsc:
				desc = false
			case SortDesc:
				desc = true
			default:
				return nil, fmt.Errorf("%w: %w: invalid sort direction %q", ErrInvalid, ErrDisallowedSort, dirRaw)
			}
		}
		if field == "" || strings.TrimSpace(field) != field || strings.ContainsAny(field, " \t\r\n") {
			return nil, fmt.Errorf("%w: %w: invalid sort field %q", ErrInvalid, ErrDisallowedSort, field)
		}
		if _, dup := seen[field]; dup {
			return nil, fmt.Errorf("%w: %w: duplicate sort field %q", ErrInvalid, ErrDisallowedSort, field)
		}
		seen[field] = struct{}{}
		out = append(out, SortField{Field: field, Desc: desc})
	}
	return out, nil
}
