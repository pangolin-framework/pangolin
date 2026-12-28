// Package webauthn implements pure-stdlib WebAuthn / Passkeys registration,
// passwordless discoverable login, AAL3 MFA, and strict RFC 8949 CBOR / COSE
// verification (ES256, EdDSA, RS256) with clone detection compatible with
// synced Passkeys (signCount == 0).
package webauthn

import (
	"context"
	"errors"
	"sync"
	"time"
)

var (
	ErrInvalid                  = errors.New("WEBAUTHN_INVALID")
	ErrNotFound                 = errors.New("WEBAUTHN_NOT_FOUND")
	ErrConflict                 = errors.New("WEBAUTHN_CONFLICT")
	ErrVerificationFailed       = errors.New("WEBAUTHN_VERIFICATION_FAILED")
	ErrChallengeInvalid         = errors.New("WEBAUTHN_CHALLENGE_INVALID")
	ErrCloneDetected            = errors.New("WEBAUTHN_CLONE_DETECTED")
	ErrCredentialFrozen         = errors.New("WEBAUTHN_CREDENTIAL_FROZEN")
	ErrLastFactorProtected      = errors.New("WEBAUTHN_LAST_FACTOR_PROTECTED")
	ErrOriginNotAllowed         = errors.New("WEBAUTHN_ORIGIN_NOT_ALLOWED")
	ErrRPIDMismatch             = errors.New("WEBAUTHN_RPID_MISMATCH")
	ErrUserVerificationRequired = errors.New("WEBAUTHN_USER_VERIFICATION_REQUIRED")
)

// ACRLevelAAL3 is the Authentication Context Class Reference emitted for
// verified WebAuthn/Passkey assertions.
const ACRLevelAAL3 = "urn:pangolin:acr:aal3"

// UserVerificationRequirement controls authenticator UV flag enforcement.
type UserVerificationRequirement string

const (
	UserVerificationRequired    UserVerificationRequirement = "required"
	UserVerificationPreferred   UserVerificationRequirement = "preferred"
	UserVerificationDiscouraged UserVerificationRequirement = "discouraged"
)

// COSE signature algorithm identifiers supported by panGOlin.
const (
	AlgES256 = -7   // ECDSA w/ SHA-256 over P-256
	AlgEdDSA = -8   // EdDSA over Ed25519
	AlgRS256 = -257 // RSASSA-PKCS1-v1_5 w/ SHA-256 (>= 2048-bit)
)

// Credential stores one registered WebAuthn authenticator or Passkey.
type Credential struct {
	ID             string     `json:"id"`
	TenantID       string     `json:"tenant_id"`
	AccountID      string     `json:"account_id"`
	CredentialID   string     `json:"credential_id"` // base64url (no padding)
	PublicKeyCOSE  []byte     `json:"-"`
	Algorithm      int        `json:"algorithm"`
	AAGUID         string     `json:"aaguid,omitempty"`
	Name           string     `json:"name,omitempty"`
	SignCount      uint32     `json:"sign_count"`
	BackupEligible bool       `json:"backup_eligible"`
	BackupState    bool       `json:"backup_state"`
	Frozen         bool       `json:"frozen"`
	FrozenReason   string     `json:"frozen_reason,omitempty"`
	Transports     []string   `json:"transports,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// ClientDataJSON models the parsed WebAuthn clientDataJSON payload.
type ClientDataJSON struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin,omitempty"`
}

// RegistrationOptions is returned by BeginRegistration.
type RegistrationOptions struct {
	Challenge        string                      `json:"challenge"`
	RPID             string                      `json:"rp_id"`
	RPName           string                      `json:"rp_name"`
	UserID           string                      `json:"user_id"`
	Username         string                      `json:"username"`
	DisplayName      string                      `json:"display_name,omitempty"`
	Algorithms       []int                       `json:"algorithms"`
	ExcludeCredIDs   []string                    `json:"exclude_credential_ids,omitempty"`
	UserVerification UserVerificationRequirement `json:"user_verification"`
	ExpiresAt        time.Time                   `json:"expires_at"`
}

// RegistrationResponse carries the client attestation payload for FinishRegistration.
type RegistrationResponse struct {
	Name              string   `json:"name,omitempty"`
	ClientDataJSON    []byte   `json:"client_data_json"`
	AttestationObject []byte   `json:"attestation_object"`
	Transports        []string `json:"transports,omitempty"`
}

// AssertionOptions is returned by BeginLogin or BeginMFA.
type AssertionOptions struct {
	Challenge        string                      `json:"challenge"`
	RPID             string                      `json:"rp_id"`
	AllowCredIDs     []string                    `json:"allow_credential_ids,omitempty"`
	UserVerification UserVerificationRequirement `json:"user_verification"`
	ExpiresAt        time.Time                   `json:"expires_at"`
}

// AssertionResponse carries the authenticator assertion for FinishLogin or FinishMFA.
type AssertionResponse struct {
	CredentialID      string `json:"credential_id"` // base64url (no padding)
	ClientDataJSON    []byte `json:"client_data_json"`
	AuthenticatorData []byte `json:"authenticator_data"`
	Signature         []byte `json:"signature"`
	UserHandle        string `json:"user_handle,omitempty"`
}

