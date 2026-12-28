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
	ID               string    `json:"id"`
	AccountID        string    `json:"account_id"`
	TenantID         string    `json:"tenant_id"`
	AccountRevision  int64     `json:"account_revision,omitempty"`
	ClientIP         string    `json:"client_ip,omitempty"`
	UserAgent        string    `json:"user_agent,omitempty"`
	Revoked          bool      `json:"revoked"`
	MFAVerified      bool      `json:"mfa_verified"`
	WebAuthnVerified bool      `json:"webauthn_verified,omitempty"`
	ExpiresAt        time.Time `json:"expires_at"`
	CreatedAt        time.Time `json:"created_at"`
	LastSeenAt       time.Time `json:"last_seen_at"`
	AccSessVer       string    `json:"asv,omitempty"`
	SessVer          string    `json:"sv,omitempty"`
}

func snapshotFromSession(s Session, accSessVer, sessVer string) sessionAuthSnapshot {
	return sessionAuthSnapshot{
		ID:               s.ID,
		AccountID:        s.AccountID,
		TenantID:         s.TenantID,
		AccountRevision:  s.AccountRevision,
		ClientIP:         s.ClientIP,
		UserAgent:        s.UserAgent,
		Revoked:          s.Revoked,
		MFAVerified:      s.MFAVerified,
		WebAuthnVerified: s.WebAuthnVerified,
		ExpiresAt:        s.ExpiresAt,
		CreatedAt:        s.CreatedAt,
		LastSeenAt:       s.LastSeenAt,
		AccSessVer:       accSessVer,
		SessVer:          sessVer,
	}
}

