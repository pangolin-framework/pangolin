// Package interactionui defines the OIDC interaction contract for hosts.
package interactionui

import "context"

type Provider struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// LogoutError is a fixed classification, never a reflected protocol value.
type LogoutError string

const (
	MissingLogoutHint     LogoutError = "missing_hint"
	InvalidLogoutHint     LogoutError = "invalid_hint"
	InvalidLogoutRedirect LogoutError = "invalid_redirect"
)

// View contains only display data and a single-use form proof.
type View struct {
	InvalidFactor   bool        `json:"invalidFactor,omitempty"`
	LogoutError     LogoutError `json:"logoutError,omitempty"`
	IncludeTenantID bool        `json:"includeTenantID,omitempty"`
	UserInfoClaims  []string    `json:"userInfoClaims,omitempty"`
	Owner           string      `json:"owner,omitempty"`
	Brand           Brand       `json:"brand"`
	Style           string      `json:"-"`
	RedirectHost    string      `json:"redirectHost,omitempty"`
	Resource        string      `json:"resource,omitempty"`
	Account         string      `json:"account,omitempty"`
	ShowPassword    bool        `json:"showPassword,omitempty"`
	Providers       []Provider  `json:"providers,omitempty"`
	Step            string      `json:"step"`
	Product         string      `json:"product"`
	Client          string      `json:"client,omitempty"`
	Scopes          string      `json:"scopes,omitempty"`
	Action          string      `json:"action"`
	CSRF            string      `json:"csrf"`
}

type InteractionUI interface {
	Render(context.Context, View) ([]byte, error)
}

// StylesheetProvider supplies optional same-origin CSS for the renderer.
type StylesheetProvider interface{ Stylesheet() string }

// Navigator finishes a browser form POST before navigating to a validated target.
type Navigator interface {
	Continue(target string) ([]byte, error)
}
