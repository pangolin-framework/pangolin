// Package mailtemplate provides the Layer 2 mail template management module:
// Scope/Tenant database overrides with kernel/cache epoch invalidation,
// AST/size/trial-render validation inside writable UOWs, preview, test-send
// via a narrow MailSender interface, audit hooks, and permission checks.
package mailtemplate

import (
	"context"
	"errors"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/platform/mail"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
)

var (
	ErrInvalid  = errors.New("MAILTEMPLATE_MODULE_INVALID")
	ErrNotFound = errors.New("MAILTEMPLATE_OVERRIDE_NOT_FOUND")
	ErrConflict = errors.New("MAILTEMPLATE_OVERRIDE_CONFLICT")
)

// OverrideKind distinguishes template overrides from layout overrides.
type OverrideKind string

const (
	KindTemplate OverrideKind = "template"
	KindLayout   OverrideKind = "layout"
)

// MailSender is the narrow outbound mail interface used by SendTest.
// This keeps modules/mailtemplate decoupled from modules/mail.
type MailSender interface {
	Send(ctx context.Context, msg mail.Message) error
}

// OverrideRecord persists one scoped template or layout override for one locale.
type OverrideRecord struct {
	TenantID  string       `json:"tenant_id"`
	ScopeKind string       `json:"scope_kind"`
	ScopeID   string       `json:"scope_id"`
	Kind      OverrideKind `json:"kind"`
	Name      string       `json:"name"`
	Locale    string       `json:"locale"`
	Subject   string       `json:"subject,omitempty"`
	HTMLBody  string       `json:"html_body,omitempty"`
	TextBody  string       `json:"text_body,omitempty"`
	UpdatedBy string       `json:"updated_by,omitempty"`
	Version   int64        `json:"version"`
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
}

// OverrideStore persists scoped template and layout overrides.
type OverrideStore interface {
	Get(ctx context.Context, kind OverrideKind, name, locale string) (OverrideRecord, bool, error)
	Upsert(ctx context.Context, rec OverrideRecord, expectedVersion int64) (OverrideRecord, error)
	Delete(ctx context.Context, kind OverrideKind, name, locale string) error
	ListForName(ctx context.Context, kind OverrideKind, name string) ([]OverrideRecord, error)
}

// TemplateSummary describes one registered template in list responses.
type TemplateSummary struct {
	Name          string   `json:"name"`
	DisplayName   string   `json:"display_name"`
	Description   string   `json:"description"`
	Layout        string   `json:"layout"`
	DefaultLocale string   `json:"default_locale"`
	HasOverride   bool     `json:"has_override"`
	Overrides     []string `json:"override_locales,omitempty"`
}

// TemplateDetail returns effective content, metadata, and active overrides.
type TemplateDetail struct {
	Name              string           `json:"name"`
	DisplayName       string           `json:"display_name"`
	Description       string           `json:"description"`
	Layout            string           `json:"layout"`
	I18nResource      string           `json:"i18n_resource,omitempty"`
	DefaultLocale     string           `json:"default_locale"`
	RequiredVariables []string         `json:"required_variables,omitempty"`
	SampleData        map[string]any   `json:"sample_data,omitempty"`
	EffectiveLocale   string           `json:"effective_locale"`
	EffectiveSource   pmt.SourceLayer  `json:"effective_source"`
	Subject           string           `json:"subject"`
	HTMLBody          string           `json:"html_body"`
	TextBody          string           `json:"text_body"`
	Version           int64            `json:"version"`
	Overrides         []OverrideRecord `json:"overrides,omitempty"`
}

// ListDefinitionsRequest filters and paginates registered template definitions.
type ListDefinitionsRequest struct {
	Search      string
	HasOverride *bool
	Page        paging.PageRequest
}

// UpsertOverrideRequest creates or updates a scoped template or layout override.
type UpsertOverrideRequest struct {
	Kind            OverrideKind `json:"kind"`
	Name            string       `json:"name"`
	Locale          string       `json:"locale"`
	Subject         string       `json:"subject,omitempty"`
	HTMLBody        string       `json:"html_body,omitempty"`
	TextBody        string       `json:"text_body,omitempty"`
	ExpectedVersion int64        `json:"expected_version,omitempty"`
}

// PreviewRequest renders either the effective saved template or an unsaved draft.
type PreviewRequest struct {
	Name     string         `json:"name"`
	Locale   string         `json:"locale,omitempty"`
	Layout   string         `json:"layout,omitempty"`
	Subject  string         `json:"subject,omitempty"`
	HTMLBody string         `json:"html_body,omitempty"`
	TextBody string         `json:"text_body,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
}

// SendTestRequest renders a saved or draft template and sends it via MailSender.
type SendTestRequest struct {
	From     string         `json:"from,omitempty"`
	FromName string         `json:"from_name,omitempty"`
	To       string         `json:"to"`
	Name     string         `json:"name"`
	Locale   string         `json:"locale,omitempty"`
	Layout   string         `json:"layout,omitempty"`
	Subject  string         `json:"subject,omitempty"`
	HTMLBody string         `json:"html_body,omitempty"`
	TextBody string         `json:"text_body,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
}

// AuditEvent captures one template override or test-send audit record.
type AuditEvent struct {
	Action string
	Target string
	Fields map[string]string
}

// AuditRecorder is a narrow hook for recording template changes in platform/audit.
type AuditRecorder interface {
	Record(ctx context.Context, ev AuditEvent) error
}
