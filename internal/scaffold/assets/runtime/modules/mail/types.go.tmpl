// Package mail provides the Layer 2 mail management and delivery module:
// encrypted runtime SMTP settings via platform/settings, strict
// TransportFactory-based delivery (never falling back to legacy net/smtp),
// transactional UOW-participating background queue delivery via platform/jobs,
// metadata-only delivery logs, audit hooks, and permission checks.
package mail

import (
	"context"
	"errors"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/platform/mail"
)

const (
	// JobTypeSendMail is the platform/jobs job type used for asynchronous mail delivery.
	JobTypeSendMail = "mail.send"
	// JobVersionSendMail is the current schema version of JobTypeSendMail.
	JobVersionSendMail = 1
	// DefaultMaxQueuedPayloadBytes bounds the JSON payload queued into platform/jobs.
	DefaultMaxQueuedPayloadBytes = 256 << 10 // 256 KiB
)

var (
	ErrInvalid         = errors.New("MAIL_MODULE_INVALID")
	ErrNotFound        = errors.New("MAIL_DELIVERY_NOT_FOUND")
	ErrConflict        = errors.New("MAIL_DELIVERY_CONFLICT")
	ErrPayloadTooLarge = errors.New("MAIL_PAYLOAD_TOO_LARGE")
)

// DeliveryStatus represents the lifecycle state of one outbound mail delivery.
type DeliveryStatus string

const (
	StatusQueued  DeliveryStatus = "queued"
	StatusSending DeliveryStatus = "sending"
	StatusSent    DeliveryStatus = "sent"
	StatusFailed  DeliveryStatus = "failed"
)

// DeliveryRecord stores metadata-only outbound mail delivery history (never body
// content or SMTP credentials).
type DeliveryRecord struct {
	ID             string         `json:"id"`
	TenantID       string         `json:"tenant_id"`
	ScopeKind      string         `json:"scope_kind"`
	ScopeID        string         `json:"scope_id"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	Status         DeliveryStatus `json:"status"`
	FromAddress    string         `json:"from_address"`
	Recipients     []string       `json:"recipients"`
	Subject        string         `json:"subject"`
	AttemptCount   int            `json:"attempt_count"`
	LastError      string         `json:"last_error,omitempty"`
	JobID          string         `json:"job_id,omitempty"`
	CreatedBy      string         `json:"created_by,omitempty"`
	Version        int64          `json:"version"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
	SentAt         *time.Time     `json:"sent_at,omitempty"`
}

// ListDeliveriesRequest filters and paginates delivery records within the active scope.
type ListDeliveriesRequest struct {
	Status DeliveryStatus
	Page   paging.PageRequest
}

// DeliveryStore persists metadata-only outbound mail delivery records.
type DeliveryStore interface {
	Create(ctx context.Context, rec DeliveryRecord) (DeliveryRecord, bool, error)
	GetByID(ctx context.Context, id string) (DeliveryRecord, error)
	GetByIdempotencyKey(ctx context.Context, key string) (DeliveryRecord, bool, error)
	UpdateState(ctx context.Context, id string, expectedVersion int64, status DeliveryStatus, attempts int, lastError string, sentAt *time.Time) (DeliveryRecord, error)
	List(ctx context.Context, req ListDeliveriesRequest) (paging.PageResult[DeliveryRecord], error)
}

// JobEnqueuer enqueues a background job inside the caller's active writable UOW.
type JobEnqueuer interface {
	Enqueue(ctx context.Context, j jobs.Job) error
}

// EnqueueRequest requests reliable asynchronous delivery inside a writable UOW.
type EnqueueRequest struct {
	Message  mail.Message
	DueAt    time.Time
	Deadline time.Time
}

// TestSendRequest requests sending a diagnostic test email.
type TestSendRequest struct {
	To       string `json:"to"`
	Subject  string `json:"subject,omitempty"`
	TextBody string `json:"text_body,omitempty"`
	HTMLBody string `json:"html_body,omitempty"`
}

// AuditEvent captures one management or test-send audit record.
type AuditEvent struct {
	Action string
	Target string
	Fields map[string]string
}

// AuditRecorder is a narrow hook for recording management operations in platform/audit.
type AuditRecorder interface {
	Record(ctx context.Context, ev AuditEvent) error
}
