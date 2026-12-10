// Package webhook implements tenant-scoped outbound webhooks with declarative
// event schemas (OpenAPI 3.1 export), dual-secret overlapping rotation,
// Standard Webhooks HMAC-SHA256 signing & receiver verification, dial-time SSRF
// protection, exponential backoff retries, circuit breaker auto-disable, and
// delivery retention pruning.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	PermissionRead   = "webhook.subscriptions.read"
	PermissionManage = "webhook.subscriptions.manage"

	HeaderWebhookID        = "webhook-id"
	HeaderWebhookTimestamp = "webhook-timestamp"
	HeaderWebhookSignature = "webhook-signature"

	SecretPrefix = "whsec_"
)

var (
	ErrInvalid          = errors.New("WEBHOOK_INVALID")
	ErrNotFound         = errors.New("WEBHOOK_NOT_FOUND")
	ErrLeaseLost        = errors.New("WEBHOOK_LEASE_LOST")
	ErrSSRFBlocked      = errors.New("WEBHOOK_SSRF_BLOCKED")
	ErrRedirectBlocked  = errors.New("WEBHOOK_REDIRECT_BLOCKED")
	ErrInvalidSignature = errors.New("WEBHOOK_INVALID_SIGNATURE")
	ErrTimestampExpired = errors.New("WEBHOOK_TIMESTAMP_EXPIRED")
)

// RegisterPermissions declares webhook subscription permissions.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "webhook",
		DisplayName: "Webhooks",
		Description: "Manage tenant outbound webhook subscriptions and delivery logs.",
	})
	b.Add(policy.PermissionDefinition{Code: PermissionRead, Group: "webhook", DisplayName: "Read Webhooks"})
	b.Add(policy.PermissionDefinition{Code: PermissionManage, Group: "webhook", DisplayName: "Manage Webhooks"})
	return nil
}

// EventDefinition declares one outbound webhook event and its JSON Schema.
type EventDefinition struct {
	Name          string         `json:"name"`
	Version       string         `json:"version"`
	Description   string         `json:"description,omitempty"`
	PayloadSchema map[string]any `json:"payload_schema,omitempty"`
}

// EventRegistry holds module-declared outbound webhook definitions and exports
// them as an OpenAPI 3.1 `webhooks` map.
type EventRegistry struct {
	defs map[string]EventDefinition
}

func NewEventRegistry(defs ...EventDefinition) (*EventRegistry, error) {
	r := &EventRegistry{defs: make(map[string]EventDefinition, len(defs))}
	for _, d := range defs {
		if err := r.Register(d); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *EventRegistry) Register(d EventDefinition) error {
	if strings.TrimSpace(d.Name) != d.Name || d.Name == "" || strings.TrimSpace(d.Version) == "" {
		return ErrInvalid
	}
	if _, dup := r.defs[d.Name]; dup {
		return fmt.Errorf("%w: duplicate webhook event %q", ErrInvalid, d.Name)
	}
	r.defs[d.Name] = d
	return nil
}

func (r *EventRegistry) Get(name string) (EventDefinition, bool) {
	d, ok := r.defs[name]
	return d, ok
}

func (r *EventRegistry) List() []EventDefinition {
	out := make([]EventDefinition, 0, len(r.defs))
	for _, d := range r.defs {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// OpenAPIWebhooks returns an OpenAPI 3.1 `webhooks` object describing all
// registered outbound events, their Standard Webhooks headers, and payload schemas.
func (r *EventRegistry) OpenAPIWebhooks() map[string]any {
	out := make(map[string]any, len(r.defs))
	for _, d := range r.List() {
		schema := d.PayloadSchema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		out[d.Name] = map[string]any{
			"post": map[string]any{
				"summary":     d.Name + " (" + d.Version + ")",
				"description": d.Description,
				"requestBody": map[string]any{
					"required": true,
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": schema,
						},
					},
				},
				"responses": map[string]any{
					"200": map[string]any{"description": "Webhook received"},
				},
			},
		}
	}
	return out
}

// GenerateSecret generates a Standard Webhooks secret ("whsec_<base64>").
func GenerateSecret() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return SecretPrefix + base64.StdEncoding.EncodeToString(raw), nil
}

