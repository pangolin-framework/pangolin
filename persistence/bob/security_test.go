package bob_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	pangobob "github.com/pangolin-framework/pangolin/persistence/bob"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/stephenafamo/bob"
	"github.com/stephenafamo/bob/clause"
	bobsqlite "github.com/stephenafamo/bob/dialect/sqlite"
	"github.com/stephenafamo/bob/dialect/sqlite/dialect"
	"github.com/stephenafamo/bob/dialect/sqlite/dm"
	"github.com/stephenafamo/bob/dialect/sqlite/sm"
	"github.com/stephenafamo/bob/dialect/sqlite/um"
	"github.com/stephenafamo/bob/expr"
	"github.com/stephenafamo/scan"
)

type publishedFilter interface {
	PublishedOnly() bool
}

type customWhereable struct {
	conds []any
}

func (c *customWhereable) AppendWhere(e ...any) {
	c.conds = append(c.conds, e...)
}

type ptrWhereWrapper struct {
	*clause.Where
}

type nestedWhereWrapper struct {
	clause.Where
}

type outerNestedWhereWrapper struct {
	nestedWhereWrapper
}

type outerPtrNestedWhereWrapper struct {
	*nestedWhereWrapper
}

type noColsRows struct {
	closed bool
	err    error
}

func (r *noColsRows) Next() bool        { return false }
func (r *noColsRows) Scan(...any) error { return nil }
func (r *noColsRows) Close()            { r.closed = true }
func (r *noColsRows) Err() error        { return r.err }

type stubNoColsExec struct {
	key  string
	rows database.Rows
}

func (e *stubNoColsExec) DatabaseKey() string { return e.key }
func (e *stubNoColsExec) Exec(context.Context, string, ...any) (database.ExecResult, error) {
	return database.ExecResult{RowsAffected: 1, LastInsertID: 42}, nil
}
func (e *stubNoColsExec) QueryWrite(context.Context, string, ...any) (database.Rows, error) {
	return e.rows, nil
}
func (e *stubNoColsExec) Query(context.Context, string, ...any) (database.Rows, error) {
	return e.rows, nil
}
func (e *stubNoColsExec) QueryRow(context.Context, string, ...any) database.Row      { return nil }
func (e *stubNoColsExec) QueryRowWrite(context.Context, string, ...any) database.Row { return nil }

type stubBinder struct {
	exec database.Executor
}

func (b stubBinder) DatabaseKey() string                             { return b.exec.DatabaseKey() }
func (b stubBinder) Bind(context.Context) (database.Executor, error) { return b.exec, nil }

type stubNoColsResource struct {
	exec database.Executor
}

func (r stubNoColsResource) DatabaseKey() string { return r.exec.DatabaseKey() }
func (r stubNoColsResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return database.WithExecutor(ctx, stubBinder{exec: r.exec}), stubTx{}, nil
}

type stubTx struct{}

func (stubTx) Commit(context.Context) error   { return nil }
func (stubTx) Rollback(context.Context) error { return nil }

