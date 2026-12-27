package apikey

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	// SettingKeyPrefix is the platform/settings key governing the literal API Key
	// prefix for new and rotated keys.
	SettingKeyPrefix = "apikeys.prefix"
	// SettingKeySecretLength is the platform/settings key governing the random
	// Base62 secret body length in characters for new and rotated keys.
	SettingKeySecretLength = "apikeys.secret_length"
	// SettingKeyLastUsedTouchInterval is the platform/settings key governing
	// the LastUsedAt write-throttling interval during Verify ("0s" touches on
	// every verification).
	SettingKeyLastUsedTouchInterval = "apikeys.last_used_touch_interval"
)

// SettingsResolver resolves scoped setting values for modules/apikey.
// *settings.Service satisfies this interface directly.
type SettingsResolver interface {
	Resolve(ctx context.Context, key string) (settings.Result, error)
}

// TenantSettingsResolver resolves tenant-level DisallowUserLayer settings when
// scope.Current(ctx) is not yet bound (such as during Verify). *settings.Service
// satisfies this interface directly.
type TenantSettingsResolver interface {
	ResolveTenant(ctx context.Context, tenantID, key string) (settings.Result, error)
}

type settingDefaults struct {
	prefix                string
	secretLength          int
	lastUsedTouchInterval time.Duration
}

// SettingOption customizes default values on SettingDefinitions.
type SettingOption func(*settingDefaults) error

// WithDefaultPrefix sets the Definition.Default value for SettingKeyPrefix.
func WithDefaultPrefix(prefix string) SettingOption {
	return func(d *settingDefaults) error {
		if err := ValidatePrefix(prefix); err != nil {
			return err
		}
		d.prefix = prefix
		return nil
	}
}

// WithDefaultSecretLength sets the Definition.Default value for SettingKeySecretLength.
func WithDefaultSecretLength(length int) SettingOption {
	return func(d *settingDefaults) error {
		if err := ValidateSecretLength(length); err != nil {
			return err
		}
		d.secretLength = length
		return nil
	}
}

// WithDefaultLastUsedTouchInterval sets the Definition.Default value for
// SettingKeyLastUsedTouchInterval (0s disables throttling and updates on every Verify).
func WithDefaultLastUsedTouchInterval(interval time.Duration) SettingOption {
	return func(d *settingDefaults) error {
		if interval < 0 {
			return fmt.Errorf("%w: last_used_touch_interval must not be negative", ErrInvalid)
		}
		d.lastUsedTouchInterval = interval
		return nil
	}
}

// SettingDefinitions returns the platform/settings Definitions for
// SettingKeyPrefix, SettingKeySecretLength, and SettingKeyLastUsedTouchInterval.
// All definitions inherit across Config -> Global -> Tenant -> Enterprise ->
// Organization and disallow LayerUser overrides so end users holding
// settings.write.user cannot weaken tenant API Key policy.
func SettingDefinitions(opts ...SettingOption) ([]settings.Definition, error) {
	d := settingDefaults{
		prefix:                DefaultPrefix,
		secretLength:          DefaultSecretLength,
		lastUsedTouchInterval: defaultLastUsedTouchWindow,
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(&d); err != nil {
			return nil, err
		}
	}
	prefixJSON, _ := json.Marshal(d.prefix)
	lengthJSON := json.RawMessage(strconv.Itoa(d.secretLength))
	touchJSON, _ := json.Marshal(d.lastUsedTouchInterval.String())
	return []settings.Definition{
		{
			Key:               SettingKeyPrefix,
			Default:           prefixJSON,
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "apikeys",
			DisplayName:       "API Key Prefix",
			Description:       "Literal prefix prepended to newly created and rotated API keys (1-32 ASCII characters matching ^[A-Za-z0-9][A-Za-z0-9_-]*$).",
			Validate: func(raw json.RawMessage) error {
				_, err := parsePrefixSetting(raw)
				return err
			},
		},
		{
			Key:               SettingKeySecretLength,
			Default:           lengthJSON,
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "apikeys",
			DisplayName:       "API Key Secret Length",
			Description:       "Length in Base62 characters of the random secret segment for newly created and rotated API keys (30-128).",
			Validate: func(raw json.RawMessage) error {
				_, err := parseSecretLengthSetting(raw)
				return err
			},
		},
		{
			Key:               SettingKeyLastUsedTouchInterval,
			Default:           touchJSON,
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "apikeys",
			DisplayName:       "API Key Last-Used Touch Interval",
			Description:       "Minimum duration between LastUsedAt database updates during Verify (e.g. \"30s\"; \"0s\" updates on every verification).",
			Validate: func(raw json.RawMessage) error {
				_, err := parseTouchIntervalSetting(raw)
				return err
			},
		},
	}, nil
}

