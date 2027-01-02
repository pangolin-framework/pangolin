package mailtemplate

import (
	"context"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/mail"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const defaultCacheTTL = 5 * time.Minute

// Config configures NewService.
type Config struct {
	Registry         *pmt.Registry
	FS               fs.FS
	I18n             *i18n.Manager
	Store            OverrideStore
	Cache            kcache.Store
	CacheTTL         time.Duration
	Sender           MailSender
	DefaultFrom      string
	DefaultFromName  string
	DefaultLocale    string
	Audit            AuditRecorder
	Clock            clock.Clock
	MaxRenderBytes   int64
	MaxSubjectBytes  int
	MaxTemplateBytes int64
	StrictMissingKey *bool
}

// Service coordinates mail template rendering, scoped DB overrides with
// version-stamped caching, AST/trial-render validation, preview, and test sends.
type Service struct {
	registry         *pmt.Registry
	store            OverrideStore
	cache            kcache.Store
	cacheTTL         time.Duration
	engine           *pmt.Engine
	sender           MailSender
	defaultFrom      string
	defaultFromName  string
	audit            AuditRecorder
	clock            clock.Clock
	maxTemplateBytes int64
}

type overrideContentProvider struct {
	store    OverrideStore
	cache    kcache.Store
	cacheTTL time.Duration
}

func overrideEpochKey(b scope.ScopeBinding, kind OverrideKind, name, locale string) (kcache.Key, error) {
	id := string(kind) + ":" + name + ":" + locale
	return kcache.NewKey("mailtemplate", b.Ref.TenantID, "ovep", b.Ref.Kind+":"+b.Ref.ID+":"+id)
}

func (p *overrideContentProvider) lookup(ctx context.Context, kind OverrideKind, name, locale string) (pmt.Content, bool, error) {
	if p.store == nil {
		return pmt.Content{}, false, nil
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return pmt.Content{}, false, nil
	}
	normLoc := i18n.NormalizeLocale(locale)
	var (
		rec   OverrideRecord
		found bool
	)
	if !kcache.IsNilStore(p.cache) && kcache.BackendOf(p.cache) != "nop" && p.cacheTTL > 0 {
		verKey, err := overrideEpochKey(b, kind, name, normLoc)
		if err != nil {
			return pmt.Content{}, false, err
		}
		entry, err := uow.CacheReadStamped[OverrideRecord](
			ctx, p.cache, verKey,
			func(ver string) (kcache.Key, error) {
				return kcache.NewKey("mailtemplate", b.Ref.TenantID, "ov", b.Ref.Kind+":"+b.Ref.ID+":"+string(kind)+":"+name+":"+normLoc+":"+ver)
			},
			p.cacheTTL, p.cacheTTL,
			func(loadCtx context.Context) (kcache.Entry[OverrideRecord], error) {
				r, ok, err := p.store.Get(loadCtx, kind, name, normLoc)
				if err != nil {
					return kcache.Entry[OverrideRecord]{}, err
				}
				if !ok {
					return kcache.Entry[OverrideRecord]{Found: false}, nil
				}
				return kcache.Entry[OverrideRecord]{Found: true, Value: r}, nil
			},
		)
		if err != nil {
			return pmt.Content{}, false, err
		}
		rec = entry.Value
		found = entry.Found
	} else {
		var err error
		rec, found, err = p.store.Get(ctx, kind, name, normLoc)
		if err != nil {
			return pmt.Content{}, false, err
		}
	}
	if !found {
		return pmt.Content{}, false, nil
	}
	return pmt.Content{
		Subject:  rec.Subject,
		HTMLBody: rec.HTMLBody,
		TextBody: rec.TextBody,
		Locale:   rec.Locale,
		Source:   pmt.SourceOverride,
		Version:  rec.Version,
	}, true, nil
}

func (p *overrideContentProvider) ResolveTemplate(ctx context.Context, name, locale string) (pmt.Content, bool, error) {
	return p.lookup(ctx, KindTemplate, name, locale)
}

func (p *overrideContentProvider) ResolveLayout(ctx context.Context, name, locale string) (pmt.Content, bool, error) {
	return p.lookup(ctx, KindLayout, name, locale)
}

// NewService constructs a mailtemplate management Service from cfg.
func NewService(cfg Config) (*Service, error) {
	if cfg.Registry == nil {
		return nil, fmt.Errorf("%w: registry is required", ErrInvalid)
	}
	if cfg.CacheTTL < 0 {
		return nil, fmt.Errorf("%w: cache TTL must not be negative", ErrInvalid)
	}
	ttl := cfg.CacheTTL
	if ttl == 0 {
		ttl = defaultCacheTTL
	}
	maxTpl := cfg.MaxTemplateBytes
	if maxTpl == 0 {
		maxTpl = pmt.DefaultMaxTemplateBytes
	}
	prov := &overrideContentProvider{
		store:    cfg.Store,
		cache:    kcache.Effective(cfg.Cache),
		cacheTTL: ttl,
	}
	eng, err := pmt.NewEngine(pmt.EngineConfig{
		Registry:         cfg.Registry,
		FS:               cfg.FS,
		I18n:             cfg.I18n,
		Providers:        []pmt.ContentProvider{prov},
		DefaultLocale:    cfg.DefaultLocale,
		MaxRenderBytes:   cfg.MaxRenderBytes,
		MaxSubjectBytes:  cfg.MaxSubjectBytes,
		MaxTemplateBytes: maxTpl,
		StrictMissingKey: cfg.StrictMissingKey,
	})
	if err != nil {
		return nil, err
	}
	return &Service{
		registry:         cfg.Registry,
		store:            cfg.Store,
		cache:            kcache.Effective(cfg.Cache),
		cacheTTL:         ttl,
		engine:           eng,
		sender:           cfg.Sender,
		defaultFrom:      strings.TrimSpace(cfg.DefaultFrom),
		defaultFromName:  strings.TrimSpace(cfg.DefaultFromName),
		audit:            cfg.Audit,
		clock:            clock.Effective(cfg.Clock),
		maxTemplateBytes: maxTpl,
	}, nil
}

// Engine returns the underlying platform/mailtemplate.Engine.
func (s *Service) Engine() *pmt.Engine {
	if s == nil {
		return nil
	}
	return s.engine
}

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

func (s *Service) recordAudit(ctx context.Context, action, target string, fields map[string]string) {
	if s.audit == nil {
		return
	}
	_ = s.audit.Record(ctx, AuditEvent{Action: action, Target: target, Fields: fields})
}

func (s *Service) invalidateOverrideCache(ctx context.Context, b scope.ScopeBinding, kind OverrideKind, name, locale string) {
	if kcache.IsNilStore(s.cache) || kcache.BackendOf(s.cache) == "nop" {
		return
	}
	if key, err := overrideEpochKey(b, kind, name, locale); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, s.cache, key)
	}
}

