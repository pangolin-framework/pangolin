// Package externalcred manages tenant- and principal-scoped outbound
// connections and encrypted OAuth2/machine credentials for external control
// planes (Git Forge, Harbor, K8s IAM, custom OAuth2 apps without id_token).
//
// It is built purely on the Go standard library, platform/httpclient (SSRF
// protection), security/keyring (AES-256-GCM envelope encryption), and
// platform/lock (distributed refresh serialization) with zero third-party deps.
package externalcred

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrInvalid      = errors.New("EXTERNALCRED_INVALID")
	ErrNotFound     = errors.New("EXTERNALCRED_NOT_FOUND")
	ErrConflict     = errors.New("EXTERNALCRED_CONFLICT")
	ErrDisabled     = errors.New("EXTERNALCRED_DISABLED")
	ErrTokenRevoked = errors.New("EXTERNALCRED_TOKEN_REVOKED")
	ErrRefreshFail  = errors.New("EXTERNALCRED_REFRESH_FAILED")
	ErrOAuthState   = errors.New("EXTERNALCRED_OAUTH_STATE_INVALID")
)

// AuthType selects the credential acquisition protocol for an external connection.
type AuthType string

const (
	AuthTypeOAuth2PKCE   AuthType = "oauth2_pkce"
	AuthTypeMachineToken AuthType = "machine_token"
)

func (t AuthType) Valid() bool {
	return t == AuthTypeOAuth2PKCE || t == AuthTypeMachineToken
}

// TokenState represents the lifecycle state of a principal-bound token.
type TokenState string

const (
	TokenStateActive  TokenState = "active"
	TokenStateRevoked TokenState = "revoked"
	TokenStateExpired TokenState = "expired"
)

func (s TokenState) Valid() bool {
	return s == TokenStateActive || s == TokenStateRevoked || s == TokenStateExpired
}

// Connection defines one tenant-owned external API integration.
// Sensitive fields are encrypted via keyring.PurposeExternalCred and excluded from JSON.
type Connection struct {
	TenantID        string    `json:"tenant_id"`
	ConnectionID    string    `json:"connection_id"`
	Name            string    `json:"name"`
	AuthType        AuthType  `json:"auth_type"`
	AuthorizeURL    string    `json:"authorize_url,omitempty"`
	TokenURL        string    `json:"token_url,omitempty"`
	APIBaseURL      string    `json:"api_base_url"`
	ClientID        string    `json:"client_id,omitempty"`
	ClientSecretEnc string    `json:"-"`
	RedirectURL     string    `json:"redirect_url,omitempty"`
	DefaultScopes   string    `json:"default_scopes,omitempty"`
	AllowPrivateNet bool      `json:"allow_private_net"`
	CAPEM           string    `json:"ca_pem,omitempty"`
	Enabled         bool      `json:"enabled"`
	Version         int64     `json:"version"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// PrincipalToken stores encrypted OAuth2 or machine tokens bound to one principal.
type PrincipalToken struct {
	TenantID          string             `json:"tenant_id"`
	ConnectionID      string             `json:"connection_id"`
	Principal         scope.PrincipalRef `json:"principal"`
	ExternalAccountID string             `json:"external_account_id,omitempty"`
	AccessTokenEnc    string             `json:"-"`
	RefreshTokenEnc   string             `json:"-"`
	TokenType         string             `json:"token_type"`
	Scopes            string             `json:"scopes,omitempty"`
	ExpiresAt         *time.Time         `json:"expires_at,omitempty"`
	State             TokenState         `json:"state"`
	Version           int64              `json:"version"`
	CreatedAt         time.Time          `json:"created_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
}

// AccessToken is the redacted runtime credential returned by AcquireAccessToken.
type AccessToken struct {
	Token             keyring.SecretBytes `json:"-"`
	TokenType         string              `json:"token_type"`
	Scopes            string              `json:"scopes,omitempty"`
	ExpiresAt         *time.Time          `json:"expires_at,omitempty"`
	ExternalAccountID string              `json:"external_account_id,omitempty"`
}

// ExchangedToken represents a freshly minted token from a TokenExchanger or OAuth2 endpoint.
type ExchangedToken struct {
	AccessToken       keyring.SecretBytes
	RefreshToken      keyring.SecretBytes
	TokenType         string
	Scopes            string
	ExpiresAt         *time.Time
	ExternalAccountID string
}

