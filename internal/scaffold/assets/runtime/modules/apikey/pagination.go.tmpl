package apikey

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	// DefaultPageLimit is the page size used when ListRequest.Limit is 0.
	DefaultPageLimit = 50
	// MaxPageLimit bounds ListRequest.Limit.
	MaxPageLimit = 100
	// MaxPageOffset bounds ListRequest.Offset; deeper pages use Cursor.
	MaxPageOffset = 10000
	// maxCursorLength rejects oversized cursors before decoding.
	maxCursorLength = 512
)

// KeyStatusFilter narrows a paginated listing by key lifecycle state.
type KeyStatusFilter string

const (
	StatusAll     KeyStatusFilter = ""
	StatusActive  KeyStatusFilter = "active"
	StatusExpired KeyStatusFilter = "expired"
	StatusRevoked KeyStatusFilter = "revoked"
)

// Valid reports whether f is a supported status filter.
func (f KeyStatusFilter) Valid() bool {
	switch f {
	case StatusAll, StatusActive, StatusExpired, StatusRevoked:
		return true
	default:
		return false
	}
}

// ListRequest requests one page of API keys inside the caller's active scope,
// ordered by created_at DESC, id ASC. Use either Offset (bounded page numbers)
// or Cursor (stable keyset continuation), never both.
type ListRequest struct {
	Limit  int             `json:"limit,omitempty"`
	Offset int             `json:"offset,omitempty"`
	Cursor string          `json:"cursor,omitempty"`
	Status KeyStatusFilter `json:"status,omitempty"`
	Mode   AuthorityMode   `json:"mode,omitempty"`
}

// KeyPage is one page of sanitized API keys. Total counts every key matching
// the filters (independent of Offset/Cursor). NextCursor is set when HasMore.
type KeyPage struct {
	Items      []APIKey `json:"items"`
	Total      int64    `json:"total"`
	Limit      int      `json:"limit"`
	Offset     int      `json:"offset"`
	NextCursor string   `json:"next_cursor,omitempty"`
	HasMore    bool     `json:"has_more"`
}

// PageCursor is the decoded keyset position of the last item of a page.
type PageCursor struct {
	CreatedAt time.Time
	ID        string
}

// PageQuery is the validated Store-level query. Store implementations return
// at most Limit keys ordered by created_at DESC, id ASC that come strictly
// after After (when set), skipping Offset keys, plus the total count of keys
// matching Status/Mode/Creator ignoring After and Offset. Status filters are
// evaluated against Now.
type PageQuery struct {
	Limit   int
	Offset  int
	After   *PageCursor
	Status  KeyStatusFilter
	Mode    AuthorityMode
	Creator *scope.PrincipalRef
	Now     time.Time
}

type cursorPayload struct {
	CreatedAt string `json:"t"`
	ID        string `json:"i"`
	Binding   string `json:"b"`
}

