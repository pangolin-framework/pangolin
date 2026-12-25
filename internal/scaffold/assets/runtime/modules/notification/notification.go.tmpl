// Package notification implements an in-app notification inbox, per-channel
// user subscription preferences (with non-disableable Mandatory security
// categories), and transactional multi-channel dispatch hooks (email, IM
// webhooks via platform/httpclient, and optional realtime bridge).
package notification

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	ChannelInApp     = "in_app"
	ChannelEmail     = "email"
	ChannelWebhookIM = "webhook_im"

	SeverityInfo    = "info"
	SeverityWarning = "warning"
	SeverityError   = "error"
)

var (
	ErrInvalid = errors.New("NOTIFICATION_INVALID")
	ErrNotFound = errors.New("NOTIFICATION_NOT_FOUND")
)

// CategoryDefinition declares one notification category and whether users may opt out.
type CategoryDefinition struct {
	Name            string
	Mandatory       bool
	DefaultChannels []string
}

// Message is one persisted in-app notification entry.
type Message struct {
	ID        string             `json:"id"`
	TenantID  string             `json:"tenant_id"`
	ScopeKind string             `json:"scope_kind"`
	ScopeID   string             `json:"scope_id"`
	Recipient scope.PrincipalRef `json:"recipient"`
	Category  string             `json:"category"`
	Severity  string             `json:"severity"`
	Title     string             `json:"title"`
	Summary   string             `json:"summary"`
	ActionURL string             `json:"action_url,omitempty"`
	ReadAt    *time.Time         `json:"read_at,omitempty"`
	CreatedAt time.Time          `json:"created_at"`
}

// PublishRequest describes one notification event to persist and dispatch.
type PublishRequest struct {
	Recipient scope.PrincipalRef
	Category  string
	Severity  string
	Title     string
	Summary   string
	ActionURL string
}

// ExternalDispatcher enqueues reliable external delivery (e.g. via events/outbox
// or platform/jobs) strictly inside the caller's writable UOW transaction.
type ExternalDispatcher interface {
	Enqueue(ctx context.Context, channel string, msg Message, deliveryID string) error
}

// Store persists inbox messages and user preferences.
type Store interface {
	InsertMessage(ctx context.Context, msg Message) error
	ListInbox(ctx context.Context, recipient scope.PrincipalRef, unreadOnly bool, limit, offset int) ([]Message, error)
	UnreadCount(ctx context.Context, recipient scope.PrincipalRef) (int64, error)
	MarkRead(ctx context.Context, recipient scope.PrincipalRef, id string, readAt time.Time) error
	MarkAllRead(ctx context.Context, recipient scope.PrincipalRef, readAt time.Time) (int64, error)
	SetPreference(ctx context.Context, principal scope.PrincipalRef, category, channel string, enabled bool, updatedAt time.Time) error
	GetPreference(ctx context.Context, principal scope.PrincipalRef, category, channel string) (bool, bool, error)
}

// Service coordinates inbox storage, preference enforcement, and external dispatch.
type Service struct {
	store      Store
	categories map[string]CategoryDefinition
	dispatcher ExternalDispatcher
	clock      clock.Clock
}

// Option customizes Service.
type Option func(*Service)

func WithClock(c clock.Clock) Option {
	return func(s *Service) {
		if c != nil {
			s.clock = c
		}
	}
}

func WithExternalDispatcher(d ExternalDispatcher) Option {
	return func(s *Service) { s.dispatcher = d }
}

func WithCategories(defs ...CategoryDefinition) Option {
	return func(s *Service) {
		for _, def := range defs {
			name := strings.TrimSpace(def.Name)
			if name == "" {
				continue
			}
			def.Name = name
			if len(def.DefaultChannels) == 0 {
				def.DefaultChannels = []string{ChannelInApp}
			} else {
				def.DefaultChannels = slices.Clone(def.DefaultChannels)
			}
			s.categories[name] = def
		}
	}
}

func NewService(store Store, opts ...Option) (*Service, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	s := &Service{store: store, categories: map[string]CategoryDefinition{}}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	return s, nil
}

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

func (s *Service) channelEnabled(ctx context.Context, recipient scope.PrincipalRef, category, channel string, def CategoryDefinition) (bool, error) {
	if def.Mandatory {
		return true, nil
	}
	enabled, found, err := s.store.GetPreference(ctx, recipient, category, channel)
	if err != nil {
		return false, err
	}
	if found {
		return enabled, nil
	}
	return slices.Contains(def.DefaultChannels, channel), nil
}

