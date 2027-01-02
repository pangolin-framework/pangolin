package mail

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func sClockUnwrap(c interface{ Now() time.Time }) clock.Clock {
	if clk, ok := c.(clock.Clock); ok {
		return clk
	}
	return nil
}

// Config configures NewService.
//
// SMTP transport strictly flows through TransportFactory (platform/mail/gomail).
// Legacy net/smtp SMTPMailer is never instantiated here.
type Config struct {
	Store                 DeliveryStore
	Settings              *settings.Service
	TransportFactory      mail.TransportFactory
	StaticMailer          mail.Mailer
	Jobs                  JobEnqueuer
	UOW                   uow.UnitOfWorkManager
	Audit                 AuditRecorder
	Clock                 clock.Clock
	MaxAttachmentBytes    int64
	MaxQueuedPayloadBytes int
	DefaultJobDeadline    time.Duration
}

// Service coordinates mail delivery, encrypted SMTP settings, transactional
// job queueing, delivery metadata tracking, and test sends.
type Service struct {
	store                 DeliveryStore
	settings              *settings.Service
	factory               mail.TransportFactory
	staticMailer          mail.Mailer
	jobs                  JobEnqueuer
	uow                   uow.UnitOfWorkManager
	audit                 AuditRecorder
	clock                 clock.Clock
	maxAttachmentBytes    int64
	maxQueuedPayloadBytes int
	defaultJobDeadline    time.Duration
}

// NewService constructs a mail management Service from cfg.
func NewService(cfg Config) (*Service, error) {
	maxAtt := cfg.MaxAttachmentBytes
	if maxAtt < 0 {
		return nil, fmt.Errorf("%w: negative max attachment bytes", ErrInvalid)
	}
	if maxAtt == 0 {
		maxAtt = mail.DefaultMaxAttachmentBytes
	}
	maxPayload := cfg.MaxQueuedPayloadBytes
	if maxPayload < 0 {
		return nil, fmt.Errorf("%w: negative max queued payload bytes", ErrInvalid)
	}
	if maxPayload == 0 {
		maxPayload = DefaultMaxQueuedPayloadBytes
	}
	deadline := cfg.DefaultJobDeadline
	if deadline < 0 {
		return nil, fmt.Errorf("%w: negative default job deadline", ErrInvalid)
	}
	if deadline == 0 {
		deadline = 24 * time.Hour
	}
	return &Service{
		store:                 cfg.Store,
		settings:              cfg.Settings,
		factory:               cfg.TransportFactory,
		staticMailer:          cfg.StaticMailer,
		jobs:                  cfg.Jobs,
		uow:                   cfg.UOW,
		audit:                 cfg.Audit,
		clock:                 clock.Effective(cfg.Clock),
		maxAttachmentBytes:    maxAtt,
		maxQueuedPayloadBytes: maxPayload,
		defaultJobDeadline:    deadline,
	}, nil
}

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

func (s *Service) applyDefaults(msg mail.Message, rs resolvedSettings) mail.Message {
	if strings.TrimSpace(msg.From) == "" {
		msg.From = rs.view.DefaultFromAddress
	}
	if strings.TrimSpace(msg.FromName) == "" {
		msg.FromName = rs.view.DefaultFromName
	}
	if strings.TrimSpace(msg.ReplyTo) == "" {
		msg.ReplyTo = rs.view.DefaultReplyTo
	}
	return msg
}

func (s *Service) maxBytes(rs resolvedSettings) int64 {
	if rs.view.MaxAttachmentBytes > 0 {
		return rs.view.MaxAttachmentBytes
	}
	return s.maxAttachmentBytes
}

func (s *Service) resolveMailer(rs resolvedSettings) (mail.Mailer, error) {
	if s.staticMailer != nil {
		return s.staticMailer, nil
	}
	if s.factory == nil {
		return nil, fmt.Errorf("%w: no TransportFactory configured (wire platform/mail/gomail)", mail.ErrTransportUnavailable)
	}
	opts := rs.transportOptions(s.clock)
	if err := opts.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", mail.ErrTransportUnavailable, err)
	}
	return s.factory.NewMailer(opts)
}

func collectRecipients(msg mail.Message) []string {
	out := make([]string, 0, len(msg.To)+len(msg.CC)+len(msg.BCC))
	out = append(out, msg.To...)
	out = append(out, msg.CC...)
	out = append(out, msg.BCC...)
	return out
}