func decodeSecret(secret string) ([]byte, error) {
	if !strings.HasPrefix(secret, SecretPrefix) {
		return nil, fmt.Errorf("%w: secret must start with %s", ErrInvalid, SecretPrefix)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, SecretPrefix))
	if err != nil || len(raw) < 16 {
		return nil, fmt.Errorf("%w: invalid secret encoding", ErrInvalid)
	}
	return raw, nil
}

// SignPayload produces a Standard Webhooks `v1,<base64>` signature for one secret.
func SignPayload(secret, msgID string, timestamp time.Time, body []byte) (string, error) {
	key, err := decodeSecret(secret)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msgID))
	mac.Write([]byte("."))
	mac.Write([]byte(strconv.FormatInt(timestamp.UTC().Unix(), 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

// VerifySignature verifies an incoming Standard Webhooks request (supporting
// multiple space-separated signatures emitted during dual-secret rotation).
func VerifySignature(secret string, headers http.Header, body []byte, tolerance time.Duration, now time.Time) error {
	if headers == nil {
		return ErrInvalidSignature
	}
	msgID := strings.TrimSpace(headers.Get(HeaderWebhookID))
	tsStr := strings.TrimSpace(headers.Get(HeaderWebhookTimestamp))
	sigHeader := strings.TrimSpace(headers.Get(HeaderWebhookSignature))
	if msgID == "" || tsStr == "" || sigHeader == "" {
		return ErrInvalidSignature
	}
	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return ErrInvalidSignature
	}
	ts := time.Unix(tsUnix, 0).UTC()
	if tolerance <= 0 {
		tolerance = 5 * time.Minute
	}
	diff := now.UTC().Sub(ts)
	if diff < 0 {
		diff = -diff
	}
	if diff > tolerance {
		return ErrTimestampExpired
	}
	expected, err := SignPayload(secret, msgID, ts, body)
	if err != nil {
		return err
	}
	for _, candidate := range strings.Fields(sigHeader) {
		if subtle.ConstantTimeCompare([]byte(candidate), []byte(expected)) == 1 {
			return nil
		}
	}
	return ErrInvalidSignature
}

var blockedIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),      // CGNAT (RFC 6598)
	netip.MustParsePrefix("192.0.0.0/24"),       // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"),      // Benchmarking (RFC 2544)
	netip.MustParsePrefix("240.0.0.0/4"),        // Reserved / Class E
	netip.MustParsePrefix("255.255.255.255/32"), // Limited broadcast
	netip.MustParsePrefix("64:ff9b::/96"),       // NAT64 well-known (RFC 6052)
	netip.MustParsePrefix("64:ff9b:1::/48"),     // NAT64 local-use (RFC 8215)
	netip.MustParsePrefix("100::/64"),           // Discard-only (RFC 6666)
	netip.MustParsePrefix("2001::/32"),          // Teredo (RFC 4380)
	netip.MustParsePrefix("2002::/16"),          // 6to4 (RFC 3056)
	netip.MustParsePrefix("::/96"),              // IPv4-compatible IPv6
	netip.MustParsePrefix("fec0::/10"),          // Deprecated site-local IPv6
}

// IsBlockedIP reports whether ip belongs to loopback, private RFC1918, ULA,
// link-local/cloud metadata, CGNAT, NAT64, tunneling, reserved, multicast, or unspecified ranges.
func IsBlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || !ip.IsGlobalUnicast() {
		return true
	}
	for _, pfx := range blockedIPPrefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

