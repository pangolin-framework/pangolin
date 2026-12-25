// Package pubkeyauth implements Public-Key Challenge-Response Authentication
// with Out-of-Band Enrollment built 100% on the Go standard library
// (crypto/ed25519).
//
// IMPORTANT: This module is NOT OAuth 2.0 Device Authorization Grant (RFC 8628).
// Confirmation codes follow RFC 10027 Section 6.1.16 (Request Initiation
// Verification):
//   - The client generates an Ed25519 keypair locally and initiates enrollment
//     by submitting its public key, hostname, and label without receiving a
//     confirmation code.
//   - An authenticated user opens the approval URL in a browser and approves.
//     When account policy requires confirmation, the server generates a
//     one-time confirmation code at approval time for display in the browser
//     and transitions the enrollment to "awaiting_confirmation".
//   - The user enters that code into the CLI or desktop client, which submits
//     ConfirmEnrollment to activate the key (status -> "approved").
//   - Control-channel connections and HTTP management requests authenticate via
//     single-use server-issued 32-byte challenges with NUL-delimited,
//     audience-bound Ed25519 signatures over 3 configurable headers.
//   - Manual public-key import (ImportKey) allows authenticated users to bind
//     an Ed25519 public key directly without browser polling.
package pubkeyauth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrInvalid                = errors.New("PUBKEYAUTH_INVALID")
	ErrNotFound               = errors.New("PUBKEYAUTH_NOT_FOUND")
	ErrConflict               = errors.New("PUBKEYAUTH_CONFLICT")
	ErrExpired                = errors.New("PUBKEYAUTH_EXPIRED")
	ErrRevoked                = errors.New("PUBKEYAUTH_REVOKED")
	ErrInvalidCode            = errors.New("PUBKEYAUTH_INVALID_CONFIRM_CODE")
	ErrInvalidSig             = errors.New("PUBKEYAUTH_INVALID_SIGNATURE")
	ErrReplayDetected         = errors.New("PUBKEYAUTH_REPLAY_DETECTED")
	ErrAccountCheckerRequired = errors.New("PUBKEYAUTH_ACCOUNT_CHECKER_REQUIRED")
	ErrOwnerInactive          = errors.New("PUBKEYAUTH_OWNER_INACTIVE")
	ErrAuthorityUnavailable   = errors.New("PUBKEYAUTH_AUTHORITY_UNAVAILABLE")
)

const (
	PermissionManage = "pubkeyauth.keys.manage"

	StatusPending              = "pending"
	StatusAwaitingConfirmation = "awaiting_confirmation"
	StatusApproved             = "approved"
	StatusRejected             = "rejected"
	StatusExpired              = "expired"

	DefaultAudience        = "pangolin"
	DefaultChallengeDomain = "pangolin-pubkey-challenge-v1"
	DefaultRequestDomain   = "pangolin-pubkey-request-v1"
	DefaultRotationDomain  = "pangolin-pubkey-rotate-v1"

	DefaultHeaderKeyID     = "X-PubKey-Id"
	DefaultHeaderChallenge = "X-PubKey-Challenge"
	DefaultHeaderSignature = "X-PubKey-Signature"

	defaultMaxConfirmAttempts = 5
	challengeNonceSize        = 32
)

// InvalidCodeError reports a confirmation-code mismatch together with the
// remaining attempts before automatic lockout/rejection.
type InvalidCodeError struct {
	AttemptsLeft int
}

func (e *InvalidCodeError) Error() string {
	return fmt.Sprintf("%s (attempts_left=%d)", ErrInvalidCode.Error(), e.AttemptsLeft)
}

func (e *InvalidCodeError) Unwrap() error { return ErrInvalidCode }

// RegisterPermissions declares pubkeyauth permissions in a policy.DefinitionBuilder.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "pubkeyauth",
		DisplayName: "Public-Key Authentication",
		Description: "Approve, import, rotate, and revoke Ed25519 client public keys.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionManage,
		Group:       "pubkeyauth",
		DisplayName: "Manage Public Keys",
	})
	return nil
}

// HeaderNames configures the 3 authentication headers used for both
// control-channel challenge authentication and signed HTTP API requests.
type HeaderNames struct {
	KeyID     string
	Challenge string
	Signature string
}

// Protocol defines the canonical Ed25519 wire format, domain-separation tags,
// audience binding, header names, and base64 encodings.
//
// Canonical payloads use NUL (\x00) separators and raw 32-byte server nonces:
//   - Challenge: "<ChallengeDomain>\x00<Audience>\x00<keyID>\x00<raw32ByteNonce>"
//   - Request:   "<RequestDomain>\x00<Audience>\x00<keyID>\x00<METHOD>\x00<requestURI>\x00<sha256Hex(body)>\x00<raw32ByteNonce>"
//   - Rotation:  "<RotationDomain>\x00<Audience>\x00<keyID>\x00<targetFingerprint>"
type Protocol struct {
	Audience          string
	ChallengeDomain   string
	RequestDomain     string
	RotationDomain    string
	Headers           HeaderNames
	ChallengeEncoding *base64.Encoding
	SignatureEncoding *base64.Encoding
	// AllowPaddedBase64 permits standard '='-padded base64 inputs alongside the
	// configured unpadded ChallengeEncoding / SignatureEncoding (URLEncoding for
	// RawURLEncoding; StdEncoding for RawStdEncoding). Defaults to false.
	AllowPaddedBase64 bool
}

// Effective returns a copy of p with safe framework defaults applied to empty fields.
func (p Protocol) Effective() Protocol {
	out := p
	out.Audience = strings.TrimSpace(out.Audience)
	if out.Audience == "" {
		out.Audience = DefaultAudience
	}
	out.ChallengeDomain = strings.TrimSpace(out.ChallengeDomain)
	if out.ChallengeDomain == "" {
		out.ChallengeDomain = DefaultChallengeDomain
	}
	out.RequestDomain = strings.TrimSpace(out.RequestDomain)
	if out.RequestDomain == "" {
		out.RequestDomain = DefaultRequestDomain
	}
	out.RotationDomain = strings.TrimSpace(out.RotationDomain)
	if out.RotationDomain == "" {
		out.RotationDomain = DefaultRotationDomain
	}
	out.Headers.KeyID = strings.TrimSpace(out.Headers.KeyID)
	if out.Headers.KeyID == "" {
		out.Headers.KeyID = DefaultHeaderKeyID
	}
	out.Headers.Challenge = strings.TrimSpace(out.Headers.Challenge)
	if out.Headers.Challenge == "" {
		out.Headers.Challenge = DefaultHeaderChallenge
	}
	out.Headers.Signature = strings.TrimSpace(out.Headers.Signature)
	if out.Headers.Signature == "" {
		out.Headers.Signature = DefaultHeaderSignature
	}
	if out.ChallengeEncoding == nil {
		out.ChallengeEncoding = base64.RawURLEncoding
	}
	if out.SignatureEncoding == nil {
		out.SignatureEncoding = base64.RawURLEncoding
	}
	return out
}

// ChallengePayload constructs the canonical NUL-separated bytes signed for
// control-channel / challenge authentication.
func (p Protocol) ChallengePayload(keyID string, rawNonce []byte) []byte {
	ep := p.Effective()
	var buf bytes.Buffer
	buf.Grow(len(ep.ChallengeDomain) + 1 + len(ep.Audience) + 1 + len(keyID) + 1 + len(rawNonce))
	buf.WriteString(ep.ChallengeDomain)
	buf.WriteByte(0)
	buf.WriteString(ep.Audience)
	buf.WriteByte(0)
	buf.WriteString(keyID)
	buf.WriteByte(0)
	buf.Write(rawNonce)
	return buf.Bytes()
}

