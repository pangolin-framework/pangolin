// Package http bridges modules/aiagent SSE streaming and approval-resume
// endpoints onto net/http and transport/http without coupling modules/aiagent
// core to transport/http.
package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/aiagent"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aitools/schema"
	"github.com/pangolin-framework/pangolin/security/identity"
	web "github.com/pangolin-framework/pangolin/transport/http"
)

// HandlerConfig configures SSE run and resume HTTP endpoints.
// Mount these endpoints outside generic SecurityHeaders middleware per ADR24 §7.
type HandlerConfig struct {
	Runner        *aiagent.Runner
	Permission    string
	MaxBodyBytes  int64
	Timeout       time.Duration
	Credentials   web.CredentialExtractor
	Authenticate  func(context.Context, string) (context.Context, error)
	ResolveTenant func(context.Context, *http.Request) (context.Context, error)
	ResolveScope  func(context.Context, *http.Request) (context.Context, error)
	Authorize     func(context.Context, string) error
}

func (c HandlerConfig) valid() bool {
	return c.Runner != nil && c.Permission != "" && c.Authenticate != nil &&
		c.ResolveTenant != nil && c.ResolveScope != nil && c.Authorize != nil
}

// StartStreamRequest is the strictly decoded JSON payload for StreamHandler.
type StartStreamRequest struct {
	RunID          string `json:"run_id,omitempty"`
	ConversationID string `json:"conversation_id" jsonschema:"required,minLength=1"`
	WorkspaceID    string `json:"workspace_id,omitempty"`
	Model          string `json:"model,omitempty"`
	Instructions   string `json:"instructions,omitempty"`
	Message        string `json:"message" jsonschema:"required,minLength=1"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// ResumeStreamRequest is the strictly decoded JSON payload for ResumeHandler.
type ResumeStreamRequest struct {
	RunID          string `json:"run_id" jsonschema:"required,minLength=1"`
	ApprovalID     string `json:"approval_id" jsonschema:"required,minLength=1"`
	Instructions   string `json:"instructions,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// StreamHandler starts an agent run and streams sequenced SSE events while
// clearing the response write deadline via http.ResponseController.
func StreamHandler(cfg HandlerConfig) (http.Handler, error) {
	if !cfg.valid() {
		return nil, aiagent.ErrInvalid
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Minute
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel, cloned, ok := admit(w, r, cfg)
		if !ok {
			if cancel != nil {
				cancel()
			}
			return
		}
		defer cancel()
		req, err := decodeBody[StartStreamRequest](w, cloned, cfg.MaxBodyBytes)
		if err != nil {
			web.WriteError(w, cloned, err)
			return
		}
		if strings.TrimSpace(req.ConversationID) == "" || strings.TrimSpace(req.Message) == "" {
			web.WriteError(w, cloned, web.NewProblemError(http.StatusUnprocessableEntity, "VALIDATION_FAILED", schema.ErrValidation))
			return
		}
		streamSSE(w, cloned, ctx, func(sink aiagent.EventSink) (aiagent.RunRecord, error) {
			return cfg.Runner.Start(ctx, aiagent.RunRequest{
				RunID:          req.RunID,
				ConversationID: req.ConversationID,
				WorkspaceID:    req.WorkspaceID,
				Model:          req.Model,
				Instructions:   req.Instructions,
				UserMessage:    req.Message,
				IdempotencyKey: req.IdempotencyKey,
			}, sink)
		})
	}), nil
}

