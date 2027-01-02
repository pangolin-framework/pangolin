package mail

import (
	"context"
	"encoding/json"
	"fmt"
	netmail "net/mail"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/settings"
)

const (
	SettingSMTPHost           = "mail.smtp.host"
	SettingSMTPPort           = "mail.smtp.port"
	SettingSMTPSecurity       = "mail.smtp.security"
	SettingSMTPAuthType       = "mail.smtp.auth_type"
	SettingSMTPUsername       = "mail.smtp.username"
	SettingSMTPPassword       = "mail.smtp.password"
	SettingAllowInsecureAuth  = "mail.smtp.allow_insecure_auth"
	SettingSMTPTimeoutSeconds = "mail.smtp.timeout_seconds"
	SettingDefaultFromAddress = "mail.default_from_address"
	SettingDefaultFromName    = "mail.default_from_name"
	SettingDefaultReplyTo     = "mail.default_reply_to"
	SettingMaxAttachmentBytes = "mail.max_attachment_bytes"
)

// SettingsView is the safe, redacted view of active mail settings.
// The plaintext SMTP password is never exposed.
type SettingsView struct {
	Host               string            `json:"host"`
	Port               int               `json:"port"`
	Security           mail.SecurityMode `json:"security"`
	AuthType           mail.AuthType     `json:"auth_type"`
	Username           string            `json:"username"`
	HasPassword        bool              `json:"has_password"`
	AllowInsecureAuth  bool              `json:"allow_insecure_auth"`
	TimeoutSeconds     int               `json:"timeout_seconds"`
	DefaultFromAddress string            `json:"default_from_address"`
	DefaultFromName    string            `json:"default_from_name"`
	DefaultReplyTo     string            `json:"default_reply_to"`
	MaxAttachmentBytes int64             `json:"max_attachment_bytes"`
}

// UpdateSettingsInput updates one or more mail settings at the caller's active scope.
// Omitting Password preserves the existing encrypted secret; ClearPassword removes it.
type UpdateSettingsInput struct {
	Host               *string            `json:"host,omitempty"`
	Port               *int               `json:"port,omitempty"`
	Security           *mail.SecurityMode `json:"security,omitempty"`
	AuthType           *mail.AuthType     `json:"auth_type,omitempty"`
	Username           *string            `json:"username,omitempty"`
	Password           *string            `json:"password,omitempty"`
	ClearPassword      bool               `json:"clear_password,omitempty"`
	AllowInsecureAuth  *bool              `json:"allow_insecure_auth,omitempty"`
	TimeoutSeconds     *int               `json:"timeout_seconds,omitempty"`
	DefaultFromAddress *string            `json:"default_from_address,omitempty"`
	DefaultFromName    *string            `json:"default_from_name,omitempty"`
	DefaultReplyTo     *string            `json:"default_reply_to,omitempty"`
	MaxAttachmentBytes *int64             `json:"max_attachment_bytes,omitempty"`
}

