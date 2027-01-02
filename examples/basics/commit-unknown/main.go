// Package main demonstrates handling UOW_COMMIT_UNKNOWN, mapping it to HTTP 503
// Problem Details via transport/http.WriteError, and reconciling the true outcome
// with idempotency.Store.Query in a fresh read-only UOW.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

const (
	modeNormal int32 = iota
	modeCommitThenDropWire
	modeDropBeforeCommit
)

type ambiguousCommitResource struct {
	base *sqlite.Resource
	mode atomic.Int32
}

func (r *ambiguousCommitResource) DatabaseKey() string { return r.base.DatabaseKey() }

func (r *ambiguousCommitResource) RequiresTransaction() bool { return r.base.RequiresTransaction() }

func (r *ambiguousCommitResource) Begin(ctx context.Context, o uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	txCtx, tx, err := r.base.Begin(ctx, o)
	if err != nil {
		return nil, nil, err
	}
	// Preserve the exact txCtx returned by sqlite.Resource so database.Current(ctx) continues to work.
	return txCtx, &ambiguousCommitTx{Transaction: tx, mode: r.mode.Load()}, nil
}

type ambiguousCommitTx struct {
	uow.Transaction
	mode int32
}

func (t *ambiguousCommitTx) Commit(ctx context.Context) error {
	switch t.mode {
	case modeCommitThenDropWire:
		if err := t.Transaction.Commit(ctx); err != nil {
			return err
		}
		return errors.New("connection reset after COMMIT")
	case modeDropBeforeCommit:
		_ = t.Transaction.Rollback(ctx)
		return context.DeadlineExceeded
	default:
		return t.Transaction.Commit(ctx)
	}
}

func (t *ambiguousCommitTx) Flush(ctx context.Context) error {
	if f, ok := t.Transaction.(interface{ Flush(context.Context) error }); ok {
		return f.Flush(ctx)
	}
	return nil
}

func (t *ambiguousCommitTx) BeforeCommit(ctx context.Context) error {
	if f, ok := t.Transaction.(interface{ BeforeCommit(context.Context) error }); ok {
		return f.BeforeCommit(ctx)
	}
	return nil
}

func (t *ambiguousCommitTx) Prepare(ctx context.Context) error {
	if f, ok := t.Transaction.(interface{ Prepare(context.Context) error }); ok {
		return f.Prepare(ctx)
	}
	return nil
}

func (t *ambiguousCommitTx) Release(ctx context.Context) error {
	if f, ok := t.Transaction.(interface{ Release(context.Context) error }); ok {
		return f.Release(ctx)
	}
	return nil
}

func (t *ambiguousCommitTx) CommitFailureOutcome(error) uow.Outcome { return uow.Unknown }

type orderRow struct {
	ID     string
	Status string
}

var ordersMeta = database.MustEntityMeta[orderRow](database.EntityConfig{
	Table:     "orders",
	OwnerMode: database.OwnerModeScopeAware,
})