// VerifyResult reports the verified credential metadata from FinishMFA.
type VerifyResult struct {
	Credential   Credential `json:"credential"`
	AMR          []string   `json:"amr"`
	UserVerified bool       `json:"user_verified"`
}

// Store persists tenant-isolated WebAuthn credentials.
type Store interface {
	InsertCredential(ctx context.Context, c Credential) error
	GetCredentialByID(ctx context.Context, tenantID, id string) (Credential, bool, error)
	GetCredentialByCredentialID(ctx context.Context, tenantID, credentialID string) (Credential, bool, error)
	ListAccountCredentials(ctx context.Context, tenantID, accountID string) ([]Credential, error)
	UpdateCredentialUsage(ctx context.Context, tenantID, id string, expectedSignCount, newSignCount uint32, backupState bool, usedAt time.Time) error
	FreezeCredential(ctx context.Context, tenantID, id, reason string, at time.Time) error
	RenameCredential(ctx context.Context, tenantID, accountID, id, name string, at time.Time) error
	UnfreezeCredential(ctx context.Context, tenantID, id string, at time.Time) error
	DeleteCredential(ctx context.Context, tenantID, accountID, id string) error
}

// MemoryStore is a concurrency-safe in-memory Store suitable for unit tests and
// single-process deployments.
type MemoryStore struct {
	mu    sync.RWMutex
	byID  map[string]Credential
	byCID map[string]string
}

// NewMemoryStore creates an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		byID:  map[string]Credential{},
		byCID: map[string]string{},
	}
}

func memKey(tenantID, id string) string { return tenantID + "\x00" + id }

func cloneCred(c Credential) Credential {
	cp := c
	cp.PublicKeyCOSE = append([]byte(nil), c.PublicKeyCOSE...)
	cp.Transports = append([]string(nil), c.Transports...)
	if c.LastUsedAt != nil {
		t := *c.LastUsedAt
		cp.LastUsedAt = &t
	}
	return cp
}

func (m *MemoryStore) InsertCredential(_ context.Context, c Credential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ik := memKey(c.TenantID, c.ID)
	ck := memKey(c.TenantID, c.CredentialID)
	if _, dup := m.byID[ik]; dup {
		return ErrConflict
	}
	if _, dup := m.byCID[ck]; dup {
		return ErrConflict
	}
	m.byID[ik] = cloneCred(c)
	m.byCID[ck] = ik
	return nil
}

func (m *MemoryStore) GetCredentialByID(_ context.Context, tenantID, id string) (Credential, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.byID[memKey(tenantID, id)]
	if !ok {
		return Credential{}, false, nil
	}
	return cloneCred(c), true, nil
}

func (m *MemoryStore) GetCredentialByCredentialID(_ context.Context, tenantID, credentialID string) (Credential, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ik, ok := m.byCID[memKey(tenantID, credentialID)]
	if !ok {
		return Credential{}, false, nil
	}
	c, ok := m.byID[ik]
	if !ok {
		return Credential{}, false, nil
	}
	return cloneCred(c), true, nil
}

func (m *MemoryStore) ListAccountCredentials(_ context.Context, tenantID, accountID string) ([]Credential, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Credential
	for _, c := range m.byID {
		if c.TenantID == tenantID && c.AccountID == accountID {
			out = append(out, cloneCred(c))
		}
	}
	return out, nil
}

func (m *MemoryStore) UpdateCredentialUsage(_ context.Context, tenantID, id string, expectedSignCount, newSignCount uint32, backupState bool, usedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ik := memKey(tenantID, id)
	c, ok := m.byID[ik]
	if !ok {
		return ErrNotFound
	}
	if c.Frozen {
		return ErrCredentialFrozen
	}
	if c.SignCount != expectedSignCount {
		return ErrConflict
	}
	t := usedAt.UTC()
	c.SignCount = newSignCount
	c.BackupState = backupState
	c.LastUsedAt = &t
	c.UpdatedAt = t
	m.byID[ik] = c
	return nil
}

func (m *MemoryStore) FreezeCredential(_ context.Context, tenantID, id, reason string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ik := memKey(tenantID, id)
	c, ok := m.byID[ik]
	if !ok {
		return ErrNotFound
	}
	c.Frozen = true
	c.FrozenReason = reason
	c.UpdatedAt = at.UTC()
	m.byID[ik] = c
	return nil
}

func (m *MemoryStore) RenameCredential(_ context.Context, tenantID, accountID, id, name string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ik := memKey(tenantID, id)
	c, ok := m.byID[ik]
	if !ok || c.AccountID != accountID {
		return ErrNotFound
	}
	c.Name = name
	c.UpdatedAt = at.UTC()
	m.byID[ik] = c
	return nil
}

func (m *MemoryStore) UnfreezeCredential(_ context.Context, tenantID, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ik := memKey(tenantID, id)
	c, ok := m.byID[ik]
	if !ok {
		return ErrNotFound
	}
	c.Frozen = false
	c.FrozenReason = ""
	c.UpdatedAt = at.UTC()
	m.byID[ik] = c
	return nil
}

func (m *MemoryStore) DeleteCredential(_ context.Context, tenantID, accountID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ik := memKey(tenantID, id)
	c, ok := m.byID[ik]
	if !ok || c.AccountID != accountID {
		return ErrNotFound
	}
	delete(m.byID, ik)
	delete(m.byCID, memKey(tenantID, c.CredentialID))
	return nil
}
