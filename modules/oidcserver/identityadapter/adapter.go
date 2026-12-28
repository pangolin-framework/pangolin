// Package identityadapter connects the OP to the existing Identity application API.
package identityadapter

import (
	"context"
	"errors"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/webauthn"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
)

type Adapter struct {
	service    *identity.Service
	challenges identity.MFAChallengeStore
	clock      clock.Clock
	idle       time.Duration
	ttl        func(context.Context, string) identity.TTLPolicy
}

var _ op.Identity = (*Adapter)(nil)
var _ op.PasswordAuthenticator = (*Adapter)(nil)

// New uses the same configuration passed to identity.NewService. Only policy
// callbacks, the idle timeout and the clock are retained from cfg.
func New(service *identity.Service, cfg identity.Config) *Adapter {
	return NewWithChallenges(service, cfg, identity.NewMemoryMFAChallengeStore(cfg.Clock))
}

// NewWithChallenges accepts a shared challenge store for multi-node logins.
func NewWithChallenges(service *identity.Service, cfg identity.Config, challenges identity.MFAChallengeStore) *Adapter {
	return &Adapter{service: service, challenges: challenges, clock: clock.Effective(cfg.Clock), idle: cfg.IdleTimeout, ttl: cfg.TTLResolver}
}

func (a *Adapter) Login(ctx context.Context, in op.LoginRequest) (string, error) {
	tokens, err := a.service.Login(ctx, identity.LoginRequest{
		TenantID: in.TenantID, Identifier: in.Identifier, Password: in.Password, TOTPCode: in.TOTPCode, RecoveryCode: in.RecoveryCode,
	})
	if errors.Is(err, identity.ErrTOTPRequired) {
		return "", op.ErrFactorRequired
	}
	if err != nil {
		return "", err
	}
	if tokens.Account.TenantID != in.TenantID {
		return "", identity.ErrSessionRevoked
	}
	return tokens.SessionToken, nil
}

func (a *Adapter) checkFactor(ctx context.Context, sess identity.Session, acc identity.Account) error {
	required, err := a.service.MFARequired(ctx, acc)
	if err != nil {
		return err
	}
	if !sess.MFAVerified && required {
		return identity.ErrTOTPRequired
	}
	return ctx.Err()
}

func (a *Adapter) VerifySession(ctx context.Context, token string) (op.Session, error) {
	sess, acc, err := a.service.VerifySession(ctx, token)
	if err != nil {
		return op.Session{}, err
	}
	if err = a.checkFactor(ctx, sess, acc); err != nil {
		return op.Session{}, err
	}
	return op.Session{ID: sess.ID, TenantID: sess.TenantID, AccountID: acc.ID, Username: acc.Username, CreatedAt: sess.CreatedAt, ExpiresAt: sess.ExpiresAt, MFAVerified: sess.MFAVerified}, nil
}

// CheckSession performs a delegation check without a browser credential.
// VerifySession is reserved for browser requests because it can touch LastSeenAt.
func (a *Adapter) CheckSession(ctx context.Context, tenant, subject, sid string) error {
	if ctx == nil || tenant == "" || subject == "" || sid == "" {
		return identity.ErrSessionRevoked
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	list, err := a.service.ListSessions(ctx, tenant, subject)
	if err != nil {
		return err
	}
	for _, s := range list {
		if s.ID != sid {
			continue
		}
		now := a.clock.Now()
		if s.TenantID != tenant || s.AccountID != subject || s.Revoked || !s.ExpiresAt.After(now) {
			return identity.ErrSessionRevoked
		}
		idle := a.idle
		if a.ttl != nil {
			if d := a.ttl(ctx, tenant).IdleTimeout; d > 0 {
				idle = d
			}
		}
		if idle > 0 && !now.Before(s.LastSeenAt.Add(idle)) {
			return identity.ErrSessionRevoked
		}
		acc, err := a.service.GetAccount(ctx, tenant, subject)
		if err != nil {
			return err
		}
		if acc.ID != subject || acc.TenantID != tenant || acc.State != identity.StateActive || s.AccountRevision > 0 && s.AccountRevision != acc.Revision {
			return identity.ErrSessionRevoked
		}
		return a.checkFactor(ctx, s, acc)
	}
	return identity.ErrSessionRevoked
}

func (a *Adapter) RevokeSession(ctx context.Context, tenant, subject, sid string) error {
	return a.service.RevokeSession(ctx, tenant, subject, sid)
}

// IsSessionNotFound identifies a missing session for bulk deprovisioning.
// Do not suppress joined failures, even when one cause is ErrNotFound.
func (*Adapter) IsSessionNotFound(err error) bool {
	for err != nil {
		if err == identity.ErrNotFound {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

// WebAuthnACR adapts the standalone WebAuthn verifier to the OP claim contract.
type WebAuthnACR struct{ Provider *webauthn.ACRProvider }

var _ op.ACRProvider = WebAuthnACR{}

func (a WebAuthnACR) SupportedACRs(tenant string) []string {
	if a.Provider == nil {
		return nil
	}
	return a.Provider.SupportedACRs(tenant)
}

func (a WebAuthnACR) ResolveACR(ctx context.Context, req op.ACRRequest) (string, error) {
	if a.Provider == nil {
		return "", nil
	}
	return a.Provider.ResolveACR(ctx, req.Tenant, req.Subject, req.SessionID, req.MFAVerified)
}