// SettingConverters returns ConfigurationProvider value converters for
// SettingKeyPrefix, SettingKeySecretLength, and SettingKeyLastUsedTouchInterval
// so settings.WithConfiguration and settings.WithLockedConfiguration can load
// them from config files, environment variables, or CLI flags with strict validation.
func SettingConverters() map[string]func(string) (json.RawMessage, error) {
	return map[string]func(string) (json.RawMessage, error){
		SettingKeyPrefix: func(raw string) (json.RawMessage, error) {
			if err := ValidatePrefix(raw); err != nil {
				return nil, err
			}
			encoded, _ := json.Marshal(raw)
			return encoded, nil
		},
		SettingKeySecretLength: func(raw string) (json.RawMessage, error) {
			n, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil {
				return nil, fmt.Errorf("%w: invalid secret length %q", ErrInvalid, raw)
			}
			if err := ValidateSecretLength(n); err != nil {
				return nil, err
			}
			return json.RawMessage(strconv.Itoa(n)), nil
		},
		SettingKeyLastUsedTouchInterval: func(raw string) (json.RawMessage, error) {
			d, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil || d < 0 {
				return nil, fmt.Errorf("%w: invalid last_used_touch_interval %q", ErrInvalid, raw)
			}
			encoded, _ := json.Marshal(d.String())
			return encoded, nil
		},
	}
}

func (s *Service) effectiveLastUsedTouchInterval(ctx context.Context, target scope.ScopeRef) time.Duration {
	fallback := s.cfg.LastUsedTouchInterval
	if s.cfg.Settings == nil {
		return fallback
	}
	var (
		res settings.Result
		err error
	)
	if b, ok := scope.Current(ctx); ok && b.Ref == target {
		res, err = s.cfg.Settings.Resolve(ctx, SettingKeyLastUsedTouchInterval)
	} else if tr, ok := s.cfg.Settings.(TenantSettingsResolver); ok {
		res, err = tr.ResolveTenant(ctx, target.TenantID, SettingKeyLastUsedTouchInterval)
	} else {
		return fallback
	}
	if err != nil {
		if errors.Is(err, settings.ErrNotDefined) {
			return fallback
		}
		slog.WarnContext(ctx, "apikey last_used_touch_interval setting resolution failed; falling back to config", "error", err)
		return fallback
	}
	if len(bytes.TrimSpace(res.Value)) == 0 {
		return fallback
	}
	d, perr := parseTouchIntervalSetting(res.Value)
	if perr != nil {
		slog.WarnContext(ctx, "apikey last_used_touch_interval setting invalid; falling back to config", "error", perr)
		return fallback
	}
	return d
}

func parseTouchIntervalSetting(raw json.RawMessage) (time.Duration, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, fmt.Errorf("%w: last_used_touch_interval setting must be a JSON duration string", ErrInvalid)
	}
	var v string
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&v); err != nil {
		return 0, fmt.Errorf("%w: last_used_touch_interval setting must be a JSON duration string", ErrInvalid)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return 0, fmt.Errorf("%w: trailing JSON data in last_used_touch_interval setting", ErrInvalid)
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%w: last_used_touch_interval must be a non-negative duration", ErrInvalid)
	}
	return d, nil
}

func (s *Service) resolveKeyFormat(ctx context.Context) (string, int, error) {
	if s.cfg.Settings == nil {
		return s.cfg.DefaultPrefix, s.cfg.DefaultSecretLength, nil
	}
	pRes, err := s.cfg.Settings.Resolve(ctx, SettingKeyPrefix)
	if err != nil {
		return "", 0, err
	}
	keyPrefix, err := parsePrefixSetting(pRes.Value)
	if err != nil {
		return "", 0, err
	}
	lRes, err := s.cfg.Settings.Resolve(ctx, SettingKeySecretLength)
	if err != nil {
		return "", 0, err
	}
	secretLength, err := parseSecretLengthSetting(lRes.Value)
	if err != nil {
		return "", 0, err
	}
	return keyPrefix, secretLength, nil
}

func parsePrefixSetting(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", fmt.Errorf("%w: prefix setting must be a JSON string", ErrInvalid)
	}
	var v string
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&v); err != nil {
		return "", fmt.Errorf("%w: prefix setting must be a JSON string", ErrInvalid)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return "", fmt.Errorf("%w: trailing JSON data in prefix setting", ErrInvalid)
	}
	if err := ValidatePrefix(v); err != nil {
		return "", err
	}
	return v, nil
}

func parseSecretLengthSetting(raw json.RawMessage) (int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, fmt.Errorf("%w: secret_length setting must be a JSON integer", ErrInvalid)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var tok any
	if err := dec.Decode(&tok); err != nil {
		return 0, fmt.Errorf("%w: secret_length setting must be a JSON integer", ErrInvalid)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return 0, fmt.Errorf("%w: trailing JSON data in secret_length setting", ErrInvalid)
	}
	num, ok := tok.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%w: secret_length setting must be a JSON integer", ErrInvalid)
	}
	n, err := strconv.Atoi(num.String())
	if err != nil {
		return 0, fmt.Errorf("%w: secret_length setting must be a base-10 integer", ErrInvalid)
	}
	if err := ValidateSecretLength(n); err != nil {
		return 0, err
	}
	return n, nil
}