// RequestPayload constructs the canonical NUL-separated bytes signed for
// server-challenge HTTP management requests.
func (p Protocol) RequestPayload(keyID, method, requestURI string, body, rawNonce []byte) []byte {
	ep := p.Effective()
	bodyHash := sha256.Sum256(body)
	bodyHex := hex.EncodeToString(bodyHash[:])
	upperMethod := strings.ToUpper(method)
	var buf bytes.Buffer
	buf.Grow(len(ep.RequestDomain) + 1 + len(ep.Audience) + 1 + len(keyID) + 1 + len(upperMethod) + 1 + len(requestURI) + 1 + len(bodyHex) + 1 + len(rawNonce))
	buf.WriteString(ep.RequestDomain)
	buf.WriteByte(0)
	buf.WriteString(ep.Audience)
	buf.WriteByte(0)
	buf.WriteString(keyID)
	buf.WriteByte(0)
	buf.WriteString(upperMethod)
	buf.WriteByte(0)
	buf.WriteString(requestURI)
	buf.WriteByte(0)
	buf.WriteString(bodyHex)
	buf.WriteByte(0)
	buf.Write(rawNonce)
	return buf.Bytes()
}

// RotationPayload constructs the canonical NUL-separated bytes signed by both
// the current and replacement private keys during dual-proof key rotation.
func (p Protocol) RotationPayload(keyID, targetFingerprint string) []byte {
	ep := p.Effective()
	var buf bytes.Buffer
	buf.Grow(len(ep.RotationDomain) + 1 + len(ep.Audience) + 1 + len(keyID) + 1 + len(targetFingerprint))
	buf.WriteString(ep.RotationDomain)
	buf.WriteByte(0)
	buf.WriteString(ep.Audience)
	buf.WriteByte(0)
	buf.WriteString(keyID)
	buf.WriteByte(0)
	buf.WriteString(targetFingerprint)
	return buf.Bytes()
}

// EncodeChallenge encodes rawNonce using the protocol's challenge base64 encoding.
func (p Protocol) EncodeChallenge(rawNonce []byte) string {
	return p.Effective().ChallengeEncoding.EncodeToString(rawNonce)
}

func decodeBase64Strict(enc *base64.Encoding, allowPadded bool, raw string) ([]byte, error) {
	b, err := enc.DecodeString(raw)
	if err == nil || !allowPadded {
		return b, err
	}
	switch enc {
	case base64.RawURLEncoding:
		return base64.URLEncoding.DecodeString(raw)
	case base64.RawStdEncoding:
		return base64.StdEncoding.DecodeString(raw)
	default:
		return nil, err
	}
}

// DecodeChallenge decodes challenge and strictly requires a 32-byte nonce.
func (p Protocol) DecodeChallenge(challenge string) ([]byte, error) {
	ep := p.Effective()
	raw, err := decodeBase64Strict(ep.ChallengeEncoding, ep.AllowPaddedBase64, strings.TrimSpace(challenge))
	if err != nil || len(raw) != challengeNonceSize {
		return nil, ErrInvalidSig
	}
	return raw, nil
}

// EncodeSignature encodes an Ed25519 signature using the protocol's signature encoding.
func (p Protocol) EncodeSignature(sig []byte) string {
	return p.Effective().SignatureEncoding.EncodeToString(sig)
}

