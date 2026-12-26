package approval_test

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/modules/approval"
	apdb "github.com/pangolin-framework/pangolin/modules/approval/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestRegressionMigratedApproval(t *testing.T) { verifyAllSigners(t, true) }
func TestRegressionBasicStore(t *testing.T)       { verifyAllSigners(t, false) }

func verifyAllSigners(t *testing.T, legacy bool) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "approval.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	defer db.Close()
	apply := func(src fs.FS) {
		t.Helper()
		runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"ap": src}), 4960010, 5000000)
		if err != nil {
			t.Fatal(err)
		}
		if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "ap", Directory: "ap"}}); err != nil {
			t.Fatal(err)
		}
	}
	src := apdb.MigrationsFor(dbport.EngineSQLite)
	snap := map[string]any{"amount": 100}
	if legacy {
		const name = "4960010_approval.sql"
		sql, err := fs.ReadFile(src, name)
		if err != nil {
			t.Fatal(err)
		}
		apply(fstest.MapFS{name: {Data: sql}})
		hash, err := approval.ComputeSnapshotHash(snap)
		if err != nil {
			t.Fatal(err)
		}
		at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		ts := func(n int) any {
			return dbport.TimestampParam(dbport.SQLiteDialect, at.Add(time.Duration(n)*time.Second))
		}
		for _, id := range []string{"returned", "added"} {
			required := 1
			if id == "returned" {
				required = 2
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO pangolin_approval_requests(id,tenant_id,scope_kind,scope_id,resource_type,resource_id,snapshot_hash,maker_kind,maker_id,current_stage,quorum_mode,quorum_required,created_at,updated_at)
        VALUES (?,'t','tenant','t','po',?,?,'user','alice','finance','all',?,?,?)`, id, id, hash, required, ts(0), ts(2)); err != nil {
				t.Fatal(err)
			}
		}
		// The returned request previously visited finance. Keep its original vote for audit.
		for _, row := range []struct {
			id, stage, user, state string
			created                int
			acted                  any
		}{
			{"returned", "finance", "bob", "approved", 0, ts(1)},
			{"returned", "finance", "carol", "cancelled", 0, ts(2)},
			{"returned", "prep", "dave", "cancelled", 2, ts(3)},
			{"returned", "finance", "carol", "pending", 3, nil},
			{"returned", "finance", "ellen", "pending", 3, nil},
			{"added", "finance", "bob", "pending", 0, nil},
			{"added", "finance", "carol", "pending", 1, nil},
		} {
			if _, err := db.ExecContext(ctx, `INSERT INTO pangolin_approval_tasks(id,tenant_id,scope_kind,scope_id,request_id,stage,assignee_kind,assignee_id,state,created_at,acted_at)
        VALUES (?,'t','tenant','t',?,?,'user',?,?,?,?)`, row.id+row.user+row.state, row.id, row.stage, row.user, row.state, ts(row.created), row.acted); err != nil {
				t.Fatal(err)
			}
		}
	}
	apply(src)
	apply(src)
	store, err := apdb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	var port approval.Store = store
	if !legacy {
		port = struct{ approval.Store }{store}
	}
	svc, err := approval.NewService(port)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	user := func(id string) scope.PrincipalRef { return scope.PrincipalRef{Kind: "user", ID: id} }
	tx := func(actor string, fn func(context.Context) error) {
		t.Helper()
		identity := func(context.Context) (scope.PrincipalRef, string, bool) { return user(actor), "t", true }
		reg, err := scope.NewRegistry(identity, scope.TenantScopeProvider{Identity: identity})
		if err != nil {
			t.Fatal(err)
		}
		c, err := reg.Bind(ctx, scope.ScopeRef{Kind: "tenant", ID: "t", TenantID: "t"})
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.Within(c, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, fn); err != nil {
			t.Fatal(err)
		}
	}
	vote := func(request, actor, want string) {
		t.Helper()
		var task string
		if err := db.QueryRowContext(ctx, "SELECT id FROM pangolin_approval_tasks WHERE request_id=? AND assignee_id=? AND state='pending'", request, actor).Scan(&task); err != nil {
			t.Fatal(err)
		}
		var result approval.Request
		tx(actor, func(c context.Context) error {
			var e error
			result, e = svc.Decide(c, task, true, snap, "yes")
			return e
		})
		var status string
		if err := db.QueryRowContext(ctx, "SELECT status FROM pangolin_approval_requests WHERE id=?", request).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if result.Status != want || status != want || result.QuorumRequired != 2 {
			t.Fatalf("%s after %s: service=%s db=%s required=%d want %s and 2", request, actor, result.Status, status, result.QuorumRequired, want)
		}
	}
	if legacy {
		vote("returned", "carol", "pending")
		vote("returned", "ellen", "approved")
		vote("added", "bob", "pending")
		vote("added", "carol", "approved")
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pangolin_approval_tasks WHERE id='returnedbobapproved' AND state='approved'").Scan(&n); err != nil || n != 1 {
			t.Fatal("lost previous vote", err)
		}
	} else {
		var r approval.Request
		tx("alice", func(c context.Context) error {
			var e error
			r, _, e = svc.Submit(c, approval.SubmitRequest{ResourceType: "po", ResourceID: "new", Snapshot: snap, QuorumMode: approval.QuorumAll, Assignees: []scope.PrincipalRef{user("bob")}})
			return e
		})
		tx("bob", func(c context.Context) error { _, e := svc.AddSigner(c, r.ID, user("carol")); return e })
		vote(r.ID, "bob", "pending")
		vote(r.ID, "carol", "approved")
	}
}
