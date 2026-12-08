package apikey

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/platform/settings"
)

const (
	// SettingKeyPrefix is the platform/settings key governing the literal API Key
	// prefix for new and rotated keys.
	SettingKeyPrefix = "apikeys.prefix"
	// SettingKeySecretLength is the platform/settings key governing the random
	// Base62 secret body length in characters for new and rotated keys.
	SettingKeySecretLength = "apikeys.secret_length"
)

// SettingsResolver resolves scoped setting values for modules/apikey.
// *settings.Service satisfies this interface directly.
type SettingsResolver interface {
	Resolve(ctx context.Context, key string) (settings.Result, error)
}

type settingDefaults struct {
	prefix       string
	secretLength int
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

// SettingDefinitions returns the platform/settings Definitions for
// SettingKeyPrefix and SettingKeySecretLength. Both definitions inherit across
// Config -> Global -> Tenant -> Enterprise -> Organization and disallow
// LayerUser overrides so end users holding settings.write.user cannot weaken
// tenant API Key policy.
func SettingDefinitions(opts ...SettingOption) ([]settings.Definition, error) {
	d := settingDefaults{
		prefix:       DefaultPrefix,
		secretLength: DefaultSecretLength,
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
	}, nil
}

// SettingConverters returns ConfigurationProvider value converters for
// SettingKeyPrefix and SettingKeySecretLength so settings.WithConfiguration
// and settings.WithLockedConfiguration can load both settings from config
// files, environment variables, or CLI flags with strict validation.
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
	}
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