func (s sessionAuthSnapshot) toSession() Session {
	return Session{
		ID:               s.ID,
		AccountID:        s.AccountID,
		TenantID:         s.TenantID,
		AccountRevision:  s.AccountRevision,
		ClientIP:         s.ClientIP,
		UserAgent:        s.UserAgent,
		Revoked:          s.Revoked,
		MFAVerified:      s.MFAVerified,
		WebAuthnVerified: s.WebAuthnVerified,
		ExpiresAt:        s.ExpiresAt,
		CreatedAt:        s.CreatedAt,
		LastSeenAt:       s.LastSeenAt,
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

// AuthSnapshotValidator lets shared stores reject stale allow decisions even
// when the writer could not reach the cache. A non-empty session must be live.
type AuthSnapshotValidator interface {
	ValidateAuthSnapshot(ctx context.Context, tenantID, accountID, sessionID string, revision int64) error
}

func (s *Service) getAccountCached(ctx context.Context, tenantID, accountID, sessionID string) (Account, error) {
	v, ok := s.cfg.Store.(AuthSnapshotValidator)
	if !ok || !s.cacheActive() || uow.InWriteTransaction(ctx) {
		return s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	}
	loaded := false
	read := func() (Account, error) {
		vk, err := accountVerKey(tenantID, accountID)
		if err != nil || s.cacheGuard.Bypass() {
			loaded = true
			return s.cfg.Store.GetAccount(ctx, tenantID, accountID)
		}
		entry, err := uow.CacheReadStamped(ctx, s.cfg.Cache, vk, func(ver string) (kcache.Key, error) {
			return kcache.NewKey("identity", tenantID, "acc", accountID, ver)
		}, s.cfg.CacheTTL, s.identityNegCacheTTL(), func(lctx context.Context) (kcache.Entry[accountAuthSnapshot], error) {
			loaded = true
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
	acc, err := read()
	if err != nil {
		return Account{}, err
	}
	// A cached denial can outlive activation when the writer lost cache access.
	// A fresh active account still needs to be checked against any cached session.
	if !loaded && acc.State != StateActive {
		fresh, e := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
		if e != nil {
			return Account{}, e
		}
		acc = snapshotFromAccount(fresh).toAccount()
		loaded = true
	}
	if acc.State != StateActive || (loaded && sessionID == "") {
		return acc, nil
	}
	err = v.ValidateAuthSnapshot(ctx, tenantID, accountID, sessionID, acc.Revision)
	if !loaded && errors.Is(err, ErrSessionRevoked) {
		fresh, e := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
		if e != nil {
			return Account{}, e
		}
		acc = snapshotFromAccount(fresh).toAccount()
		if acc.State != StateActive || sessionID == "" {
			return acc, nil
		}
		err = v.ValidateAuthSnapshot(ctx, tenantID, accountID, sessionID, acc.Revision)
	}
	if err != nil {
		return Account{}, err
	}
	return acc, nil
}

func (s *Service) readSessionStamped(
	ctx context.Context,
	verKey kcache.Key,
	dataKey func(ver string) (kcache.Key, error),
	knownAccountID string,
	isHashLookup bool,
	load func(context.Context) (Session, error),
) (Session, error) {
	if _, ok := s.cfg.Store.(AuthSnapshotValidator); !ok || s.cacheGuard.Bypass() || !s.cacheActive() || s.cfg.CacheTTL <= 0 || uow.InWriteTransaction(ctx) {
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
		if snap.AccSessVer != "" && snap.TenantID != "" && snap.AccountID != "" && (!isHashLookup || (snap.SessVer != "" && snap.ID != "")) {
			if asvk, aerr := accountSessionsVerKey(snap.TenantID, snap.AccountID); aerr == nil {
				if isHashLookup {
					if svk, serr := sessionVerKey(snap.TenantID, snap.ID); serr == nil {
						if got, merr := s.cfg.Cache.GetMany(ctx, []kcache.Key{asvk, svk}); merr == nil &&
							string(got[asvk]) == snap.AccSessVer &&
							string(got[svk]) == snap.SessVer {
							return snap.toSession(), nil
						}
					}
				} else if raw, rhit, rerr := s.cfg.Cache.Get(ctx, asvk); rerr == nil && rhit && string(raw) == snap.AccSessVer {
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

	// Slow-reader fence: if the lookup stamp changed during load, do not seed
	// secondary epochs or cache a potentially stale session snapshot.
	if curV, vHit, vErr := s.cfg.Cache.Get(ctx, verKey); vErr != nil || !vHit || string(curV) != ver {
		return sess, nil
	}

	// Seqlock: bind hash lookups to both account session epoch and session ID
	// epoch (so revoke/replay stays effective even when token hash is unknown),
	// and re-read authoritative session whenever an epoch was freshly seeded.
	accSessVer := preAccSessVer
	sessVer := ver
	asvk, aerr := accountSessionsVerKey(sess.TenantID, sess.AccountID)
	if aerr != nil {
		return sess, nil
	}
	var (
		svk         kcache.Key
		needConfirm bool
	)
	if isHashLookup {
		var serr error
		svk, serr = sessionVerKey(sess.TenantID, sess.ID)
		if serr != nil {
			return sess, nil
		}
		sv, sverr := kcache.LoadEpoch(ctx, s.cfg.Cache, svk, epochTTL)
		if sverr != nil || sv == "" {
			return sess, nil
		}
		sessVer = sv
		needConfirm = true
	}
	if knownAccountID == "" || knownAccountID != sess.AccountID || accSessVer == "" {
		seeded, serr := kcache.LoadEpoch(ctx, s.cfg.Cache, asvk, epochTTL)
		if serr != nil || seeded == "" {
			return sess, nil
		}
		accSessVer = seeded
		needConfirm = true
	}
	if needConfirm {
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
	keys := []kcache.Key{verKey, asvk}
	if isHashLookup {
		keys = append(keys, svk)
	}
	check, merr := s.cfg.Cache.GetMany(ctx, keys)
	if merr != nil || string(check[verKey]) != ver || string(check[asvk]) != accSessVer || (isHashLookup && string(check[svk]) != sessVer) {
		return sess, nil
	}
	_ = typed.Set(ctx, dk, kcache.Entry[sessionAuthSnapshot]{Found: true, Value: snapshotFromSession(sess, accSessVer, sessVer)}, s.cfg.CacheTTL)
	return sess, nil
}

func (s *Service) getSessionCached(ctx context.Context, tenantID, accountID, sessionID string) (Session, error) {
	if _, ok := s.cfg.Store.(AuthSnapshotValidator); !ok || s.cacheGuard.Bypass() || !s.cacheActive() {
		return s.cfg.Store.GetSession(ctx, tenantID, sessionID)
	}
	vk, err := sessionVerKey(tenantID, sessionID)
	if err != nil {
		return s.cfg.Store.GetSession(ctx, tenantID, sessionID)
	}
	return s.readSessionStamped(ctx, vk, func(ver string) (kcache.Key, error) {
		return kcache.NewKey("identity", tenantID, "sess", sessionID, ver)
	}, accountID, false, func(lctx context.Context) (Session, error) {
		return s.cfg.Store.GetSession(lctx, tenantID, sessionID)
	})
}

// getSessionByHashCached also reports whether the session came from cache.
func (s *Service) getSessionByHashCached(ctx context.Context, tokenHash string) (Session, bool, error) {
	loaded := false
	load := func(c context.Context) (Session, error) {
		loaded = true
		return s.cfg.Store.GetSessionByTokenHash(c, tokenHash)
	}
	vk, err := sessionHashVerKey(tokenHash)
	if err != nil {
		sess, err := load(ctx)
		return sess, false, err
	}
	sess, err := s.readSessionStamped(ctx, vk, func(ver string) (kcache.Key, error) {
		return kcache.HostKey("identity", "sesshash", tokenHash, ver)
	}, "", true, load)
	return sess, !loaded, err
}

func (s *Service) invalidateAccount(ctx context.Context, tenantID, accountID string) {
	if !s.cacheActive() {
		return
	}
	if k, err := accountVerKey(tenantID, accountID); err == nil {
		s.cacheGuard.Invalidate(ctx, s.cfg.Cache, s.identityEpochTTL(), k)
	}
}

func (s *Service) invalidateAccountSessions(ctx context.Context, tenantID, accountID string) {
	if !s.cacheActive() {
		return
	}
	if k, err := accountSessionsVerKey(tenantID, accountID); err == nil {
		s.cacheGuard.Invalidate(ctx, s.cfg.Cache, s.identityEpochTTL(), k)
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
		s.cacheGuard.Invalidate(ctx, s.cfg.Cache, s.identityEpochTTL(), keys...)
	}
}
