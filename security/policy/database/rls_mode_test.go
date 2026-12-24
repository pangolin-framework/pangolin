package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type policyRec struct {
	mu      sync.Mutex
	queries []string
	begins  int
}

type policyConn struct{ rec *policyRec }

func (c *policyConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c *policyConn) Close() error                        { return nil }
func (c *policyConn) Begin() (driver.Tx, error)           { return c.BeginTx(context.Background(), driver.TxOptions{}) }
func (c *policyConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.rec.mu.Lock()
	c.rec.begins++
	c.rec.mu.Unlock()
	return policyTx{}, nil
}
func (c *policyConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	c.rec.mu.Lock()
	c.rec.queries = append(c.rec.queries, q)
	c.rec.mu.Unlock()
	return driver.RowsAffected(1), nil
}
func (c *policyConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.rec.mu.Lock()
	c.rec.queries = append(c.rec.queries, q)
	c.rec.mu.Unlock()
	return policyEmptyRows{}, nil
}

type policyTx struct{}

func (policyTx) Commit() error   { return nil }
func (policyTx) Rollback() error { return nil }

type policyEmptyRows struct{}

func (policyEmptyRows) Columns() []string         { return []string{"c1"} }
func (policyEmptyRows) Close() error              { return nil }
func (policyEmptyRows) Next([]driver.Value) error { return io.EOF }

type policyConnector struct{ rec *policyRec }

func (c policyConnector) Connect(context.Context) (driver.Conn, error) { return &policyConn{rec: c.rec}, nil }
func (policyConnector) Driver() driver.Driver                          { return nil }

type policyScopeProv struct{}

func (policyScopeProv) Kinds() []string { return []string{"tenant"} }
func (policyScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (policyScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestAppOnlySkipsSetConfigAndStandaloneReadTx(t *testing.T) {
	rec := &policyRec{}
	db := sql.OpenDB(policyConnector{rec: rec})
	t.Cleanup(func() { _ = db.Close() })

	store, err := NewStore(db, dbport.PostgresDialect.WithRLSMode(dbport.RLSAppOnly))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	sr, err := scope.NewRegistry(
		func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
		},
		policyScopeProv{},
	)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	ctx, err := sr.Bind(context.Background(), ref)
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}

	if _, err := store.ListRoles(ctx, ref); err != nil {
		t.Fatalf("ListRoles: %v", err)
	}
	if rec.begins != 0 {
		t.Fatalf("app_only standalone read should not open BeginTx, got %d", rec.begins)
	}
	_, _ = store.CreateRole(ctx, policy.Role{Scope: ref, Name: "viewer"})
	for _, q := range rec.queries {
		if strings.Contains(q, "set_config") {
			t.Fatalf("app_only must not execute set_config, saw %q", q)
		}
	}
}
