package identityadapter

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/pangolin-framework/pangolin/modules/identity"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
)

var _ op.MFAAuthenticator = (*Adapter)(nil)

func (a *Adapter) BeginLogin(ctx context.Context, in op.LoginRequest) (string, string, error) {
	tokens, challenge, err := a.service.BeginLogin(ctx, identity.LoginRequest{TenantID: in.TenantID, Identifier: in.Identifier, Password: in.Password}, a.challenges)
	if err != nil {
		return "", "", err
	}
	if challenge != "" {
		return "", challenge, nil
	}
	if tokens.Account.TenantID != in.TenantID {
		return "", "", identity.ErrSessionRevoked
	}
	return tokens.SessionToken, "", nil
}

func (a *Adapter) CompleteLogin(ctx context.Context, in op.FactorRequest) (string, error) {
	tokens, err := a.service.CompleteLogin(ctx, identity.MFARequest{Challenge: in.Challenge, Code: in.Code, RecoveryCode: in.RecoveryCode}, a.challenges)
	if errors.Is(err, identity.ErrInvalidTOTP) {
		return "", op.ErrInvalidFactor
	}
	if err != nil {
		return "", err
	}
	if tokens.Account.TenantID != in.TenantID {
		return "", identity.ErrSessionRevoked
	}
	return tokens.SessionToken, nil
}

// ChallengeStore uses the tenant-bound OP store inside the interaction UOW.
// Records are insert-only until consumed, so the expected revision is one.
type ChallengeStore struct{ Store op.Store }

const kind = "mfa_challenge"

func (s ChallengeStore) SaveChallenge(ctx context.Context, key string, v identity.MFAChallenge) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.Store.Write(ctx, kind, key, 0, raw)
}

func (s ChallengeStore) FindChallenge(ctx context.Context, key string) (identity.MFAChallenge, error) {
	var v identity.MFAChallenge
	if err := s.Store.Lock(ctx, kind, key); err != nil {
		return v, err
	}
	raw, rev, err := s.Store.Read(ctx, kind, key)
	if err != nil {
		return v, err
	}
	if rev != 1 {
		return v, identity.ErrInvalidCredentials
	}
	err = json.Unmarshal(raw, &v)
	return v, err
}

func (s ChallengeStore) ConsumeChallenge(ctx context.Context, key string) error {
	deleted, err := s.Store.Delete(ctx, kind, key, 1)
	if err != nil {
		return err
	}
	if !deleted {
		return identity.ErrInvalidCredentials
	}
	return nil
}
