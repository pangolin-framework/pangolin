package externalcred

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type connKey struct{ tenantID, connectionID string }
type principalKey struct {
	tenantID  string
	principal scope.PrincipalRef
}
type tokKey struct {
	tenantID, connectionID string
	principalKind          string
	principalID            string
}

// MemoryStore is an in-process thread-safe Store implementation with optimistic
// version checks for tests and embedded deployments.
type MemoryStore struct {
	mu                    sync.RWMutex
	conns                 map[connKey]Connection
	connectionGenerations map[connKey]int64
	principalGenerations  map[principalKey]int64
	toks                  map[tokKey]PrincipalToken
	clk                   clock.Clock
}

// NewMemoryStore creates a new MemoryStore using clk (or clock.System).
func NewMemoryStore(clk clock.Clock) *MemoryStore {
	return &MemoryStore{
		conns:                 make(map[connKey]Connection),
		connectionGenerations: make(map[connKey]int64),
		principalGenerations:  make(map[principalKey]int64),
		toks:                  make(map[tokKey]PrincipalToken),
		clk:                   clock.Effective(clk),
	}
}

func (m *MemoryStore) now() time.Time { return m.clk.Now().UTC() }

func checkStoreContext(ctx context.Context, tenantID string) error {
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != tenantID {
		return scope.ErrDenied
	}
	return ctx.Err()
}

func cloneConn(c Connection) Connection { return c }

func cloneTok(t PrincipalToken) PrincipalToken {
	if t.ExpiresAt != nil {
		cp := t.ExpiresAt.UTC()
		t.ExpiresAt = &cp
	}
	return t
}