// Publish atomically persists the in-app notification and enqueues external
// channel deliveries inside the active writable UOW transaction.
func (s *Service) Publish(ctx context.Context, req PublishRequest) (Message, []string, error) {
	if ctx == nil || strings.TrimSpace(req.Category) == "" || strings.TrimSpace(req.Title) == "" || req.Recipient.ID == "" {
		return Message{}, nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Message{}, nil, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return Message{}, nil, err
	}
	sev := strings.TrimSpace(req.Severity)
	if sev == "" {
		sev = SeverityInfo
	}
	def, ok := s.categories[req.Category]
	if !ok {
		def = CategoryDefinition{Name: req.Category, DefaultChannels: []string{ChannelInApp}}
	}
	msg := Message{
		ID:        "ntf_" + rand.Text(),
		TenantID:  b.Ref.TenantID,
		ScopeKind: b.Ref.Kind,
		ScopeID:   b.Ref.ID,
		Recipient: req.Recipient,
		Category:  req.Category,
		Severity:  sev,
		Title:     strings.TrimSpace(req.Title),
		Summary:   strings.TrimSpace(req.Summary),
		ActionURL: strings.TrimSpace(req.ActionURL),
		CreatedAt: s.now(),
	}
	inApp, err := s.channelEnabled(ctx, req.Recipient, req.Category, ChannelInApp, def)
	if err != nil {
		return Message{}, nil, err
	}
	var dispatched []string
	if inApp {
		if err := s.store.InsertMessage(ctx, msg); err != nil {
			return Message{}, nil, err
		}
		dispatched = append(dispatched, ChannelInApp)
	}
	if s.dispatcher != nil {
		for _, ch := range def.DefaultChannels {
			if ch == ChannelInApp {
				continue
			}
			en, err := s.channelEnabled(ctx, req.Recipient, req.Category, ch, def)
			if err != nil {
				return Message{}, nil, err
			}
			if !en {
				continue
			}
			deliveryID := msg.ID + ":" + ch
			if err := s.dispatcher.Enqueue(ctx, ch, msg, deliveryID); err != nil {
				return Message{}, nil, err
			}
			dispatched = append(dispatched, ch)
		}
	}
	return msg, dispatched, nil
}

// SetPreference updates a user's channel preference unless the category is Mandatory.
func (s *Service) SetPreference(ctx context.Context, principal scope.PrincipalRef, category, channel string, enabled bool) error {
	if ctx == nil || principal.ID == "" || strings.TrimSpace(category) == "" || strings.TrimSpace(channel) == "" {
		return ErrInvalid
	}
	if def, ok := s.categories[category]; ok && def.Mandatory && !enabled {
		return ErrInvalid
	}
	return s.store.SetPreference(ctx, principal, category, channel, enabled, s.now())
}

func (s *Service) ListInbox(ctx context.Context, recipient scope.PrincipalRef, unreadOnly bool, limit, offset int) ([]Message, error) {
	return s.store.ListInbox(ctx, recipient, unreadOnly, limit, offset)
}

func (s *Service) UnreadCount(ctx context.Context, recipient scope.PrincipalRef) (int64, error) {
	return s.store.UnreadCount(ctx, recipient)
}

func (s *Service) MarkRead(ctx context.Context, recipient scope.PrincipalRef, id string) error {
	return s.store.MarkRead(ctx, recipient, id, s.now())
}

func (s *Service) MarkAllRead(ctx context.Context, recipient scope.PrincipalRef) (int64, error) {
	return s.store.MarkAllRead(ctx, recipient, s.now())
}

// SendIMWebhook posts a Slack/Teams-compatible JSON notification through an
// SSRF-safe HTTP client (such as platform/httpclient).
func SendIMWebhook(ctx context.Context, client *http.Client, webhookURL string, msg Message) error {
	if ctx == nil || client == nil || strings.TrimSpace(webhookURL) == "" {
		return ErrInvalid
	}
	payload, err := json.Marshal(map[string]any{
		"text":     msg.Title + ": " + msg.Summary,
		"category": msg.Category,
		"severity": msg.Severity,
		"url":      msg.ActionURL,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ErrInvalid
	}
	return nil
}
