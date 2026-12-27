package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/platform/settings"
)

const (
	// SettingKeyAccessTTL governs Access JWT lifetime per tenant (duration > 0).
	SettingKeyAccessTTL = "identity.access_ttl"
	// SettingKeyRefreshTTL governs Refresh Token lifetime per tenant (duration > 0).
	SettingKeyRefreshTTL = "identity.refresh_ttl"
	// SettingKeySessionTTL governs stateful browser Session lifetime per tenant (duration > 0).
	SettingKeySessionTTL = "identity.session_ttl"
	// SettingKeyIdleTimeout governs sliding session idle timeout per tenant
	// (duration >= 0; "0s" disables idle timeout).
	SettingKeyIdleTimeout = "identity.idle_timeout"
	// SettingKeySessionTouchInterval governs Store.TouchSession write throttling
	// per tenant (duration > 0).
	SettingKeySessionTouchInterval = "identity.session_touch_interval"
	// SettingKeyImpersonationTTL governs impersonation JWT lifetime per tenant (duration > 0).
	SettingKeyImpersonationTTL = "identity.impersonation_ttl"
	// SettingKeyRequireApproval governs whether newly registered accounts enter
	// StatePending awaiting administrator approval (boolean).
	SettingKeyRequireApproval = "identity.require_approval"
)

// TenantSettingsResolver resolves tenant-level DisallowUserLayer settings
// without requiring scope.Current(ctx). *settings.Service satisfies this
// interface directly.
type TenantSettingsResolver interface {
	ResolveTenant(ctx context.Context, tenantID, key string) (settings.Result, error)
}

type settingDefaults struct {
	accessTTL            time.Duration
	refreshTTL           time.Duration
	sessionTTL           time.Duration
	idleTimeout          time.Duration
	sessionTouchInterval time.Duration
	impersonationTTL     time.Duration
	requireApproval      bool
}

func defaultIdentitySettingValues() settingDefaults {
	return settingDefaults{
		accessTTL:            15 * time.Minute,
		refreshTTL:           30 * 24 * time.Hour,
		sessionTTL:           7 * 24 * time.Hour,
		idleTimeout:          0,
		sessionTouchInterval: 30 * time.Second,
		impersonationTTL:     15 * time.Minute,
		requireApproval:      false,
	}
}

// SettingOption customizes default values on SettingDefinitions.
type SettingOption func(*settingDefaults) error

// WithDefaultAccessTTL sets the Definition.Default for SettingKeyAccessTTL.
func WithDefaultAccessTTL(d time.Duration) SettingOption {
	return func(s *settingDefaults) error {
		if d <= 0 {
			return fmt.Errorf("%w: access_ttl must be positive", ErrInvalid)
		}
		s.accessTTL = d
		return nil
	}
}

// WithDefaultRefreshTTL sets the Definition.Default for SettingKeyRefreshTTL.
func WithDefaultRefreshTTL(d time.Duration) SettingOption {
	return func(s *settingDefaults) error {
		if d <= 0 {
			return fmt.Errorf("%w: refresh_ttl must be positive", ErrInvalid)
		}
		s.refreshTTL = d
		return nil
	}
}

// WithDefaultSessionTTL sets the Definition.Default for SettingKeySessionTTL.
func WithDefaultSessionTTL(d time.Duration) SettingOption {
	return func(s *settingDefaults) error {
		if d <= 0 {
			return fmt.Errorf("%w: session_ttl must be positive", ErrInvalid)
		}
		s.sessionTTL = d
		return nil
	}
}

// WithDefaultIdleTimeout sets the Definition.Default for SettingKeyIdleTimeout.
func WithDefaultIdleTimeout(d time.Duration) SettingOption {
	return func(s *settingDefaults) error {
		if d < 0 {
			return fmt.Errorf("%w: idle_timeout must not be negative", ErrInvalid)
		}
		s.idleTimeout = d
		return nil
	}
}