func (m *MemoryStore) CreateConnection(ctx context.Context, conn Connection) (Connection, error) {
	if ctx == nil {
		return Connection{}, ErrInvalid
	}
	if err := checkStoreContext(ctx, conn.TenantID); err != nil {
		return Connection{}, err
	}
	if err := ValidateConnection(conn); err != nil {
		return Connection{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := connKey{conn.TenantID, conn.ConnectionID}
	if _, dup := m.conns[k]; dup {
		return Connection{}, ErrConflict
	}
	now := m.now()
	conn.Version = 1
	conn.CreatedAt = now
	conn.UpdatedAt = now
	m.conns[k] = cloneConn(conn)
	return cloneConn(conn), nil
}

func (m *MemoryStore) UpdateConnection(ctx context.Context, conn Connection, expectedVersion int64) (Connection, error) {
	if ctx == nil || expectedVersion <= 0 {
		return Connection{}, ErrInvalid
	}
	if err := checkStoreContext(ctx, conn.TenantID); err != nil {
		return Connection{}, err
	}
	if err := ValidateConnection(conn); err != nil {
		return Connection{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := connKey{conn.TenantID, conn.ConnectionID}
	cur, ok := m.conns[k]
	if !ok {
		return Connection{}, ErrNotFound
	}
	if cur.Version != expectedVersion {
		return Connection{}, fmt.Errorf("%w: expected version %d, got %d", ErrConflict, expectedVersion, cur.Version)
	}
	conn.Version = expectedVersion + 1
	conn.CreatedAt = cur.CreatedAt
	conn.UpdatedAt = m.now()
	m.conns[k] = cloneConn(conn)
	return cloneConn(conn), nil
}

func (m *MemoryStore) GetConnection(ctx context.Context, tenantID, connectionID string) (Connection, error) {
	if ctx == nil || !validID(tenantID) || !validID(connectionID) {
		return Connection{}, ErrInvalid
	}
	if err := checkStoreContext(ctx, tenantID); err != nil {
		return Connection{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.conns[connKey{tenantID, connectionID}]
	if !ok {
		return Connection{}, ErrNotFound
	}
	return cloneConn(c), nil
}

func (m *MemoryStore) ListConnections(ctx context.Context, tenantID string) ([]Connection, error) {
	if ctx == nil || !validID(tenantID) {
		return nil, ErrInvalid
	}
	if err := checkStoreContext(ctx, tenantID); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Connection
	for _, c := range m.conns {
		if c.TenantID == tenantID {
			out = append(out, cloneConn(c))
		}
	}
	slices.SortFunc(out, func(a, b Connection) int {
		return strings.Compare(a.ConnectionID, b.ConnectionID)
	})
	return out, nil
}

func (m *MemoryStore) DeleteConnection(ctx context.Context, tenantID, connectionID string) error {
	if ctx == nil || !validID(tenantID) || !validID(connectionID) {
		return ErrInvalid
	}
	if err := checkStoreContext(ctx, tenantID); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := connKey{tenantID, connectionID}
	if _, ok := m.conns[k]; !ok {
		return ErrNotFound
	}
	for tk := range m.toks {
		if tk.tenantID == tenantID && tk.connectionID == connectionID {
			return fmt.Errorf("%w: connection still has bound principal tokens", ErrConflict)
		}
	}
	delete(m.conns, k)
	m.connectionGenerations[k]++
	return nil
}

func (m *MemoryStore) GetPrincipalToken(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) (PrincipalToken, error) {
	if ctx == nil || !validID(tenantID) || !validID(connectionID) || !validPrincipal(principal) {
		return PrincipalToken{}, ErrInvalid
	}
	if err := checkStoreContext(ctx, tenantID); err != nil {
		return PrincipalToken{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.toks[tokKey{tenantID, connectionID, principal.Kind, principal.ID}]
	if !ok {
		return PrincipalToken{}, ErrNotFound
	}
	return cloneTok(t), nil
}

func (m *MemoryStore) revisionLocked(k connKey, principal scope.PrincipalRef) OAuthRevision {
	return OAuthRevision{ConnectionVersion: m.conns[k].Version, ConnectionGeneration: m.connectionGenerations[k], PrincipalGeneration: m.principalGenerations[principalKey{k.tenantID, principal}]}
}

func (m *MemoryStore) OAuthRevision(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) (OAuthRevision, error) {
	if ctx == nil || !validID(tenantID) || !validID(connectionID) || !validPrincipal(principal) {
		return OAuthRevision{}, ErrInvalid
	}
	if err := checkStoreContext(ctx, tenantID); err != nil {
		return OAuthRevision{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	k := connKey{tenantID, connectionID}
	if _, ok := m.conns[k]; !ok {
		return OAuthRevision{}, ErrNotFound
	}
	return m.revisionLocked(k, principal), nil
}

func (m *MemoryStore) BindOAuthToken(ctx context.Context, tok PrincipalToken, expected OAuthRevision) (PrincipalToken, error) {
	return m.upsertPrincipalToken(ctx, tok, &expected)
}

func (m *MemoryStore) UpsertPrincipalToken(ctx context.Context, tok PrincipalToken) (PrincipalToken, error) {
	return m.upsertPrincipalToken(ctx, tok, nil)
}

func (m *MemoryStore) upsertPrincipalToken(ctx context.Context, tok PrincipalToken, expected *OAuthRevision) (PrincipalToken, error) {
	if ctx == nil {
		return PrincipalToken{}, ErrInvalid
	}
	if err := checkStoreContext(ctx, tok.TenantID); err != nil {
		return PrincipalToken{}, err
	}
	if tok.State == "" {
		tok.State = TokenStateActive
	}
	if tok.TokenType == "" {
		tok.TokenType = "Bearer"
	}
	if err := ValidatePrincipalToken(tok); err != nil {
		return PrincipalToken{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ck := connKey{tok.TenantID, tok.ConnectionID}
	if expected != nil && (expected.ConnectionVersion <= 0 || m.revisionLocked(ck, tok.Principal) != *expected) {
		return PrincipalToken{}, ErrOAuthState
	}
	if _, ok := m.conns[ck]; !ok {
		return PrincipalToken{}, ErrNotFound
	}
	k := tokKey{tok.TenantID, tok.ConnectionID, tok.Principal.Kind, tok.Principal.ID}
	now := m.now()
	if cur, exists := m.toks[k]; exists {
		tok.Version = cur.Version + 1
		tok.CreatedAt = cur.CreatedAt
	} else {
		tok.Version = 1
		tok.CreatedAt = now
	}
	tok.UpdatedAt = now
	m.toks[k] = cloneTok(tok)
	return cloneTok(tok), nil
}

func (m *MemoryStore) UpdatePrincipalTokenCAS(ctx context.Context, tok PrincipalToken, expectedVersion int64) (PrincipalToken, error) {
	if ctx == nil || expectedVersion <= 0 {
		return PrincipalToken{}, ErrInvalid
	}
	if err := checkStoreContext(ctx, tok.TenantID); err != nil {
		return PrincipalToken{}, err
	}
	if tok.State == "" {
		tok.State = TokenStateActive
	}
	if tok.TokenType == "" {
		tok.TokenType = "Bearer"
	}
	if err := ValidatePrincipalToken(tok); err != nil {
		return PrincipalToken{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tokKey{tok.TenantID, tok.ConnectionID, tok.Principal.Kind, tok.Principal.ID}
	cur, ok := m.toks[k]
	if !ok {
		return PrincipalToken{}, ErrNotFound
	}
	if cur.Version != expectedVersion {
		return PrincipalToken{}, fmt.Errorf("%w: expected version %d, got %d", ErrConflict, expectedVersion, cur.Version)
	}
	tok.Version = expectedVersion + 1
	tok.CreatedAt = cur.CreatedAt
	tok.UpdatedAt = m.now()
	m.toks[k] = cloneTok(tok)
	return cloneTok(tok), nil
}

func (m *MemoryStore) RevokePrincipalToken(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) error {
	if ctx == nil || !validID(tenantID) || !validID(connectionID) || !validPrincipal(principal) {
		return ErrInvalid
	}
	if err := checkStoreContext(ctx, tenantID); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tokKey{tenantID, connectionID, principal.Kind, principal.ID}
	cur, ok := m.toks[k]
	if !ok {
		return ErrNotFound
	}
	cur.State = TokenStateRevoked
	cur.AccessTokenEnc = "[REVOKED]"
	cur.RefreshTokenEnc = ""
	cur.Version++
	cur.UpdatedAt = m.now()
	m.toks[k] = cur
	return nil
}

func (m *MemoryStore) RevokeAllPrincipalTokens(ctx context.Context, tenantID string, principal scope.PrincipalRef) error {
	if ctx == nil || !validID(tenantID) || !validPrincipal(principal) {
		return ErrInvalid
	}
	if err := checkStoreContext(ctx, tenantID); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.principalGenerations[principalKey{tenantID, principal}]++
	now := m.now()
	for k, cur := range m.toks {
		if k.tenantID == tenantID && k.principalKind == principal.Kind && k.principalID == principal.ID {
			cur.State = TokenStateRevoked
			cur.AccessTokenEnc = "[REVOKED]"
			cur.RefreshTokenEnc = ""
			cur.Version++
			cur.UpdatedAt = now
			m.toks[k] = cur
		}
	}
	return nil
}

var _ Store = (*MemoryStore)(nil)
