// Package deviceauth implements legacy Ed25519 device key login.
//
// Deprecated: As of v0.6.0, modules/deviceauth is deprecated and scheduled for
// removal in v1.0.0. Use github.com/pangolin-framework/pangolin/modules/pubkeyauth
// (Public-Key Challenge-Response Authentication with Out-of-Band Enrollment and
// RFC 10027 Request Initiation Verification) instead.
package deviceauth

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
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrInvalid        = errors.New("DEVICEAUTH_INVALID")
	ErrNotFound       = errors.New("DEVICEAUTH_NOT_FOUND")
	ErrConflict       = errors.New("DEVICEAUTH_CONFLICT")
	ErrExpired        = errors.New("DEVICEAUTH_EXPIRED")
	ErrRevoked        = errors.New("DEVICEAUTH_REVOKED")
	ErrInvalidCode    = errors.New("DEVICEAUTH_INVALID_CONFIRM_CODE")
	ErrInvalidSig     = errors.New("DEVICEAUTH_INVALID_SIGNATURE")
	ErrReplayDetected = errors.New("DEVICEAUTH_REPLAY_DETECTED")
)

const defaultMaxConfirmAttempts = 5

const (
	PermissionManage = "deviceauth.devices.manage"

	HeaderDeviceID        = "X-Device-ID"
	HeaderDeviceTimestamp = "X-Device-Timestamp"
	HeaderDeviceNonce     = "X-Device-Nonce"
	HeaderDeviceSignature = "X-Device-Signature"
)

// RegisterPermissions declares deviceauth permissions in a policy.DefinitionBuilder.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "deviceauth",
		DisplayName: "Device Authentication",
		Description: "Approve, rotate, and revoke Ed25519 client devices.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionManage,
		Group:       "deviceauth",
		DisplayName: "Manage Devices",
	})
	return nil
}