// SettingDefinitions returns all 12 runtime setting definitions for modules/mail.
// All settings enforce DisallowUserLayer: true so ordinary users cannot alter
// tenant or scope SMTP policies.
func SettingDefinitions() []settings.Definition {
	mustJSON := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		return b
	}
	validateString := func(noWhitespace bool) func(json.RawMessage) error {
		return func(raw json.RawMessage) error {
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				return fmt.Errorf("%w: must be string", ErrInvalid)
			}
			if strings.ContainsAny(s, "\r\n\x00") {
				return fmt.Errorf("%w: %w", ErrInvalid, mail.ErrHeaderInjection)
			}
			if noWhitespace && strings.ContainsAny(s, " \t") {
				return fmt.Errorf("%w: must not contain whitespace", ErrInvalid)
			}
			return nil
		}
	}
	validateOptionalEmail := func(raw json.RawMessage) error {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return fmt.Errorf("%w: must be string", ErrInvalid)
		}
		if strings.ContainsAny(s, "\r\n\x00") {
			return fmt.Errorf("%w: %w", ErrInvalid, mail.ErrHeaderInjection)
		}
		t := strings.TrimSpace(s)
		if t == "" {
			return nil
		}
		if _, err := netmail.ParseAddress(t); err != nil {
			return fmt.Errorf("%w: invalid email address", ErrInvalid)
		}
		return nil
	}
	return []settings.Definition{
		{
			Key:               SettingSMTPHost,
			Default:           mustJSON(""),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "SMTP Host",
			Description:       "SMTP server hostname or IP address.",
			Validate:          validateString(true),
		},
		{
			Key:               SettingSMTPPort,
			Default:           mustJSON(587),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "SMTP Port",
			Description:       "SMTP server TCP port (1-65535).",
			Validate: func(raw json.RawMessage) error {
				var p int
				if err := json.Unmarshal(raw, &p); err != nil {
					return fmt.Errorf("%w: port must be integer", ErrInvalid)
				}
				if p < 1 || p > 65535 {
					return fmt.Errorf("%w: port must be between 1 and 65535", ErrInvalid)
				}
				return nil
			},
		},
		{
			Key:               SettingSMTPSecurity,
			Default:           mustJSON(string(mail.SecuritySTARTTLS)),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "SMTP Security Mode",
			Description:       "TLS transport mode: none, starttls, or implicit_tls.",
			Validate: func(raw json.RawMessage) error {
				var s string
				if err := json.Unmarshal(raw, &s); err != nil {
					return fmt.Errorf("%w: security must be string", ErrInvalid)
				}
				switch mail.SecurityMode(s) {
				case mail.SecurityNone, mail.SecuritySTARTTLS, mail.SecurityImplicitTLS:
					return nil
				default:
					return fmt.Errorf("%w: invalid security mode %q", ErrInvalid, s)
				}
			},
		},
		{
			Key:               SettingSMTPAuthType,
			Default:           mustJSON(string(mail.AuthNone)),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "SMTP Auth Type",
			Description:       "SMTP authentication mechanism.",
			Validate: func(raw json.RawMessage) error {
				var s string
				if err := json.Unmarshal(raw, &s); err != nil {
					return fmt.Errorf("%w: auth_type must be string", ErrInvalid)
				}
				switch mail.AuthType(s) {
				case mail.AuthNone, mail.AuthAuto, mail.AuthPlain, mail.AuthLogin,
					mail.AuthCRAMMD5, mail.AuthSCRAMSHA1, mail.AuthSCRAMSHA256, mail.AuthXOAUTH2:
					return nil
				default:
					return fmt.Errorf("%w: invalid auth_type %q", ErrInvalid, s)
				}
			},
		},
		{
			Key:               SettingSMTPUsername,
			Default:           mustJSON(""),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "SMTP Username",
			Description:       "Optional SMTP authentication username.",
			Validate:          validateString(false),
		},
		{
			Key:               SettingSMTPPassword,
			Default:           mustJSON(""),
			Inherit:           true,
			DisallowUserLayer: true,
			Encrypted:         true,
			Group:             "mail",
			DisplayName:       "SMTP Password",
			Description:       "Encrypted SMTP authentication password or token.",
			Validate: func(raw json.RawMessage) error {
				var s string
				if err := json.Unmarshal(raw, &s); err != nil {
					return fmt.Errorf("%w: password must be string", ErrInvalid)
				}
				return nil
			},
		},
		{
			Key:               SettingAllowInsecureAuth,
			Default:           mustJSON(false),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "Allow Insecure SMTP Auth",
			Description:       "Explicit opt-in allowing SMTP auth when security mode is none.",
			Validate: func(raw json.RawMessage) error {
				var b bool
				if err := json.Unmarshal(raw, &b); err != nil {
					return fmt.Errorf("%w: allow_insecure_auth must be boolean", ErrInvalid)
				}
				return nil
			},
		},
		{
			Key:               SettingSMTPTimeoutSeconds,
			Default:           mustJSON(15),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "SMTP Timeout (seconds)",
			Description:       "Dial and send timeout in seconds (must be > 0).",
			Validate: func(raw json.RawMessage) error {
				var n int
				if err := json.Unmarshal(raw, &n); err != nil {
					return fmt.Errorf("%w: timeout_seconds must be integer", ErrInvalid)
				}
				if n <= 0 {
					return fmt.Errorf("%w: timeout_seconds must be positive", ErrInvalid)
				}
				return nil
			},
		},
		{
			Key:               SettingDefaultFromAddress,
			Default:           mustJSON(""),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "Default From Address",
			Description:       "Fallback sender email address when Message.From is empty.",
			Validate:          validateOptionalEmail,
		},
		{
			Key:               SettingDefaultFromName,
			Default:           mustJSON(""),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "Default From Name",
			Description:       "Fallback sender display name when Message.FromName is empty.",
			Validate:          validateString(false),
		},
		{
			Key:               SettingDefaultReplyTo,
			Default:           mustJSON(""),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "Default Reply-To Address",
			Description:       "Fallback Reply-To email address when Message.ReplyTo is empty.",
			Validate:          validateOptionalEmail,
		},
		{
			Key:               SettingMaxAttachmentBytes,
			Default:           mustJSON(mail.DefaultMaxAttachmentBytes),
			Inherit:           true,
			DisallowUserLayer: true,
			Group:             "mail",
			DisplayName:       "Max Attachment Bytes",
			Description:       "Maximum cumulative attachment and inline CID size in bytes (must be > 0).",
			Validate: func(raw json.RawMessage) error {
				var n int64
				if err := json.Unmarshal(raw, &n); err != nil {
					return fmt.Errorf("%w: max_attachment_bytes must be integer", ErrInvalid)
				}
				if n <= 0 {
					return fmt.Errorf("%w: max_attachment_bytes must be positive", ErrInvalid)
				}
				return nil
			},
		},
	}
}