// TokenExchanger optionally converts a decrypted machine credential (such as a
// GitHub App private key or PAT) into a short-lived outbound bearer token.
type TokenExchanger interface {
	Exchange(ctx context.Context, conn Connection, machineSecret keyring.SecretBytes, principal scope.PrincipalRef) (ExchangedToken, error)
}

// Store persists tenant-isolated connections and principal-bound encrypted tokens.
type Store interface {
	CreateConnection(ctx context.Context, conn Connection) (Connection, error)
	UpdateConnection(ctx context.Context, conn Connection, expectedVersion int64) (Connection, error)
	GetConnection(ctx context.Context, tenantID, connectionID string) (Connection, error)
	ListConnections(ctx context.Context, tenantID string) ([]Connection, error)
	DeleteConnection(ctx context.Context, tenantID, connectionID string) error

	GetPrincipalToken(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) (PrincipalToken, error)
	UpsertPrincipalToken(ctx context.Context, tok PrincipalToken) (PrincipalToken, error)
	UpdatePrincipalTokenCAS(ctx context.Context, tok PrincipalToken, expectedVersion int64) (PrincipalToken, error)
	RevokePrincipalToken(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) error
	RevokeAllPrincipalTokens(ctx context.Context, tenantID string, principal scope.PrincipalRef) error
}

// ConnectionAAD returns the canonical GCM associated data binding a connection secret.
func ConnectionAAD(tenantID, connectionID string) []byte {
	return []byte("externalcred:conn:" + tenantID + ":" + connectionID)
}

// TokenAAD returns the canonical GCM associated data binding a principal token.
func TokenAAD(tenantID, connectionID string, principal scope.PrincipalRef) []byte {
	return []byte("externalcred:tok:" + tenantID + ":" + connectionID + ":" + principal.Kind + ":" + principal.ID)
}

func validID(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && len(s) <= 128 && !strings.ContainsAny(s, ":\x00")
}

func validPrincipal(p scope.PrincipalRef) bool {
	return validID(p.ID) && (p.Kind == "user" || p.Kind == "service")
}

func validateURL(raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid url %q", ErrInvalid, raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	if allowPrivate && u.Scheme == "http" {
		return nil
	}
	return fmt.Errorf("%w: url %q must use https (or http only when allow_private_net is true)", ErrInvalid, raw)
}

// ValidateConnection checks structural invariants of Connection.
func ValidateConnection(conn Connection) error {
	if !validID(conn.TenantID) || !validID(conn.ConnectionID) || strings.TrimSpace(conn.Name) == "" {
		return fmt.Errorf("%w: tenant_id, connection_id, and name are required", ErrInvalid)
	}
	if !conn.AuthType.Valid() {
		return fmt.Errorf("%w: invalid auth_type %q", ErrInvalid, conn.AuthType)
	}
	if err := validateURL(conn.APIBaseURL, conn.AllowPrivateNet); err != nil {
		return err
	}
	if conn.AuthType == AuthTypeOAuth2PKCE {
		if strings.TrimSpace(conn.ClientID) == "" {
			return fmt.Errorf("%w: oauth2_pkce requires client_id", ErrInvalid)
		}
		if err := validateURL(conn.AuthorizeURL, conn.AllowPrivateNet); err != nil {
			return err
		}
		if err := validateURL(conn.TokenURL, conn.AllowPrivateNet); err != nil {
			return err
		}
		if conn.RedirectURL != "" {
			if err := validateURL(conn.RedirectURL, conn.AllowPrivateNet); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidatePrincipalToken checks structural invariants of PrincipalToken.
func ValidatePrincipalToken(tok PrincipalToken) error {
	if !validID(tok.TenantID) || !validID(tok.ConnectionID) || !validPrincipal(tok.Principal) {
		return fmt.Errorf("%w: invalid principal token owner", ErrInvalid)
	}
	if tok.AccessTokenEnc == "" {
		return fmt.Errorf("%w: access_token_enc is required", ErrInvalid)
	}
	if tok.State == "" {
		tok.State = TokenStateActive
	}
	if !tok.State.Valid() {
		return fmt.Errorf("%w: invalid token state %q", ErrInvalid, tok.State)
	}
	return nil
}