func redactError(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, mail.ErrHeaderInjection):
		return mail.ErrHeaderInjection.Error()
	case errors.Is(err, mail.ErrTooLarge):
		return mail.ErrTooLarge.Error()
	case errors.Is(err, mail.ErrTransportUnavailable):
		return mail.ErrTransportUnavailable.Error()
	case errors.Is(err, mail.ErrInvalid):
		return mail.ErrInvalid.Error()
	default:
		return mail.ErrSendFailed.Error()
	}
}

func (s *Service) recordAudit(ctx context.Context, action, target string, fields map[string]string) {
	if s.audit == nil {
		return
	}
	_ = s.audit.Record(ctx, AuditEvent{Action: action, Target: target, Fields: fields})
}

// Send validates and sends msg immediately through the configured TransportFactory
// (or StaticMailer), recording metadata-only DeliveryRecord when Store is wired.
// SMTP network I/O fails closed with mail.ErrTransportUnavailable when no
// TransportFactory or valid SMTP settings exist.
func (s *Service) Send(ctx context.Context, msg mail.Message) (DeliveryRecord, error) {
	if s == nil || ctx == nil {
		return DeliveryRecord{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return DeliveryRecord{}, err
	}
	rs, err := s.resolveSettings(ctx)
	if err != nil {
		return DeliveryRecord{}, err
	}
	msg = s.applyDefaults(msg, rs)
	if err := mail.Validate(msg, s.maxBytes(rs)); err != nil {
		return DeliveryRecord{}, err
	}
	b, hasScope := scope.Current(ctx)
	if s.store != nil && !hasScope {
		return DeliveryRecord{}, scope.ErrDenied
	}
	if s.store != nil && msg.IdempotencyKey != "" {
		if existing, found, err := s.store.GetByIdempotencyKey(ctx, msg.IdempotencyKey); err != nil {
			return DeliveryRecord{}, err
		} else if found && existing.Status == StatusSent {
			return existing, nil
		}
	}
	mailer, err := s.resolveMailer(rs)
	if err != nil {
		return DeliveryRecord{}, err
	}

	var rec DeliveryRecord
	now := s.now()
	if s.store != nil {
		rec = DeliveryRecord{
			ID:             "ml_" + rand.Text(),
			TenantID:       b.Ref.TenantID,
			ScopeKind:      b.Ref.Kind,
			ScopeID:        b.Ref.ID,
			IdempotencyKey: strings.TrimSpace(msg.IdempotencyKey),
			Status:         StatusSending,
			FromAddress:    strings.TrimSpace(msg.From),
			Recipients:     collectRecipients(msg),
			Subject:        msg.Subject,
			AttemptCount:   1,
			CreatedBy:      b.Principal.ID,
			Version:        1,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		var created bool
		rec, created, err = s.store.Create(ctx, rec)
		if err != nil {
			return DeliveryRecord{}, err
		}
		if !created && rec.Status == StatusSent {
			return rec, nil
		}
	}

	sendErr := mailer.Send(ctx, msg)
	finished := s.now()
	if sendErr != nil {
		if s.store != nil {
			_, _ = s.store.UpdateState(ctx, rec.ID, rec.Version, StatusFailed, rec.AttemptCount, redactError(sendErr), nil)
		}
		return rec, sendErr
	}
	if s.store != nil {
		rec, err = s.store.UpdateState(ctx, rec.ID, rec.Version, StatusSent, rec.AttemptCount, "", &finished)
		if err != nil {
			return rec, err
		}
	}
	return rec, nil
}

type queuedPayload struct {
	DeliveryID string       `json:"delivery_id"`
	Message    mail.Message `json:"message"`
}

// Enqueue atomically creates a queued DeliveryRecord and enqueues a platform/jobs
// job strictly inside the caller's active writable UOW transaction.
func (s *Service) Enqueue(ctx context.Context, req EnqueueRequest) (DeliveryRecord, error) {
	if s == nil || ctx == nil {
		return DeliveryRecord{}, ErrInvalid
	}
	if s.store == nil || s.jobs == nil {
		return DeliveryRecord{}, fmt.Errorf("%w: store and job enqueuer required for Enqueue", ErrInvalid)
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return DeliveryRecord{}, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return DeliveryRecord{}, err
	}
	rs, err := s.resolveSettings(ctx)
	if err != nil {
		return DeliveryRecord{}, err
	}
	msg := s.applyDefaults(req.Message, rs)
	if err := mail.Validate(msg, s.maxBytes(rs)); err != nil {
		return DeliveryRecord{}, err
	}
	now := s.now()
	dueAt := req.DueAt
	if dueAt.IsZero() {
		dueAt = now
	}
	deadline := req.Deadline
	if deadline.IsZero() {
		deadline = dueAt.Add(s.defaultJobDeadline)
	}
	if !deadline.After(dueAt) {
		return DeliveryRecord{}, fmt.Errorf("%w: deadline must be after due_at", ErrInvalid)
	}

	deliveryID := "ml_" + rand.Text()
	jobID := "mljob_" + deliveryID
	rec := DeliveryRecord{
		ID:             deliveryID,
		TenantID:       b.Ref.TenantID,
		ScopeKind:      b.Ref.Kind,
		ScopeID:        b.Ref.ID,
		IdempotencyKey: strings.TrimSpace(msg.IdempotencyKey),
		Status:         StatusQueued,
		FromAddress:    strings.TrimSpace(msg.From),
		Recipients:     collectRecipients(msg),
		Subject:        msg.Subject,
		AttemptCount:   0,
		JobID:          jobID,
		CreatedBy:      b.Principal.ID,
		Version:        1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	payloadBytes, err := json.Marshal(queuedPayload{DeliveryID: deliveryID, Message: msg})
	if err != nil {
		return DeliveryRecord{}, err
	}
	if len(payloadBytes) > s.maxQueuedPayloadBytes {
		return DeliveryRecord{}, fmt.Errorf("%w: payload %d exceeds %d bytes", ErrPayloadTooLarge, len(payloadBytes), s.maxQueuedPayloadBytes)
	}

	stored, created, err := s.store.Create(ctx, rec)
	if err != nil {
		return DeliveryRecord{}, err
	}
	if !created {
		return stored, nil
	}

	job := jobs.Job{
		ID:       jobID,
		Type:     JobTypeSendMail,
		Version:  JobVersionSendMail,
		Owner:    b.Ref,
		Actor:    b.Principal,
		Payload:  payloadBytes,
		DueAt:    dueAt,
		Deadline: deadline,
	}
	if err := s.jobs.Enqueue(ctx, job); err != nil {
		return DeliveryRecord{}, err
	}
	return stored, nil
}

// JobDefinition returns the platform/jobs.Definition for JobTypeSendMail.
// The handler intentionally performs SMTP network I/O OUTSIDE any DB transaction,
// using short UOWs (when Config.UOW is set) only for metadata state transitions.
func (s *Service) JobDefinition() jobs.Definition {
	return jobs.Definition{
		Type:    JobTypeSendMail,
		Version: JobVersionSendMail,
		Validate: func(raw json.RawMessage) error {
			var p queuedPayload
			if err := json.Unmarshal(raw, &p); err != nil {
				return err
			}
			if strings.TrimSpace(p.DeliveryID) == "" {
				return fmt.Errorf("%w: missing delivery_id", ErrInvalid)
			}
			return mail.Validate(p.Message, s.maxAttachmentBytes)
		},
		Handle: func(ctx context.Context, j jobs.Job) error {
			var p queuedPayload
			if err := json.Unmarshal(j.Payload, &p); err != nil {
				return err
			}
			return s.handleQueuedDelivery(ctx, p)
		},
	}
}

func (s *Service) runShortUOW(ctx context.Context, write bool, fn func(context.Context) error) error {
	if s.uow == nil {
		return fn(ctx)
	}
	mode := uow.ReadOnly
	if write {
		mode = uow.ReadWrite
	}
	return s.uow.Within(ctx, uow.Options{Mode: mode, Transaction: uow.Transactional, Propagation: uow.RequiresNew}, fn)
}

func (s *Service) handleQueuedDelivery(ctx context.Context, p queuedPayload) error {
	if s.store == nil {
		return fmt.Errorf("%w: store required for queued job", ErrInvalid)
	}
	var (
		rec DeliveryRecord
		rs  resolvedSettings
	)
	if err := s.runShortUOW(ctx, true, func(txCtx context.Context) error {
		var err error
		rec, err = s.store.GetByID(txCtx, p.DeliveryID)
		if err != nil {
			return err
		}
		if rec.Status == StatusSent {
			return nil
		}
		rs, err = s.resolveSettings(txCtx)
		if err != nil {
			return err
		}
		rec, err = s.store.UpdateState(txCtx, rec.ID, rec.Version, StatusSending, rec.AttemptCount+1, "", nil)
		return err
	}); err != nil {
		return err
	}
	if rec.Status == StatusSent {
		return nil
	}
	msg := s.applyDefaults(p.Message, rs)
	if err := mail.Validate(msg, s.maxBytes(rs)); err != nil {
		_ = s.runShortUOW(ctx, true, func(txCtx context.Context) error {
			_, uErr := s.store.UpdateState(txCtx, rec.ID, rec.Version, StatusFailed, rec.AttemptCount, redactError(err), nil)
			return uErr
		})
		return err
	}
	mailer, err := s.resolveMailer(rs)
	if err != nil {
		_ = s.runShortUOW(ctx, true, func(txCtx context.Context) error {
			_, uErr := s.store.UpdateState(txCtx, rec.ID, rec.Version, StatusFailed, rec.AttemptCount, redactError(err), nil)
			return uErr
		})
		return err
	}
	// SMTP network I/O runs strictly OUTSIDE any DB transaction.
	sendErr := mailer.Send(ctx, msg)
	finished := s.now()
	if sendErr != nil {
		_ = s.runShortUOW(ctx, true, func(txCtx context.Context) error {
			_, uErr := s.store.UpdateState(txCtx, rec.ID, rec.Version, StatusFailed, rec.AttemptCount, redactError(sendErr), nil)
			return uErr
		})
		return sendErr
	}
	return s.runShortUOW(ctx, true, func(txCtx context.Context) error {
		_, uErr := s.store.UpdateState(txCtx, rec.ID, rec.Version, StatusSent, rec.AttemptCount, "", &finished)
		return uErr
	})
}

// GetSettings returns the redacted active mail settings for the caller's scope.
func (s *Service) GetSettings(ctx context.Context, auth policy.Authorizer) (SettingsView, error) {
	if s == nil || ctx == nil {
		return SettingsView{}, ErrInvalid
	}
	if err := policy.Require(ctx, auth, PermissionSettingsRead, nil); err != nil {
		return SettingsView{}, err
	}
	rs, err := s.resolveSettings(ctx)
	if err != nil {
		return SettingsView{}, err
	}
	return rs.view, nil
}

// UpdateSettings updates mail settings at the caller's scope (never logging secrets)
// and records an audit event.
func (s *Service) UpdateSettings(ctx context.Context, auth policy.Authorizer, in UpdateSettingsInput) (SettingsView, error) {
	if s == nil || ctx == nil {
		return SettingsView{}, ErrInvalid
	}
	if s.settings == nil {
		return SettingsView{}, fmt.Errorf("%w: settings.Service not configured", ErrInvalid)
	}
	if err := policy.Require(ctx, auth, PermissionSettingsWrite, nil); err != nil {
		return SettingsView{}, err
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return SettingsView{}, scope.ErrDenied
	}
	layerName := settings.LayerName(b.Ref.Kind)
	if b.Ref.Kind == "org.enterprise" {
		layerName = settings.LayerEnterprise
	} else if b.Ref.Kind == "org.organization" {
		layerName = settings.LayerOrganization
	}
	scopedAuth := mailSettingsAuthorizer{inner: auth, targetScope: b.Ref}
	putVal := func(key string, val any) error {
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		_, err = s.settings.UpdateLayer(ctx, scopedAuth, layerName, key, raw)
		return err
	}
	var updatedKeys []string
	if in.Host != nil {
		if err := putVal(SettingSMTPHost, *in.Host); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingSMTPHost)
	}
	if in.Port != nil {
		if err := putVal(SettingSMTPPort, *in.Port); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingSMTPPort)
	}
	if in.Security != nil {
		if err := putVal(SettingSMTPSecurity, string(*in.Security)); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingSMTPSecurity)
	}
	if in.AuthType != nil {
		if err := putVal(SettingSMTPAuthType, string(*in.AuthType)); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingSMTPAuthType)
	}
	if in.Username != nil {
		if err := putVal(SettingSMTPUsername, *in.Username); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingSMTPUsername)
	}
	if in.ClearPassword {
		if err := putVal(SettingSMTPPassword, ""); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingSMTPPassword)
	} else if in.Password != nil {
		if err := putVal(SettingSMTPPassword, *in.Password); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingSMTPPassword)
	}
	if in.AllowInsecureAuth != nil {
		if err := putVal(SettingAllowInsecureAuth, *in.AllowInsecureAuth); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingAllowInsecureAuth)
	}
	if in.TimeoutSeconds != nil {
		if err := putVal(SettingSMTPTimeoutSeconds, *in.TimeoutSeconds); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingSMTPTimeoutSeconds)
	}
	if in.DefaultFromAddress != nil {
		if err := putVal(SettingDefaultFromAddress, *in.DefaultFromAddress); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingDefaultFromAddress)
	}
	if in.DefaultFromName != nil {
		if err := putVal(SettingDefaultFromName, *in.DefaultFromName); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingDefaultFromName)
	}
	if in.DefaultReplyTo != nil {
		if err := putVal(SettingDefaultReplyTo, *in.DefaultReplyTo); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingDefaultReplyTo)
	}
	if in.MaxAttachmentBytes != nil {
		if err := putVal(SettingMaxAttachmentBytes, *in.MaxAttachmentBytes); err != nil {
			return SettingsView{}, err
		}
		updatedKeys = append(updatedKeys, SettingMaxAttachmentBytes)
	}
	slices.Sort(updatedKeys)
	s.recordAudit(ctx, "mail.settings.updated", b.Ref.Kind+":"+b.Ref.ID, map[string]string{
		"keys": strings.Join(updatedKeys, ","),
	})
	rs, err := s.resolveSettings(ctx)
	if err != nil {
		return SettingsView{}, err
	}
	return rs.view, nil
}