func setupBooksSQLite(t *testing.T) (*sqlite.Resource, uow.UnitOfWorkManager) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "bob_security.db"),
		MaxOpen: 4,
		Key:     "bob-sec-sqlite",
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	_, err = res.Pool().Exec(`
		CREATE TABLE books (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			scope_kind TEXT NOT NULL,
			scope_id TEXT NOT NULL,
			title TEXT NOT NULL,
			status TEXT NOT NULL,
			deleted_at TEXT
		);
		INSERT INTO books VALUES ('b1', 't-a', 'tenant', 't-a', 'Active A', 'published', NULL);
		INSERT INTO books VALUES ('b2', 't-a', 'tenant', 't-a', 'Deleted A', 'published', '2026-01-01T00:00:00Z');
		INSERT INTO books VALUES ('b3', 't-b', 'tenant', 't-b', 'Active B', 'published', NULL);
		INSERT INTO books VALUES ('b4', 't-a', 'tenant', 't-a', 'Draft A', 'draft', NULL);
	`)
	if err != nil {
		t.Fatalf("seed schema: %v", err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	return res, mgr
}

func TestBobORPrecedenceIsolationBypassBlocked(t *testing.T) {
	_, mgr := setupBooksSQLite(t)
	ctxA := testScopedCtx(t, "t-a")
	ctxB := testScopedCtx(t, "t-b")
	exec := pangobob.Executor{}

	type bookRow struct {
		ID    string `db:"id"`
		Title string `db:"title"`
	}

	ownerMod := pangobob.ContextualOwnerMod[*dialect.SelectQuery]("", database.OwnerModeScopeAware)
	softDelMod := pangobob.ContextualSoftDeleteMod[*dialect.SelectQuery]("", "")
	pubMod := pangobob.ContextualFilterMod[publishedFilter, *dialect.SelectQuery](func() bob.Expression {
		return expr.OP("OR",
			expr.OP("=", expr.Quote("status"), expr.Arg("published")),
			expr.OP("=", expr.Quote("status"), expr.Arg("featured")),
		)
	})

	// 1. Adversarial expr.OP("OR", ...) MUST render parenthesized AND never leak t-b or deleted rows.
	err := mgr.Within(ctxA, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q := bobsqlite.Select(
			sm.Columns("id", "title"),
			sm.From("books"),
			sm.Where(expr.OP("OR",
				expr.OP("=", expr.Quote("id"), expr.Arg("b1")),
				expr.OP("=", expr.Quote("id"), expr.Arg("b3")),
			)),
		)
		txCtx, err := ownerMod.Apply(txCtx, q.Expression)
		if err != nil {
			return err
		}
		txCtx, err = softDelMod.Apply(txCtx, q.Expression)
		if err != nil {
			return err
		}
		txCtx, err = pubMod.Apply(txCtx, q.Expression)
		if err != nil {
			return err
		}

		sqlStr, args, err := q.Build(txCtx)
		if err != nil {
			return err
		}
		wantSubstrings := []string{
			`("id" = ?1 OR "id" = ?2)`,
			`AND ("tenant_id" = ?3 AND "scope_kind" = ?4 AND "scope_id" = ?5)`,
			`AND ("deleted_at" IS NULL)`,
			`AND ("status" = ?6 OR "status" = ?7)`,
		}
		for _, want := range wantSubstrings {
			if !strings.Contains(sqlStr, want) {
				t.Fatalf("SQL missing parenthesized clause %q:\n%s", want, sqlStr)
			}
		}
		if len(args) != 7 {
			t.Fatalf("unexpected arg count %d: %#v", len(args), args)
		}

		rows, err := bob.All(txCtx, exec, q, scan.StructMapper[bookRow]())
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].ID != "b1" {
			t.Fatalf("OR precedence bypass leaked rows: got %+v", rows)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expr.OP OR test: %v", err)
	}

	// 2. Chain .Or(...) targeting foreign tenant row b3 and deleted row b2 MUST only return b1.
	err = mgr.Within(ctxA, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q := bobsqlite.Select(
			sm.Columns("id", "title"),
			sm.From("books"),
			sm.Where(
				bobsqlite.Quote("id").EQ(bobsqlite.Arg("b1")).
					Or(bobsqlite.Quote("id").EQ(bobsqlite.Arg("b2"))).
					Or(bobsqlite.Quote("id").EQ(bobsqlite.Arg("b3"))),
			),
		)
		q.Expression.AppendContextualMod(ownerMod, softDelMod)

		sqlStr, _, err := q.Build(txCtx)
		if err != nil {
			return err
		}
		if !strings.Contains(sqlStr, `AND ("tenant_id" = `) || !strings.Contains(sqlStr, `AND ("deleted_at" IS NULL)`) {
			t.Fatalf("rendered SQL not safely grouped: %s", sqlStr)
		}

		rows, err := bob.All(txCtx, exec, q, scan.StructMapper[bookRow]())
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].ID != "b1" {
			t.Fatalf(".Or(...) query leaked rows: got %+v", rows)
		}
		return nil
	})
	if err != nil {
		t.Fatalf(".Or test: %v", err)
	}

	// 3. UPDATE and DELETE with OR predicates MUST NOT mutate another tenant's rows.
	err = mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		u := bobsqlite.Update(
			um.Table("books"),
			um.SetCol("title").ToArg("Hacked"),
			um.Where(expr.OP("OR",
				expr.OP("=", expr.Quote("id"), expr.Arg("b1")),
				expr.OP("=", expr.Quote("id"), expr.Arg("b3")),
			)),
		)
		u.Expression.AppendContextualMod(
			pangobob.ContextualOwnerMod[*dialect.UpdateQuery]("", database.OwnerModeTenantOnly),
			pangobob.ContextualSoftDeleteMod[*dialect.UpdateQuery]("", "deleted_at"),
		)
		if _, err := u.Exec(txCtx, exec); err != nil {
			return err
		}

		d := bobsqlite.Delete(
			dm.From("books"),
			dm.Where(expr.OP("OR",
				expr.OP("=", expr.Quote("id"), expr.Arg("b4")),
				expr.OP("=", expr.Quote("id"), expr.Arg("b3")),
			)),
		)
		d.Expression.AppendContextualMod(
			pangobob.ContextualOwnerMod[*dialect.DeleteQuery]("", database.OwnerModeScopeAware),
		)
		if _, err := d.Exec(txCtx, exec); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("update/delete OR test: %v", err)
	}

	// Verify tenant t-b's b3 was NEVER touched by t-a's OR UPDATE or OR DELETE.
	err = mgr.Within(ctxB, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q := bobsqlite.Select(sm.Columns("id", "title"), sm.From("books"))
		q.Expression.AppendContextualMod(ownerMod)
		rows, err := bob.All(txCtx, exec, q, scan.StructMapper[bookRow]())
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].ID != "b3" || rows[0].Title != "Active B" {
			t.Fatalf("tenant t-b row corrupted by t-a OR statement: %+v", rows)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify t-b: %v", err)
	}
}

