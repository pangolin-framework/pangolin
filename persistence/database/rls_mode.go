package database

import (
	"errors"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

// RLSMode controls whether PostgreSQL deployments enforce transaction-local
// FORCE ROW LEVEL SECURITY and separated database roles (RLSEnforced, default)
// or rely solely on panGOlin's application-layer isolation (RLSAppOnly, matching
// MySQL and SQLite).
type RLSMode string

const (
	// RLSEnforced enables PostgreSQL FORCE RLS, separated app/worker roles,
	// and per-transaction set_config calls. This is the default mode.
	RLSEnforced RLSMode = "enforced"
	// RLSAppOnly disables PostgreSQL FORCE RLS, separated role enforcement,
	// and per-transaction set_config calls so deployments can run under a
	// single non-superuser DB owner account or coexist with legacy services.
	RLSAppOnly RLSMode = "app_only"
)

// ErrInvalidRLSMode indicates an unrecognized database.postgres.rls_mode value.
var ErrInvalidRLSMode = errors.New("DATABASE_INVALID_RLS_MODE")

// Effective returns m when non-empty, defaulting the zero value to RLSEnforced.
func (m RLSMode) Effective() RLSMode {
	if m == "" {
		return RLSEnforced
	}
	return m
}

// Valid reports whether m is one of the canonical RLSMode values (RLSEnforced
// or RLSAppOnly). Empty string is not considered explicitly valid by Valid;
// callers wanting the default should invoke Effective first.
func (m RLSMode) Valid() bool {
	return m == RLSEnforced || m == RLSAppOnly
}

// ParseRLSMode parses raw (case-insensitive, whitespace-trimmed) into an
// RLSMode. Empty or unknown strings fail closed with ErrInvalidRLSMode.
func ParseRLSMode(raw string) (RLSMode, error) {
	switch RLSMode(strings.ToLower(strings.TrimSpace(raw))) {
	case RLSEnforced:
		return RLSEnforced, nil
	case RLSAppOnly:
		return RLSAppOnly, nil
	default:
		return "", fmt.Errorf("%w: %q (supported: enforced, app_only)", ErrInvalidRLSMode, raw)
	}
}

// RLSModeFromConfig reads the PostgreSQL RLS mode from r (defaulting key to
// "database.postgres.rls_mode" when empty). A missing or empty key returns
// RLSEnforced; a nil Reader or invalid value fails closed with ErrInvalidRLSMode.
func RLSModeFromConfig(r config.Reader, key string) (RLSMode, error) {
	if r == nil {
		return "", fmt.Errorf("%w: nil config.Reader", ErrInvalidRLSMode)
	}
	if strings.TrimSpace(key) == "" {
		key = "database.postgres.rls_mode"
	}
	raw, ok := r.Lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return RLSEnforced, nil
	}
	return ParseRLSMode(raw)
}
