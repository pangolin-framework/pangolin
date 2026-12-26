package identity

import (
	"context"
	"errors"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

const defaultIdentityCacheTTL = 30 * time.Second

// accountAuthSnapshot is the strictly redacted subset of Account safe to store
// in a shared external cache (no PasswordHash, TOTPSecretEnc, or pending secrets).
type accountAuthSnapshot struct {
	ID          string       `json:"id"`
	TenantID    string       `json:"tenant_id"`
	Email       string       `json:"email"`
	Username    string       `json:"username"`
	DisplayName string       `json:"display_name,omitempty"`
	State       AccountState `json:"state"`
	TOTPEnabled bool         `json:"totp_enabled"`
	Revision    int64        `json:"revision"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
}

func snapshotFromAccount(a Account) accountAuthSnapshot {
	return accountAuthSnapshot{
		ID:          a.ID,
		TenantID:    a.TenantID,
		Email:       a.Email,
		Username:    a.Username,
		DisplayName: a.DisplayName,
		State:       a.State,
		TOTPEnabled: a.TOTPEnabled,
		Revision:    a.Revision,
		CreatedAt:   a.CreatedAt,
		UpdatedAt:   a.UpdatedAt,
	}
}

func (a accountAuthSnapshot) toAccount() Account {
	return Account{
		ID:          a.ID,
		TenantID:    a.TenantID,
		Email:       a.Email,
		Username:    a.Username,
		DisplayName: a.DisplayName,
		State:       a.State,
		TOTPEnabled: a.TOTPEnabled,
		Revision:    a.Revision,
		CreatedAt:   a.CreatedAt,
		UpdatedAt:   a.UpdatedAt,
	}
}

// sessionAuthSnapshot omits TokenHash so only metadata lives in external cache.
type sessionAuthSnapshot struct {
	ID              string    `json:"id"`
	AccountID       string    `json:"account_id"`
	TenantID        string    `json:"tenant_id"`
	AccountRevision int64     `json:"account_revision,omitempty"`
	ClientIP        string    `json:"client_ip,omitempty"`
	UserAgent       string    `json:"user_agent,omitempty"`
	Revoked         bool      `json:"revoked"`
	MFAVerified     bool      `json:"mfa_verified"`
	ExpiresAt       time.Time `json:"expires_at"`
	CreatedAt       time.Time `json:"created_at"`
	LastSeenAt      time.Time `json:"last_seen_at"`
}

func snapshotFromSession(s Session) sessionAuthSnapshot {
	return sessionAuthSnapshot{
		ID:              s.ID,
		AccountID:       s.AccountID,
		TenantID:        s.TenantID,
		AccountRevision: s.AccountRevision,
		ClientIP:        s.ClientIP,
		UserAgent:       s.UserAgent,
		Revoked:         s.Revoked,
		MFAVerified:     s.MFAVerified,
		ExpiresAt:       s.ExpiresAt,
		CreatedAt:       s.CreatedAt,
		LastSeenAt:      s.LastSeenAt,
	}
}

func (s sessionAuthSnapshot) toSession() Session {
	return Session{
		ID:              s.ID,
		AccountID:       s.AccountID,
		TenantID:        s.TenantID,
		AccountRevision: s.AccountRevision,
		ClientIP:        s.ClientIP,
		UserAgent:       s.UserAgent,
		Revoked:         s.Revoked,
		MFAVerified:     s.MFAVerified,
		ExpiresAt:       s.ExpiresAt,
		CreatedAt:       s.CreatedAt,
		LastSeenAt:      s.LastSeenAt,
	}
}

func accountCacheKey(tenantID, accountID string) (kcache.Key, error) {
	return kcache.NewKey("identity", tenantID, "acc", accountID)
}

func sessionCacheKey(tenantID, sessionID string) (kcache.Key, error) {
	return kcache.NewKey("identity", tenantID, "sess", sessionID)
}

func sessionHashCacheKey(tokenHash string) (kcache.Key, error) {
	return kcache.HostKey("identity", "sesshash", tokenHash)
}

func (s *Service) cacheActive() bool {
	return s.cfg.Cache != nil && kcache.BackendOf(s.cfg.Cache) != "nop"
}

func (s *Service) getAccountCached(ctx context.Context, tenantID, accountID string) (Account, error) {
	if !s.cacheActive() {
		return s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	}
	k, err := accountCacheKey(tenantID, accountID)
	if err != nil {
		return s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	}
	entry, err := uow.CacheReadThrough(ctx, s.cfg.Cache, k, s.cfg.CacheTTL, func(lctx context.Context) (kcache.Entry[accountAuthSnapshot], error) {
		acc, gerr := s.cfg.Store.GetAccount(lctx, tenantID, accountID)
		if errors.Is(gerr, ErrNotFound) {
			return kcache.Entry[accountAuthSnapshot]{Found: false}, nil
		}
		if gerr != nil {
			return kcache.Entry[accountAuthSnapshot]{}, gerr
		}
		return kcache.Entry[accountAuthSnapshot]{Found: true, Value: snapshotFromAccount(acc)}, nil
	})
	if err != nil {
		return Account{}, err
	}
	if !entry.Found {
		return Account{}, ErrNotFound
	}
	return entry.Value.toAccount(), nil
}

func (s *Service) getSessionCached(ctx context.Context, tenantID, sessionID string) (Session, error) {
	if !s.cacheActive() {
		return s.cfg.Store.GetSession(ctx, tenantID, sessionID)
	}
	k, err := sessionCacheKey(tenantID, sessionID)
	if err != nil {
		return s.cfg.Store.GetSession(ctx, tenantID, sessionID)
	}
	entry, err := uow.CacheReadThrough(ctx, s.cfg.Cache, k, s.cfg.CacheTTL, func(lctx context.Context) (kcache.Entry[sessionAuthSnapshot], error) {
		sess, gerr := s.cfg.Store.GetSession(lctx, tenantID, sessionID)
		if errors.Is(gerr, ErrNotFound) {
			return kcache.Entry[sessionAuthSnapshot]{Found: false}, nil
		}
		if gerr != nil {
			return kcache.Entry[sessionAuthSnapshot]{}, gerr
		}
		return kcache.Entry[sessionAuthSnapshot]{Found: true, Value: snapshotFromSession(sess)}, nil
	})
	if err != nil {
		return Session{}, err
	}
	if !entry.Found {
		return Session{}, ErrNotFound
	}
	return entry.Value.toSession(), nil
}

func (s *Service) getSessionByHashCached(ctx context.Context, tokenHash string) (Session, error) {
	if !s.cacheActive() {
		return s.cfg.Store.GetSessionByTokenHash(ctx, tokenHash)
	}
	k, err := sessionHashCacheKey(tokenHash)
	if err != nil {
		return s.cfg.Store.GetSessionByTokenHash(ctx, tokenHash)
	}
	entry, err := uow.CacheReadThrough(ctx, s.cfg.Cache, k, s.cfg.CacheTTL, func(lctx context.Context) (kcache.Entry[sessionAuthSnapshot], error) {
		sess, gerr := s.cfg.Store.GetSessionByTokenHash(lctx, tokenHash)
		if errors.Is(gerr, ErrNotFound) {
			return kcache.Entry[sessionAuthSnapshot]{Found: false}, nil
		}
		if gerr != nil {
			return kcache.Entry[sessionAuthSnapshot]{}, gerr
		}
		return kcache.Entry[sessionAuthSnapshot]{Found: true, Value: snapshotFromSession(sess)}, nil
	})
	if err != nil {
		return Session{}, err
	}
	if !entry.Found {
		return Session{}, ErrNotFound
	}
	return entry.Value.toSession(), nil
}

func (s *Service) invalidateAccount(ctx context.Context, tenantID, accountID string) {
	if !s.cacheActive() {
		return
	}
	if k, err := accountCacheKey(tenantID, accountID); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, s.cfg.Cache, k)
	}
}

func (s *Service) invalidateSession(ctx context.Context, tenantID, sessionID, tokenHash string) {
	if !s.cacheActive() {
		return
	}
	var keys []kcache.Key
	if sessionID != "" {
		if k, err := sessionCacheKey(tenantID, sessionID); err == nil {
			keys = append(keys, k)
		}
	}
	if tokenHash != "" {
		if k, err := sessionHashCacheKey(tokenHash); err == nil {
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		_ = uow.CacheInvalidateAfterCommit(ctx, s.cfg.Cache, keys...)
	}
}