// cursorBinding ties a cursor to the scope and filters it was issued for, so
// it cannot be replayed against another tenant, scope, creator or filter.
func cursorBinding(target scope.ScopeRef, q PageQuery) string {
	h := sha256.New()
	for _, part := range []string{target.TenantID, target.Kind, target.ID, string(q.Status), string(q.Mode)} {
		_, _ = fmt.Fprintf(h, "%d:%s|", len(part), part)
	}
	if q.Creator != nil {
		_, _ = fmt.Fprintf(h, "c%d:%s|%d:%s", len(q.Creator.Kind), q.Creator.Kind, len(q.Creator.ID), q.Creator.ID)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func encodeCursor(binding string, last APIKey) string {
	raw, _ := json.Marshal(cursorPayload{CreatedAt: last.CreatedAt.UTC().Format(time.RFC3339Nano), ID: last.ID, Binding: binding})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeCursor validates cursor against binding and returns its position.
func decodeCursor(binding, cursor string) (*PageCursor, error) {
	if len(cursor) > maxCursorLength {
		return nil, fmt.Errorf("%w: cursor too long", ErrInvalid)
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed cursor", ErrInvalid)
	}
	var p cursorPayload
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil || dec.More() {
		return nil, fmt.Errorf("%w: malformed cursor", ErrInvalid)
	}
	if p.Binding != binding {
		return nil, fmt.Errorf("%w: cursor does not match scope or filters", ErrInvalid)
	}
	t, err := time.Parse(time.RFC3339Nano, p.CreatedAt)
	if err != nil || p.ID == "" || strings.TrimSpace(p.ID) != p.ID {
		return nil, fmt.Errorf("%w: malformed cursor", ErrInvalid)
	}
	return &PageCursor{CreatedAt: t.UTC(), ID: p.ID}, nil
}

// buildPageQuery validates req and produces the Store query; Limit is the
// requested page size (callers fetch Limit+1 to detect more pages).
func (s *Service) buildPageQuery(target scope.ScopeRef, creator *scope.PrincipalRef, req ListRequest) (PageQuery, string, int, error) {
	limit := req.Limit
	if limit == 0 {
		limit = DefaultPageLimit
	}
	if limit < 0 || limit > MaxPageLimit {
		return PageQuery{}, "", 0, fmt.Errorf("%w: limit must be between 1 and %d", ErrInvalid, MaxPageLimit)
	}
	if req.Offset < 0 || req.Offset > MaxPageOffset {
		return PageQuery{}, "", 0, fmt.Errorf("%w: offset must be between 0 and %d", ErrInvalid, MaxPageOffset)
	}
	if req.Offset > 0 && req.Cursor != "" {
		return PageQuery{}, "", 0, fmt.Errorf("%w: offset and cursor are mutually exclusive", ErrInvalid)
	}
	if !req.Status.Valid() {
		return PageQuery{}, "", 0, fmt.Errorf("%w: unsupported status %q", ErrInvalid, req.Status)
	}
	if req.Mode != "" && !req.Mode.Valid() {
		return PageQuery{}, "", 0, fmt.Errorf("%w: unsupported mode %q", ErrInvalid, req.Mode)
	}
	q := PageQuery{Limit: limit + 1, Offset: req.Offset, Status: req.Status, Mode: req.Mode, Creator: creator, Now: s.now()}
	binding := cursorBinding(target, q)
	if req.Cursor != "" {
		after, err := decodeCursor(binding, req.Cursor)
		if err != nil {
			return PageQuery{}, "", 0, err
		}
		q.After = after
	}
	return q, binding, limit, nil
}

func (s *Service) listPage(ctx context.Context, target scope.ScopeRef, creator *scope.PrincipalRef, req ListRequest, fetch func(PageQuery) ([]APIKey, int64, error)) (KeyPage, error) {
	q, binding, limit, err := s.buildPageQuery(target, creator, req)
	if err != nil {
		return KeyPage{}, err
	}
	items, total, err := fetch(q)
	if err != nil {
		return KeyPage{}, err
	}
	page := KeyPage{Items: make([]APIKey, 0, min(len(items), limit)), Total: total, Limit: limit, Offset: req.Offset}
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
	}
	for _, k := range items {
		if k.Scope != target {
			return KeyPage{}, scope.ErrDenied
		}
		page.Items = append(page.Items, sanitizeKey(k))
	}
	if page.HasMore {
		page.NextCursor = encodeCursor(binding, items[len(items)-1])
	}
	return page, nil
}

// ListPage returns one page of API keys inside the active scope. It requires
// the read permission and never returns secret hashes.
func (s *Service) ListPage(ctx context.Context, authz policy.Authorizer, req ListRequest) (KeyPage, error) {
	if s == nil || s.cfg.Store == nil || ctx == nil {
		return KeyPage{}, ErrInvalid
	}
	if err := policy.Require(ctx, authz, s.permRead(), nil); err != nil {
		return KeyPage{}, err
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return KeyPage{}, scope.ErrDenied
	}
	return s.listPage(ctx, b.Ref, nil, req, func(q PageQuery) ([]APIKey, int64, error) {
		return s.cfg.Store.ListPage(ctx, b.Ref, q)
	})
}

// ListByCreatorPage returns one page of API keys created by creator inside the
// active scope. Self-lookup needs no read permission; another creator's keys
// require it. Secret hashes are never returned.
func (s *Service) ListByCreatorPage(ctx context.Context, authz policy.Authorizer, creator scope.PrincipalRef, req ListRequest) (KeyPage, error) {
	if s == nil || s.cfg.Store == nil || ctx == nil || strings.TrimSpace(creator.Kind) == "" || strings.TrimSpace(creator.ID) == "" {
		return KeyPage{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return KeyPage{}, scope.ErrDenied
	}
	if creator != b.Principal {
		if authz == nil {
			return KeyPage{}, scope.ErrDenied
		}
		if err := policy.Require(ctx, authz, s.permRead(), nil); err != nil {
			return KeyPage{}, err
		}
	}
	c := creator
	return s.listPage(ctx, b.Ref, &c, req, func(q PageQuery) ([]APIKey, int64, error) {
		items, total, err := s.cfg.Store.ListPage(ctx, b.Ref, q)
		if err != nil {
			return nil, 0, err
		}
		for _, k := range items {
			if k.Creator != c {
				return nil, 0, scope.ErrDenied
			}
		}
		return items, total, nil
	})
}