// WithDefaultSessionTouchInterval sets the Definition.Default for SettingKeySessionTouchInterval.
func WithDefaultSessionTouchInterval(d time.Duration) SettingOption {
	return func(s *settingDefaults) error {
		if d <= 0 {
			return fmt.Errorf("%w: session_touch_interval must be positive", ErrInvalid)
		}
		s.sessionTouchInterval = d
		return nil
	}
}

// WithDefaultImpersonationTTL sets the Definition.Default for SettingKeyImpersonationTTL.
func WithDefaultImpersonationTTL(d time.Duration) SettingOption {
	return func(s *settingDefaults) error {
		if d <= 0 {
			return fmt.Errorf("%w: impersonation_ttl must be positive", ErrInvalid)
		}
		s.impersonationTTL = d
		return nil
	}
}

// WithDefaultRequireApproval sets the Definition.Default for SettingKeyRequireApproval.
func WithDefaultRequireApproval(required bool) SettingOption {
	return func(s *settingDefaults) error {
		s.requireApproval = required
		return nil
	}
}

// SettingDefinitions returns the platform/settings Definitions for all seven
// runtime-adjustable identity policies. Every definition inherits across
// Config -> Global -> Tenant and disallows LayerUser overrides so end users
// cannot weaken tenant authentication policy.
func SettingDefinitions(opts ...SettingOption) ([]settings.Definition, error) {
	d := defaultIdentitySettingValues()
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(&d); err != nil {
			return nil, err
		}
	}
	mustJSON := func(v any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	durationDef := func(key, name, desc string, def time.Duration, allowZero bool) settings.Definition {
		return settings.Definition{
			Key:               key,
			Default:           mustJSON(def.String()),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "identity",
			DisplayName:       name,
			Description:       desc,
			Validate: func(raw json.RawMessage) error {
				_, err := parseIdentityDuration(raw, allowZero)
				return err
			},
		}
	}
	return []settings.Definition{
		durationDef(SettingKeyAccessTTL, "Access Token TTL", "Lifetime of newly issued Access JWTs (Go duration string > 0).", d.accessTTL, false),
		durationDef(SettingKeyRefreshTTL, "Refresh Token TTL", "Lifetime of newly issued Refresh Tokens (Go duration string > 0).", d.refreshTTL, false),
		durationDef(SettingKeySessionTTL, "Session TTL", "Absolute lifetime of stateful browser sessions (Go duration string > 0).", d.sessionTTL, false),
		durationDef(SettingKeyIdleTimeout, "Session Idle Timeout", "Sliding idle timeout for active sessions (Go duration string >= 0; \"0s\" disables idle timeout).", d.idleTimeout, true),
		durationDef(SettingKeySessionTouchInterval, "Session Touch Interval", "Minimum duration between best-effort LastSeenAt updates (Go duration string > 0).", d.sessionTouchInterval, false),
		durationDef(SettingKeyImpersonationTTL, "Impersonation Token TTL", "Lifetime of impersonation JWTs (Go duration string > 0).", d.impersonationTTL, false),
		{
			Key:               SettingKeyRequireApproval,
			Default:           mustJSON(d.requireApproval),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "identity",
			DisplayName:       "Require Account Approval",
			Description:       "When true, newly registered accounts start in pending state awaiting administrator approval.",
			Validate: func(raw json.RawMessage) error {
				_, err := parseIdentityBool(raw)
				return err
			},
		},
	}, nil
}

