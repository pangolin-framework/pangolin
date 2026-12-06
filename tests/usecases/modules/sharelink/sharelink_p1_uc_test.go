package sharelink_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type p1RecordingAuditSink struct {
	mu     sync.Mutex
	events []sharelink.AuditEvent
	err    error
}

func (s *p1RecordingAuditSink) RecordShareLinkAudit(_ context.Context, ev sharelink.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return s.err
}

func (s *p1RecordingAuditSink) snapshot() []sharelink.AuditEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sharelink.AuditEvent, len(s.events))
	copy(out, s.events)
	return out
}

func (s *p1RecordingAuditSink) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = nil
}

func TestUC_SHR_06_AuditSinkRecordsAllowedAndDeniedEvents(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		sink := &p1RecordingAuditSink{}
		svc, actors := setupSharelink(t, env, clk, sharelink.WithAudit(sink))
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		bobCtx := actors.AsUser(t, "t-beta", "bob")

		t.Run("happy-create-redeem-and-revoke-emit-audit-events", func(t *testing.T) {
			sink.reset()
			link, tok, err := svc.Create(alphaCtx, sharelink.CreateRequest{
				ResourceType: "doc", ResourceID: "aud-1", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Hour,
			})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if _, err := svc.Redeem(bobCtx, tok, "read"); err != nil {
				t.Fatalf("Redeem: %v", err)
			}
			if err := svc.Revoke(alphaCtx, link.ID); err != nil {
				t.Fatalf("Revoke: %v", err)
			}

			evs := sink.snapshot()
			if len(evs) != 3 {
				t.Fatalf("expected 3 audit events, got %d: %+v", len(evs), evs)
			}
			if evs[0].Action != "sharelink.create" || evs[0].Result != "created" || evs[0].ActorID != "alice" || evs[0].LinkID != link.ID {
				t.Fatalf("create audit mismatch: %+v", evs[0])
			}
			if evs[1].Action != "sharelink.redeem" || evs[1].Result != "allowed" || evs[1].ActorID != "bob" || evs[1].LinkID != link.ID {
				t.Fatalf("redeem allowed audit mismatch: %+v", evs[1])
			}
			if evs[2].Action != "sharelink.revoke" || evs[2].Result != "revoked" || evs[2].ActorID != "alice" || evs[2].LinkID != link.ID {
				t.Fatalf("revoke audit mismatch: %+v", evs[2])
			}
		})

		t.Run("negative-every-rejection-reason-writes-audit-event", func(t *testing.T) {
			// 1. Disallowed action & exhausted
			_, capTok, err := svc.Create(alphaCtx, sharelink.CreateRequest{
				ResourceType: "doc", ResourceID: "aud-neg", AllowedActions: []string{"read"}, AllowAnonymous: true, MaxUses: 1, TTL: time.Hour,
			})
			if err != nil {
				t.Fatalf("Create cap: %v", err)
			}
			// 2. Auth-only anonymous rejection
			_, authTok, err := svc.Create(alphaCtx, sharelink.CreateRequest{
				ResourceType: "doc", ResourceID: "aud-auth", AllowedActions: []string{"read"}, AllowAnonymous: false, TTL: time.Hour,
			})
			if err != nil {
				t.Fatalf("Create auth: %v", err)
			}
			// 3. Revoked rejection
			revLink, revTok, err := svc.Create(alphaCtx, sharelink.CreateRequest{
				ResourceType: "doc", ResourceID: "aud-rev", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Hour,
			})
			if err != nil {
				t.Fatalf("Create rev: %v", err)
			}
			_ = svc.Revoke(alphaCtx, revLink.ID)
			// 4. Expired rejection
			_, expTok, err := svc.Create(alphaCtx, sharelink.CreateRequest{
				ResourceType: "doc", ResourceID: "aud-exp", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Minute,
			})
			if err != nil {
				t.Fatalf("Create exp: %v", err)
			}

			sink.reset()

			if _, err := svc.Redeem(context.Background(), capTok, "delete"); !errors.Is(err, sharelink.ErrActionDenied) {
				t.Fatalf("action_denied err = %v", err)
			}
			if _, err := svc.Redeem(context.Background(), authTok, "read"); !errors.Is(err, sharelink.ErrAuthRequired) {
				t.Fatalf("auth_required err = %v", err)
			}
			if _, err := svc.Redeem(context.Background(), revTok, "read"); !errors.Is(err, sharelink.ErrRevoked) {
				t.Fatalf("revoked err = %v", err)
			}
			if _, err := svc.Redeem(context.Background(), capTok, "read"); err != nil {
				t.Fatalf("consume single use err = %v", err)
			}
			if _, err := svc.Redeem(context.Background(), capTok, "read"); !errors.Is(err, sharelink.ErrUsageExhausted) {
				t.Fatalf("exhausted err = %v", err)
			}
			clk.Advance(2 * time.Minute)
			if _, err := svc.Redeem(context.Background(), expTok, "read"); !errors.Is(err, sharelink.ErrExpired) {
				t.Fatalf("expired err = %v", err)
			}

			evs := sink.snapshot()
			wantResults := []string{"action_denied", "auth_required", "revoked", "allowed", "exhausted", "expired"}
			if len(evs) != len(wantResults) {
				t.Fatalf("audit count = %d, want %d (%+v)", len(evs), len(wantResults), evs)
			}
			for i, want := range wantResults {
				if evs[i].Action != "sharelink.redeem" || evs[i].Result != want {
					t.Fatalf("event[%d] = %+v, want Action=sharelink.redeem Result=%q", i, evs[i], want)
				}
			}
			if evs[1].ActorID != "anonymous" {
				t.Fatalf("anonymous actor mismatch: %+v", evs[1])
			}
		})

		t.Run("boundary-unknown-token-and-sink-error-do-not-break-operations", func(t *testing.T) {
			sink.reset()
			if _, err := svc.Redeem(context.Background(), "nonexistent-token", "read"); !errors.Is(err, sharelink.ErrNotFound) {
				t.Fatalf("unknown token err = %v, want ErrNotFound", err)
			}
			if got := len(sink.snapshot()); got != 0 {
				t.Fatalf("unknown token emitted %d events, want 0", got)
			}

			// Even when AuditSink returns an error, Create/Redeem still complete cleanly.
			sink.mu.Lock()
			sink.err = errors.New("audit sink temporarily unavailable")
			sink.mu.Unlock()
			defer func() {
				sink.mu.Lock()
				sink.err = nil
				sink.mu.Unlock()
			}()

			_, tok, err := svc.Create(alphaCtx, sharelink.CreateRequest{
				ResourceType: "doc", ResourceID: "aud-err", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Hour,
			})
			if err != nil {
				t.Fatalf("Create with failing audit sink: %v", err)
			}
			if _, err := svc.Redeem(context.Background(), tok, "read"); err != nil {
				t.Fatalf("Redeem with failing audit sink: %v", err)
			}
			_ = scope.ScopeRef{}
		})
	})
}
