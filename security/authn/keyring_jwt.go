package authn

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// TokenClaims represents the structured JWT claims issued and verified by KeyRingJWT.
type TokenClaims struct {
	Issuer          string              `json:"iss"`
	Audience        []string            `json:"aud"`
	Subject         string              `json:"sub"`
	PrincipalKind   string              `json:"pk,omitempty"`
	TenantID        string              `json:"tenant_id"`
	SessionID       string              `json:"sid,omitempty"`
	AccountRevision int64               `json:"rev,omitempty"`
	Actor           *scope.PrincipalRef `json:"act,omitempty"`
	AMR             []string            `json:"amr,omitempty"`
	JTI             string              `json:"jti,omitempty"`
	IssuedAt        int64               `json:"iat"`
	NotBefore       int64               `json:"nbf,omitempty"`
	ExpiresAt       int64               `json:"exp"`
}

// KeyRingJWTConfig configures self-issued JWT signing and verification backed
// by security/keyring.KeyRing across HS256, EdDSA (Ed25519), ES256, and RS256.
type KeyRingJWTConfig struct {
	Purpose   string
	Issuer    string
	Audience  string
	AccessTTL time.Duration
	ClockSkew time.Duration
	Clock     clock.Clock
	// AccountChecker, when set, runs on every verified token so instant account
	// suspension, password change, or session revocation takes effect immediately
	// without waiting for short-lived access JWT expiry.
	AccountChecker func(ctx context.Context, claims TokenClaims) error
}

// KeyRingJWT signs and verifies self-issued JWTs using pure Go stdlib crypto
// and security/keyring.KeyRing. It implements identity.Verifier for Bearer tokens.
type KeyRingJWT struct {
	kr       keyring.KeyRing
	cfg      KeyRingJWTConfig
	pipeline *identity.Pipeline
}