// SettingConverters returns ConfigurationProvider converters for all seven
// identity.* runtime settings.
func SettingConverters() map[string]func(string) (json.RawMessage, error) {
	durConv := func(key string, allowZero bool) func(string) (json.RawMessage, error) {
		return func(raw string) (json.RawMessage, error) {
			d, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil || (!allowZero && d <= 0) || (allowZero && d < 0) {
				return nil, fmt.Errorf("%w: invalid %s %q", ErrInvalid, key, raw)
			}
			encoded, _ := json.Marshal(d.String())
			return encoded, nil
		}
	}
	return map[string]func(string) (json.RawMessage, error){
		SettingKeyAccessTTL:            durConv(SettingKeyAccessTTL, false),
		SettingKeyRefreshTTL:           durConv(SettingKeyRefreshTTL, false),
		SettingKeySessionTTL:           durConv(SettingKeySessionTTL, false),
		SettingKeyIdleTimeout:          durConv(SettingKeyIdleTimeout, true),
		SettingKeySessionTouchInterval: durConv(SettingKeySessionTouchInterval, false),
		SettingKeyImpersonationTTL:     durConv(SettingKeyImpersonationTTL, false),
		SettingKeyRequireApproval: func(raw string) (json.RawMessage, error) {
			trimmed := strings.ToLower(strings.TrimSpace(raw))
			switch trimmed {
			case "true":
				return json.RawMessage("true"), nil
			case "false":
				return json.RawMessage("false"), nil
			default:
				return nil, fmt.Errorf("%w: invalid %s %q", ErrInvalid, SettingKeyRequireApproval, raw)
			}
		},
	}
}

func parseIdentityDuration(raw json.RawMessage, allowZero bool) (time.Duration, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, fmt.Errorf("%w: identity duration setting must be a JSON string", ErrInvalid)
	}
	var v string
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&v); err != nil {
		return 0, fmt.Errorf("%w: identity duration setting must be a JSON string", ErrInvalid)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return 0, fmt.Errorf("%w: trailing JSON data in identity duration setting", ErrInvalid)
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil || (!allowZero && d <= 0) || (allowZero && d < 0) {
		return 0, fmt.Errorf("%w: invalid identity duration value %q", ErrInvalid, v)
	}
	return d, nil
}

func parseIdentityBool(raw json.RawMessage) (bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false, fmt.Errorf("%w: identity boolean setting must be a JSON boolean", ErrInvalid)
	}
	var v bool
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&v); err != nil {
		return false, fmt.Errorf("%w: identity boolean setting must be a JSON boolean", ErrInvalid)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return false, fmt.Errorf("%w: trailing JSON data in identity boolean setting", ErrInvalid)
	}
	return v, nil
}

func (s *Service) resolveDurationSetting(ctx context.Context, tenantID, key string, allowZero bool, fallback time.Duration) (time.Duration, error) {
	if s.cfg.Settings == nil {
		return fallback, nil
	}
	res, err := s.cfg.Settings.ResolveTenant(ctx, tenantID, key)
	if err != nil {
		if errors.Is(err, settings.ErrNotDefined) {
			return fallback, nil
		}
		return 0, err
	}
	d, perr := parseIdentityDuration(res.Value, allowZero)
	if perr != nil {
		return 0, perr
	}
	return d, nil
}

func (s *Service) resolveBoolSetting(ctx context.Context, tenantID, key string, fallback bool) (bool, error) {
	if s.cfg.Settings == nil {
		return fallback, nil
	}
	res, err := s.cfg.Settings.ResolveTenant(ctx, tenantID, key)
	if err != nil {
		if errors.Is(err, settings.ErrNotDefined) {
			return fallback, nil
		}
		return false, err
	}
	v, perr := parseIdentityBool(res.Value)
	if perr != nil {
		return false, perr
	}
	return v, nil
}

func (s *Service) resolveTouchIntervalBestEffort(ctx context.Context, tenantID string) time.Duration {
	d, err := s.resolveDurationSetting(ctx, tenantID, SettingKeySessionTouchInterval, false, s.cfg.SessionTouchInterval)
	if err != nil {
		slog.WarnContext(ctx, "identity session_touch_interval setting resolution failed; falling back to config", "error", err)
		return s.cfg.SessionTouchInterval
	}
	return d
}
