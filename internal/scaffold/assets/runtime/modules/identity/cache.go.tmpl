package identity

import (
	"context"
	"errors"
	"log/slog"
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
// AccSessVer binds the cached session to its account's session epoch so
// RevokeAllAccountSessions / RevokeOtherSessions invalidate even legacy
// AccountRevision == 0 sessions immediately in O(1).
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
	AccSessVer      string    `json:"asv,omitempty"`
}

func snapshotFromSession(s Session, accSessVer string) sessionAuthSnapshot {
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
		AccSessVer:      accSessVer,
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

func accountVerKey(tenantID, accountID string) (kcache.Key, error) {
	return kcache.NewKey("identity", tenantID, "accver", accountID)
}

func accountSessionsVerKey(tenantID, accountID string) (kcache.Key, error) {
	return kcache.NewKey("identity", tenantID, "accsessver", accountID)
}

func sessionVerKey(tenantID, sessionID string) (kcache.Key, error) {
	return kcache.NewKey("identity", tenantID, "sessver", sessionID)
}

func sessionHashVerKey(tokenHash string) (kcache.Key, error) {
	return kcache.HostKey("identity", "sesshashver", tokenHash)
}

func (s *Service) cacheActive() bool {
	return s.cfg.Cache != nil && kcache.BackendOf(s.cfg.Cache) != "nop"
}

func (s *Service) identityEpochTTL() time.Duration {
	return kcache.EffectiveEpochTTL(s.cfg.CacheTTL, s.cfg.CacheEpochTTL)
}

func (s *Service) identityNegCacheTTL() time.Duration {
	if s.cfg.NegativeCacheTTL > 0 {
		return s.cfg.NegativeCacheTTL
	}
	const maxNeg = 5 * time.Second
	if s.cfg.CacheTTL > 0 && s.cfg.CacheTTL < maxNeg {
		return s.cfg.CacheTTL
	}
	return maxNeg
}

func (s *Service) getAccountCached(ctx context.Context, tenantID, accountID string) (Account, error) {
	if !s.cacheActive() {
		return s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	}
	vk, err := accountVerKey(tenantID, accountID)
	if err != nil {
		return s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	}
	entry, err := uow.CacheReadStamped(ctx, s.cfg.Cache, vk, func(ver string) (kcache.Key, error) {
		return kcache.NewKey("identity", tenantID, "acc", accountID, ver)
	}, s.cfg.CacheTTL, s.identityNegCacheTTL(), func(lctx context.Context) (kcache.Entry[accountAuthSnapshot], error) {
		acc, gerr := s.cfg.Store.GetAccount(lctx, tenantID, accountID)
		if errors.Is(gerr, ErrNotFound) {
			return kcache.Entry[accountAuthSnapshot]{Found: false}, nil
		}
		if gerr != nil {
			return kcache.Entry[accountAuthSnapshot]{}, gerr
		}
		return kcache.Entry[accountAuthSnapshot]{Found: true, Value: snapshotFromAccount(acc)}, nil
	}, uow.WithEpochTTL(s.identityEpochTTL()))
	if err != nil {
		return Account{}, err
	}
	if !entry.Found {
		return Account{}, ErrNotFound
	}
	return entry.Value.toAccount(), nil
}

func (s *Service) readSessionStamped(
	ctx context.Context,
	verKey kcache.Key,
	dataKey func(ver string) (kcache.Key, error),
	knownAccountID string,
	load func(context.Context) (Session, error),
) (Session, error) {
	if !s.cacheActive() || s.cfg.CacheTTL <= 0 || uow.InWriteTransaction(ctx) {
		return load(ctx)
	}
	epochTTL := s.identityEpochTTL()
	ver, err := kcache.LoadEpoch(ctx, s.cfg.Cache, verKey, epochTTL)
	if err != nil || ver == "" {
		return load(ctx)
	}
	var preAccSessVer string
	if knownAccountID != "" {
		if asvk, aerr := accountSessionsVerKey(verKey.Partition, knownAccountID); aerr == nil {
			if av, averr := kcache.LoadEpoch(ctx, s.cfg.Cache, asvk, epochTTL); averr == nil {
				preAccSessVer = av
			}
		}
	}
	dk, err := dataKey(ver)
	if err != nil {
		return load(ctx)
	}
	typed, err := kcache.NewTyped[kcache.Entry[sessionAuthSnapshot]](s.cfg.Cache)
	if err != nil {
		return load(ctx)
	}
	if entry, hit, gerr := typed.Get(ctx, dk); gerr == nil && hit {
		if !entry.Found {
			return Session{}, ErrNotFound
		}
		snap := entry.Value
		if snap.AccSessVer != "" && snap.TenantID != "" && snap.AccountID != "" {
			if asvk, aerr := accountSessionsVerKey(snap.TenantID, snap.AccountID); aerr == nil {
				if raw, rhit, rerr := s.cfg.Cache.Get(ctx, asvk); rerr == nil && rhit && string(raw) == snap.AccSessVer {
					return snap.toSession(), nil
				}
			}
		}
	} else if gerr != nil {
		slog.WarnContext(ctx, "identity session cache read degraded", "error", gerr)
	}

	sess, lerr := load(ctx)
	if errors.Is(lerr, ErrNotFound) {
		_ = typed.Set(ctx, dk, kcache.Entry[sessionAuthSnapshot]{Found: false}, s.identityNegCacheTTL())
		return Session{}, ErrNotFound
	}
	if lerr != nil {
		return Session{}, lerr
	}

	// Seqlock: verify account session epoch was known before DB read (or confirm
	// after seeding it) and verify both stamps still match before caching.
	accSessVer := preAccSessVer
	asvk, aerr := accountSessionsVerKey(sess.TenantID, sess.AccountID)
	if aerr != nil {
		return sess, nil
	}
	if knownAccountID == "" || knownAccountID != sess.AccountID || accSessVer == "" {
		seeded, serr := kcache.LoadEpoch(ctx, s.cfg.Cache, asvk, epochTTL)
		if serr != nil || seeded == "" {
			return sess, nil
		}
		accSessVer = seeded
		// Re-read authoritative session once to guarantee the loaded row isn't
		// older than the freshly seeded epoch.
		confirm, cerr := s.cfg.Store.GetSession(ctx, sess.TenantID, sess.ID)
		if cerr != nil {
			if errors.Is(cerr, ErrNotFound) {
				return Session{}, ErrNotFound
			}
			return sess, nil
		}
		if sess.TokenHash != "" && confirm.TokenHash != sess.TokenHash {
			return sess, nil
		}
		sess = confirm
	}
	check, merr := s.cfg.Cache.GetMany(ctx, []kcache.Key{verKey, asvk})
	if merr != nil || string(check[verKey]) != ver || string(check[asvk]) != accSessVer {
		return sess, nil
	}
	_ = typed.Set(ctx, dk, kcache.Entry[sessionAuthSnapshot]{Found: true, Value: snapshotFromSession(sess, accSessVer)}, s.cfg.CacheTTL)
	return sess, nil
}

func (s *Service) getSessionCached(ctx context.Context, tenantID, accountID, sessionID string) (Session, error) {
	if !s.cacheActive() {
		return s.cfg.Store.GetSession(ctx, tenantID, sessionID)
	}
	vk, err := sessionVerKey(tenantID, sessionID)
	if err != nil {
		return s.cfg.Store.GetSession(ctx, tenantID, sessionID)
	}
	return s.readSessionStamped(ctx, vk, func(ver string) (kcache.Key, error) {
		return kcache.NewKey("identity", tenantID, "sess", sessionID, ver)
	}, accountID, func(lctx context.Context) (Session, error) {
		return s.cfg.Store.GetSession(lctx, tenantID, sessionID)
	})
}

func (s *Service) getSessionByHashCached(ctx context.Context, tokenHash string) (Session, error) {
	if !s.cacheActive() {
		return s.cfg.Store.GetSessionByTokenHash(ctx, tokenHash)
	}
	vk, err := sessionHashVerKey(tokenHash)
	if err != nil {
		return s.cfg.Store.GetSessionByTokenHash(ctx, tokenHash)
	}
	return s.readSessionStamped(ctx, vk, func(ver string) (kcache.Key, error) {
		return kcache.HostKey("identity", "sesshash", tokenHash, ver)
	}, "", func(lctx context.Context) (Session, error) {
		return s.cfg.Store.GetSessionByTokenHash(lctx, tokenHash)
	})
}

func (s *Service) invalidateAccount(ctx context.Context, tenantID, accountID string) {
	if !s.cacheActive() {
		return
	}
	if k, err := accountVerKey(tenantID, accountID); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, s.cfg.Cache, k)
	}
}

func (s *Service) invalidateAccountSessions(ctx context.Context, tenantID, accountID string) {
	if !s.cacheActive() {
		return
	}
	if k, err := accountSessionsVerKey(tenantID, accountID); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, s.cfg.Cache, k)
	}
}

func (s *Service) invalidateSession(ctx context.Context, tenantID, sessionID, tokenHash string) {
	if !s.cacheActive() {
		return
	}
	var keys []kcache.Key
	if sessionID != "" {
		if k, err := sessionVerKey(tenantID, sessionID); err == nil {
			keys = append(keys, k)
		}
	}
	if tokenHash != "" {
		if k, err := sessionHashVerKey(tokenHash); err == nil {
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		_ = uow.CacheInvalidateAfterCommit(ctx, s.cfg.Cache, keys...)
	}
}