// PublicKeyFingerprint returns a human-verifiable SHA-256 fingerprint for an Ed25519 public key.
func PublicKeyFingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// HashConfirmCode normalizes a confirmation code (trim, strip '-', uppercase)
// and computes its SHA-256 hex digest for at-rest storage and constant-time comparison.
func HashConfirmCode(code string) string {
	norm := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	if norm == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

// Registration tracks one pending browser-approved device enrollment.
type Registration struct {
	ID              string    `json:"id"`
	TenantID        string    `json:"tenant_id"`
	DeviceName      string    `json:"device_name"`
	PublicKey       []byte    `json:"public_key"`
	Fingerprint     string    `json:"fingerprint"`
	ConfirmCode     string    `json:"confirm_code,omitempty"`
	ConfirmCodeHash string    `json:"-"`
	FailedAttempts  int       `json:"-"`
	ApprovalURL     string    `json:"approval_url"`
	Status          string    `json:"status"` // "pending" | "approved" | "rejected"
	DeviceID        string    `json:"device_id,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
	CreatedAt       time.Time `json:"created_at"`
}

// Device represents an approved Ed25519 client device bound to a principal and scope.
type Device struct {
	ID          string             `json:"id"`
	Scope       scope.ScopeRef     `json:"scope"`
	Owner       scope.PrincipalRef `json:"owner"`
	Name        string             `json:"name"`
	PublicKey   []byte             `json:"public_key"`
	Fingerprint string             `json:"fingerprint"`
	Revoked     bool               `json:"revoked"`
	CreatedAt   time.Time          `json:"created_at"`
	UpdatedAt   time.Time          `json:"updated_at"`
}

// Challenge represents a single-use Challenge-Response authentication nonce.
type Challenge struct {
	ID        string    `json:"id"`
	DeviceID  string    `json:"device_id"`
	Nonce     string    `json:"nonce"`
	ExpiresAt time.Time `json:"expires_at"`
	Used      bool      `json:"used"`
}

// Store is the driver-neutral persistence Port across PostgreSQL, MySQL, and SQLite.
type Store interface {
	CreateRegistration(ctx context.Context, reg Registration) error
	GetRegistration(ctx context.Context, id string) (Registration, error)
	ApproveRegistration(ctx context.Context, regID string, device Device) error
	RejectRegistration(ctx context.Context, regID string) error
	RecordFailedConfirmAttempt(ctx context.Context, regID string, maxAttempts int) error

	GetDevice(ctx context.Context, deviceID string) (Device, error)
	ListDevices(ctx context.Context, target scope.ScopeRef, owner scope.PrincipalRef) ([]Device, error)
	RotateDeviceKey(ctx context.Context, deviceID, expectedFingerprint string, newPub []byte, newFingerprint string, now time.Time) (Device, error)
	RevokeDevice(ctx context.Context, target scope.ScopeRef, deviceID string, now time.Time) error

	CreateChallenge(ctx context.Context, ch Challenge) error
	ConsumeChallenge(ctx context.Context, challengeID string, now time.Time) (Challenge, error)

	// RecordRequestNonce atomically records (deviceID, nonce) if unused and returns
	// true on first use or false if already seen (replay).
	RecordRequestNonce(ctx context.Context, deviceID, nonce string, expiresAt time.Time) (bool, error)
	PruneExpiredNonces(ctx context.Context, now time.Time) (int64, error)
}

// Config configures the Device Key Login Service.
type Config struct {
	Store              Store
	ApprovalBaseURL    string
	RegistrationTTL    time.Duration
	ChallengeTTL       time.Duration
	ReplayWindow       time.Duration
	MaxBodyBytes       int64
	MaxConfirmAttempts int
	Clock              clock.Clock
	OnRevoked          func(ctx context.Context, tenantID, deviceID string)
}

// Service implements legacy browser-approved Ed25519 device registration,
// Challenge-Response login, HTTP request signing, rotation, and revocation.
//
// Deprecated: Use github.com/pangolin-framework/pangolin/modules/pubkeyauth.Service instead.
type Service struct {
	cfg      Config
	pipeline *secid.Pipeline
}

// NewService constructs a legacy Device Key Login Service.
//
// Deprecated: Use github.com/pangolin-framework/pangolin/modules/pubkeyauth.NewService instead.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, ErrInvalid
	}
	if strings.TrimSpace(cfg.ApprovalBaseURL) == "" {
		cfg.ApprovalBaseURL = "https://auth.pangolin.local/device/approve"
	}
	if cfg.RegistrationTTL <= 0 {
		cfg.RegistrationTTL = 10 * time.Minute
	}
	if cfg.ChallengeTTL <= 0 {
		cfg.ChallengeTTL = 2 * time.Minute
	}
	if cfg.ReplayWindow <= 0 {
		cfg.ReplayWindow = 5 * time.Minute
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if cfg.MaxConfirmAttempts <= 0 {
		cfg.MaxConfirmAttempts = defaultMaxConfirmAttempts
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	s := &Service{cfg: cfg}
	s.pipeline, _ = secid.NewPipeline(s)
	return s, nil
}

func (s *Service) now() time.Time { return clock.Effective(s.cfg.Clock).Now().UTC() }

// StartRegistrationRequest initiates a browser-approved device enrollment.
type StartRegistrationRequest struct {
	TenantID           string
	DeviceName         string
	PublicKey          ed25519.PublicKey
	RequireConfirmCode bool
}

// StartRegistration creates a pending device registration with an approval URL,
// public-key fingerprint, and optional human-entered confirmation code.
func (s *Service) StartRegistration(ctx context.Context, req StartRegistrationRequest) (Registration, error) {
	req.TenantID = strings.TrimSpace(req.TenantID)
	req.DeviceName = strings.TrimSpace(req.DeviceName)
	if req.TenantID == "" || req.DeviceName == "" || len(req.PublicKey) != ed25519.PublicKeySize {
		return Registration{}, ErrInvalid
	}
	id, err := randomHex("dreg", 12)
	if err != nil {
		return Registration{}, err
	}
	var confirmCode string
	if req.RequireConfirmCode {
		confirmCode, err = randomConfirmCode()
		if err != nil {
			return Registration{}, err
		}
	}
	fp := PublicKeyFingerprint(req.PublicKey)
	u, err := url.Parse(s.cfg.ApprovalBaseURL)
	if err != nil {
		return Registration{}, ErrInvalid
	}
	q := u.Query()
	q.Set("registration_id", id)
	q.Set("fp", fp)
	u.RawQuery = q.Encode()

	now := s.now()
	reg := Registration{
		ID:              id,
		TenantID:        req.TenantID,
		DeviceName:      req.DeviceName,
		PublicKey:       append([]byte(nil), req.PublicKey...),
		Fingerprint:     fp,
		ConfirmCode:     confirmCode,
		ConfirmCodeHash: HashConfirmCode(confirmCode),
		ApprovalURL:     u.String(),
		Status:          "pending",
		ExpiresAt:       now.Add(s.cfg.RegistrationTTL),
		CreatedAt:       now,
	}
	stored := reg
	stored.ConfirmCode = ""
	if err := s.cfg.Store.CreateRegistration(ctx, stored); err != nil {
		return Registration{}, err
	}
	return reg, nil
}

// ApproveRegistration approves a pending registration inside the authenticated
// user's trusted scope, checking the optional confirmation code and activating the device.
func (s *Service) ApproveRegistration(ctx context.Context, authz policy.Authorizer, registrationID, confirmCode string) (Device, error) {
	if _, _, delegated := secid.DelegatedKey(ctx); delegated || secid.IsImpersonating(ctx) {
		return Device{}, secid.ErrImpersonationDenied
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Device{}, scope.ErrDenied
	}
	if authz != nil {
		if err := policy.Require(ctx, authz, PermissionManage, nil); err != nil {
			return Device{}, err
		}
	} else if b.Principal.Kind != secid.PrincipalUser || strings.TrimSpace(b.Principal.ID) == "" {
		return Device{}, scope.ErrDenied
	}
	reg, err := s.cfg.Store.GetRegistration(ctx, registrationID)
	if err != nil {
		return Device{}, err
	}
	if reg.TenantID != b.Ref.TenantID {
		return Device{}, scope.ErrDenied
	}
	if reg.Status != "pending" {
		return Device{}, ErrInvalid
	}
	now := s.now()
	if !reg.ExpiresAt.After(now) {
		return Device{}, ErrExpired
	}
	wantHash := reg.ConfirmCodeHash
	if wantHash == "" && reg.ConfirmCode != "" {
		wantHash = HashConfirmCode(reg.ConfirmCode)
	}
	if wantHash != "" {
		gotHash := HashConfirmCode(confirmCode)
		if subtle.ConstantTimeCompare([]byte(wantHash), []byte(gotHash)) != 1 {
			if err := s.cfg.Store.RecordFailedConfirmAttempt(ctx, reg.ID, s.cfg.MaxConfirmAttempts); err != nil {
				return Device{}, err
			}
			return Device{}, ErrInvalidCode
		}
	}
	devID, err := randomHex("dev", 12)
	if err != nil {
		return Device{}, err
	}
	dev := Device{
		ID:          devID,
		Scope:       b.Ref,
		Owner:       b.Principal,
		Name:        reg.DeviceName,
		PublicKey:   append([]byte(nil), reg.PublicKey...),
		Fingerprint: reg.Fingerprint,
		Revoked:     false,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.cfg.Store.ApproveRegistration(ctx, reg.ID, dev); err != nil {
		return Device{}, err
	}
	return dev, nil
}

// PollRegistration checks the current status of a device registration.
// Plaintext ConfirmCode is NEVER returned from PollRegistration.
func (s *Service) PollRegistration(ctx context.Context, registrationID string) (Registration, error) {
	reg, err := s.cfg.Store.GetRegistration(ctx, registrationID)
	if err != nil {
		return Registration{}, err
	}
	reg.ConfirmCode = ""
	reg.ConfirmCodeHash = ""
	if reg.Status == "pending" && !reg.ExpiresAt.After(s.now()) {
		reg.Status = "expired"
	}
	return reg, nil
}

// IssueChallenge creates a single-use Challenge-Response nonce for an active device.
func (s *Service) IssueChallenge(ctx context.Context, deviceID string) (Challenge, error) {
	dev, err := s.cfg.Store.GetDevice(ctx, deviceID)
	if err != nil {
		return Challenge{}, err
	}
	if dev.Revoked {
		return Challenge{}, ErrRevoked
	}
	id, err := randomHex("dch", 12)
	if err != nil {
		return Challenge{}, err
	}
	nonce, err := randomB64(32)
	if err != nil {
		return Challenge{}, err
	}
	ch := Challenge{
		ID:        id,
		DeviceID:  dev.ID,
		Nonce:     nonce,
		ExpiresAt: s.now().Add(s.cfg.ChallengeTTL),
	}
	if err := s.cfg.Store.CreateChallenge(ctx, ch); err != nil {
		return Challenge{}, err
	}
	return ch, nil
}

// ChallengeSigningPayload builds the canonical message signed by the device private key.
func ChallengeSigningPayload(challengeID, deviceID, nonce string) []byte {
	return []byte("PANGOLIN-DEV-CHALLENGE-V1\n" + challengeID + "\n" + deviceID + "\n" + nonce)
}

// SignChallenge is a pure-stdlib client helper for signing a Challenge.
func SignChallenge(ch Challenge, priv ed25519.PrivateKey) string {
	sig := ed25519.Sign(priv, ChallengeSigningPayload(ch.ID, ch.DeviceID, ch.Nonce))
	return base64.RawURLEncoding.EncodeToString(sig)
}

// VerifyChallenge consumes a single-use challenge and verifies the Ed25519 signature.
func (s *Service) VerifyChallenge(ctx context.Context, challengeID, sigB64 string) (Device, secid.Result, error) {
	ch, err := s.cfg.Store.ConsumeChallenge(ctx, challengeID, s.now())
	if err != nil {
		return Device{}, secid.Result{}, err
	}
	dev, err := s.cfg.Store.GetDevice(ctx, ch.DeviceID)
	if err != nil {
		return Device{}, secid.Result{}, err
	}
	if dev.Revoked {
		return Device{}, secid.Result{}, ErrRevoked
	}
	sig, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Device{}, secid.Result{}, ErrInvalidSig
	}
	if !ed25519.Verify(ed25519.PublicKey(dev.PublicKey), ChallengeSigningPayload(ch.ID, ch.DeviceID, ch.Nonce), sig) {
		return Device{}, secid.Result{}, ErrInvalidSig
	}
	return dev, secid.Result{
		Status:     secid.StatusAuthenticated,
		Principal:  dev.Owner,
		Tenant:     dev.Scope.TenantID,
		Method:     secid.MethodDevice,
		Assurances: []string{"device_ed25519"},
	}, nil
}

// Kind implements security/identity.Verifier for Challenge-Response credentials
// formatted as "<challenge_id>.<base64_signature>".
func (s *Service) Kind() string { return secid.DeviceKind }

// Verify implements security/identity.Verifier.
func (s *Service) Verify(ctx context.Context, cred secid.Credential) (secid.Result, error) {
	if cred.Kind != secid.DeviceKind {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	parts := strings.SplitN(cred.Value, ".", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	_, res, err := s.VerifyChallenge(ctx, parts[0], parts[1])
	if err != nil {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	return res, nil
}

// CanonicalHTTPPayload constructs the deterministic Ed25519 signing input
// binding HTTP Method, RequestURI, SHA-256(body), timestamp, nonce, and deviceID.
func CanonicalHTTPPayload(method, requestURI string, body []byte, timestamp int64, nonce, deviceID string) []byte {
	bodyHash := sha256.Sum256(body)
	return []byte(fmt.Sprintf("PANGOLIN-DEV-HTTP-V1\n%s\n%s\n%s\n%d\n%s\n%s",
		strings.ToUpper(method),
		requestURI,
		hex.EncodeToString(bodyHash[:]),
		timestamp,
		nonce,
		deviceID,
	))
}

// SignHTTPRequest signs an outbound HTTP request with the device's Ed25519
// private key (Method + URI + Body + Timestamp + Nonce) for calling management APIs.
func SignHTTPRequest(req *http.Request, deviceID string, priv ed25519.PrivateKey, now time.Time) error {
	if req == nil || req.URL == nil || deviceID == "" || len(priv) != ed25519.PrivateKeySize {
		return ErrInvalid
	}
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		if err != nil {
			return err
		}
		_ = req.Body.Close()
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	if now.IsZero() {
		//archguard:allow-wall-clock reason=optional zero-time fallback for standalone deprecated SignHTTPRequest helper
		now = time.Now().UTC()
	}
	ts := now.UTC().Unix()
	nonce, err := randomB64(16)
	if err != nil {
		return err
	}
	payload := CanonicalHTTPPayload(req.Method, req.URL.RequestURI(), body, ts, nonce, deviceID)
	sig := ed25519.Sign(priv, payload)
	req.Header.Set(HeaderDeviceID, deviceID)
	req.Header.Set(HeaderDeviceTimestamp, strconv.FormatInt(ts, 10))
	req.Header.Set(HeaderDeviceNonce, nonce)
	req.Header.Set(HeaderDeviceSignature, base64.RawURLEncoding.EncodeToString(sig))
	return nil
}

// VerifyHTTPRequest verifies a device-signed HTTP management request (checking
// active device state, timestamp skew window, single-use nonce replay guard,
// and Ed25519 signature over Method + URI + Body + Timestamp + Nonce), restores
// r.Body for downstream handlers, and returns the verified Device.
func (s *Service) VerifyHTTPRequest(ctx context.Context, r *http.Request) (Device, error) {
	if s == nil || r == nil || r.URL == nil || ctx == nil {
		return Device{}, ErrInvalid
	}
	for _, h := range []string{HeaderDeviceID, HeaderDeviceTimestamp, HeaderDeviceNonce, HeaderDeviceSignature} {
		if len(r.Header.Values(h)) != 1 {
			return Device{}, ErrInvalidSig
		}
	}
	deviceID := strings.TrimSpace(r.Header.Get(HeaderDeviceID))
	tsStr := strings.TrimSpace(r.Header.Get(HeaderDeviceTimestamp))
	nonce := strings.TrimSpace(r.Header.Get(HeaderDeviceNonce))
	sigStr := strings.TrimSpace(r.Header.Get(HeaderDeviceSignature))
	if deviceID == "" || tsStr == "" || nonce == "" || sigStr == "" || len(nonce) > 128 {
		return Device{}, ErrInvalidSig
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return Device{}, ErrInvalidSig
	}
	now := s.now()
	reqTime := time.Unix(ts, 0).UTC()
	skew := now.Sub(reqTime)
	if skew < 0 {
		skew = -skew
	}
	if skew > s.cfg.ReplayWindow {
		return Device{}, ErrExpired
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigStr)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Device{}, ErrInvalidSig
	}
	dev, err := s.cfg.Store.GetDevice(ctx, deviceID)
	if err != nil {
		return Device{}, err
	}
	if dev.Revoked {
		return Device{}, ErrRevoked
	}
	var body []byte
	if r.Body != nil {
		body, err = io.ReadAll(io.LimitReader(r.Body, s.cfg.MaxBodyBytes+1))
		if err != nil || int64(len(body)) > s.cfg.MaxBodyBytes {
			return Device{}, ErrInvalid
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	payload := CanonicalHTTPPayload(r.Method, r.URL.RequestURI(), body, ts, nonce, deviceID)
	if !ed25519.Verify(ed25519.PublicKey(dev.PublicKey), payload, sig) {
		return Device{}, ErrInvalidSig
	}
	nonceBase := now
	if reqTime.After(nonceBase) {
		nonceBase = reqTime
	}
	fresh, err := s.cfg.Store.RecordRequestNonce(ctx, deviceID, nonce, nonceBase.Add(s.cfg.ReplayWindow))
	if err != nil {
		return Device{}, err
	}
	if !fresh {
		return Device{}, ErrReplayDetected
	}
	return dev, nil
}

// PruneExpiredNonces removes expired HTTP request nonces up to the current clock time.
func (s *Service) PruneExpiredNonces(ctx context.Context) (int64, error) {
	if s == nil || ctx == nil {
		return 0, ErrInvalid
	}
	return s.cfg.Store.PruneExpiredNonces(ctx, s.now())
}

// RotationProofPayload constructs the dual-proof signing input for safe key rotation.
func RotationProofPayload(deviceID, targetFingerprint string) []byte {
	return []byte("PANGOLIN-DEV-ROTATE-V1\n" + deviceID + "\n" + targetFingerprint)
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RotateKey safely rotates a device's Ed25519 public key after verifying dual
// proof-of-possession from both the current private key and the new private key,
// burning both proofs against replay/swap rollback and enforcing fingerprint CAS.
func (s *Service) RotateKey(ctx context.Context, deviceID string, newPub ed25519.PublicKey, oldProofSig, newProofSig []byte) (Device, error) {
	if deviceID == "" || len(newPub) != ed25519.PublicKeySize {
		return Device{}, ErrInvalid
	}
	dev, err := s.cfg.Store.GetDevice(ctx, deviceID)
	if err != nil {
		return Device{}, err
	}
	if dev.Revoked {
		return Device{}, ErrRevoked
	}
	newFP := PublicKeyFingerprint(newPub)
	if newFP == dev.Fingerprint {
		return Device{}, ErrInvalid
	}
	if len(oldProofSig) != ed25519.SignatureSize || !ed25519.Verify(ed25519.PublicKey(dev.PublicKey), RotationProofPayload(deviceID, newFP), oldProofSig) {
		return Device{}, ErrInvalidSig
	}
	if len(newProofSig) != ed25519.SignatureSize || !ed25519.Verify(newPub, RotationProofPayload(deviceID, dev.Fingerprint), newProofSig) {
		return Device{}, ErrInvalidSig
	}
	now := s.now()
	proofExpiry := now.AddDate(100, 0, 0)
	freshOld, err := s.cfg.Store.RecordRequestNonce(ctx, deviceID, "rot_sig:"+sha256HexBytes(oldProofSig), proofExpiry)
	if err != nil {
		return Device{}, err
	}
	if !freshOld {
		return Device{}, ErrReplayDetected
	}
	freshNew, err := s.cfg.Store.RecordRequestNonce(ctx, deviceID, "rot_sig:"+sha256HexBytes(newProofSig), proofExpiry)
	if err != nil {
		return Device{}, err
	}
	if !freshNew {
		return Device{}, ErrReplayDetected
	}
	return s.cfg.Store.RotateDeviceKey(ctx, deviceID, dev.Fingerprint, append([]byte(nil), newPub...), newFP, now)
}

// Revoke immediately revokes deviceID so all future challenges and signed HTTP
// requests fail closed. When authz is nil, only the non-impersonated device
// owner in the matching scope may self-revoke.
func (s *Service) Revoke(ctx context.Context, authz policy.Authorizer, deviceID string) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if authz != nil {
		if err := policy.Require(ctx, authz, PermissionManage, nil); err != nil {
			return err
		}
	} else if _, _, delegated := secid.DelegatedKey(ctx); delegated || secid.IsImpersonating(ctx) {
		return secid.ErrImpersonationDenied
	}
	dev, err := s.cfg.Store.GetDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	if dev.Scope != b.Ref {
		return ErrNotFound
	}
	if authz == nil && dev.Owner != b.Principal {
		return scope.ErrDenied
	}
	if err := s.cfg.Store.RevokeDevice(ctx, b.Ref, deviceID, s.now()); err != nil {
		return err
	}
	if s.cfg.OnRevoked != nil {
		s.cfg.OnRevoked(ctx, b.Ref.TenantID, deviceID)
	}
	return nil
}

// ListDevices lists all devices owned by the active principal in the active scope.
func (s *Service) ListDevices(ctx context.Context) ([]Device, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	return s.cfg.Store.ListDevices(ctx, b.Ref, b.Principal)
}

func randomHex(prefix string, n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}

func randomB64(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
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