type resolvedSettings struct {
	view     SettingsView
	password string
}

func (s *Service) resolveSettings(ctx context.Context) (resolvedSettings, error) {
	if s.settings == nil {
		return resolvedSettings{
			view: SettingsView{
				Port:               587,
				Security:           mail.SecuritySTARTTLS,
				AuthType:           mail.AuthNone,
				TimeoutSeconds:     15,
				MaxAttachmentBytes: s.maxAttachmentBytes,
			},
		}, nil
	}
	getStr := func(key string) (string, error) {
		res, err := s.settings.Resolve(ctx, key)
		if err != nil {
			return "", err
		}
		var v string
		if err := json.Unmarshal(res.Value, &v); err != nil {
			return "", err
		}
		return v, nil
	}
	getInt := func(key string) (int, error) {
		res, err := s.settings.Resolve(ctx, key)
		if err != nil {
			return 0, err
		}
		var v int
		if err := json.Unmarshal(res.Value, &v); err != nil {
			return 0, err
		}
		return v, nil
	}
	getInt64 := func(key string) (int64, error) {
		res, err := s.settings.Resolve(ctx, key)
		if err != nil {
			return 0, err
		}
		var v int64
		if err := json.Unmarshal(res.Value, &v); err != nil {
			return 0, err
		}
		return v, nil
	}
	getBool := func(key string) (bool, error) {
		res, err := s.settings.Resolve(ctx, key)
		if err != nil {
			return false, err
		}
		var v bool
		if err := json.Unmarshal(res.Value, &v); err != nil {
			return false, err
		}
		return v, nil
	}

	host, err := getStr(SettingSMTPHost)
	if err != nil {
		return resolvedSettings{}, err
	}
	port, err := getInt(SettingSMTPPort)
	if err != nil {
		return resolvedSettings{}, err
	}
	sec, err := getStr(SettingSMTPSecurity)
	if err != nil {
		return resolvedSettings{}, err
	}
	authType, err := getStr(SettingSMTPAuthType)
	if err != nil {
		return resolvedSettings{}, err
	}
	user, err := getStr(SettingSMTPUsername)
	if err != nil {
		return resolvedSettings{}, err
	}
	pw, err := getStr(SettingSMTPPassword)
	if err != nil {
		return resolvedSettings{}, err
	}
	insecure, err := getBool(SettingAllowInsecureAuth)
	if err != nil {
		return resolvedSettings{}, err
	}
	timeoutSec, err := getInt(SettingSMTPTimeoutSeconds)
	if err != nil {
		return resolvedSettings{}, err
	}
	fromAddr, err := getStr(SettingDefaultFromAddress)
	if err != nil {
		return resolvedSettings{}, err
	}
	fromName, err := getStr(SettingDefaultFromName)
	if err != nil {
		return resolvedSettings{}, err
	}
	replyTo, err := getStr(SettingDefaultReplyTo)
	if err != nil {
		return resolvedSettings{}, err
	}
	maxAtt, err := getInt64(SettingMaxAttachmentBytes)
	if err != nil {
		return resolvedSettings{}, err
	}
	return resolvedSettings{
		view: SettingsView{
			Host:               host,
			Port:               port,
			Security:           mail.SecurityMode(sec),
			AuthType:           mail.AuthType(authType),
			Username:           user,
			HasPassword:        pw != "",
			AllowInsecureAuth:  insecure,
			TimeoutSeconds:     timeoutSec,
			DefaultFromAddress: fromAddr,
			DefaultFromName:    fromName,
			DefaultReplyTo:     replyTo,
			MaxAttachmentBytes: maxAtt,
		},
		password: pw,
	}, nil
}

func (rs resolvedSettings) transportOptions(clk interface{ Now() time.Time }) mail.TransportOptions {
	var c = sClockUnwrap(clk)
	return mail.TransportOptions{
		Host:               rs.view.Host,
		Port:               rs.view.Port,
		Username:           rs.view.Username,
		Password:           rs.password,
		Security:           rs.view.Security,
		Auth:               rs.view.AuthType,
		Timeout:            time.Duration(rs.view.TimeoutSeconds) * time.Second,
		MaxAttachmentBytes: rs.view.MaxAttachmentBytes,
		AllowInsecureAuth:  rs.view.AllowInsecureAuth,
		Clock:              c,
	}
}