// ValidateTargetURL checks scheme, userinfo, and literal IP restrictions before persisting.
func ValidateTargetURL(rawURL string, allowHTTP, allowPrivate bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid target URL", ErrInvalid)
	}
	if u.User != nil {
		return fmt.Errorf("%w: URL userinfo forbidden", ErrSSRFBlocked)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !allowHTTP {
			return fmt.Errorf("%w: https required", ErrSSRFBlocked)
		}
	default:
		return fmt.Errorf("%w: unsupported scheme %q", ErrSSRFBlocked, u.Scheme)
	}
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return ErrInvalid
	}
	if strings.ContainsRune(host, '%') {
		return fmt.Errorf("%w: IPv6 zone identifier blocked", ErrSSRFBlocked)
	}
	if !allowPrivate {
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
			return fmt.Errorf("%w: internal hostname %q blocked", ErrSSRFBlocked, host)
		}
		if ip, err := netip.ParseAddr(host); err == nil && IsBlockedIP(ip) {
			return fmt.Errorf("%w: private/local IP %s blocked", ErrSSRFBlocked, ip)
		}
	}
	return nil
}

// NewSSRFProtectedClient builds an *http.Client that validates every resolved IP
// at dial time (defending against DNS rebinding) and blocks HTTP redirects.
func NewSSRFProtectedClient(timeout time.Duration, allowPrivate bool) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			var ips []netip.Addr
			if parsed, parseErr := netip.ParseAddr(host); parseErr == nil {
				ips = []netip.Addr{parsed}
			} else {
				ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host)
				if err != nil {
					return nil, err
				}
			}
			for _, ip := range ips {
				if !allowPrivate && IsBlockedIP(ip) {
					return nil, fmt.Errorf("%w: resolved IP %s blocked", ErrSSRFBlocked, ip)
				}
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("%w: no IP resolved for %s", ErrSSRFBlocked, host)
			}
			// Dial the already-validated IP literal to close TOCTOU DNS rebinding.
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].Unmap().String(), port))
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return ErrRedirectBlocked
		},
	}
}

// Subscription represents one tenant webhook endpoint subscription with
// optional dual-secret overlap and circuit breaker state.
type Subscription struct {
	ID                  string     `json:"id"`
	TenantID            string     `json:"tenant_id"`
	ScopeKind           string     `json:"scope_kind"`
	ScopeID             string     `json:"scope_id"`
	TargetURL           string     `json:"target_url"`
	Events              []string   `json:"events"`
	PrimarySecret       string     `json:"-"` // Never serialized in JSON responses.
	SecondarySecret     string     `json:"-"`
	SecondaryExpiresAt  *time.Time `json:"secondary_expires_at,omitempty"`
	Active              bool       `json:"active"`
	DisabledReason      string     `json:"disabled_reason,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// DeliveryStatus tracks outbound webhook delivery attempts.
type DeliveryStatus string

const (
	DeliveryPending   DeliveryStatus = "pending"
	DeliverySucceeded DeliveryStatus = "succeeded"
	DeliveryDead      DeliveryStatus = "dead"
)

// Delivery tracks one outbound webhook message for a subscription.
type Delivery struct {
	ID             string          `json:"id"`
	SubscriptionID string          `json:"subscription_id"`
	TenantID       string          `json:"tenant_id"`
	ScopeKind      string          `json:"scope_kind"`
	ScopeID        string          `json:"scope_id"`
	EventName      string          `json:"event_name"`
	Payload        json.RawMessage `json:"payload"`
	Status         DeliveryStatus  `json:"status"`
	Attempts       int             `json:"attempts"`
	NextAttemptAt  time.Time       `json:"next_attempt_at"`
	LeaseToken     string          `json:"-"`
	LeaseUntil     *time.Time      `json:"-"`
	LastHTTPStatus int             `json:"last_http_status,omitempty"`
	LastError      string          `json:"last_error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	CompletedAt    *time.Time      `json:"completed_at,omitempty"`
}