var ordersSchema = fstest.MapFS{
	"5000001_orders.sql": &fstest.MapFile{
		Data: []byte(`-- +goose Up
CREATE TABLE orders (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  status TEXT NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
);
-- +goose Down
SELECT 1;
`),
	},
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	clk := clock.NewSentinelFake()

	tmpDir, err := os.MkdirTemp("", "pangolin-commit-unknown-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	sqlRes, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(tmpDir, "demo.db"),
		MaxOpen: 4,
	})
	if err != nil {
		return err
	}
	defer sqlRes.Pool().Close()

	migFS := migration.JoinFS(map[string]fs.FS{
		"idempotency": idempotency.MigrationsFor(database.EngineSQLite),
		"orders":      ordersSchema,
	})
	migRunner, err := migration.New(sqlRes.Pool(), database.SQLiteDialect, migFS, 0, 9999999)
	if err != nil {
		return err
	}
	if err := migRunner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "idempotency", Directory: "idempotency"},
		{Module: "orders", DependsOn: []string{"idempotency"}, Directory: "orders"},
	}); err != nil {
		return err
	}

	res := &ambiguousCommitResource{base: sqlRes}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		return err
	}

	copyBytes := func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
	idemStore, err := idempotency.New(idempotency.Config{
		MaxKeyBytes:  128,
		MaxBodyBytes: 1 << 20,
		RetryWindow:  time.Hour,
		Retention:    24 * time.Hour,
		Protect:      copyBytes,
		Unprotect:    copyBytes,
		Dialect:      database.SQLiteDialect,
		Clock:        clk,
	}, func(context.Context, string) error { return nil })
	if err != nil {
		return err
	}

	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "tenant-a", true
	})
	aliceCtx, err := resolver.Bind(ctx, scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"})
	if err != nil {
		return err
	}

	createOrder := func(key, orderID string) error {
		reqBody := []byte(fmt.Sprintf(`{"orderId":%q}`, orderID))
		_, cmdErr := application.CommandResult(aliceCtx, mgr, func(work context.Context) ([]byte, error) {
			payload, _, execErr := idemStore.Execute(work, "orders.create", key, reqBody, func(txCtx context.Context) ([]byte, error) {
				q, args, buildErr := ordersMeta.BuildInsert(txCtx, database.SQLiteDialect, []database.ColumnValue{
					{Column: "id", Value: orderID},
					{Column: "status", Value: "created"},
				})
				if buildErr != nil {
					return nil, buildErr
				}
				ex, curErr := database.Current(txCtx)
				if curErr != nil {
					return nil, curErr
				}
				if _, sqlErr := ex.Exec(txCtx, q, args...); sqlErr != nil {
					return nil, sqlErr
				}
				return []byte(fmt.Sprintf(`{"orderId":%q,"status":"created"}`, orderID)), nil
			})
			return payload, execErr
		})
		return cmdErr
	}

	reconcile := func(key string) (idempotency.Result, error) {
		res.mode.Store(modeNormal)
		return application.QueryResult(aliceCtx, mgr, func(work context.Context) (idempotency.Result, error) {
			return idemStore.Query(work, "orders.create", key)
		})
	}

	// Scenario A: Commit succeeded on SQLite, then wire dropped before acknowledgment.
	res.mode.Store(modeCommitThenDropWire)
	errA := createOrder("idem-committed", "O-101")
	var uowErrA uow.Error
	scenarioAUnknown := errors.Is(errA, uow.ErrCommitUnknown) && errors.As(errA, &uowErrA) && uowErrA.Outcome() == uow.Unknown

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/orders", nil)
	transport.WriteError(rec, httpReq, errA)
	var prob transport.Problem
	if uErr := json.Unmarshal(rec.Body.Bytes(), &prob); uErr != nil {
		return uErr
	}
	if rec.Code != http.StatusServiceUnavailable || prob.Code != "UOW_COMMIT_UNKNOWN" || prob.Outcome != "unknown" || prob.TransactionCode != "UOW_COMMIT_UNKNOWN" || prob.OperationID == "" {
		return fmt.Errorf("unexpected HTTP problem response: status=%d body=%s", rec.Code, rec.Body.String())
	}

	recA, err := reconcile("idem-committed")
	if err != nil {
		return err
	}

	// Scenario B: Commit timed out before reaching persistence. Missing record stays "unknown".
	res.mode.Store(modeDropBeforeCommit)
	errB := createOrder("idem-unpersisted", "O-102")
	scenarioBUnknown := errors.Is(errB, uow.ErrCommitUnknown)
	recB, err := reconcile("idem-unpersisted")
	if err != nil {
		return err
	}

	fmt.Printf("scenario_a_err_commit_unknown=%v http_status=%d outcome=%s reconciled_state=%s payload=%s\n",
		scenarioAUnknown, rec.Code, prob.Outcome, recA.State, string(recA.Payload))
	fmt.Printf("scenario_b_err_commit_unknown=%v reconciled_state=%s\n",
		scenarioBUnknown, recB.State)
	return nil
}
