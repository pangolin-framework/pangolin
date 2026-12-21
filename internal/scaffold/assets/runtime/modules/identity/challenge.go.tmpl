package identity

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

// MFAProvider selects and verifies a host's second factor. Verify returns
// the authentication method for AMR only after validating the proof.
// Implementations own any factor-specific replay protection.
type MFAProvider interface {
	Required(context.Context, MFASubject) (bool, error)
	Verify(context.Context, MFASubject, MFAProof) (string, error)
}

// MFASubject excludes the password hash, TOTP secret and session credentials.
type MFASubject struct {
	TenantID, AccountID string
	Revision            int64
}

type MFAProof struct{ Code, RecoveryCode string }

func subjectOf(acc Account) MFASubject {
	return MFASubject{TenantID: acc.TenantID, AccountID: acc.ID, Revision: acc.Revision}
}

// NewServiceWithMFA replaces the built-in second-factor verifier.
func NewServiceWithMFA(cfg Config, provider MFAProvider) (*Service, error) {
	if provider == nil {
		return nil, ErrInvalid
	}
	s, err := NewService(cfg)
	if err != nil {
		return nil, err
	}
	s.mfa = provider
	return s, nil
}

// MFARequired evaluates the current account and tenant settings as well as
// any additional requirement from the configured factor provider.
func (s *Service) MFARequired(ctx context.Context, acc Account) (bool, error) {
	required := acc.TOTPEnabled || s.cfg.RequireTOTP != nil && s.cfg.RequireTOTP(ctx, acc.TenantID)
	if s.mfa == nil {
		return required, nil
	}
	extra, err := s.mfa.Required(ctx, subjectOf(acc))
	return required || extra, err
}

// MFAChallenge is the verified first factor. It contains no credentials.
type MFAChallenge struct {
	TenantID  string    `json:"tenant_id"`
	AccountID string    `json:"account_id"`
	Revision  int64     `json:"revision"`
	ExpiresAt time.Time `json:"expires_at"`
}

// MFAChallengeStore is supplied by the trusted host. Keys are digests of
// opaque challenges. Consume must succeed at most once across all replicas.
type MFAChallengeStore interface {
	SaveChallenge(context.Context, string, MFAChallenge) error
	FindChallenge(context.Context, string) (MFAChallenge, error)
	ConsumeChallenge(context.Context, string) error
}

// MFARequest completes a pending login with exactly one second factor.
type MFARequest struct {
	Challenge    string `json:"challenge"`
	Code         string `json:"code,omitempty"`
	RecoveryCode string `json:"recoveryCode,omitempty"`
	ClientIP     string `json:"-"`
	UserAgent    string `json:"-"`
}

// BeginLogin returns either tokens or a five-minute challenge, never both.
// Login remains the single-request API.
func (s *Service) BeginLogin(ctx context.Context, req LoginRequest, store MFAChallengeStore) (AuthTokens, string, error) {
	if store == nil || req.TOTPCode != "" || req.RecoveryCode != "" {
		return AuthTokens{}, "", ErrInvalid
	}
	acc, err := s.authenticatePassword(ctx, req)
	if err != nil {
		return AuthTokens{}, "", err
	}
	required, err := s.MFARequired(ctx, acc)
	if err != nil {
		return AuthTokens{}, "", err
	}
	if !required {
		tokens, err := s.issueSessionAndTokens(ctx, acc, []string{"pwd"}, false, req.ClientIP, req.UserAgent)
		return tokens, "", err
	}
	if s.mfa == nil && !acc.TOTPEnabled {
		return AuthTokens{}, "", ErrTOTPRequired
	}
	challenge, err := generateOpaqueToken("mfa")
	if err != nil {
		return AuthTokens{}, "", err
	}
	state := MFAChallenge{TenantID: acc.TenantID, AccountID: acc.ID, Revision: acc.Revision, ExpiresAt: s.now().Add(5 * time.Minute)}
	if err = store.SaveChallenge(ctx, hashOpaqueToken(challenge), state); err != nil {
		return AuthTokens{}, "", err
	}
	s.recordEvent(ctx, acc.TenantID, acc.ID, "login.totp_required", req.ClientIP, "")
	return AuthTokens{}, challenge, nil
}

// CompleteLogin rechecks account state and consumes the challenge before issuance.
func (s *Service) CompleteLogin(ctx context.Context, req MFARequest, store MFAChallengeStore) (AuthTokens, error) {
	if ctx == nil || store == nil || req.Challenge == "" || (req.Code == "") == (req.RecoveryCode == "") {
		return AuthTokens{}, ErrInvalid
	}
	key := hashOpaqueToken(req.Challenge)
	state, err := store.FindChallenge(ctx, key)
	if err != nil {
		return AuthTokens{}, err
	}
	if state.AccountID == "" || state.TenantID == "" || !s.now().Before(state.ExpiresAt) {
		return AuthTokens{}, ErrInvalidCredentials
	}
	acc, err := s.GetAccount(ctx, state.TenantID, state.AccountID)
	if err != nil {
		return AuthTokens{}, err
	}
	if acc.ID != state.AccountID || acc.TenantID != state.TenantID || acc.State != StateActive || acc.Revision != state.Revision || s.mfa == nil && !acc.TOTPEnabled {
		return AuthTokens{}, ErrInvalidCredentials
	}
	required, err := s.MFARequired(ctx, acc)
	if err != nil {
		return AuthTokens{}, err
	}
	if !required {
		return AuthTokens{}, ErrInvalidCredentials
	}
	// The default UI accepts either proof in one field. Only the built-in
	// verifier interprets a non-six-digit entry as a recovery code.
	if s.mfa == nil && req.Code != "" {
		req.Code = strings.TrimSpace(req.Code)
		if len(req.Code) != 6 || strings.Trim(req.Code, "0123456789") != "" {
			req.RecoveryCode, req.Code = req.Code, ""
		}
	}
	return s.finishMFA(ctx, acc, req, func() error {
		if !s.now().Before(state.ExpiresAt) {
			return ErrInvalidCredentials
		}
		return store.ConsumeChallenge(ctx, key)
	})
}

type memoryChallenges struct {
	mu    sync.Mutex
	clock clock.Clock
	items map[string]MFAChallenge
}

// NewMemoryMFAChallengeStore is for a single process. Multiple replicas
// need a shared store with atomic consumption.
func NewMemoryMFAChallengeStore(c clock.Clock) MFAChallengeStore {
	return &memoryChallenges{clock: clock.Effective(c), items: make(map[string]MFAChallenge)}
}
func (m *memoryChallenges) SaveChallenge(ctx context.Context, key string, c MFAChallenge) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	now := m.clock.Now()
	for k, v := range m.items {
		if !now.Before(v.ExpiresAt) {
			delete(m.items, k)
		}
	}
	if _, ok := m.items[key]; ok {
		return ErrInvalid
	}
	m.items[key] = c
	return nil
}
func (m *memoryChallenges) FindChallenge(ctx context.Context, key string) (MFAChallenge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return MFAChallenge{}, err
	}
	v, ok := m.items[key]
	if !ok || !m.clock.Now().Before(v.ExpiresAt) {
		delete(m.items, key)
		return MFAChallenge{}, ErrInvalidCredentials
	}
	return v, nil
}
func (m *memoryChallenges) ConsumeChallenge(ctx context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	v, ok := m.items[key]
	delete(m.items, key)
	if !ok || !m.clock.Now().Before(v.ExpiresAt) {
		return ErrInvalidCredentials
	}
	return nil
}