// NewKeyRingJWT creates a KeyRing-backed JWT issuer and verifier.
func NewKeyRingJWT(kr keyring.KeyRing, cfg KeyRingJWTConfig) (*KeyRingJWT, error) {
	if kr == nil || strings.TrimSpace(cfg.Issuer) == "" || strings.TrimSpace(cfg.Audience) == "" {
		return nil, fmt.Errorf("%w: keyring, issuer, and audience are required", keyring.ErrInvalid)
	}
	if strings.TrimSpace(cfg.Purpose) == "" {
		cfg.Purpose = keyring.PurposeJWTSigning
	}
	if cfg.AccessTTL <= 0 {
		cfg.AccessTTL = 15 * time.Minute
	}
	if cfg.ClockSkew < 0 {
		return nil, fmt.Errorf("%w: negative clock skew", keyring.ErrInvalid)
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	cfg.Issuer = strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	cfg.Audience = strings.TrimSpace(cfg.Audience)
	j := &KeyRingJWT{kr: kr, cfg: cfg}
	j.pipeline, _ = identity.NewPipeline(j)
	return j, nil
}

// Kind implements identity.Verifier.
func (j *KeyRingJWT) Kind() string { return identity.BearerKind }

// Sign signs claims using the active key in KeyRing for cfg.Purpose.
// Supports HS256, EdDSA (Ed25519), ES256 (P-256), and RS256.
func (j *KeyRingJWT) Sign(ctx context.Context, claims TokenClaims) (string, error) {
	if j == nil || j.kr == nil || ctx == nil {
		return "", keyring.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(claims.Subject) == "" || strings.TrimSpace(claims.TenantID) == "" {
		return "", fmt.Errorf("%w: subject and tenant_id are required", keyring.ErrInvalid)
	}
	now := clock.Effective(j.cfg.Clock).Now().UTC()
	if claims.Issuer == "" {
		claims.Issuer = j.cfg.Issuer
	}
	if len(claims.Audience) == 0 {
		claims.Audience = []string{j.cfg.Audience}
	}
	if claims.PrincipalKind == "" {
		claims.PrincipalKind = identity.PrincipalUser
	}
	if claims.IssuedAt == 0 {
		claims.IssuedAt = now.Unix()
	}
	if claims.NotBefore == 0 {
		claims.NotBefore = claims.IssuedAt
	}
	if claims.ExpiresAt == 0 {
		claims.ExpiresAt = now.Add(j.cfg.AccessTTL).Unix()
	}

	key, err := j.kr.Active(ctx, j.cfg.Purpose)
	if err != nil {
		return "", err
	}
	defer key.Material.Zero()
	if key.State != keyring.StateActive {
		return "", keyring.ErrKeyRevoked
	}
	header := struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
		Kid string `json:"kid"`
	}{
		Alg: string(key.Algorithm),
		Typ: "JWT",
		Kid: key.ID,
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)

	sig, err := signJWTInput(key, []byte(signingInput))
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// ParseAndVerify verifies signature, key state, algorithm match, issuer,
// audience, timestamps, and optional AccountChecker.
func (j *KeyRingJWT) ParseAndVerify(ctx context.Context, token string) (TokenClaims, error) {
	if j == nil || j.kr == nil || ctx == nil || len(token) == 0 || len(token) > identity.MaxCredentialBytes {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	if err := ctx.Err(); err != nil {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(headerBytes, &header) != nil || header.Alg == "" || header.Kid == "" {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	alg := keyring.Algorithm(header.Alg)
	switch alg {
	case keyring.AlgHS256, keyring.AlgEd25519, keyring.AlgES256, keyring.AlgRS256:
	default:
		return TokenClaims{}, identity.ErrUnauthenticated
	}

	key, err := j.kr.Get(ctx, j.cfg.Purpose, header.Kid)
	if err != nil {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	defer key.Material.Zero()
	if (key.State != keyring.StateActive && key.State != keyring.StateRetiring) || key.Algorithm != alg {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	if err := verifyJWTInput(key, []byte(parts[0]+"."+parts[1]), sig); err != nil {
		return TokenClaims{}, identity.ErrUnauthenticated
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	var raw struct {
		Issuer          string              `json:"iss"`
		Audience        json.RawMessage     `json:"aud"`
		Subject         string              `json:"sub"`
		PrincipalKind   string              `json:"pk"`
		TenantID        string              `json:"tenant_id"`
		SessionID       string              `json:"sid"`
		AccountRevision int64               `json:"rev"`
		Actor           *scope.PrincipalRef `json:"act"`
		AMR             []string            `json:"amr"`
		JTI             string              `json:"jti"`
		IssuedAt        int64               `json:"iat"`
		NotBefore       int64               `json:"nbf"`
		ExpiresAt       int64               `json:"exp"`
	}
	if json.Unmarshal(claimsBytes, &raw) != nil {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	var auds []string
	var singleAud string
	if json.Unmarshal(raw.Audience, &singleAud) == nil {
		auds = []string{singleAud}
	} else if json.Unmarshal(raw.Audience, &auds) != nil {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	now := clock.Effective(j.cfg.Clock).Now().UTC().Unix()
	skew := int64(j.cfg.ClockSkew.Seconds())
	if raw.Issuer != j.cfg.Issuer ||
		!slices.Contains(auds, j.cfg.Audience) ||
		raw.Subject == "" ||
		raw.TenantID == "" ||
		raw.ExpiresAt+skew <= now ||
		(raw.NotBefore > 0 && raw.NotBefore-skew > now) {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	pk := raw.PrincipalKind
	if pk == "" {
		pk = identity.PrincipalUser
	}
	claims := TokenClaims{
		Issuer:          raw.Issuer,
		Audience:        auds,
		Subject:         raw.Subject,
		PrincipalKind:   pk,
		TenantID:        raw.TenantID,
		SessionID:       raw.SessionID,
		AccountRevision: raw.AccountRevision,
		Actor:           raw.Actor,
		AMR:             raw.AMR,
		JTI:             raw.JTI,
		IssuedAt:        raw.IssuedAt,
		NotBefore:       raw.NotBefore,
		ExpiresAt:       raw.ExpiresAt,
	}
	if j.cfg.AccountChecker != nil {
		if err := j.cfg.AccountChecker(ctx, claims); err != nil {
			return TokenClaims{}, identity.ErrUnauthenticated
		}
	}
	if ctx.Err() != nil {
		return TokenClaims{}, identity.ErrUnauthenticated
	}
	return claims, nil
}

// Verify implements identity.Verifier.
func (j *KeyRingJWT) Verify(ctx context.Context, cred identity.Credential) (identity.Result, error) {
	if cred.Kind != identity.BearerKind {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	claims, err := j.ParseAndVerify(ctx, cred.Value)
	if err != nil {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	method := identity.MethodJWT
	if claims.Actor != nil {
		method = identity.MethodImpersonation
	}
	return identity.Result{
		Status:     identity.StatusAuthenticated,
		Principal:  scope.PrincipalRef{Kind: claims.PrincipalKind, ID: claims.Subject},
		Actor:      claims.Actor,
		Tenant:     claims.TenantID,
		Method:     method,
		Assurances: claims.AMR,
	}, nil
}

// Authenticate verifies a Bearer JWT and installs trusted identity into ctx.
func (j *KeyRingJWT) Authenticate(ctx context.Context, token string) (context.Context, error) {
	return j.AuthenticateCredential(ctx, identity.Credential{Kind: identity.BearerKind, Value: token})
}

// AuthenticateCredential verifies a credential via the trusted identity pipeline.
func (j *KeyRingJWT) AuthenticateCredential(ctx context.Context, cred identity.Credential) (context.Context, error) {
	if j == nil || j.pipeline == nil {
		return nil, identity.ErrUnauthenticated
	}
	return j.pipeline.AuthenticateCredential(ctx, cred)
}

func signJWTInput(key keyring.Key, input []byte) ([]byte, error) {
	switch key.Algorithm {
	case keyring.AlgHS256:
		raw, err := key.SymmetricKey()
		if err != nil {
			return nil, err
		}
		defer clear(raw)
		mac := hmac.New(sha256.New, raw)
		_, _ = mac.Write(input)
		return mac.Sum(nil), nil
	case keyring.AlgEd25519:
		signer, err := key.Signer()
		if err != nil {
			return nil, err
		}
		priv := signer.(ed25519.PrivateKey)
		defer clear(priv)
		return ed25519.Sign(priv, input), nil
	case keyring.AlgES256:
		signer, err := key.Signer()
		if err != nil {
			return nil, err
		}
		ecKey := signer.(*ecdsa.PrivateKey)
		digest := sha256.Sum256(input)
		r, s, err := ecdsa.Sign(rand.Reader, ecKey, digest[:])
		if err != nil {
			return nil, err
		}
		sig := make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
		return sig, nil
	case keyring.AlgRS256:
		signer, err := key.Signer()
		if err != nil {
			return nil, err
		}
		rsaKey := signer.(*rsa.PrivateKey)
		digest := sha256.Sum256(input)
		return rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, digest[:])
	default:
		return nil, fmt.Errorf("%w: unsupported JWT signing algorithm %q", keyring.ErrInvalid, key.Algorithm)
	}
}

func verifyJWTInput(key keyring.Key, input, sig []byte) error {
	switch key.Algorithm {
	case keyring.AlgHS256:
		raw, err := key.SymmetricKey()
		if err != nil {
			return err
		}
		defer clear(raw)
		mac := hmac.New(sha256.New, raw)
		_, _ = mac.Write(input)
		if !hmac.Equal(mac.Sum(nil), sig) {
			return errors.New("hmac mismatch")
		}
		return nil
	case keyring.AlgEd25519:
		pub, err := key.PublicKey()
		if err != nil {
			return err
		}
		if len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub.(ed25519.PublicKey), input, sig) {
			return errors.New("ed25519 signature invalid")
		}
		return nil
	case keyring.AlgES256:
		pub, err := key.PublicKey()
		if err != nil {
			return err
		}
		if len(sig) != 64 {
			return errors.New("es256 signature length invalid")
		}
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		digest := sha256.Sum256(input)
		if !ecdsa.Verify(pub.(*ecdsa.PublicKey), digest[:], r, s) {
			return errors.New("es256 signature invalid")
		}
		return nil
	case keyring.AlgRS256:
		pub, err := key.PublicKey()
		if err != nil {
			return err
		}
		digest := sha256.Sum256(input)
		return rsa.VerifyPKCS1v15(pub.(*rsa.PublicKey), crypto.SHA256, digest[:], sig)
	default:
		return fmt.Errorf("%w: unsupported JWT algorithm %q", keyring.ErrInvalid, key.Algorithm)
	}
}

var _ identity.Verifier = (*KeyRingJWT)(nil)
