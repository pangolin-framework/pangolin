// Package mailtemplate provides a mail-specific template engine built on
// kernel/vfs, platform/i18n, and platform/mail. It natively models Subject,
// HTML (auto-escaped html/template), Text (text/template), and reusable mail
// layouts (including standard.layout), with strict AST safety validation,
// bounded output buffers, and pluggable ContentProviders for Layer 2 DB
// overrides.
package mailtemplate

import (
	"context"
	"errors"
	"time"

	"github.com/pangolin-framework/pangolin/platform/mail"
)

const (
	// StandardLayoutName is the built-in responsive mail layout name registered by default.
	StandardLayoutName = "standard.layout"

	// DefaultMaxRenderBytes bounds rendered HTML and text bodies (1 MiB).
	DefaultMaxRenderBytes int64 = 1 << 20
	// DefaultMaxSubjectBytes bounds rendered subjects (RFC 5322 line limit).
	DefaultMaxSubjectBytes = 998
	// DefaultMaxTemplateBytes bounds each template source field (256 KiB).
	DefaultMaxTemplateBytes int64 = 256 << 10
)

var (
	// ErrInvalid indicates invalid registry, engine, request, or template identifier.
	ErrInvalid = errors.New("MAILTEMPLATE_INVALID")
	// ErrNotFound indicates a requested template or layout is not registered or has no content.
	ErrNotFound = errors.New("MAILTEMPLATE_NOT_FOUND")
	// ErrCompileFailed indicates template parsing failed.
	ErrCompileFailed = errors.New("MAILTEMPLATE_COMPILE_FAILED")
	// ErrRenderFailed indicates template execution failed or panicked.
	ErrRenderFailed = errors.New("MAILTEMPLATE_RENDER_FAILED")
	// ErrRenderLimitExceeded indicates rendered output exceeded MaxRenderBytes or MaxSubjectBytes.
	ErrRenderLimitExceeded = errors.New("MAILTEMPLATE_RENDER_LIMIT_EXCEEDED")
	// ErrTemplateTooLarge indicates template source exceeded MaxTemplateBytes.
	ErrTemplateTooLarge = errors.New("MAILTEMPLATE_TEMPLATE_TOO_LARGE")
	// ErrUnsafeTemplate indicates forbidden template directives (define/block/template).
	ErrUnsafeTemplate = errors.New("MAILTEMPLATE_UNSAFE_TEMPLATE")
)

// SourceLayer identifies where effective template or layout content originated.
type SourceLayer string

const (
	SourceOverride SourceLayer = "override"
	SourceVFS      SourceLayer = "vfs"
	SourceInline   SourceLayer = "inline"
)

// LayoutDefinition declares a reusable mail wrapper layout.
type LayoutDefinition struct {
	Name          string
	DisplayName   string
	Description   string
	VirtualPath   string // Base path in io/fs.FS without extension (e.g. "mail/layouts/standard")
	DefaultLocale string
	DefaultHTML   string
	DefaultText   string
}

// Definition declares one mail template with Subject, HTML, and Text content.
type Definition struct {
	Name              string
	DisplayName       string
	Description       string
	Layout            string // Optional LayoutDefinition name (e.g. StandardLayoutName)
	VirtualPath       string // Base path in io/fs.FS without extension (e.g. "mail/templates/welcome")
	I18nResource      string // Optional platform/i18n resource name for L() helper
	DefaultLocale     string
	DefaultSubject    string
	DefaultHTML       string
	DefaultText       string
	RequiredVariables []string
	SampleData        map[string]any
}

// Content holds resolved raw template or layout text and its provenance.
type Content struct {
	Subject  string
	HTMLBody string
	TextBody string
	Locale   string
	Source   SourceLayer
	Version  int64
}

// ContentProvider supplies override template/layout content ahead of VFS and inline defaults.
// Implementations return (Content{}, false, nil) when no override matches.
type ContentProvider interface {
	ResolveTemplate(ctx context.Context, name, locale string) (Content, bool, error)
	ResolveLayout(ctx context.Context, name, locale string) (Content, bool, error)
}

// RenderRequest requests rendering of a registered template.
type RenderRequest struct {
	Name   string
	Locale string
	Data   map[string]any
	// Layout overrides the definition's configured layout when non-empty.
	// Use "-" to explicitly disable layout wrapping for this render.
	Layout string
	// Timezone optionally overrides the i18n context timezone for FormatTime.
	Timezone *time.Location
}

// RenderCustomRequest requests rendering of unsaved draft template content (e.g. preview or test send).
type RenderCustomRequest struct {
	Subject      string
	HTMLBody     string
	TextBody     string
	Locale       string
	Layout       string
	I18nResource string
	Data         map[string]any
	Timezone     *time.Location
}

// RenderedMail holds the rendered, sanitized email parts ready to build a mail.Message.
type RenderedMail struct {
	Subject      string
	HTMLBody     string
	TextBody     string
	Locale       string
	Source       SourceLayer
	Layout       string
	LayoutSource SourceLayer
}

// ToMessage merges rendered Subject, HTMLBody, and TextBody onto base.
func (r RenderedMail) ToMessage(base mail.Message) mail.Message {
	base.Subject = r.Subject
	base.HTMLBody = r.HTMLBody
	base.TextBody = r.TextBody
	return base
}