// SendTest validates PermissionTestSend, delivers a diagnostic email through
// Send, and records an audit event.
func (s *Service) SendTest(ctx context.Context, auth policy.Authorizer, req TestSendRequest) (DeliveryRecord, error) {
	if s == nil || ctx == nil {
		return DeliveryRecord{}, ErrInvalid
	}
	if err := policy.Require(ctx, auth, PermissionTestSend, nil); err != nil {
		return DeliveryRecord{}, err
	}
	if strings.TrimSpace(req.To) == "" {
		return DeliveryRecord{}, fmt.Errorf("%w: recipient required", ErrInvalid)
	}
	subject := strings.TrimSpace(req.Subject)
	if subject == "" {
		subject = "panGOlin SMTP Test"
	}
	textBody := req.TextBody
	if textBody == "" && req.HTMLBody == "" {
		textBody = "This is a diagnostic test email sent from panGOlin."
	}
	rec, err := s.Send(ctx, mail.Message{
		To:       []string{strings.TrimSpace(req.To)},
		Subject:  subject,
		TextBody: textBody,
		HTMLBody: req.HTMLBody,
	})
	s.recordAudit(ctx, "mail.test.sent", strings.TrimSpace(req.To), map[string]string{
		"status": string(rec.Status),
		"error":  redactError(err),
	})
	return rec, err
}