func TestBobModsAliasesEdgeCasesAndExecutorAdapters(t *testing.T) {
	_, mgr := setupBooksSQLite(t)
	ctxA := testScopedCtx(t, "t-a")
	exec := pangobob.Executor{}

	// 1. Alias quoting on OwnerMod, SoftDeleteMod, and FilterMod + disabled/nil filter branches.
	q := bobsqlite.Select(
		sm.Columns(expr.Quote("b", "id")),
		sm.From("books").As("b"),
		sm.Where(expr.OP("OR", expr.OP("=", expr.Quote("b", "id"), expr.Arg("b1")), expr.OP("=", expr.Quote("b", "id"), expr.Arg("b3")))),
	)
	aliasOwner := pangobob.ContextualOwnerMod[*dialect.SelectQuery]("b", database.OwnerModeTenantOnly)
	aliasSoft := pangobob.ContextualSoftDeleteMod[*dialect.SelectQuery]("b", "deleted_at")
	nilPredMod := pangobob.ContextualFilterMod[publishedFilter, *dialect.SelectQuery](nil)
	returnsNilMod := pangobob.ContextualFilterMod[publishedFilter, *dialect.SelectQuery](func() bob.Expression { return nil })
	disabledCtx, err := datafilter.WithDisabled[publishedFilter](ctxA)
	if err != nil {
		t.Fatalf("WithDisabled: %v", err)
	}
	activeMod := pangobob.ContextualFilterMod[publishedFilter, *dialect.SelectQuery](func() bob.Expression {
		return expr.OP("=", expr.Quote("b", "status"), expr.Arg("published"))
	})
	q.Expression.AppendContextualMod(aliasOwner, aliasSoft, nilPredMod, returnsNilMod, activeMod)
	sqlStr, _, err := q.Build(disabledCtx)
	if err != nil {
		t.Fatalf("Build aliased query: %v", err)
	}
	if !strings.Contains(sqlStr, `("b"."tenant_id" = ?3)`) || !strings.Contains(sqlStr, `("b"."deleted_at" IS NULL)`) || strings.Contains(sqlStr, `"status"`) {
		t.Fatalf("unexpected aliased SQL: %s", sqlStr)
	}

	// 2. Negative tests: missing scope and unknown OwnerMode fail closed.
	if _, err := aliasOwner.Apply(context.Background(), q.Expression); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied without binding, got %v", err)
	}
	badOwner := pangobob.ContextualOwnerMod[*dialect.SelectQuery]("", database.OwnerMode(99))
	if _, err := badOwner.Apply(ctxA, q.Expression); !errors.Is(err, database.ErrInvalidQuerySpec) {
		t.Fatalf("expected ErrInvalidQuerySpec for unknown OwnerMode, got %v", err)
	}

	// 3. Direct *clause.Where, embedded pointer/nested struct Whereables, and custom Whereable.
	directWhere := &clause.Where{Conditions: []any{expr.OP("OR", expr.Raw("a = 1"), expr.Raw("b = 2"))}}
	if _, err := pangobob.ContextualOwnerMod[*clause.Where]("", database.OwnerModeTenantOnly).Apply(ctxA, directWhere); err != nil {
		t.Fatalf("direct *clause.Where: %v", err)
	}
	if len(directWhere.Conditions) != 2 {
		t.Fatalf("expected 2 grouped conditions on *clause.Where, got %d", len(directWhere.Conditions))
	}

	ptrW := &ptrWhereWrapper{Where: &clause.Where{Conditions: []any{expr.Raw("x = 1 OR y = 2")}}}
	if _, err := pangobob.ContextualOwnerMod[*ptrWhereWrapper]("", database.OwnerModeTenantOnly).Apply(ctxA, ptrW); err != nil {
		t.Fatalf("ptrWhereWrapper: %v", err)
	}
	nestedW := &outerNestedWhereWrapper{nestedWhereWrapper: nestedWhereWrapper{Where: clause.Where{Conditions: []any{expr.Raw("x = 1 OR y = 2")}}}}
	if _, err := pangobob.ContextualOwnerMod[*outerNestedWhereWrapper]("", database.OwnerModeTenantOnly).Apply(ctxA, nestedW); err != nil {
		t.Fatalf("outerNestedWhereWrapper: %v", err)
	}
	ptrNestedW := &outerPtrNestedWhereWrapper{nestedWhereWrapper: &nestedWhereWrapper{Where: clause.Where{Conditions: []any{expr.Raw("x = 1 OR y = 2")}}}}
	if _, err := pangobob.ContextualOwnerMod[*outerPtrNestedWhereWrapper]("", database.OwnerModeTenantOnly).Apply(ctxA, ptrNestedW); err != nil {
		t.Fatalf("outerPtrNestedWhereWrapper: %v", err)
	}
	customW := &customWhereable{}
	if _, err := pangobob.ContextualOwnerMod[*customWhereable]("", database.OwnerModeTenantOnly).Apply(ctxA, customW); err != nil {
		t.Fatalf("customWhereable: %v", err)
	}
	if len(customW.conds) != 1 {
		t.Fatalf("expected 1 condition on customWhereable, got %d", len(customW.conds))
	}

	// 4. Executor guards outside UOW and WithWriteQueryIntent routing through QueryWrite.
	if _, err := exec.ExecContext(ctxA, "SELECT 1"); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("ExecContext outside UOW: %v", err)
	}
	if _, err := exec.QueryContext(ctxA, "SELECT 1"); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("QueryContext outside UOW: %v", err)
	}

	err = mgr.Within(ctxA, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		wCtx := pangobob.WithWriteQueryIntent(txCtx)
		if _, err := exec.QueryContext(wCtx, "SELECT 1"); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("QueryContext with write intent in ReadOnly UOW: %v", err)
		}
		return uow.ErrReadOnly
	})
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("expected ReadOnly failure, got %v", err)
	}

	err = mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		wCtx, err := pangobob.WriteGuardHook(txCtx, exec, struct{}{})
		if err != nil {
			return err
		}
		rows, err := exec.QueryContext(wCtx, "INSERT INTO books VALUES (?, ?, ?, ?, ?, ?, NULL) RETURNING id", "b9", "t-a", "tenant", "t-a", "Returning", "published")
		if err != nil {
			return err
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil || len(cols) != 1 || cols[0] != "id" {
			t.Fatalf("unexpected columns: %v err=%v", cols, err)
		}
		if !rows.Next() {
			t.Fatalf("expected returning row")
		}
		var id string
		if err := rows.Scan(&id); err != nil || id != "b9" {
			t.Fatalf("unexpected scan: id=%q err=%v", id, err)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("QueryWrite returning test: %v", err)
	}

	// 5. rowsAdapter ErrColumnsUnsupported and execResultAdapter LastInsertId.
	rowsErr := errors.New("cursor-boom")
	stubExec := &stubNoColsExec{key: "nocols", rows: &noColsRows{err: rowsErr}}
	stubMgr, err := uow.NewManager(stubNoColsResource{exec: stubExec}, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatalf("stubMgr: %v", err)
	}
	err = stubMgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		res, err := exec.ExecContext(txCtx, "INSERT INTO x VALUES(1)")
		if err != nil {
			return err
		}
		if id, err := res.LastInsertId(); err != nil || id != 42 {
			t.Fatalf("LastInsertId = (%d, %v), want (42, nil)", id, err)
		}
		rows, err := exec.QueryContext(txCtx, "SELECT 1")
		if err != nil {
			return err
		}
		if _, err := rows.Columns(); !errors.Is(err, pangobob.ErrColumnsUnsupported) {
			t.Fatalf("expected ErrColumnsUnsupported, got %v", err)
		}
		if !errors.Is(rows.Err(), rowsErr) {
			t.Fatalf("expected rowsErr, got %v", rows.Err())
		}
		_ = rows.Close()
		return nil
	})
	if err != nil {
		t.Fatalf("stubMgr Within: %v", err)
	}

	// 6. Concurrent tenant-isolated queries with OR predicates never leak across tenants.
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tenant := "t-a"
			wantID := "b1"
			if idx%2 == 1 {
				tenant = "t-b"
				wantID = "b3"
			}
			tCtx := testScopedCtx(t, tenant)
			err := mgr.Within(tCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
				q := bobsqlite.Select(
					sm.Columns("id"),
					sm.From("books"),
					sm.Where(expr.OP("OR",
						expr.OP("=", expr.Quote("id"), expr.Arg("b1")),
						expr.OP("=", expr.Quote("id"), expr.Arg("b3")),
					)),
				)
				q.Expression.AppendContextualMod(
					pangobob.ContextualOwnerMod[*dialect.SelectQuery]("", database.OwnerModeScopeAware),
					pangobob.ContextualSoftDeleteMod[*dialect.SelectQuery]("", "deleted_at"),
				)
				type idRow struct {
					ID string `db:"id"`
				}
				rows, err := bob.All(txCtx, exec, q, scan.StructMapper[idRow]())
				if err != nil {
					return err
				}
				if len(rows) != 1 || rows[0].ID != wantID {
					return errors.New("cross-tenant leak under concurrency")
				}
				return nil
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent isolation test failed: %v", err)
	}
}
