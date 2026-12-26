package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	evdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type staticAuthz struct{ err error }

func (a staticAuthz) Authorize(context.Context, string) error { return a.err }

func TestEventsAdminStatsListDeadAndReplay(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ev_admin.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	sources := migration.JoinFS(map[string]fs.FS{
		"audit":  audit.MigrationsFor(dbport.EngineSQLite),
		"scope":  migration.ScopeMigrationsFor(dbport.EngineSQLite),
		"events": evdb.MigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "events", DependsOn: []string{"scope"}, Directory: "events"},
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = db.ExecContext(ctx, `INSERT INTO pangolin_resource_scopes(tenant_id,scope_kind,scope_id,state,version) VALUES('t1','tenant','t1','active',1)`)

	clk := clock.NewFake(time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC))
	pol := outbox.Policy{Lease: 5 * time.Second, SendTimeout: time.Second, RetryInitial: time.Second, RetryMax: 10 * time.Second, MaxAttempts: 1}
	st, err := evdb.NewStore(db, dbport.SQLiteDialect, pol, evdb.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "ops"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	// Insert one dead outbox event and one dead inbox event.
	env := distributed.Envelope{
		ID: "evt-dead-1", Type: "order.created", SchemaVersion: 1,
		OccurredAt: clk.Now().Add(-10 * time.Minute), TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		Producer: "orders", CorrelationID: "c1", Payload: json.RawMessage(`{"x":1}`),
	}
	raw, _ := distributed.Encode(env)
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return st.Append(uCtx, env, raw)
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = db.ExecContext(ctx, `UPDATE pangolin_events_outbox SET state='dead', attempts=3, last_error='boom' WHERE event_id='evt-dead-1'`)

	if err := st.Persist(ctx, "g1", env, raw, "orders"); err != nil {
		t.Fatal(err)
	}
	_, _ = db.ExecContext(ctx, `UPDATE pangolin_events_inbox SET state='dead', attempts=3 WHERE event_id='evt-dead-1'`)

	// Invalid queue name rejected.
	if _, err := st.AdminStats(ctx, "bogus"); !errors.Is(err, evdb.ErrCapacity) {
		t.Fatalf("bad AdminStats = %v", err)
	}
	if _, err := st.ListDead(ctx, "bogus", 10, 0); !errors.Is(err, evdb.ErrCapacity) {
		t.Fatalf("bad ListDead = %v", err)
	}

	// AdminStats & ListDead for outbox and inbox.
	outStats, err := st.AdminStats(ctx, "outbox")
	if err != nil || outStats.Dead != 1 {
		t.Fatalf("outStats = (%+v, %v)", outStats, err)
	}
	inStats, err := st.AdminStats(ctx, "inbox")
	if err != nil || inStats.Dead != 1 {
		t.Fatalf("inStats = (%+v, %v)", inStats, err)
	}
	outDead, err := st.ListDead(ctx, "outbox", 0, -5)
	if err != nil || len(outDead) != 1 || outDead[0].LastError != "boom" {
		t.Fatalf("outDead = (%+v, %v)", outDead, err)
	}
	inDead, err := st.ListDead(ctx, "inbox", 500, 0)
	if err != nil || len(inDead) != 1 || inDead[0].ConsumerGroup != "g1" {
		t.Fatalf("inDead = (%+v, %v)", inDead, err)
	}

	// ReplayDeadBatch guardrails.
	if _, err := st.ReplayDeadBatch(aCtx, nil, "outbox", []string{"evt-dead-1"}, "t"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("nil authz = %v", err)
	}
	if _, err := st.ReplayDeadBatch(aCtx, staticAuthz{err: scope.ErrDenied}, "outbox", []string{"evt-dead-1"}, "t"); err == nil {
		t.Fatal("denied authz should fail")
	}
	if _, err := st.ReplayDeadBatch(aCtx, staticAuthz{}, "outbox", []string{"evt-dead-1"}, "t"); err == nil {
		t.Fatal("outside UOW should fail")
	}

	// Authorized ReplayDeadBatch for outbox + inbox inside UOW writes audit records.
	var nOut, nIn int64
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		var rErr error
		nOut, rErr = st.ReplayDeadBatch(uCtx, staticAuthz{}, "outbox", []string{"evt-dead-1"}, "tr-out")
		if rErr != nil {
			return rErr
		}
		nIn, rErr = st.ReplayDeadBatch(uCtx, staticAuthz{}, "inbox", []string{"evt-dead-1"}, "tr-in")
		return rErr
	}); err != nil || nOut != 1 || nIn != 1 {
		t.Fatalf("ReplayDeadBatch = (%d, %d, %v)", nOut, nIn, err)
	}
	var auditCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pangolin_audit_records WHERE action='events.dlq.replay'`).Scan(&auditCount); err != nil || auditCount != 2 {
		t.Fatalf("audit count = (%d, %v), want 2", auditCount, err)
	}
}