// Store persists webhook subscriptions and delivery logs scoped strictly by
// (tenant_id, scope_kind, scope_id).
type Store interface {
	CreateSubscription(ctx context.Context, sub Subscription) error
	GetSubscription(ctx context.Context, tenantID, scopeKind, scopeID, id string) (Subscription, bool, error)
	ListSubscriptions(ctx context.Context, tenantID, scopeKind, scopeID string) ([]Subscription, error)
	UpdateSubscription(ctx context.Context, sub Subscription) error
	DeleteSubscription(ctx context.Context, tenantID, scopeKind, scopeID, id string) error
	FindActiveSubscriptions(ctx context.Context, tenantID, scopeKind, scopeID, eventName string) ([]Subscription, error)

	EnqueueDelivery(ctx context.Context, d Delivery) error
	ListDueDeliveries(ctx context.Context, now time.Time, limit int) ([]Delivery, error)
	ListSubscriptionDeliveries(ctx context.Context, tenantID, scopeKind, scopeID, subscriptionID string, limit int) ([]Delivery, error)
	UpdateDelivery(ctx context.Context, d Delivery) error
	PruneDeliveries(ctx context.Context, completedBefore time.Time) (int64, error)
}

// LeaseStore is optionally implemented by Store backends to atomically claim
// due deliveries with a lease token/expiry and apply targeted failure/success
// updates without overwriting secret columns.
type LeaseStore interface {
	ClaimDueDeliveries(ctx context.Context, now, leaseUntil time.Time, limit int) ([]Delivery, error)
	RecordDeliverySuccess(ctx context.Context, tenantID, scopeKind, scopeID, subscriptionID string, updatedAt time.Time) error
	RecordDeliveryFailure(ctx context.Context, tenantID, scopeKind, scopeID, subscriptionID string, threshold int, updatedAt time.Time) (opened bool, active bool, err error)
}

// LeaseRenewStore is optionally implemented by Store backends to renew an active
// delivery lease before dispatching subsequent items in a claimed batch.
type LeaseRenewStore interface {
	RenewDeliveryLease(ctx context.Context, id, leaseToken string, now, leaseUntil time.Time) error
}

// ConditionalDeadStore is optionally implemented by Store backends to
// transition a freshly released pending delivery to DeliveryDead after the
// circuit breaker opens only if no other worker has claimed or completed it.
type ConditionalDeadStore interface {
	MarkDeliveryDeadIfPending(ctx context.Context, id string, expectedAttempts int, completedAt time.Time) error
}

// DeliveryPolicy controls retries, circuit breaking, and delivery retention.
type DeliveryPolicy struct {
	MaxAttempts             int
	BaseBackoff             time.Duration
	MaxBackoff              time.Duration
	CircuitBreakerThreshold int
	Retention               time.Duration
	AllowHTTP               bool // False in production; may be enabled in local/dev tests.
	AllowPrivateTargets     bool // False in production; blocks SSRF to loopback/private IPs.
}

func DefaultDeliveryPolicy() DeliveryPolicy {
	return DeliveryPolicy{
		MaxAttempts:             5,
		BaseBackoff:             5 * time.Second,
		MaxBackoff:              15 * time.Minute,
		CircuitBreakerThreshold: 10,
		Retention:               14 * 24 * time.Hour,
	}
}

// Service manages tenant webhook subscriptions, dual-secret rotation, event
// enqueueing, SSRF-safe signed delivery, retries, circuit breaking, and pruning.
type Service struct {
	registry  *EventRegistry
	store     Store
	policy    DeliveryPolicy
	encryptor keyring.EnvelopeEncryptor
	client    *http.Client
	clock     clock.Clock
}

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

type ServiceOption func(*Service)

func WithEncryptor(enc keyring.EnvelopeEncryptor) ServiceOption {
	return func(s *Service) { s.encryptor = enc }
}

func WithHTTPClient(c *http.Client) ServiceOption {
	return func(s *Service) {
		if c != nil {
			s.client = c
		}
	}
}