// ResumeHandler resumes a WaitingForApproval run and streams SSE events.
func ResumeHandler(cfg HandlerConfig) (http.Handler, error) {
	if !cfg.valid() {
		return nil, aiagent.ErrInvalid
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Minute
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel, cloned, ok := admit(w, r, cfg)
		if !ok {
			if cancel != nil {
				cancel()
			}
			return
		}
		defer cancel()
		req, err := decodeBody[ResumeStreamRequest](w, cloned, cfg.MaxBodyBytes)
		if err != nil {
			web.WriteError(w, cloned, err)
			return
		}
		if strings.TrimSpace(req.RunID) == "" || strings.TrimSpace(req.ApprovalID) == "" {
			web.WriteError(w, cloned, web.NewProblemError(http.StatusUnprocessableEntity, "VALIDATION_FAILED", schema.ErrValidation))
			return
		}
		streamSSE(w, cloned, ctx, func(sink aiagent.EventSink) (aiagent.RunRecord, error) {
			return cfg.Runner.Resume(ctx, aiagent.ResumeRequest{
				RunID:          req.RunID,
				ApprovalID:     req.ApprovalID,
				Instructions:   req.Instructions,
				IdempotencyKey: req.IdempotencyKey,
			}, sink)
		})
	}), nil
}

func streamSSE(w http.ResponseWriter, r *http.Request, ctx context.Context, exec func(aiagent.EventSink) (aiagent.RunRecord, error)) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		web.WriteError(w, r, web.NewProblemError(http.StatusInternalServerError, "STREAM_UNSUPPORTED", errors.New("flusher unavailable")))
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	sink := aiagent.EventSinkFunc(func(_ context.Context, ev aiagent.Event) error {
		payload, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Kind, payload)
		if err != nil {
			return err
		}
		flusher.Flush()
		return nil
	})
	_, err := exec(sink)
	if err != nil {
		var apr *aitools.ApprovalRequiredError
		if errors.As(err, &apr) {
			// Already emitted as waiting_approval event; keep stream cleanly terminated.
			return
		}
		payload, _ := json.Marshal(map[string]any{"code": "RUN_ERROR"})
		_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", payload)
		flusher.Flush()
	}
}

func admit(w http.ResponseWriter, r *http.Request, cfg HandlerConfig) (context.Context, context.CancelFunc, *http.Request, bool) {
	ctx, cancel := context.WithTimeout(r.Context(), cfg.Timeout)
	cloned := r.Clone(ctx)
	extractor := cfg.Credentials
	if extractor == nil {
		extractor = web.BearerCredentials()
	}
	cred, ok, err := extractor(cloned)
	if err != nil || !ok {
		if err == nil {
			err = identity.ErrUnauthenticated
		}
		web.WriteError(w, cloned, err)
		return nil, cancel, cloned, false
	}
	ctx, err = cfg.Authenticate(ctx, cred.Value)
	if err != nil {
		web.WriteError(w, cloned, err)
		return nil, cancel, cloned, false
	}
	cloned = cloned.WithContext(ctx)
	ctx, err = cfg.ResolveTenant(ctx, cloned)
	if err != nil {
		web.WriteError(w, cloned, err)
		return nil, cancel, cloned, false
	}
	cloned = cloned.WithContext(ctx)
	ctx, err = cfg.ResolveScope(ctx, cloned)
	if err != nil {
		web.WriteError(w, cloned, err)
		return nil, cancel, cloned, false
	}
	cloned = cloned.WithContext(ctx)
	if err := cfg.Authorize(ctx, cfg.Permission); err != nil {
		web.WriteError(w, cloned, err)
		return nil, cancel, cloned, false
	}
	return ctx, cancel, cloned, true
}

func decodeBody[T any](w http.ResponseWriter, r *http.Request, limit int64) (T, error) {
	var zero T
	if r.Body == nil {
		return zero, web.NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", schema.ErrMalformedJSON)
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return zero, web.ErrBodyTooLarge
		}
		return zero, web.NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", err)
	}
	val, err := schema.DecodeStrict[T](raw, limit)
	if err != nil {
		if errors.Is(err, schema.ErrValidation) {
			return zero, web.NewProblemError(http.StatusUnprocessableEntity, "VALIDATION_FAILED", err)
		}
		return zero, web.NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", err)
	}
	return val, nil
}