// ListDeliveries lists metadata-only delivery logs for the caller's active scope.
func (s *Service) ListDeliveries(ctx context.Context, auth policy.Authorizer, req ListDeliveriesRequest) (paging.PageResult[DeliveryRecord], error) {
	if s == nil || ctx == nil {
		return paging.PageResult[DeliveryRecord]{}, ErrInvalid
	}
	if s.store == nil {
		return paging.PageResult[DeliveryRecord]{}, fmt.Errorf("%w: store not configured", ErrInvalid)
	}
	if err := policy.Require(ctx, auth, PermissionLogsRead, nil); err != nil {
		return paging.PageResult[DeliveryRecord]{}, err
	}
	if _, ok := scope.Current(ctx); !ok {
		return paging.PageResult[DeliveryRecord]{}, scope.ErrDenied
	}
	return s.store.List(ctx, req)
}

// GetDelivery returns one delivery log metadata record within the caller's active scope.
func (s *Service) GetDelivery(ctx context.Context, auth policy.Authorizer, id string) (DeliveryRecord, error) {
	if s == nil || ctx == nil || strings.TrimSpace(id) == "" {
		return DeliveryRecord{}, ErrInvalid
	}
	if s.store == nil {
		return DeliveryRecord{}, fmt.Errorf("%w: store not configured", ErrInvalid)
	}
	if err := policy.Require(ctx, auth, PermissionLogsRead, nil); err != nil {
		return DeliveryRecord{}, err
	}
	if _, ok := scope.Current(ctx); !ok {
		return DeliveryRecord{}, scope.ErrDenied
	}
	return s.store.GetByID(ctx, strings.TrimSpace(id))
}

// mailSettingsAuthorizer bridges a verified mail.settings.write authorization
// to settings.write strictly for the caller's exact scope.
type mailSettingsAuthorizer struct {
	inner       policy.Authorizer
	targetScope scope.ScopeRef
}

func (a mailSettingsAuthorizer) Authorize(ctx context.Context, permission string) error {
	if permission == settings.PermissionWrite {
		if b, ok := scope.Current(ctx); ok && b.Ref == a.targetScope {
			return nil
		}
		return scope.ErrDenied
	}
	if a.inner == nil {
		return scope.ErrDenied
	}
	return a.inner.Authorize(ctx, permission)
}