func WithClock(c clock.Clock) ServiceOption {
	return func(s *Service) {
		if c != nil {
			s.clock = c
		}
	}
}

func NewService(reg *EventRegistry, store Store, pol DeliveryPolicy, opts ...ServiceOption) (*Service, error) {
	if reg == nil || store == nil {
		return nil, ErrInvalid
	}
	if pol.MaxAttempts <= 0 {
		pol.MaxAttempts = 5
	}
	if pol.BaseBackoff <= 0 {
		pol.BaseBackoff = 5 * time.Second
	}
	if pol.MaxBackoff < pol.BaseBackoff {
		pol.MaxBackoff = pol.BaseBackoff
	}
	if pol.CircuitBreakerThreshold <= 0 {
		pol.CircuitBreakerThreshold = 10
	}
	if pol.Retention <= 0 {
		pol.Retention = 14 * 24 * time.Hour
	}
	s := &Service{
		registry: reg,
		store:    store,
		policy:   pol,
		client:   NewSSRFProtectedClient(10*time.Second, pol.AllowPrivateTargets),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	return s, nil
}

const webhookSecretPurpose = "webhook.signing_secret"

func (s *Service) sealSecret(ctx context.Context, tenantID, plain string) (string, error) {
	if s.encryptor == nil || plain == "" {
		return plain, nil
	}
	ct, err := s.encryptor.Encrypt(ctx, webhookSecretPurpose, []byte(plain), []byte(tenantID))
	if err != nil {
		return "", err
	}
	return string(ct), nil
}

func (s *Service) openSecret(ctx context.Context, tenantID, stored string) (string, error) {
	if s.encryptor == nil || stored == "" {
		return stored, nil
	}
	pt, err := s.encryptor.Decrypt(ctx, webhookSecretPurpose, []byte(stored), []byte(tenantID))
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// CreateSubscription registers a new tenant webhook subscription and returns
// the created Subscription plus the one-time plaintext signing secret.
func (s *Service) CreateSubscription(ctx context.Context, targetURL string, events []string) (Subscription, string, error) {
	if ctx == nil || len(events) == 0 {
		return Subscription{}, "", ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Subscription{}, "", scope.ErrDenied
	}
	if err := ValidateTargetURL(targetURL, s.policy.AllowHTTP, s.policy.AllowPrivateTargets); err != nil {
		return Subscription{}, "", err
	}
	for _, ev := range events {
		if _, exists := s.registry.Get(ev); !exists {
			return Subscription{}, "", fmt.Errorf("%w: unknown event %q", ErrInvalid, ev)
		}
	}
	plainSecret, err := GenerateSecret()
	if err != nil {
		return Subscription{}, "", err
	}
	sealed, err := s.sealSecret(ctx, b.Ref.TenantID, plainSecret)
	if err != nil {
		return Subscription{}, "", err
	}
	now := s.now().UTC()
	sub := Subscription{
		ID:            "whsub_" + rand.Text(),
		TenantID:      b.Ref.TenantID,
		ScopeKind:     b.Ref.Kind,
		ScopeID:       b.Ref.ID,
		TargetURL:     strings.TrimSpace(targetURL),
		Events:        slices.Clone(events),
		PrimarySecret: sealed,
		Active:        true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.store.CreateSubscription(ctx, sub); err != nil {
		return Subscription{}, "", err
	}
	return sub, plainSecret, nil
}

// RotateSecret generates a new primary secret and retains the previous secret
// as SecondarySecret for gracePeriod so receivers experience zero downtime.
func (s *Service) RotateSecret(ctx context.Context, subscriptionID string, gracePeriod time.Duration) (Subscription, string, error) {
	if ctx == nil || subscriptionID == "" || gracePeriod <= 0 {
		return Subscription{}, "", ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Subscription{}, "", scope.ErrDenied
	}
	sub, found, err := s.store.GetSubscription(ctx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, subscriptionID)
	if err != nil {
		return Subscription{}, "", err
	}
	if !found {
		return Subscription{}, "", ErrNotFound
	}
	newPlain, err := GenerateSecret()
	if err != nil {
		return Subscription{}, "", err
	}
	newSealed, err := s.sealSecret(ctx, b.Ref.TenantID, newPlain)
	if err != nil {
		return Subscription{}, "", err
	}
	now := s.now().UTC()
	exp := now.Add(gracePeriod)
	sub.SecondarySecret = sub.PrimarySecret
	sub.SecondaryExpiresAt = &exp
	sub.PrimarySecret = newSealed
	sub.UpdatedAt = now
	if err := s.store.UpdateSubscription(ctx, sub); err != nil {
		return Subscription{}, "", err
	}
	return sub, newPlain, nil
}

// Publish enqueues delivery records for all active subscriptions of the active
// tenant listening to eventName.
func (s *Service) Publish(ctx context.Context, eventName string, payload json.RawMessage) (int, error) {
	if ctx == nil || !json.Valid(payload) {
		return 0, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	if _, exists := s.registry.Get(eventName); !exists {
		return 0, fmt.Errorf("%w: unknown event %q", ErrInvalid, eventName)
	}
	subs, err := s.store.FindActiveSubscriptions(ctx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, eventName)
	if err != nil {
		return 0, err
	}
	now := s.now().UTC()
	enqueued := 0
	for _, sub := range subs {
		d := Delivery{
			ID:             "msg_" + rand.Text(),
			SubscriptionID: sub.ID,
			TenantID:       sub.TenantID,
			ScopeKind:      sub.ScopeKind,
			ScopeID:        sub.ScopeID,
			EventName:      eventName,
			Payload:        append(json.RawMessage(nil), payload...),
			Status:         DeliveryPending,
			Attempts:       0,
			NextAttemptAt:  now,
			CreatedAt:      now,
		}
		if err := s.store.EnqueueDelivery(ctx, d); err != nil {
			return enqueued, err
		}
		enqueued++
	}
	return enqueued, nil
}

// DispatchReport summarizes one batch of webhook delivery attempts.
// Succeeded, Retried, and Dead count only durably persisted state transitions.
// LeaseLost tracks items whose lease expired or was taken over by another worker.
// PersistErrors tracks store write failures surfaced in the returned error.
type DispatchReport struct {
	Attempted     int
	Succeeded     int
	Retried       int
	Dead          int
	CircuitOpened int
	LeaseLost     int
	PersistErrors int
}

// DeliverDue sends signed HTTP POST requests for due deliveries, handling
// dual-secret overlap signing, SSRF blocking, exponential backoff, circuit
// breaking, per-item lease verification/renewal, and durable outcome reporting.
func (s *Service) DeliverDue(ctx context.Context, limit int) (DispatchReport, error) {
	if ctx == nil {
		return DispatchReport{}, ErrInvalid
	}
	if limit <= 0 {
		limit = 50
	}
	claimNow := s.now().UTC()
	leaseDur := 30 * time.Second
	if s.client != nil && s.client.Timeout > 0 && s.client.Timeout*2 > leaseDur {
		leaseDur = s.client.Timeout * 2
	}
	leaseStore, hasLease := s.store.(LeaseStore)
	renewStore, hasRenew := s.store.(LeaseRenewStore)
	condDeadStore, hasCondDead := s.store.(ConditionalDeadStore)
	var due []Delivery
	var err error
	if hasLease {
		due, err = leaseStore.ClaimDueDeliveries(ctx, claimNow, claimNow.Add(leaseDur), limit)
	} else {
		due, err = s.store.ListDueDeliveries(ctx, claimNow, limit)
	}
	if err != nil {
		return DispatchReport{}, err
	}
	var (
		rep         DispatchReport
		persistErrs []error
	)
	recordPersistErr := func(err error) {
		rep.PersistErrors++
		persistErrs = append(persistErrs, err)
	}
	for _, del := range due {
		now := s.now().UTC()
		// Guard against sending after a batch lease has already expired or is close
		// to expiring due to earlier slow deliveries in the same batch.
		if del.LeaseToken != "" && del.LeaseUntil != nil {
			if !del.LeaseUntil.After(now) {
				rep.LeaseLost++
				continue
			}
			if hasRenew && del.LeaseUntil.Sub(now) < leaseDur/2 {
				nextUntil := now.Add(leaseDur)
				if rerr := renewStore.RenewDeliveryLease(ctx, del.ID, del.LeaseToken, now, nextUntil); rerr != nil {
					if errors.Is(rerr, ErrLeaseLost) {
						rep.LeaseLost++
					} else {
						recordPersistErr(rerr)
					}
					continue
				}
				del.LeaseUntil = &nextUntil
			}
		}

		rep.Attempted++
		sub, found, err := s.store.GetSubscription(ctx, del.TenantID, del.ScopeKind, del.ScopeID, del.SubscriptionID)
		if err != nil {
			// Transient lookup failure: retry with backoff instead of marking permanently dead.
			del.LastError = "transient subscription lookup error"
			del.NextAttemptAt = now.Add(s.policy.BaseBackoff)
			if uerr := s.store.UpdateDelivery(ctx, del); uerr != nil {
				if errors.Is(uerr, ErrLeaseLost) {
					rep.LeaseLost++
				} else {
					recordPersistErr(uerr)
				}
				continue
			}
			rep.Retried++
			continue
		}
		if !found || !sub.Active {
			del.Status = DeliveryDead
			del.LastError = "subscription inactive or removed"
			t := now
			del.CompletedAt = &t
			if uerr := s.store.UpdateDelivery(ctx, del); uerr != nil {
				if errors.Is(uerr, ErrLeaseLost) {
					rep.LeaseLost++
				} else {
					recordPersistErr(uerr)
				}
				continue
			}
			rep.Dead++
			continue
		}

		statusCode, sendErr := s.sendSigned(ctx, sub, del, now)
		doneAt := s.now().UTC()
		del.Attempts++
		del.LastHTTPStatus = statusCode

		if sendErr == nil && statusCode >= 200 && statusCode < 300 {
			del.Status = DeliverySucceeded
			del.LastError = ""
			t := doneAt
			del.CompletedAt = &t
			if uerr := s.store.UpdateDelivery(ctx, del); uerr != nil {
				if errors.Is(uerr, ErrLeaseLost) {
					rep.LeaseLost++
				} else {
					recordPersistErr(uerr)
				}
				continue
			}
			rep.Succeeded++
			if hasLease {
				if serr := leaseStore.RecordDeliverySuccess(ctx, sub.TenantID, sub.ScopeKind, sub.ScopeID, sub.ID, doneAt); serr != nil {
					recordPersistErr(serr)
				}
			} else if sub.ConsecutiveFailures > 0 {
				sub.ConsecutiveFailures = 0
				sub.UpdatedAt = doneAt
				if serr := s.store.UpdateSubscription(ctx, sub); serr != nil {
					recordPersistErr(serr)
				}
			}
			continue
		}

		if sendErr != nil {
			del.LastError = sendErr.Error()
		} else {
			del.LastError = fmt.Sprintf("http status %d", statusCode)
		}

		// Persist delivery failure under lease fencing FIRST so a stale worker
		// whose lease was stolen never mutates subscription circuit-breaker state.
		markedDead := del.Attempts >= s.policy.MaxAttempts
		if markedDead {
			del.Status = DeliveryDead
			t := doneAt
			del.CompletedAt = &t
		} else {
			shift := del.Attempts - 1
			if shift < 0 {
				shift = 0
			}
			if shift > 30 {
				shift = 30
			}
			backoff := s.policy.BaseBackoff << uint(shift)
			if backoff <= 0 || backoff > s.policy.MaxBackoff {
				backoff = s.policy.MaxBackoff
			}
			del.NextAttemptAt = doneAt.Add(backoff)
		}
		if uerr := s.store.UpdateDelivery(ctx, del); uerr != nil {
			if errors.Is(uerr, ErrLeaseLost) {
				rep.LeaseLost++
			} else {
				recordPersistErr(uerr)
			}
			continue
		}

		// Update subscription circuit breaker atomically without clobbering secrets.
		subActive := sub.Active
		if hasLease {
			opened, stillActive, recErr := leaseStore.RecordDeliveryFailure(ctx, sub.TenantID, sub.ScopeKind, sub.ScopeID, sub.ID, s.policy.CircuitBreakerThreshold, doneAt)
			if recErr != nil {
				recordPersistErr(recErr)
			} else {
				subActive = stillActive
				if opened {
					rep.CircuitOpened++
				}
			}
		} else {
			sub.ConsecutiveFailures++
			sub.UpdatedAt = doneAt
			if sub.ConsecutiveFailures >= s.policy.CircuitBreakerThreshold {
				sub.Active = false
				sub.DisabledReason = "circuit_breaker"
				rep.CircuitOpened++
			}
			subActive = sub.Active
			if serr := s.store.UpdateSubscription(ctx, sub); serr != nil {
				recordPersistErr(serr)
			}
		}

		if !markedDead && !subActive {
			if hasCondDead {
				if derr := condDeadStore.MarkDeliveryDeadIfPending(ctx, del.ID, del.Attempts, doneAt); derr != nil {
					if !errors.Is(derr, ErrLeaseLost) {
						recordPersistErr(derr)
					}
					rep.Retried++
					continue
				}
				markedDead = true
			} else if !hasLease {
				del.Status = DeliveryDead
				t := doneAt
				del.CompletedAt = &t
				del.LeaseToken = ""
				if uerr := s.store.UpdateDelivery(ctx, del); uerr != nil {
					recordPersistErr(uerr)
					rep.Retried++
					continue
				}
				markedDead = true
			}
		}
		if markedDead {
			rep.Dead++
		} else {
			rep.Retried++
		}
	}
	return rep, errors.Join(persistErrs...)
}

func (s *Service) sendSigned(ctx context.Context, sub Subscription, del Delivery, now time.Time) (int, error) {
	if err := ValidateTargetURL(sub.TargetURL, s.policy.AllowHTTP, s.policy.AllowPrivateTargets); err != nil {
		return 0, err
	}
	primaryPlain, err := s.openSecret(ctx, sub.TenantID, sub.PrimarySecret)
	if err != nil {
		return 0, err
	}
	sig1, err := SignPayload(primaryPlain, del.ID, now, del.Payload)
	if err != nil {
		return 0, err
	}
	sigs := []string{sig1}
	if sub.SecondarySecret != "" && sub.SecondaryExpiresAt != nil && now.Before(*sub.SecondaryExpiresAt) {
		secPlain, err := s.openSecret(ctx, sub.TenantID, sub.SecondarySecret)
		if err == nil && secPlain != "" {
			if sig2, err := SignPayload(secPlain, del.ID, now, del.Payload); err == nil {
				sigs = append(sigs, sig2)
			}
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.TargetURL, bytes.NewReader(del.Payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderWebhookID, del.ID)
	req.Header.Set(HeaderWebhookTimestamp, strconv.FormatInt(now.Unix(), 10))
	req.Header.Set(HeaderWebhookSignature, strings.Join(sigs, " "))

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// PruneExpiredDeliveries deletes completed/dead delivery logs older than policy.Retention.
func (s *Service) PruneExpiredDeliveries(ctx context.Context) (int64, error) {
	if ctx == nil {
		return 0, ErrInvalid
	}
	cutoff := s.now().UTC().Add(-s.policy.Retention)
	return s.store.PruneDeliveries(ctx, cutoff)
}

func (s *Service) Registry() *EventRegistry { return s.registry }
func (s *Service) Store() Store             { return s.store }
