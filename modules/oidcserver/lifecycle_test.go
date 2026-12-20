package oidcserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
)

type checkedAudit struct {
	op.AuditReader
	t *testing.T
}

// Exercise the blocking worker deterministically, including its second
// sleep, without waiting for real time or leaving a background goroutine.
type tickOnce struct {
	clock.TimerClock
	ticks int
}

func (c *tickOnce) Sleep(ctx context.Context, d time.Duration) error {
	c.ticks++
	if c.ticks == 1 {
		return nil
	}
	return context.Canceled
}

func (a checkedAudit) Query(c context.Context, f audit.QueryFilter) (audit.QueryPage, error) {
	p, e := a.AuditReader.Query(c, f)
	if e != nil {
		a.t.Errorf("query failed %v", e)
	}
	return p, e
}

// Exercise the same encrypted database across restart and cleanup. Simulate
// v1 rows that predate explicit retention deadlines.
func checkCleanup(t *testing.T, cfg op.Config, ctx context.Context) {
	t.Helper()
	now := cfg.Clock.Now().UTC()
	fake := clock.NewFake(now)
	ticker := &tickOnce{TimerClock: fake}
	cfg.Clock = ticker
	server := must(op.New(ctx, cfg))
	root := t.Context()
	if _, e := cfg.Store.Delete(root, "grant", "old", 1); e == nil {
		t.Fatal("unbound delete")
	}
	if server.RunCleanup(root, 0, 1) == nil {
		t.Fatal("busy loop")
	}
	if e := server.RunCleanup(root, time.Second, 2); !errors.Is(e, context.Canceled) || ticker.ticks != 2 {
		t.Fatal("worker did not stop", e)
	}
	if _, err := server.Cleanup(root, op.Cursor{}, 0); err == nil {
		t.Fatal("unbounded sweep")
	}
	if _, err := server.Cleanup(root, op.Cursor{Kind: "client"}, 10); err == nil {
		t.Fatal("arbitrary sweep")
	}
	write := func(c context.Context, kind, id string, v any) error {
		return cfg.Store.Write(c, kind, id, 0, must(json.Marshal(v)))
	}
	ok(cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		for _, k := range []string{"interaction", "logout"} {
			if e := write(c, k, "old", map[string]any{"expires_at": now.Add(-48 * time.Hour).Unix()}); e != nil {
				return e
			}
		}
		if e := write(c, "jti", "old", now.Add(-30*24*time.Hour).Unix()); e != nil {
			return e
		}
		if e := write(c, "grant", "old", map[string]any{"created_at": now.Add(-30 * 24 * time.Hour).Unix()}); e != nil {
			return e
		}
		if e := write(c, "refresh", "old", "old"); e != nil {
			return e
		}
		if e := write(c, "code", "old", "old"); e != nil {
			return e
		}
		if e := write(c, "consent", "old", map[string]any{"Revoked": true}); e != nil {
			return e
		}
		if e := write(c, "interaction", "keep", map[string]any{"expires_at": now.Add(time.Hour).Unix()}); e != nil {
			return e
		}
		if e := write(c, "grant", "keep", map[string]any{"created_at": now.Unix()}); e != nil {
			return e
		}
		if e := write(c, "refresh", "keep", "keep"); e != nil {
			return e
		}
		if deleted, e := cfg.Store.Delete(c, "grant", "keep", 2); e != nil || deleted {
			return errors.New("stale delete succeeded")
		}
		if e := write(c, "external", "dangling", map[string]string{"Interaction": "missing"}); e != nil {
			return e
		}
		if e := write(c, "external", "pending", map[string]string{"Interaction": "keep"}); e != nil {
			return e
		}
		if _, err := server.Cleanup(c, op.Cursor{}, 10); err == nil {
			return errors.New("nested sweep")
		}
		return nil
	}))
	sweep := func() {
		var cursor op.Cursor
		for range 1000 {
			page := must(server.Cleanup(root, cursor, 7))
			if page.Scanned > 7 || page.Deleted > page.Scanned {
				t.Fatal("invalid batch size")
			}
			if page.Next.Kind == "" {
				return
			}
			cursor = page.Next
		}
		t.Fatal("cleanup did not terminate")
	}
	sweep()
	check := func(kind, id string, want bool) {
		t.Helper()
		ok(cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
			_, rev, err := cfg.Store.Read(c, kind, id)
			if (rev > 0) != want {
				return errors.New("unexpected retention: " + kind + "/" + id)
			}
			return err
		}))
	}
	for _, k := range []string{"interaction", "logout", "jti", "grant", "refresh", "code", "consent"} {
		check(k, "old", false)
	}
	for _, k := range []string{"interaction", "grant", "refresh"} {
		check(k, "keep", true)
	}
	check("client", "demo", true)
	check("external", "dangling", false)
	check("external", "pending", true)
	fake.Advance(72 * time.Hour)
	sweep()
	check("interaction", "keep", false)
	check("external", "pending", false)
	check("client", "demo", true)
	ok(cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if e := write(c, "interaction", "a", map[string]any{"expires_at": now.Unix()}); e != nil {
			return e
		}
		return cfg.Store.Write(c, "interaction", "b", 0, []byte("{"))
	}))
	ticker.ticks = 0
	if e := server.RunCleanup(root, time.Second, 500); e == nil || errors.Is(e, context.Canceled) {
		t.Fatal("bad row did not abort page")
	}
	check("interaction", "a", true)
}

func TestAdminSchema(t *testing.T) {
	var doc struct {
		Paths   map[string]map[string]json.RawMessage
		OpenAPI string
	}
	ok(json.Unmarshal(op.AdminOpenAPI(), &doc))
	if doc.OpenAPI == "" || len(doc.Paths) != 19 {
		t.Fatalf("admin paths: %d", len(doc.Paths))
	}
	for _, p := range []string{"issuer", "keys", "claim-mappings", "scopes", "audiences", "capabilities", "operations/{operationId}", "audit", "clients", "clients/{id}", "grants", "consents", "sessions"} {
		if len(doc.Paths["/"+p]["get"]) == 0 {
			t.Fatal("missing read", p)
		}
	}
	for _, p := range []string{"clients", "clients/{id}/rotate-secret", "clients/{id}/enable", "clients/{id}/disable", "grants/{id}/revoke", "sessions/{id}/revoke", "consents/{id}/revoke"} {
		if len(doc.Paths["/"+p]["post"]) == 0 {
			t.Fatal("missing command", p)
		}
	}
	if len(doc.Paths["/clients/{id}"]["put"]) == 0 {
		t.Fatal("missing edit")
	}
}
