package webauthn

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/cache"
	secid "github.com/pangolin-framework/pangolin/security/identity"
)

// Config configures the WebAuthn / Passkeys Service.
type Config struct {
	RPID               string
	RPDisplayName      string
	AllowedOrigins     []string
	AllowLocalhostHTTP bool
	ChallengeTTL       time.Duration
	UserVerification   UserVerificationRequirement
	Store              Store
	Challenges         cache.EphemeralStore
	Identity           *identity.Service
	Audit              *audit.Recorder
	Clock              clock.Clock
	OtherFactorChecker func(ctx context.Context, tenantID, accountID string) (bool, error)
}

type storedChallenge struct {
	Kind      string    `json:"kind"` // register | login | mfa
	TenantID  string    `json:"tenant_id"`
	AccountID string    `json:"account_id,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Service implements WebAuthn registration, passwordless discoverable Passkey
// login, and AAL3 MFA backed by EphemeralStore single-use challenges.
type Service struct {
	cfg      Config
	rpIDHash [32]byte
	origins  map[string]struct{}
}

// NewService validates RPID and origin allowlists fail-closed and constructs Service.
func NewService(cfg Config) (*Service, error) {
	rpID := strings.TrimSpace(cfg.RPID)
	if rpID == "" || strings.ContainsAny(rpID, " \t\r\n*/:?#") {
		return nil, fmt.Errorf("%w: invalid RPID %q", ErrInvalid, cfg.RPID)
	}
	if len(cfg.AllowedOrigins) == 0 {
		return nil, fmt.Errorf("%w: at least one allowed origin is required", ErrInvalid)
	}
	origins := make(map[string]struct{}, len(cfg.AllowedOrigins))
	for _, raw := range cfg.AllowedOrigins {
		norm, err := validateOrigin(raw, cfg.AllowLocalhostHTTP)
		if err != nil {
			return nil, err
		}
		origins[norm] = struct{}{}
	}
	if cfg.Store == nil || cfg.Challenges == nil {
		return nil, fmt.Errorf("%w: store and ephemeral challenge store are required", ErrInvalid)
	}
	if cfg.ChallengeTTL <= 0 {
		cfg.ChallengeTTL = 5 * time.Minute
	}
	if cfg.UserVerification == "" {
		cfg.UserVerification = UserVerificationPreferred
	}
	switch cfg.UserVerification {
	case UserVerificationRequired, UserVerificationPreferred, UserVerificationDiscouraged:
	default:
		return nil, fmt.Errorf("%w: invalid user verification requirement %q", ErrInvalid, cfg.UserVerification)
	}
	if strings.TrimSpace(cfg.RPDisplayName) == "" {
		cfg.RPDisplayName = rpID
	}
	cfg.RPID = rpID
	cfg.Clock = clock.Effective(cfg.Clock)
	return &Service{
		cfg:      cfg,
		rpIDHash: sha256.Sum256([]byte(rpID)),
		origins:  origins,
	}, nil
}

func validateOrigin(raw string, allowLocalhostHTTP bool) (string, error) {
	orig := strings.TrimSpace(raw)
	if orig == "" || strings.Contains(orig, "*") {
		return "", fmt.Errorf("%w: wildcard or empty origin rejected: %q", ErrOriginNotAllowed, raw)
	}
	u, err := url.Parse(orig)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: malformed origin %q", ErrOriginNotAllowed, raw)
	}
	switch u.Scheme {
	case "https":
		return orig, nil
	case "http":
		host := u.Hostname()
		if allowLocalhostHTTP && (host == "localhost" || host == "127.0.0.1") {
			return orig, nil
		}
		return "", fmt.Errorf("%w: non-HTTPS origin rejected: %q", ErrOriginNotAllowed, raw)
	default:
		return "", fmt.Errorf("%w: unsupported origin scheme: %q", ErrOriginNotAllowed, raw)
	}
}

func (s *Service) now() time.Time { return clock.Effective(s.cfg.Clock).Now().UTC() }

func challengeCacheKey(challenge string) string {
	sum := sha256.Sum256([]byte(challenge))
	return "webauthn:ch:" + hex.EncodeToString(sum[:])
}

func (s *Service) issueChallenge(ctx context.Context, kind, tenantID, accountID string) (string, time.Time, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", time.Time{}, err
	}
	ch := base64.RawURLEncoding.EncodeToString(raw[:])
	exp := s.now().Add(s.cfg.ChallengeTTL)
	payload, err := json.Marshal(storedChallenge{
		Kind: kind, TenantID: tenantID, AccountID: accountID, ExpiresAt: exp,
	})
	if err != nil {
		return "", time.Time{}, err
	}
	ok, err := s.cfg.Challenges.SetNX(ctx, challengeCacheKey(ch), payload, s.cfg.ChallengeTTL)
	if err != nil {
		return "", time.Time{}, err
	}
	if !ok {
		return "", time.Time{}, ErrConflict
	}
	return ch, exp, nil
}

func (s *Service) consumeChallenge(ctx context.Context, challenge, expectKind, expectTenant, expectAccount string) error {
	if challenge == "" {
		return ErrChallengeInvalid
	}
	raw, found, err := s.cfg.Challenges.GetAndDelete(ctx, challengeCacheKey(challenge))
	if err != nil {
		return err
	}
	if !found {
		return ErrChallengeInvalid
	}
	var sc storedChallenge
	if err := json.Unmarshal(raw, &sc); err != nil {
		return ErrChallengeInvalid
	}
	if sc.Kind != expectKind || sc.TenantID != expectTenant || !s.now().Before(sc.ExpiresAt) {
		return ErrChallengeInvalid
	}
	if expectAccount != "" && sc.AccountID != expectAccount {
		return ErrChallengeInvalid
	}
	return nil
}

func (s *Service) verifyClientData(raw []byte, expectType string) (ClientDataJSON, error) {
	var cd ClientDataJSON
	if err := json.Unmarshal(raw, &cd); err != nil {
		return ClientDataJSON{}, fmt.Errorf("%w: invalid clientDataJSON", ErrVerificationFailed)
	}
	if cd.Type != expectType {
		return ClientDataJSON{}, fmt.Errorf("%w: unexpected clientData type %q", ErrVerificationFailed, cd.Type)
	}
	if cd.CrossOrigin {
		return ClientDataJSON{}, fmt.Errorf("%w: cross-origin ceremony rejected", ErrOriginNotAllowed)
	}
	if _, ok := s.origins[cd.Origin]; !ok {
		return ClientDataJSON{}, fmt.Errorf("%w: %q", ErrOriginNotAllowed, cd.Origin)
	}
	return cd, nil
}

func (s *Service) verifyRPAndFlags(ad AuthenticatorData) error {
	if subtle.ConstantTimeCompare(ad.RPIDHash[:], s.rpIDHash[:]) != 1 {
		return ErrRPIDMismatch
	}
	if !ad.Flags.UserPresent() {
		return fmt.Errorf("%w: user presence flag missing", ErrVerificationFailed)
	}
	if s.cfg.UserVerification == UserVerificationRequired && !ad.Flags.UserVerified() {
		return ErrUserVerificationRequired
	}
	return nil
}

func (s *Service) recordAudit(ctx context.Context, action, resource, result string) error {
	if s.cfg.Audit == nil {
		return nil
	}
	return s.cfg.Audit.Record(ctx, audit.Record{
		Action:   action,
		Resource: resource,
		Result:   result,
		Trace:    "webauthn",
	})
}

func newID(prefix string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(b[:]), nil
}

// BeginRegistration initiates a WebAuthn credential registration ceremony.
func (s *Service) BeginRegistration(ctx context.Context, tenantID, accountID, username, displayName string) (RegistrationOptions, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" {
		return RegistrationOptions{}, ErrInvalid
	}
	ch, exp, err := s.issueChallenge(ctx, "register", tenantID, accountID)
	if err != nil {
		return RegistrationOptions{}, err
	}
	existing, err := s.cfg.Store.ListAccountCredentials(ctx, tenantID, accountID)
	if err != nil {
		return RegistrationOptions{}, err
	}
	exclude := make([]string, 0, len(existing))
	for _, c := range existing {
		exclude = append(exclude, c.CredentialID)
	}
	return RegistrationOptions{
		Challenge:        ch,
		RPID:             s.cfg.RPID,
		RPName:           s.cfg.RPDisplayName,
		UserID:           accountID,
		Username:         username,
		DisplayName:      displayName,
		Algorithms:       []int{AlgES256, AlgEdDSA, AlgRS256},
		ExcludeCredIDs:   exclude,
		UserVerification: s.cfg.UserVerification,
		ExpiresAt:        exp,
	}, nil
}

// FinishRegistration verifies attestationObject + clientDataJSON, consumes the
// challenge atomically, and persists the new credential.
func (s *Service) FinishRegistration(ctx context.Context, tenantID, accountID string, resp RegistrationResponse) (Credential, error) {
	name := strings.TrimSpace(resp.Name)
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" || len(name) > 128 {
		return Credential{}, ErrInvalid
	}
	cd, err := s.verifyClientData(resp.ClientDataJSON, "webauthn.create")
	if err != nil {
		return Credential{}, err
	}
	if err := s.consumeChallenge(ctx, cd.Challenge, "register", tenantID, accountID); err != nil {
		return Credential{}, err
	}
	att, err := ParseAttestationObject(resp.AttestationObject)
	if err != nil {
		return Credential{}, err
	}
	if err := s.verifyRPAndFlags(att.AuthData); err != nil {
		return Credential{}, err
	}
	id, err := newID("wac")
	if err != nil {
		return Credential{}, err
	}
	now := s.now()
	cred := Credential{
		ID:             id,
		TenantID:       tenantID,
		AccountID:      accountID,
		CredentialID:   base64.RawURLEncoding.EncodeToString(att.AuthData.CredentialID),
		PublicKeyCOSE:  append([]byte(nil), att.AuthData.COSEKeyRaw...),
		Algorithm:      att.AuthData.COSEKey.Algorithm,
		AAGUID:         att.AuthData.AAGUID,
		Name:           name,
		SignCount:      att.AuthData.SignCount,
		BackupEligible: att.AuthData.Flags.BackupEligible(),
		BackupState:    att.AuthData.Flags.BackupState(),
		Transports:     append([]string(nil), resp.Transports...),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.cfg.Store.InsertCredential(ctx, cred); err != nil {
		return Credential{}, err
	}
	if err := s.recordAudit(ctx, "webauthn.registered", cred.ID, "ok"); err != nil {
		return Credential{}, err
	}
	return cred, nil
}

// BeginLogin creates a discoverable Passkey login challenge.
func (s *Service) BeginLogin(ctx context.Context, tenantID string) (AssertionOptions, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" {
		return AssertionOptions{}, ErrInvalid
	}
	ch, exp, err := s.issueChallenge(ctx, "login", tenantID, "")
	if err != nil {
		return AssertionOptions{}, err
	}
	return AssertionOptions{
		Challenge:        ch,
		RPID:             s.cfg.RPID,
		UserVerification: s.cfg.UserVerification,
		ExpiresAt:        exp,
	}, nil
}

// FinishLogin verifies a discoverable Passkey assertion, enforces Pitfall #5
// clone detection, and issues session/refresh/access tokens via Identity.
func (s *Service) FinishLogin(ctx context.Context, tenantID string, resp AssertionResponse, clientIP, userAgent string) (identity.AuthTokens, Credential, error) {
	if s.cfg.Identity == nil {
		return identity.AuthTokens{}, Credential{}, ErrInvalid
	}
	res, err := s.verifyAssertion(ctx, tenantID, "", "login", resp)
	if err != nil {
		return identity.AuthTokens{}, Credential{}, err
	}
	tokens, err := s.cfg.Identity.IssueTokensForPasskeyLogin(ctx, tenantID, res.Credential.AccountID, res.AMR, res.UserVerified, clientIP, userAgent)
	if err != nil {
		return identity.AuthTokens{}, Credential{}, err
	}
	return tokens, res.Credential, nil
}

// BeginMFA starts a second-factor WebAuthn assertion ceremony bound to accountID.
func (s *Service) BeginMFA(ctx context.Context, tenantID, accountID string) (AssertionOptions, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" {
		return AssertionOptions{}, ErrInvalid
	}
	creds, err := s.cfg.Store.ListAccountCredentials(ctx, tenantID, accountID)
	if err != nil {
		return AssertionOptions{}, err
	}
	allow := make([]string, 0, len(creds))
	for _, c := range creds {
		if !c.Frozen {
			allow = append(allow, c.CredentialID)
		}
	}
	if len(allow) == 0 {
		return AssertionOptions{}, ErrNotFound
	}
	ch, exp, err := s.issueChallenge(ctx, "mfa", tenantID, accountID)
	if err != nil {
		return AssertionOptions{}, err
	}
	return AssertionOptions{
		Challenge:        ch,
		RPID:             s.cfg.RPID,
		AllowCredIDs:     allow,
		UserVerification: s.cfg.UserVerification,
		ExpiresAt:        exp,
	}, nil
}

// FinishMFA verifies an MFA assertion bound to accountID.
func (s *Service) FinishMFA(ctx context.Context, tenantID, accountID string, resp AssertionResponse) (VerifyResult, error) {
	if strings.TrimSpace(accountID) == "" {
		return VerifyResult{}, ErrInvalid
	}
	return s.verifyAssertion(ctx, tenantID, accountID, "mfa", resp)
}

func (s *Service) verifyAssertion(ctx context.Context, tenantID, expectAccount, expectKind string, resp AssertionResponse) (VerifyResult, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(resp.CredentialID) == "" {
		return VerifyResult{}, ErrInvalid
	}
	cd, err := s.verifyClientData(resp.ClientDataJSON, "webauthn.get")
	if err != nil {
		return VerifyResult{}, err
	}
	if err := s.consumeChallenge(ctx, cd.Challenge, expectKind, tenantID, expectAccount); err != nil {
		return VerifyResult{}, err
	}
	cred, found, err := s.cfg.Store.GetCredentialByCredentialID(ctx, tenantID, resp.CredentialID)
	if err != nil {
		return VerifyResult{}, err
	}
	if !found {
		return VerifyResult{}, ErrNotFound
	}
	if expectAccount != "" && cred.AccountID != expectAccount {
		return VerifyResult{}, ErrVerificationFailed
	}
	if resp.UserHandle != "" && resp.UserHandle != cred.AccountID {
		decoded, dErr := base64.RawURLEncoding.DecodeString(resp.UserHandle)
		if dErr != nil || string(decoded) != cred.AccountID {
			return VerifyResult{}, ErrVerificationFailed
		}
	}
	if cred.Frozen {
		return VerifyResult{}, ErrCredentialFrozen
	}
	ad, err := ParseAuthenticatorData(resp.AuthenticatorData)
	if err != nil {
		return VerifyResult{}, err
	}
	if err := s.verifyRPAndFlags(ad); err != nil {
		return VerifyResult{}, err
	}
	if !cred.BackupEligible && ad.Flags.BackupState() {
		return VerifyResult{}, fmt.Errorf("%w: backup state set on non-eligible credential", ErrVerificationFailed)
	}
	ck, err := ParseCOSEPublicKey(cred.PublicKeyCOSE)
	if err != nil {
		return VerifyResult{}, err
	}
	clientHash := sha256.Sum256(resp.ClientDataJSON)
	signed := make([]byte, len(resp.AuthenticatorData)+len(clientHash))
	copy(signed, resp.AuthenticatorData)
	copy(signed[len(resp.AuthenticatorData):], clientHash[:])
	if err := ck.Verify(signed, resp.Signature); err != nil {
		return VerifyResult{}, err
	}

	now := s.now()
	// Pitfall #5: Synced Passkeys (iCloud Keychain / Google Password Manager)
	// legitimately report signCount = 0 on every assertion. Only flag a clone
	// when at least one count is non-zero and the counter did not strictly advance.
	if (cred.SignCount > 0 || ad.SignCount > 0) && ad.SignCount <= cred.SignCount {
		// Authentication failure rolls back its UOW. Persist the security
		// response only after the root releases its connection (also on SQLite).
		freeze := func(c context.Context) error {
			if err := s.cfg.Store.FreezeCredential(c, tenantID, cred.ID, "clone_detected", now); err != nil {
				return err
			}
			return s.recordAudit(c, "webauthn.clone_detected", cred.ID, "frozen")
		}
		var freezeErr error
		if _, ok := uow.Current(ctx); ok {
			freezeErr = uow.WriteAfterRootDisposed(ctx, freeze)
		} else {
			freezeErr = freeze(ctx)
		}
		if freezeErr != nil {
			return VerifyResult{}, errors.Join(ErrCloneDetected, freezeErr)
		}
		return VerifyResult{}, ErrCloneDetected
	}
	if err := s.cfg.Store.UpdateCredentialUsage(ctx, tenantID, cred.ID, cred.SignCount, ad.SignCount, ad.Flags.BackupState(), now); err != nil {
		return VerifyResult{}, err
	}
	cred.SignCount = ad.SignCount
	cred.BackupState = ad.Flags.BackupState()
	cred.LastUsedAt = &now
	cred.UpdatedAt = now
	amr := []string{secid.MethodWebAuthn}
	if ad.Flags.UserVerified() {
		amr = append(amr, "uv")
	}
	return VerifyResult{
		Credential:   cred,
		AMR:          amr,
		UserVerified: ad.Flags.UserVerified(),
	}, nil
}

// ListCredentials lists all credentials owned by accountID in tenantID.
func (s *Service) ListCredentials(ctx context.Context, tenantID, accountID string) ([]Credential, error) {
	return s.cfg.Store.ListAccountCredentials(ctx, tenantID, accountID)
}

// RenameCredential updates the user-defined label for a credential.
func (s *Service) RenameCredential(ctx context.Context, tenantID, accountID, id, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 128 {
		return ErrInvalid
	}
	return s.cfg.Store.RenameCredential(ctx, tenantID, accountID, id, name, s.now())
}

// UnfreezeCredential clears a clone freeze flag after administrator review and records audit.
func (s *Service) UnfreezeCredential(ctx context.Context, tenantID, id string) error {
	if err := s.cfg.Store.UnfreezeCredential(ctx, tenantID, id, s.now()); err != nil {
		return err
	}
	return s.recordAudit(ctx, "webauthn.unfrozen", id, "ok")
}

// DeleteCredential removes a credential while protecting against removing the
// account's last usable authentication factor unless adminOverride is true.
func (s *Service) DeleteCredential(ctx context.Context, tenantID, accountID, id string, adminOverride bool) error {
	creds, err := s.cfg.Store.ListAccountCredentials(ctx, tenantID, accountID)
	if err != nil {
		return err
	}
	targetFound := false
	targetActive := false
	otherActive := 0
	for _, c := range creds {
		if c.ID == id {
			targetFound = true
			targetActive = !c.Frozen
		} else if !c.Frozen {
			otherActive++
		}
	}
	if !targetFound {
		return ErrNotFound
	}
	if !adminOverride && targetActive && otherActive == 0 {
		hasOther := false
		if s.cfg.OtherFactorChecker != nil {
			hasOther, err = s.cfg.OtherFactorChecker(ctx, tenantID, accountID)
			if err != nil {
				return err
			}
		} else if s.cfg.Identity != nil {
			acc, gErr := s.cfg.Identity.GetAccount(ctx, tenantID, accountID)
			if gErr != nil {
				return gErr
			}
			hasOther = acc.PasswordHash != ""
		}
		if !hasOther {
			return ErrLastFactorProtected
		}
	}
	if err := s.cfg.Store.DeleteCredential(ctx, tenantID, accountID, id); err != nil {
		return err
	}
	return s.recordAudit(ctx, "webauthn.deleted", id, "ok")
}

// MFAProvider adapts Service to modules/identity.MFAProvider.
type MFAProvider struct {
	svc *Service
}

// NewMFAProvider returns an identity.MFAProvider backed by WebAuthn assertions
// encoded as JSON inside MFAProof.Code.
func NewMFAProvider(svc *Service) identity.MFAProvider {
	return MFAProvider{svc: svc}
}

func (p MFAProvider) Required(ctx context.Context, sub identity.MFASubject) (bool, error) {
	if p.svc == nil {
		return false, ErrInvalid
	}
	creds, err := p.svc.ListCredentials(ctx, sub.TenantID, sub.AccountID)
	if err != nil {
		return false, err
	}
	for _, c := range creds {
		if !c.Frozen {
			return true, nil
		}
	}
	return false, nil
}

func (p MFAProvider) Verify(ctx context.Context, sub identity.MFASubject, proof identity.MFAProof) (string, error) {
	if p.svc == nil {
		return "", ErrInvalid
	}
	var resp AssertionResponse
	if err := json.Unmarshal([]byte(proof.Code), &resp); err != nil {
		return "", ErrVerificationFailed
	}
	if _, err := p.svc.FinishMFA(ctx, sub.TenantID, sub.AccountID, resp); err != nil {
		return "", err
	}
	return secid.MethodWebAuthn, nil
}

// ACRProvider resolves AAL3 assurance for sessions backed by active WebAuthn
// credentials without coupling modules/identity/webauthn to modules/oidcserver.
type ACRProvider struct {
	svc *Service
}

// NewACRProvider constructs an ACRProvider backed by svc.
func NewACRProvider(svc *Service) *ACRProvider { return &ACRProvider{svc: svc} }

// SupportedACRs reports supported Authentication Context Class References.
func (a *ACRProvider) SupportedACRs(_ string) []string { return []string{ACRLevelAAL3} }

// ResolveACR returns ACRLevelAAL3 only for a live WebAuthn-verified session
// whose account still holds an active credential.
func (a *ACRProvider) ResolveACR(ctx context.Context, tenant, subject, sessionID string, mfaVerified bool) (string, error) {
	if a == nil || a.svc == nil || a.svc.cfg.Identity == nil || sessionID == "" || !mfaVerified || tenant == "" || subject == "" {
		return "", nil
	}
	verified, err := a.svc.cfg.Identity.WebAuthnSessionVerified(ctx, tenant, subject, sessionID)
	if err != nil || !verified {
		return "", err
	}
	creds, err := a.svc.ListCredentials(ctx, tenant, subject)
	if err != nil {
		return "", err
	}
	for _, c := range creds {
		if c.TenantID == tenant && c.AccountID == subject && !c.Frozen {
			return ACRLevelAAL3, nil
		}
	}
	return "", nil
}