// Render resolves and renders a registered template using active scope overrides.
func (s *Service) Render(ctx context.Context, req pmt.RenderRequest) (pmt.RenderedMail, error) {
	if s == nil || ctx == nil {
		return pmt.RenderedMail{}, ErrInvalid
	}
	return s.engine.Render(ctx, req)
}

// ListDefinitions returns paginated registered mail template definitions with override flags.
func (s *Service) ListDefinitions(ctx context.Context, auth policy.Authorizer, req ListDefinitionsRequest) (paging.PageResult[TemplateSummary], error) {
	if s == nil || ctx == nil {
		return paging.PageResult[TemplateSummary]{}, ErrInvalid
	}
	if err := policy.Require(ctx, auth, PermissionRead, nil); err != nil {
		return paging.PageResult[TemplateSummary]{}, err
	}
	if _, ok := scope.Current(ctx); !ok {
		return paging.PageResult[TemplateSummary]{}, scope.ErrDenied
	}
	norm, err := (paging.Config{
		AllowedSorts: []string{"name"},
		DefaultSorts: []paging.SortField{{Field: "name"}},
	}).Normalize(req.Page)
	if err != nil {
		return paging.PageResult[TemplateSummary]{}, err
	}
	search := strings.ToLower(strings.TrimSpace(req.Search))
	var items []TemplateSummary
	for _, def := range s.registry.ListDefinitions() {
		if search != "" &&
			!strings.Contains(strings.ToLower(def.Name), search) &&
			!strings.Contains(strings.ToLower(def.DisplayName), search) {
			continue
		}
		var locales []string
		if s.store != nil {
			ovs, err := s.store.ListForName(ctx, KindTemplate, def.Name)
			if err != nil {
				return paging.PageResult[TemplateSummary]{}, err
			}
			for _, o := range ovs {
				locales = append(locales, o.Locale)
			}
			sort.Strings(locales)
		}
		hasOv := len(locales) > 0
		if req.HasOverride != nil && hasOv != *req.HasOverride {
			continue
		}
		items = append(items, TemplateSummary{
			Name:          def.Name,
			DisplayName:   def.DisplayName,
			Description:   def.Description,
			Layout:        def.Layout,
			DefaultLocale: def.DefaultLocale,
			HasOverride:   hasOv,
			Overrides:     locales,
		})
	}
	total := int64(len(items))
	start := norm.Offset
	if norm.UsingCursor() {
		found := false
		for i, it := range items {
			if it.Name == norm.Cursor {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			return paging.PageResult[TemplateSummary]{}, fmt.Errorf("%w: unknown cursor", paging.ErrCursorInvalid)
		}
	}
	if start >= len(items) {
		return paging.PageResult[TemplateSummary]{Items: []TemplateSummary{}, Total: total, Limit: norm.Limit, Offset: start}, nil
	}
	end := min(start+norm.Limit, len(items))
	page := items[start:end]
	hasMore := end < len(items)
	nextCursor := ""
	if hasMore {
		nextCursor = page[len(page)-1].Name
	}
	return paging.PageResult[TemplateSummary]{
		Items:      page,
		Total:      total,
		Limit:      norm.Limit,
		Offset:     start,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// ListLayouts returns all registered mail layout definitions.
func (s *Service) ListLayouts(ctx context.Context, auth policy.Authorizer) ([]pmt.LayoutDefinition, error) {
	if s == nil || ctx == nil {
		return nil, ErrInvalid
	}
	if err := policy.Require(ctx, auth, PermissionRead, nil); err != nil {
		return nil, err
	}
	return s.registry.ListLayouts(), nil
}

// GetTemplate returns metadata, effective content for locale, and scoped overrides for name.
func (s *Service) GetTemplate(ctx context.Context, auth policy.Authorizer, name, locale string) (TemplateDetail, error) {
	if s == nil || ctx == nil {
		return TemplateDetail{}, ErrInvalid
	}
	if err := policy.Require(ctx, auth, PermissionRead, nil); err != nil {
		return TemplateDetail{}, err
	}
	if _, ok := scope.Current(ctx); !ok {
		return TemplateDetail{}, scope.ErrDenied
	}
	def, ok := s.registry.Definition(name)
	if !ok {
		return TemplateDetail{}, fmt.Errorf("%w: template %q", pmt.ErrNotFound, name)
	}
	content, err := s.engine.ResolveContent(ctx, name, locale)
	if err != nil {
		return TemplateDetail{}, err
	}
	var ovs []OverrideRecord
	if s.store != nil {
		ovs, err = s.store.ListForName(ctx, KindTemplate, name)
		if err != nil {
			return TemplateDetail{}, err
		}
	}
	return TemplateDetail{
		Name:              def.Name,
		DisplayName:       def.DisplayName,
		Description:       def.Description,
		Layout:            def.Layout,
		I18nResource:      def.I18nResource,
		DefaultLocale:     def.DefaultLocale,
		RequiredVariables: def.RequiredVariables,
		SampleData:        def.SampleData,
		EffectiveLocale:   content.Locale,
		EffectiveSource:   content.Source,
		Subject:           content.Subject,
		HTMLBody:          content.HTMLBody,
		TextBody:          content.TextBody,
		Version:           content.Version,
		Overrides:         ovs,
	}, nil
}

// GetLayout returns metadata and effective content for a registered layout.
func (s *Service) GetLayout(ctx context.Context, auth policy.Authorizer, name, locale string) (pmt.Content, error) {
	if s == nil || ctx == nil {
		return pmt.Content{}, ErrInvalid
	}
	if err := policy.Require(ctx, auth, PermissionRead, nil); err != nil {
		return pmt.Content{}, err
	}
	if _, ok := scope.Current(ctx); !ok {
		return pmt.Content{}, scope.ErrDenied
	}
	return s.engine.ResolveLayoutContent(ctx, name, locale)
}

// UpsertOverride validates and persists a scoped template or layout override
// inside an active writable UOW, invalidating cache after commit.
func (s *Service) UpsertOverride(ctx context.Context, auth policy.Authorizer, req UpsertOverrideRequest) (OverrideRecord, error) {
	if s == nil || ctx == nil {
		return OverrideRecord{}, ErrInvalid
	}
	if s.store == nil {
		return OverrideRecord{}, fmt.Errorf("%w: override store not configured", ErrInvalid)
	}
	if err := policy.Require(ctx, auth, PermissionWrite, nil); err != nil {
		return OverrideRecord{}, err
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return OverrideRecord{}, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return OverrideRecord{}, err
	}
	name := strings.TrimSpace(req.Name)
	locale := i18n.NormalizeLocale(req.Locale)
	if !pmt.ValidName(name) || locale == "" {
		return OverrideRecord{}, fmt.Errorf("%w: valid name and locale required", ErrInvalid)
	}
	switch req.Kind {
	case KindTemplate:
		def, exists := s.registry.Definition(name)
		if !exists {
			return OverrideRecord{}, fmt.Errorf("%w: template %q", pmt.ErrNotFound, name)
		}
		if err := pmt.ValidateTemplateSource(req.Subject, req.HTMLBody, req.TextBody, s.maxTemplateBytes); err != nil {
			return OverrideRecord{}, err
		}
		if len(def.SampleData) > 0 {
			if _, err := s.engine.RenderCustom(ctx, pmt.RenderCustomRequest{
				Subject:      req.Subject,
				HTMLBody:     req.HTMLBody,
				TextBody:     req.TextBody,
				Locale:       locale,
				Layout:       def.Layout,
				I18nResource: def.I18nResource,
				Data:         def.SampleData,
			}); err != nil {
				return OverrideRecord{}, err
			}
		}
	case KindLayout:
		if _, exists := s.registry.Layout(name); !exists {
			return OverrideRecord{}, fmt.Errorf("%w: layout %q", pmt.ErrNotFound, name)
		}
		if err := pmt.ValidateLayoutSource(req.HTMLBody, req.TextBody, s.maxTemplateBytes); err != nil {
			return OverrideRecord{}, err
		}
	default:
		return OverrideRecord{}, fmt.Errorf("%w: invalid override kind %q", ErrInvalid, req.Kind)
	}

	now := s.now()
	rec := OverrideRecord{
		TenantID:  b.Ref.TenantID,
		ScopeKind: b.Ref.Kind,
		ScopeID:   b.Ref.ID,
		Kind:      req.Kind,
		Name:      name,
		Locale:    locale,
		Subject:   req.Subject,
		HTMLBody:  req.HTMLBody,
		TextBody:  req.TextBody,
		UpdatedBy: b.Principal.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	saved, err := s.store.Upsert(ctx, rec, req.ExpectedVersion)
	if err != nil {
		return OverrideRecord{}, err
	}
	s.invalidateOverrideCache(ctx, b, req.Kind, name, locale)
	s.recordAudit(ctx, "mailtemplate.override.upserted", string(req.Kind)+":"+name+":"+locale, map[string]string{
		"version": fmt.Sprintf("%d", saved.Version),
	})
	return saved, nil
}

// DeleteOverride removes a scoped override inside an active writable UOW and
// invalidates cache after commit.
func (s *Service) DeleteOverride(ctx context.Context, auth policy.Authorizer, kind OverrideKind, name, locale string) error {
	if s == nil || ctx == nil {
		return ErrInvalid
	}
	if s.store == nil {
		return fmt.Errorf("%w: override store not configured", ErrInvalid)
	}
	if err := policy.Require(ctx, auth, PermissionWrite, nil); err != nil {
		return err
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	if kind != KindTemplate && kind != KindLayout {
		return ErrInvalid
	}
	normLoc := i18n.NormalizeLocale(locale)
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" || normLoc == "" {
		return ErrInvalid
	}
	if err := s.store.Delete(ctx, kind, trimmedName, normLoc); err != nil {
		return err
	}
	s.invalidateOverrideCache(ctx, b, kind, trimmedName, normLoc)
	s.recordAudit(ctx, "mailtemplate.override.deleted", string(kind)+":"+trimmedName+":"+normLoc, nil)
	return nil
}

// Preview renders a saved template or unsaved draft content without sending.
func (s *Service) Preview(ctx context.Context, auth policy.Authorizer, req PreviewRequest) (pmt.RenderedMail, error) {
	if s == nil || ctx == nil {
		return pmt.RenderedMail{}, ErrInvalid
	}
	if err := policy.Require(ctx, auth, PermissionPreview, nil); err != nil {
		return pmt.RenderedMail{}, err
	}
	if _, ok := scope.Current(ctx); !ok {
		return pmt.RenderedMail{}, scope.ErrDenied
	}
	def, ok := s.registry.Definition(req.Name)
	if !ok {
		return pmt.RenderedMail{}, fmt.Errorf("%w: template %q", pmt.ErrNotFound, req.Name)
	}
	data := req.Data
	if data == nil {
		data = def.SampleData
	}
	hasDraft := req.Subject != "" || req.HTMLBody != "" || req.TextBody != ""
	if hasDraft {
		layout := req.Layout
		if layout == "" {
			layout = def.Layout
		}
		return s.engine.RenderCustom(ctx, pmt.RenderCustomRequest{
			Subject:      req.Subject,
			HTMLBody:     req.HTMLBody,
			TextBody:     req.TextBody,
			Locale:       req.Locale,
			Layout:       layout,
			I18nResource: def.I18nResource,
			Data:         data,
		})
	}
	return s.engine.Render(ctx, pmt.RenderRequest{
		Name:   req.Name,
		Locale: req.Locale,
		Layout: req.Layout,
		Data:   data,
	})
}

// SendTest renders a saved or draft template and delivers it via MailSender.
func (s *Service) SendTest(ctx context.Context, auth policy.Authorizer, req SendTestRequest) (pmt.RenderedMail, error) {
	if s == nil || ctx == nil {
		return pmt.RenderedMail{}, ErrInvalid
	}
	if err := policy.Require(ctx, auth, PermissionTestSend, nil); err != nil {
		return pmt.RenderedMail{}, err
	}
	if s.sender == nil {
		return pmt.RenderedMail{}, fmt.Errorf("%w: no MailSender configured", mail.ErrTransportUnavailable)
	}
	if strings.TrimSpace(req.To) == "" {
		return pmt.RenderedMail{}, fmt.Errorf("%w: recipient required", ErrInvalid)
	}
	from := strings.TrimSpace(req.From)
	if from == "" {
		from = s.defaultFrom
	}
	fromName := strings.TrimSpace(req.FromName)
	if fromName == "" {
		fromName = s.defaultFromName
	}
	def, ok := s.registry.Definition(req.Name)
	if !ok {
		return pmt.RenderedMail{}, fmt.Errorf("%w: template %q", pmt.ErrNotFound, req.Name)
	}
	data := req.Data
	if data == nil {
		data = def.SampleData
	}
	var (
		rendered pmt.RenderedMail
		err      error
	)
	if req.Subject != "" || req.HTMLBody != "" || req.TextBody != "" {
		layout := req.Layout
		if layout == "" {
			layout = def.Layout
		}
		rendered, err = s.engine.RenderCustom(ctx, pmt.RenderCustomRequest{
			Subject:      req.Subject,
			HTMLBody:     req.HTMLBody,
			TextBody:     req.TextBody,
			Locale:       req.Locale,
			Layout:       layout,
			I18nResource: def.I18nResource,
			Data:         data,
		})
	} else {
		rendered, err = s.engine.Render(ctx, pmt.RenderRequest{
			Name:   req.Name,
			Locale: req.Locale,
			Layout: req.Layout,
			Data:   data,
		})
	}
	if err != nil {
		return pmt.RenderedMail{}, err
	}
	msg := rendered.ToMessage(mail.Message{
		From:     from,
		FromName: fromName,
		To:       []string{strings.TrimSpace(req.To)},
	})
	if err := s.sender.Send(ctx, msg); err != nil {
		return rendered, err
	}
	s.recordAudit(ctx, "mailtemplate.test.sent", req.Name, map[string]string{
		"to":     strings.TrimSpace(req.To),
		"locale": rendered.Locale,
	})
	return rendered, nil
}