// DecodeSignature decodes sigB64 and strictly requires a 64-byte Ed25519 signature.
func (p Protocol) DecodeSignature(sigB64 string) ([]byte, error) {
	ep := p.Effective()
	sig, err := decodeBase64Strict(ep.SignatureEncoding, ep.AllowPaddedBase64, strings.TrimSpace(sigB64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, ErrInvalidSig
	}
	return sig, nil
}

// SignChallenge is a pure-stdlib client helper that signs a server-issued
// Challenge using the configured Protocol.
func (p Protocol) SignChallenge(keyID, challenge string, priv ed25519.PrivateKey) (string, error) {
	if strings.TrimSpace(keyID) == "" || len(priv) != ed25519.PrivateKeySize {
		return "", ErrInvalid
	}
	rawNonce, err := p.DecodeChallenge(challenge)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(priv, p.ChallengePayload(keyID, rawNonce))
	return p.EncodeSignature(sig), nil
}

// SignChallengeRequest attaches the 3 configured authentication headers for a
// control-channel / WebSocket upgrade HTTP request.
func (p Protocol) SignChallengeRequest(req *http.Request, keyID, challenge string, priv ed25519.PrivateKey) error {
	if req == nil {
		return ErrInvalid
	}
	ep := p.Effective()
	sig, err := ep.SignChallenge(keyID, challenge, priv)
	if err != nil {
		return err
	}
	req.Header.Set(ep.Headers.KeyID, keyID)
	req.Header.Set(ep.Headers.Challenge, strings.TrimSpace(challenge))
	req.Header.Set(ep.Headers.Signature, sig)
	return nil
}

// SignHTTPRequest signs an outbound HTTP management request against a
// server-issued single-use challenge and sets the 3 configured headers,
// restoring req.Body for transmission.
func (p Protocol) SignHTTPRequest(req *http.Request, keyID, challenge string, priv ed25519.PrivateKey) error {
	if req == nil || req.URL == nil || strings.TrimSpace(keyID) == "" || len(priv) != ed25519.PrivateKeySize {
		return ErrInvalid
	}
	ep := p.Effective()
	rawNonce, err := ep.DecodeChallenge(challenge)
	if err != nil {
		return err
	}
	var body []byte
	if req.Body != nil {
		body, err = io.ReadAll(req.Body)
		if err != nil {
			return err
		}
		_ = req.Body.Close()
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	payload := ep.RequestPayload(keyID, req.Method, req.URL.RequestURI(), body, rawNonce)
	sig := ed25519.Sign(priv, payload)
	req.Header.Set(ep.Headers.KeyID, keyID)
	req.Header.Set(ep.Headers.Challenge, strings.TrimSpace(challenge))
	req.Header.Set(ep.Headers.Signature, ep.EncodeSignature(sig))
	return nil
}

// DecodePublicKey decodes a base64-encoded 32-byte Ed25519 public key across
// RawURLEncoding, StdEncoding, RawStdEncoding, and URLEncoding.
func DecodePublicKey(encoded string) (ed25519.PublicKey, error) {
	s := strings.TrimSpace(encoded)
	if s == "" {
		return nil, ErrInvalid
	}
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding,
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
	} {
		raw, err := enc.DecodeString(s)
		if err == nil && len(raw) == ed25519.PublicKeySize {
			return ed25519.PublicKey(raw), nil
		}
	}
	return nil, ErrInvalid
}

// PublicKeyFingerprint returns the OpenSSH-compatible SHA-256 fingerprint for an
// Ed25519 public key ("SHA256:" + RawStdBase64).
func PublicKeyFingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// HashConfirmCode normalizes a confirmation code (trim, strip '-', uppercase)
// and returns its SHA-256 hex digest for at-rest storage and constant-time checks.
func HashConfirmCode(code string) string {
	norm := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	if norm == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

// Enrollment tracks one out-of-band Ed25519 public-key enrollment ceremony.
type Enrollment struct {
	Handle                string              `json:"handle"`
	TenantID              string              `json:"tenant_id"`
	PublicKey             []byte              `json:"public_key"`
	Fingerprint           string              `json:"fingerprint"`
	Hostname              string              `json:"hostname"`
	Label                 string              `json:"label,omitempty"`
	RegisteredFrom        string              `json:"registered_from,omitempty"`
	RegisteredFromTrusted bool                `json:"registered_from_trusted,omitempty"`
	LoginURL              string              `json:"login_url"`
	Status                string              `json:"status"`
	KeyID                 string              `json:"key_id,omitempty"`
	PollIntervalSeconds   int                 `json:"poll_interval_seconds"`
	ExpiresInSeconds      int                 `json:"expires_in_seconds"`
	ExpiresAt             time.Time           `json:"expires_at"`
	CreatedAt             time.Time           `json:"created_at"`
	ConfirmCodeHash       string              `json:"-"`
	FailedAttempts        int                 `json:"-"`
	ApprovedScope         *scope.ScopeRef     `json:"-"`
	ApprovedOwner         *scope.PrincipalRef `json:"-"`
	ApprovedLabel         string              `json:"-"`
}

// Key represents an enrolled Ed25519 public key bound to a scope and owner.
type Key struct {
	ID                    string             `json:"key_id"`
	Scope                 scope.ScopeRef     `json:"scope"`
	Owner                 scope.PrincipalRef `json:"owner"`
	Hostname              string             `json:"hostname"`
	Label                 string             `json:"label,omitempty"`
	PublicKey             []byte             `json:"public_key"`
	Fingerprint           string             `json:"fingerprint"`
	RegisteredFrom        string             `json:"registered_from,omitempty"`
	RegisteredFromTrusted bool               `json:"registered_from_trusted,omitempty"`
	Revoked               bool               `json:"revoked"`
	RevokedAt             *time.Time         `json:"revoked_at,omitempty"`
	RevokeReason          string             `json:"revoke_reason,omitempty"`
	LastUsedAt            *time.Time         `json:"last_used_at,omitempty"`
	CreatedAt             time.Time          `json:"created_at"`
	UpdatedAt             time.Time          `json:"updated_at"`
}

// Challenge represents a single-use server-issued 32-byte challenge bound to a key.
type Challenge struct {
	KeyID            string    `json:"key_id,omitempty"`
	Challenge        string    `json:"challenge"`
	RawNonce         []byte    `json:"-"`
	ExpiresInSeconds int       `json:"expires_in_seconds"`
	ExpiresAt        time.Time `json:"expires_at"`
	Used             bool      `json:"-"`
}

// StartEnrollmentRequest initiates an out-of-band public-key enrollment.
type StartEnrollmentRequest struct {
	TenantID              string
	PublicKey             ed25519.PublicKey
	Hostname              string
	Label                 string
	RegisteredFrom        string
	RegisteredFromTrusted bool
}

// ApproveEnrollmentRequest captures an authenticated browser user's approval decision.
type ApproveEnrollmentRequest struct {
	Handle             string
	RequireConfirmCode bool
	LabelOverride      string
}

// ApprovalResult reports the outcome of ApproveEnrollment.
// When Status == StatusAwaitingConfirmation, ConfirmCode is returned ONCE for
// display in the authenticated browser and must be entered into the client.
type ApprovalResult struct {
	Handle      string    `json:"handle"`
	Status      string    `json:"status"`
	Key         *Key      `json:"key,omitempty"`
	ConfirmCode string    `json:"confirm_code,omitempty"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// ConfirmResult reports successful completion of ConfirmEnrollment.
type ConfirmResult struct {
	Status string `json:"status"`
	KeyID  string `json:"key_id"`
	Key    Key    `json:"key"`
}

// ImportKeyRequest directly imports an Ed25519 public key for the authenticated user.
type ImportKeyRequest struct {
	PublicKey             ed25519.PublicKey
	Hostname              string
	Label                 string
	RegisteredFrom        string
	RegisteredFromTrusted bool
}

// Store is the driver-neutral persistence Port across PostgreSQL, MySQL 8.4, and SQLite.
type Store interface {
	CreateEnrollment(ctx context.Context, e Enrollment) error
	GetEnrollment(ctx context.Context, handle string) (Enrollment, error)
	ApproveEnrollmentImmediate(ctx context.Context, handle string, key Key) error
	MarkEnrollmentAwaitingConfirmation(ctx context.Context, handle string, approvedScope scope.ScopeRef, approvedOwner scope.PrincipalRef, approvedLabel, confirmCodeHash string, expiresAt time.Time) error
	CompleteEnrollmentConfirmation(ctx context.Context, handle string, key Key) error
	RecordFailedConfirmAttempt(ctx context.Context, handle string, maxAttempts int) (attemptsLeft int, err error)
	RejectEnrollment(ctx context.Context, handle string) error

	CreateKey(ctx context.Context, key Key) error
	GetKey(ctx context.Context, keyID string) (Key, error)
	ListKeys(ctx context.Context, target scope.ScopeRef, owner scope.PrincipalRef) ([]Key, error)
	RotateKey(ctx context.Context, keyID, expectedFingerprint string, newPub []byte, newFingerprint string, now time.Time) (Key, error)
	RevokeKey(ctx context.Context, target scope.ScopeRef, keyID string, now time.Time) error
	RevokeKeyWithReason(ctx context.Context, target scope.ScopeRef, keyID, reason string, now time.Time) error

	CreateChallenge(ctx context.Context, ch Challenge) error
	// ConsumeChallenge atomically verifies that keyID is still unrevoked and
	// matches expectedFingerprint in the same transaction that consumes the
	// single-use challenge, preventing revoke/rotate TOCTOU races.
	ConsumeChallenge(ctx context.Context, keyID, expectedFingerprint, challenge string, now time.Time) (Challenge, error)
	RecordRotationProof(ctx context.Context, keyID, proofID string, expiresAt time.Time) (bool, error)
	PruneExpiredChallenges(ctx context.Context, now time.Time) (int64, error)
}

// AccountChecker verifies whether an account in tenantID is currently active.
// *modules/identity.Service satisfies this interface directly without introducing
// a cross-module dependency.
type AccountChecker interface {
	CheckAccountActive(ctx context.Context, tenantID, accountID string) error
}

// AccountCheckerFunc adapts a function to AccountChecker.
type AccountCheckerFunc func(ctx context.Context, tenantID, accountID string) error

func (f AccountCheckerFunc) CheckAccountActive(ctx context.Context, tenantID, accountID string) error {
	if f == nil {
		return errors.Join(ErrAccountCheckerRequired, ErrInvalid)
	}
	return f(ctx, tenantID, accountID)
}

type uncheckedAccountChecker struct{}

func (uncheckedAccountChecker) CheckAccountActive(_ context.Context, tenantID, accountID string) error {
	if tenantID == "" || strings.TrimSpace(tenantID) != tenantID || accountID == "" || strings.TrimSpace(accountID) != accountID {
		return errors.Join(scope.ErrDenied, ErrInvalid)
	}
	return nil
}

// WithoutAccountCheck returns an explicit opt-out AccountChecker for
// deployments without a local account authority or isolated protocol unit tests.
// Production deployments using modules/identity should pass *identity.Service
// directly to Config.Accounts instead.
func WithoutAccountCheck() AccountChecker { return uncheckedAccountChecker{} }

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

func joinUnique(err error, sentinels ...error) error {
	errs := make([]error, 0, len(sentinels)+1)
	for _, s := range sentinels {
		if s != nil && !errors.Is(err, s) {
			errs = append(errs, s)
		}
	}
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) == 1 {
		return errs[0]
	}
	return errors.Join(errs...)
}

func classifyAuthorityError(err error, deniedExtra error) error {
	if errors.Is(err, ErrAuthorityUnavailable) || errors.Is(err, scope.ErrAuthorityUnavailable) {
		return joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
	}
	if errors.Is(err, ErrOwnerInactive) || errors.Is(err, scope.ErrDenied) || errors.Is(err, scope.ErrKindUnsupported) {
		return joinUnique(err, deniedExtra, scope.ErrDenied)
	}
	return joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
}

// Config configures the Public-Key Authentication Service.
type Config struct {
	Store Store
	// Accounts verifies that a key owner's account is currently active across
	// enrollment approval/confirmation, key import, challenge issuance,
	// challenge/HTTP signature verification, and key rotation. Pass
	// *modules/identity.Service directly, or WithoutAccountCheck() explicitly
	// when no local account authority exists. Required (fail-closed).
	Accounts AccountChecker
	// Membership optionally revalidates that the key owner remains admitted to
	// Key.Scope (for example by passing *scope.Registry).
	Membership            scope.MembershipChecker
	Protocol              Protocol
	ApprovalBaseURL       string
	ApprovalURLBuilder    func(handle, fingerprint string) (string, error)
	EnrollmentTTL         time.Duration
	ConfirmTTL            time.Duration
	PollInterval          time.Duration
	ChallengeTTL          time.Duration
	MaxBodyBytes          int64
	MaxConfirmAttempts    int
	ConfirmCodeGenerator  func() (string, error)
	AllowEmptyDeviceLabel bool
	// PermissionManage optionally overrides PermissionManage ("pubkeyauth.keys.manage").
	PermissionManage string
	Clock            clock.Clock
	OnRevoked        func(ctx context.Context, tenantID, keyID string)
}

// Service implements Public-Key Challenge-Response Authentication with
// Out-of-Band Enrollment, RFC 10027 Request Initiation Verification, manual
// public-key import, dual-proof rotation, and instant revocation.
type Service struct {
	cfg      Config
	proto    Protocol
	pipeline *secid.Pipeline
}

// NewService constructs a validated pubkeyauth Service.
func NewService(cfg Config) (*Service, error) {
	if isNilInterface(cfg.Store) {
		return nil, ErrInvalid
	}
	if isNilInterface(cfg.Accounts) {
		return nil, errors.Join(ErrAccountCheckerRequired, ErrInvalid)
	}
	if cfg.Membership != nil && isNilInterface(cfg.Membership) {
		return nil, ErrInvalid
	}
	if strings.TrimSpace(cfg.ApprovalBaseURL) == "" {
		cfg.ApprovalBaseURL = "https://auth.pangolin.local/console/devices/approve"
	}
	if cfg.EnrollmentTTL <= 0 {
		cfg.EnrollmentTTL = 10 * time.Minute
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 2 * time.Second
	}
	if cfg.ChallengeTTL <= 0 {
		cfg.ChallengeTTL = 2 * time.Minute
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if cfg.MaxConfirmAttempts <= 0 {
		cfg.MaxConfirmAttempts = defaultMaxConfirmAttempts
	}
	if cfg.ConfirmCodeGenerator == nil {
		cfg.ConfirmCodeGenerator = randomConfirmCode
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	s := &Service{
		cfg:   cfg,
		proto: cfg.Protocol.Effective(),
	}
	s.pipeline, _ = secid.NewPipeline(s)
	return s, nil
}

// Protocol returns the effective wire protocol configured on s.
func (s *Service) Protocol() Protocol {
	if s == nil {
		return (Protocol{}).Effective()
	}
	return s.proto
}

func (s *Service) now() time.Time { return clock.Effective(s.cfg.Clock).Now().UTC() }

func (s *Service) permManage() string {
	if p := strings.TrimSpace(s.cfg.PermissionManage); p != "" {
		return p
	}
	return PermissionManage
}

func (s *Service) buildLoginURL(handle, fingerprint string) (string, error) {
	if s.cfg.ApprovalURLBuilder != nil {
		u, err := s.cfg.ApprovalURLBuilder(handle, fingerprint)
		if err != nil || strings.TrimSpace(u) == "" {
			return "", ErrInvalid
		}
		return u, nil
	}
	u, err := url.Parse(s.cfg.ApprovalBaseURL)
	if err != nil {
		return "", ErrInvalid
	}
	q := u.Query()
	q.Set("handle", handle)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// StartEnrollment begins an unauthenticated out-of-band public-key enrollment.
// No confirmation code is generated or returned during registration.
func (s *Service) StartEnrollment(ctx context.Context, req StartEnrollmentRequest) (Enrollment, error) {
	if s == nil || ctx == nil {
		return Enrollment{}, ErrInvalid
	}
	req.TenantID = strings.TrimSpace(req.TenantID)
	req.Hostname = strings.TrimSpace(req.Hostname)
	req.Label = strings.TrimSpace(req.Label)
	req.RegisteredFrom = strings.TrimSpace(req.RegisteredFrom)
	if req.TenantID == "" || len(req.PublicKey) != ed25519.PublicKeySize || (!s.cfg.AllowEmptyDeviceLabel && req.Hostname == "" && req.Label == "") {
		return Enrollment{}, ErrInvalid
	}
	handle, err := randomHex("pke", 16)
	if err != nil {
		return Enrollment{}, err
	}
	fp := PublicKeyFingerprint(req.PublicKey)
	loginURL, err := s.buildLoginURL(handle, fp)
	if err != nil {
		return Enrollment{}, err
	}
	now := s.now()
	expiresAt := now.Add(s.cfg.EnrollmentTTL)
	e := Enrollment{
		Handle:                handle,
		TenantID:              req.TenantID,
		PublicKey:             append([]byte(nil), req.PublicKey...),
		Fingerprint:           fp,
		Hostname:              req.Hostname,
		Label:                 req.Label,
		RegisteredFrom:        req.RegisteredFrom,
		RegisteredFromTrusted: req.RegisteredFromTrusted,
		LoginURL:              loginURL,
		Status:                StatusPending,
		PollIntervalSeconds:   max(1, int(s.cfg.PollInterval.Seconds())),
		ExpiresInSeconds:      max(1, int(s.cfg.EnrollmentTTL.Seconds())),
		ExpiresAt:             expiresAt,
		CreatedAt:             now,
	}
	if err := s.cfg.Store.CreateEnrollment(ctx, e); err != nil {
		return Enrollment{}, err
	}
	return e, nil
}

func (s *Service) checkOwnerActive(ctx context.Context, target scope.ScopeRef, owner scope.PrincipalRef) error {
	if ctx == nil {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
	}
	if scope.Validate(target) != nil || owner.Kind != secid.PrincipalUser || owner.ID == "" || strings.TrimSpace(owner.ID) != owner.ID {
		return joinUnique(nil, ErrOwnerInactive, scope.ErrDenied)
	}
	if isNilInterface(s.cfg.Accounts) {
		return errors.Join(ErrAccountCheckerRequired, ErrInvalid)
	}
	if err := s.cfg.Accounts.CheckAccountActive(ctx, target.TenantID, owner.ID); err != nil {
		return classifyAuthorityError(err, ErrOwnerInactive)
	}
	if s.cfg.Membership != nil {
		rev, err := s.cfg.Membership.CheckMembership(ctx, owner, target)
		if err != nil {
			return classifyAuthorityError(err, ErrOwnerInactive)
		}
		if strings.TrimSpace(rev) == "" {
			return errors.Join(ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
		}
	}
	return nil
}

func (s *Service) authorizeUserScope(ctx context.Context, authz policy.Authorizer) (scope.ScopeBinding, error) {
	if ctx == nil {
		return scope.ScopeBinding{}, ErrInvalid
	}
	if _, _, delegated := secid.DelegatedKey(ctx); delegated || secid.IsImpersonating(ctx) {
		return scope.ScopeBinding{}, secid.ErrImpersonationDenied
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	if b.Principal.Kind != secid.PrincipalUser || b.Principal.ID == "" || strings.TrimSpace(b.Principal.ID) != b.Principal.ID {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	if authz != nil {
		if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
			return scope.ScopeBinding{}, err
		}
	}
	return b, nil
}

// ApproveEnrollment approves a pending enrollment inside the authenticated
// browser user's trusted scope.
//   - When req.RequireConfirmCode is false, the key is activated immediately
//     (status -> "approved").
//   - When req.RequireConfirmCode is true, a one-time confirmation code is
//     generated now, only its SHA-256 hash is persisted, status transitions to
//     "awaiting_confirmation", and the plaintext code is returned ONCE for
//     browser display (RFC 10027 Request Initiation Verification).
func (s *Service) ApproveEnrollment(ctx context.Context, authz policy.Authorizer, req ApproveEnrollmentRequest) (ApprovalResult, error) {
	if s == nil {
		return ApprovalResult{}, ErrInvalid
	}
	b, err := s.authorizeUserScope(ctx, authz)
	if err != nil {
		return ApprovalResult{}, err
	}
	if err := s.checkOwnerActive(ctx, b.Ref, b.Principal); err != nil {
		return ApprovalResult{}, err
	}
	req.Handle = strings.TrimSpace(req.Handle)
	req.LabelOverride = strings.TrimSpace(req.LabelOverride)
	if req.Handle == "" {
		return ApprovalResult{}, ErrInvalid
	}
	e, err := s.cfg.Store.GetEnrollment(ctx, req.Handle)
	if err != nil {
		return ApprovalResult{}, err
	}
	if e.TenantID != b.Ref.TenantID {
		return ApprovalResult{}, scope.ErrDenied
	}
	if e.Status != StatusPending {
		return ApprovalResult{}, ErrInvalid
	}
	now := s.now()
	if !e.ExpiresAt.After(now) {
		return ApprovalResult{}, ErrExpired
	}
	effectiveLabel := e.Label
	if req.LabelOverride != "" {
		effectiveLabel = req.LabelOverride
	}
	if !req.RequireConfirmCode {
		keyID, err := randomHex("pk", 12)
		if err != nil {
			return ApprovalResult{}, err
		}
		key := Key{
			ID:                    keyID,
			Scope:                 b.Ref,
			Owner:                 b.Principal,
			Hostname:              e.Hostname,
			Label:                 effectiveLabel,
			PublicKey:             append([]byte(nil), e.PublicKey...),
			Fingerprint:           e.Fingerprint,
			RegisteredFrom:        e.RegisteredFrom,
			RegisteredFromTrusted: e.RegisteredFromTrusted,
			Revoked:               false,
			CreatedAt:             now,
			UpdatedAt:             now,
		}
		if err := s.cfg.Store.ApproveEnrollmentImmediate(ctx, e.Handle, key); err != nil {
			return ApprovalResult{}, err
		}
		return ApprovalResult{
			Handle:    e.Handle,
			Status:    StatusApproved,
			Key:       &key,
			ExpiresAt: e.ExpiresAt,
		}, nil
	}

	plainCode, err := s.cfg.ConfirmCodeGenerator()
	if err != nil {
		return ApprovalResult{}, err
	}
	codeHash := HashConfirmCode(plainCode)
	if codeHash == "" {
		return ApprovalResult{}, ErrInvalid
	}
	confirmExpires := e.ExpiresAt
	if s.cfg.ConfirmTTL > 0 {
		confirmExpires = now.Add(s.cfg.ConfirmTTL)
	}
	if err := s.cfg.Store.MarkEnrollmentAwaitingConfirmation(
		ctx, e.Handle, b.Ref, b.Principal, effectiveLabel, codeHash, confirmExpires,
	); err != nil {
		return ApprovalResult{}, err
	}
	return ApprovalResult{
		Handle:      e.Handle,
		Status:      StatusAwaitingConfirmation,
		ConfirmCode: plainCode,
		ExpiresAt:   confirmExpires,
	}, nil
}

// PollEnrollment returns the current non-secret status of an enrollment.
// Confirmation codes and hashes are NEVER exposed from PollEnrollment.
func (s *Service) PollEnrollment(ctx context.Context, handle string) (Enrollment, error) {
	if s == nil || ctx == nil || strings.TrimSpace(handle) == "" {
		return Enrollment{}, ErrInvalid
	}
	e, err := s.cfg.Store.GetEnrollment(ctx, strings.TrimSpace(handle))
	if err != nil {
		return Enrollment{}, err
	}
	e.ConfirmCodeHash = ""
	e.ApprovedScope = nil
	e.ApprovedOwner = nil
	now := s.now()
	if (e.Status == StatusPending || e.Status == StatusAwaitingConfirmation) && !e.ExpiresAt.After(now) {
		e.Status = StatusExpired
		e.ExpiresInSeconds = 0
	} else if e.ExpiresAt.After(now) {
		e.ExpiresInSeconds = max(1, int(e.ExpiresAt.Sub(now).Seconds()))
	} else {
		e.ExpiresInSeconds = 0
	}
	e.PollIntervalSeconds = max(1, int(s.cfg.PollInterval.Seconds()))
	return e, nil
}

// GetEnrollmentForViewer returns an enrollment for an authenticated browser
// viewer inside the same tenant. Unlike anonymous PollEnrollment, it preserves
// ApprovedOwner and ApprovedScope so the browser UI can check whether the
// viewer is the approver while continuing to scrub ConfirmCodeHash.
func (s *Service) GetEnrollmentForViewer(ctx context.Context, handle string) (Enrollment, error) {
	if s == nil || ctx == nil || strings.TrimSpace(handle) == "" {
		return Enrollment{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Enrollment{}, scope.ErrDenied
	}
	e, err := s.cfg.Store.GetEnrollment(ctx, strings.TrimSpace(handle))
	if err != nil {
		return Enrollment{}, err
	}
	if e.TenantID != b.Ref.TenantID {
		return Enrollment{}, ErrNotFound
	}
	e.ConfirmCodeHash = ""
	now := s.now()
	if (e.Status == StatusPending || e.Status == StatusAwaitingConfirmation) && !e.ExpiresAt.After(now) {
		e.Status = StatusExpired
		e.ExpiresInSeconds = 0
	} else if e.ExpiresAt.After(now) {
		e.ExpiresInSeconds = max(1, int(e.ExpiresAt.Sub(now).Seconds()))
	} else {
		e.ExpiresInSeconds = 0
	}
	e.PollIntervalSeconds = max(1, int(s.cfg.PollInterval.Seconds()))
	return e, nil
}

// ConfirmEnrollment completes RFC 10027 Request Initiation Verification when the
// client submits the browser-displayed confirmation code.
// On wrong code, returns *InvalidCodeError{AttemptsLeft} (wrapping ErrInvalidCode).
func (s *Service) ConfirmEnrollment(ctx context.Context, handle, code string) (ConfirmResult, error) {
	if s == nil || ctx == nil || strings.TrimSpace(handle) == "" {
		return ConfirmResult{}, ErrInvalid
	}
	e, err := s.cfg.Store.GetEnrollment(ctx, strings.TrimSpace(handle))
	if err != nil {
		return ConfirmResult{}, err
	}
	if e.Status != StatusAwaitingConfirmation {
		return ConfirmResult{}, ErrInvalid
	}
	now := s.now()
	if !e.ExpiresAt.After(now) {
		return ConfirmResult{}, ErrExpired
	}
	if e.ConfirmCodeHash == "" || e.ApprovedScope == nil || e.ApprovedOwner == nil {
		return ConfirmResult{}, ErrInvalid
	}
	gotHash := HashConfirmCode(code)
	if subtle.ConstantTimeCompare([]byte(e.ConfirmCodeHash), []byte(gotHash)) != 1 {
		left, err := s.cfg.Store.RecordFailedConfirmAttempt(ctx, e.Handle, s.cfg.MaxConfirmAttempts)
		if err != nil {
			return ConfirmResult{}, err
		}
		return ConfirmResult{}, &InvalidCodeError{AttemptsLeft: left}
	}
	if err := s.checkOwnerActive(ctx, *e.ApprovedScope, *e.ApprovedOwner); err != nil {
		return ConfirmResult{}, err
	}

	keyID, err := randomHex("pk", 12)
	if err != nil {
		return ConfirmResult{}, err
	}
	effectiveLabel := e.Label
	if e.ApprovedLabel != "" {
		effectiveLabel = e.ApprovedLabel
	}
	key := Key{
		ID:                    keyID,
		Scope:                 *e.ApprovedScope,
		Owner:                 *e.ApprovedOwner,
		Hostname:              e.Hostname,
		Label:                 effectiveLabel,
		PublicKey:             append([]byte(nil), e.PublicKey...),
		Fingerprint:           e.Fingerprint,
		RegisteredFrom:        e.RegisteredFrom,
		RegisteredFromTrusted: e.RegisteredFromTrusted,
		Revoked:               false,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	if err := s.cfg.Store.CompleteEnrollmentConfirmation(ctx, e.Handle, key); err != nil {
		return ConfirmResult{}, err
	}
	return ConfirmResult{
		Status: StatusApproved,
		KeyID:  key.ID,
		Key:    key,
	}, nil
}

// RejectEnrollment rejects a pending or awaiting_confirmation enrollment inside
// the authenticated user's matching tenant scope.
func (s *Service) RejectEnrollment(ctx context.Context, authz policy.Authorizer, handle string) error {
	if s == nil || strings.TrimSpace(handle) == "" {
		return ErrInvalid
	}
	b, err := s.authorizeUserScope(ctx, authz)
	if err != nil {
		return err
	}
	e, err := s.cfg.Store.GetEnrollment(ctx, strings.TrimSpace(handle))
	if err != nil {
		return err
	}
	if e.TenantID != b.Ref.TenantID {
		return scope.ErrDenied
	}
	if e.Status != StatusPending && e.Status != StatusAwaitingConfirmation {
		return ErrInvalid
	}
	return s.cfg.Store.RejectEnrollment(ctx, e.Handle)
}

// ImportKey directly binds a manually pasted 32-byte Ed25519 public key to the
// authenticated user's active scope without running the enrollment/poll loop.
func (s *Service) ImportKey(ctx context.Context, authz policy.Authorizer, req ImportKeyRequest) (Key, error) {
	if s == nil {
		return Key{}, ErrInvalid
	}
	b, err := s.authorizeUserScope(ctx, authz)
	if err != nil {
		return Key{}, err
	}
	req.Hostname = strings.TrimSpace(req.Hostname)
	req.Label = strings.TrimSpace(req.Label)
	req.RegisteredFrom = strings.TrimSpace(req.RegisteredFrom)
	if len(req.PublicKey) != ed25519.PublicKeySize || (!s.cfg.AllowEmptyDeviceLabel && req.Hostname == "" && req.Label == "") {
		return Key{}, ErrInvalid
	}
	if err := s.checkOwnerActive(ctx, b.Ref, b.Principal); err != nil {
		return Key{}, err
	}
	keyID, err := randomHex("pk", 12)
	if err != nil {
		return Key{}, err
	}
	now := s.now()
	key := Key{
		ID:                    keyID,
		Scope:                 b.Ref,
		Owner:                 b.Principal,
		Hostname:              req.Hostname,
		Label:                 req.Label,
		PublicKey:             append([]byte(nil), req.PublicKey...),
		Fingerprint:           PublicKeyFingerprint(req.PublicKey),
		RegisteredFrom:        req.RegisteredFrom,
		RegisteredFromTrusted: req.RegisteredFromTrusted,
		Revoked:               false,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	if err := s.cfg.Store.CreateKey(ctx, key); err != nil {
		return Key{}, err
	}
	return key, nil
}

// IssueChallenge generates a single-use 32-byte server challenge bound to keyID.
// No separate challenge_id is required on the wire.
func (s *Service) IssueChallenge(ctx context.Context, keyID string) (Challenge, error) {
	if s == nil || ctx == nil || strings.TrimSpace(keyID) == "" {
		return Challenge{}, ErrInvalid
	}
	key, err := s.cfg.Store.GetKey(ctx, strings.TrimSpace(keyID))
	if err != nil {
		return Challenge{}, err
	}
	if key.Revoked {
		return Challenge{}, ErrRevoked
	}
	if err := s.checkOwnerActive(ctx, key.Scope, key.Owner); err != nil {
		return Challenge{}, err
	}
	rawNonce := make([]byte, challengeNonceSize)
	if _, err := rand.Read(rawNonce); err != nil {
		return Challenge{}, err
	}
	encoded := s.proto.EncodeChallenge(rawNonce)
	ch := Challenge{
		KeyID:            key.ID,
		Challenge:        encoded,
		RawNonce:         rawNonce,
		ExpiresInSeconds: max(1, int(s.cfg.ChallengeTTL.Seconds())),
		ExpiresAt:        s.now().Add(s.cfg.ChallengeTTL),
	}
	if err := s.cfg.Store.CreateChallenge(ctx, ch); err != nil {
		return Challenge{}, err
	}
	return ch, nil
}

func (s *Service) consumeChallenge(ctx context.Context, key Key, encodedChallenge string) (Challenge, error) {
	return s.cfg.Store.ConsumeChallenge(ctx, key.ID, key.Fingerprint, encodedChallenge, s.now())
}

// VerifyChallenge verifies an Ed25519 challenge-response signature BEFORE
// atomically consuming the single-use challenge so unauthenticated callers
// cannot burn valid challenges.
func (s *Service) VerifyChallenge(ctx context.Context, keyID, challenge, sigB64 string) (Key, secid.Result, error) {
	if s == nil || ctx == nil {
		return Key{}, secid.Result{}, ErrInvalid
	}
	keyID = strings.TrimSpace(keyID)
	challenge = strings.TrimSpace(challenge)
	sigB64 = strings.TrimSpace(sigB64)
	if keyID == "" || challenge == "" || sigB64 == "" {
		return Key{}, secid.Result{}, ErrInvalidSig
	}
	rawNonce, err := s.proto.DecodeChallenge(challenge)
	if err != nil {
		return Key{}, secid.Result{}, ErrInvalidSig
	}
	sig, err := s.proto.DecodeSignature(sigB64)
	if err != nil {
		return Key{}, secid.Result{}, ErrInvalidSig
	}
	key, err := s.cfg.Store.GetKey(ctx, keyID)
	if err != nil {
		return Key{}, secid.Result{}, err
	}
	if key.Revoked {
		return Key{}, secid.Result{}, ErrRevoked
	}
	payload := s.proto.ChallengePayload(key.ID, rawNonce)
	if !ed25519.Verify(ed25519.PublicKey(key.PublicKey), payload, sig) {
		return Key{}, secid.Result{}, ErrInvalidSig
	}
	if err := s.checkOwnerActive(ctx, key.Scope, key.Owner); err != nil {
		return Key{}, secid.Result{}, err
	}
	if _, err := s.consumeChallenge(ctx, key, s.proto.EncodeChallenge(rawNonce)); err != nil {
		return Key{}, secid.Result{}, err
	}
	return key, secid.Result{
		Status:     secid.StatusAuthenticated,
		Principal:  key.Owner,
		Tenant:     key.Scope.TenantID,
		Method:     secid.MethodPublicKey,
		Assurances: []string{"pubkey_ed25519"},
	}, nil
}

func (s *Service) extractAuthHeaders(r *http.Request) (keyID, challenge, sig string, err error) {
	headers := s.proto.Headers
	for _, h := range []string{headers.KeyID, headers.Challenge, headers.Signature} {
		if len(r.Header.Values(h)) != 1 {
			return "", "", "", ErrInvalidSig
		}
	}
	keyID = strings.TrimSpace(r.Header.Get(headers.KeyID))
	challenge = strings.TrimSpace(r.Header.Get(headers.Challenge))
	sig = strings.TrimSpace(r.Header.Get(headers.Signature))
	if keyID == "" || challenge == "" || sig == "" {
		return "", "", "", ErrInvalidSig
	}
	return keyID, challenge, sig, nil
}

// VerifyChallengeRequest verifies the 3 configured authentication headers on a
// control-channel / WebSocket upgrade HTTP request.
func (s *Service) VerifyChallengeRequest(ctx context.Context, r *http.Request) (Key, secid.Result, error) {
	if s == nil || ctx == nil || r == nil {
		return Key{}, secid.Result{}, ErrInvalid
	}
	keyID, challenge, sig, err := s.extractAuthHeaders(r)
	if err != nil {
		return Key{}, secid.Result{}, err
	}
	return s.VerifyChallenge(ctx, keyID, challenge, sig)
}

// VerifyHTTPRequest verifies a 3-header server-challenge signed HTTP management
// request, restores r.Body for downstream handlers, verifies the Ed25519
// signature BEFORE consuming the single-use challenge, and returns the Key.
func (s *Service) VerifyHTTPRequest(ctx context.Context, r *http.Request) (Key, secid.Result, error) {
	if s == nil || ctx == nil || r == nil || r.URL == nil {
		return Key{}, secid.Result{}, ErrInvalid
	}
	keyID, challenge, sigB64, err := s.extractAuthHeaders(r)
	if err != nil {
		return Key{}, secid.Result{}, err
	}
	rawNonce, err := s.proto.DecodeChallenge(challenge)
	if err != nil {
		return Key{}, secid.Result{}, ErrInvalidSig
	}
	sig, err := s.proto.DecodeSignature(sigB64)
	if err != nil {
		return Key{}, secid.Result{}, ErrInvalidSig
	}
	key, err := s.cfg.Store.GetKey(ctx, keyID)
	if err != nil {
		return Key{}, secid.Result{}, err
	}
	if key.Revoked {
		return Key{}, secid.Result{}, ErrRevoked
	}
	var body []byte
	if r.Body != nil {
		body, err = io.ReadAll(io.LimitReader(r.Body, s.cfg.MaxBodyBytes+1))
		if err != nil || int64(len(body)) > s.cfg.MaxBodyBytes {
			return Key{}, secid.Result{}, ErrInvalid
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	payload := s.proto.RequestPayload(key.ID, r.Method, r.URL.RequestURI(), body, rawNonce)
	if !ed25519.Verify(ed25519.PublicKey(key.PublicKey), payload, sig) {
		return Key{}, secid.Result{}, ErrInvalidSig
	}
	if err := s.checkOwnerActive(ctx, key.Scope, key.Owner); err != nil {
		return Key{}, secid.Result{}, err
	}
	if _, err := s.consumeChallenge(ctx, key, s.proto.EncodeChallenge(rawNonce)); err != nil {
		return Key{}, secid.Result{}, err
	}
	return key, secid.Result{
		Status:     secid.StatusAuthenticated,
		Principal:  key.Owner,
		Tenant:     key.Scope.TenantID,
		Method:     secid.MethodPublicKey,
		Assurances: []string{"pubkey_ed25519", "request_signed"},
	}, nil
}

// Kind implements security/identity.Verifier for credentials formatted as
// "<key_id>.<challenge>.<signature>".
func (s *Service) Kind() string { return secid.PublicKeyKind }

// Verify implements security/identity.Verifier.
func (s *Service) Verify(ctx context.Context, cred secid.Credential) (secid.Result, error) {
	if cred.Kind != secid.PublicKeyKind {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	lastDot := strings.LastIndexByte(cred.Value, '.')
	if lastDot <= 0 || lastDot == len(cred.Value)-1 {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	sig := cred.Value[lastDot+1:]
	rest := cred.Value[:lastDot]
	midDot := strings.LastIndexByte(rest, '.')
	if midDot <= 0 || midDot == len(rest)-1 {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	keyID := rest[:midDot]
	challenge := rest[midDot+1:]
	_, res, err := s.VerifyChallenge(ctx, keyID, challenge, sig)
	if err != nil {
		if errors.Is(err, ErrAuthorityUnavailable) || errors.Is(err, scope.ErrAuthorityUnavailable) {
			return secid.Result{}, joinUnique(err, secid.ErrUnauthenticated, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
		}
		return secid.Result{}, secid.ErrUnauthenticated
	}
	return res, nil
}

// RotateKey rotates keyID's Ed25519 public key after verifying audience-bound
// dual proof-of-possession from both old and new private keys, burning both
// proofs against replay/swap rollback, and enforcing fingerprint CAS.
func (s *Service) RotateKey(ctx context.Context, keyID string, newPub ed25519.PublicKey, oldProofSig, newProofSig []byte) (Key, error) {
	if s == nil || ctx == nil || strings.TrimSpace(keyID) == "" || len(newPub) != ed25519.PublicKeySize {
		return Key{}, ErrInvalid
	}
	key, err := s.cfg.Store.GetKey(ctx, strings.TrimSpace(keyID))
	if err != nil {
		return Key{}, err
	}
	if key.Revoked {
		return Key{}, ErrRevoked
	}
	newFP := PublicKeyFingerprint(newPub)
	if newFP == key.Fingerprint {
		return Key{}, ErrInvalid
	}
	if len(oldProofSig) != ed25519.SignatureSize || !ed25519.Verify(ed25519.PublicKey(key.PublicKey), s.proto.RotationPayload(key.ID, newFP), oldProofSig) {
		return Key{}, ErrInvalidSig
	}
	if len(newProofSig) != ed25519.SignatureSize || !ed25519.Verify(newPub, s.proto.RotationPayload(key.ID, key.Fingerprint), newProofSig) {
		return Key{}, ErrInvalidSig
	}
	if err := s.checkOwnerActive(ctx, key.Scope, key.Owner); err != nil {
		return Key{}, err
	}
	now := s.now()
	proofExpiry := now.AddDate(100, 0, 0)
	freshOld, err := s.cfg.Store.RecordRotationProof(ctx, key.ID, "rot_sig:"+sha256HexBytes(oldProofSig), proofExpiry)
	if err != nil {
		return Key{}, err
	}
	if !freshOld {
		return Key{}, ErrReplayDetected
	}
	freshNew, err := s.cfg.Store.RecordRotationProof(ctx, key.ID, "rot_sig:"+sha256HexBytes(newProofSig), proofExpiry)
	if err != nil {
		return Key{}, err
	}
	if !freshNew {
		return Key{}, ErrReplayDetected
	}
	return s.cfg.Store.RotateKey(ctx, key.ID, key.Fingerprint, append([]byte(nil), newPub...), newFP, now)
}

// RevokeKey immediately revokes keyID within the active scope so all subsequent
// challenges and signed requests fail closed. When authz is nil, only the
// non-impersonated owner in the matching scope may self-revoke.
func (s *Service) RevokeKey(ctx context.Context, authz policy.Authorizer, keyID string) error {
	return s.RevokeKeyWithReason(ctx, authz, keyID, "")
}

// RevokeKeyWithReason immediately revokes keyID within the active scope,
// recording RevokedAt and an optional non-secret revocation reason.
func (s *Service) RevokeKeyWithReason(ctx context.Context, authz policy.Authorizer, keyID, reason string) error {
	if s == nil || ctx == nil || strings.TrimSpace(keyID) == "" {
		return ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if authz != nil {
		if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
			return err
		}
	} else if _, _, delegated := secid.DelegatedKey(ctx); delegated || secid.IsImpersonating(ctx) {
		return secid.ErrImpersonationDenied
	}
	key, err := s.cfg.Store.GetKey(ctx, strings.TrimSpace(keyID))
	if err != nil {
		return err
	}
	if key.Scope != b.Ref {
		return ErrNotFound
	}
	if authz == nil && key.Owner != b.Principal {
		return scope.ErrDenied
	}
	if err := s.cfg.Store.RevokeKeyWithReason(ctx, b.Ref, key.ID, strings.TrimSpace(reason), s.now()); err != nil {
		return err
	}
	if s.cfg.OnRevoked != nil {
		s.cfg.OnRevoked(ctx, b.Ref.TenantID, key.ID)
	}
	return nil
}

// RevokeOwnerKeys revokes all non-revoked public keys owned by owner in the
// active scope, recording reason and invoking OnRevoked for each newly revoked
// key. Self-revocation (authz == nil) requires owner == current principal and
// rejects impersonated or delegated calls; admin revocation requires authz
// holding PermissionManage (or Config.PermissionManage).
func (s *Service) RevokeOwnerKeys(ctx context.Context, authz policy.Authorizer, owner scope.PrincipalRef, reason string) (int, error) {
	if s == nil || ctx == nil || owner.Kind != secid.PrincipalUser || owner.ID == "" || strings.TrimSpace(owner.ID) != owner.ID {
		return 0, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	if authz != nil {
		if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
			return 0, err
		}
	} else {
		if _, _, delegated := secid.DelegatedKey(ctx); delegated || secid.IsImpersonating(ctx) {
			return 0, secid.ErrImpersonationDenied
		}
		if owner != b.Principal {
			return 0, scope.ErrDenied
		}
	}
	keys, err := s.cfg.Store.ListKeys(ctx, b.Ref, owner)
	if err != nil {
		return 0, err
	}
	trimmedReason := strings.TrimSpace(reason)
	now := s.now()
	revoked := 0
	for _, k := range keys {
		if k.Revoked {
			continue
		}
		if err := s.cfg.Store.RevokeKeyWithReason(ctx, b.Ref, k.ID, trimmedReason, now); err != nil {
			return revoked, err
		}
		revoked++
		if s.cfg.OnRevoked != nil {
			s.cfg.OnRevoked(ctx, b.Ref.TenantID, k.ID)
		}
	}
	return revoked, nil
}

// GetKey retrieves a key by ID inside the active scope (enforcing owner check
// when authz is nil).
func (s *Service) GetKey(ctx context.Context, authz policy.Authorizer, keyID string) (Key, error) {
	if s == nil || ctx == nil || strings.TrimSpace(keyID) == "" {
		return Key{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Key{}, scope.ErrDenied
	}
	if authz != nil {
		if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
			return Key{}, err
		}
	}
	key, err := s.cfg.Store.GetKey(ctx, strings.TrimSpace(keyID))
	if err != nil {
		return Key{}, err
	}
	if key.Scope != b.Ref {
		return Key{}, ErrNotFound
	}
	if authz == nil && key.Owner != b.Principal {
		return Key{}, scope.ErrDenied
	}
	return key, nil
}

// ListKeys lists all public keys owned by the active principal in the active scope.
func (s *Service) ListKeys(ctx context.Context) ([]Key, error) {
	if s == nil || ctx == nil {
		return nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	return s.cfg.Store.ListKeys(ctx, b.Ref, b.Principal)
}

// ListKeysForOwner lists all public keys owned by owner in the active scope.
// Self-lookup (owner == current principal) is permitted without PermissionManage;
// viewing another owner's keys requires authz holding PermissionManage (or the
// overridden Config.PermissionManage).
func (s *Service) ListKeysForOwner(ctx context.Context, authz policy.Authorizer, owner scope.PrincipalRef) ([]Key, error) {
	if s == nil || ctx == nil || strings.TrimSpace(owner.Kind) == "" || strings.TrimSpace(owner.ID) == "" {
		return nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	if owner != b.Principal {
		if authz == nil {
			return nil, scope.ErrDenied
		}
		if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
			return nil, err
		}
	}
	return s.cfg.Store.ListKeys(ctx, b.Ref, owner)
}

// PruneExpiredChallenges removes expired challenge entries up to the current clock time.
func (s *Service) PruneExpiredChallenges(ctx context.Context) (int64, error) {
	if s == nil || ctx == nil {
		return 0, ErrInvalid
	}
	return s.cfg.Store.PruneExpiredChallenges(ctx, s.now())
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func randomHex(prefix string, n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}

func randomConfirmCode() (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	out := make([]byte, 9)
	for i := 0; i < 4; i++ {
		out[i] = alphabet[int(raw[i])%len(alphabet)]
	}
	out[4] = '-'
	for i := 0; i < 4; i++ {
		out[5+i] = alphabet[int(raw[4+i])%len(alphabet)]
	}
	return string(out), nil
}

var _ secid.Verifier = (*Service)(nil)
