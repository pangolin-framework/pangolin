package audit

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
)

type auditRLSRec struct {
	mu      sync.Mutex
	queries []string
}

type auditRLSConn struct{ rec *auditRLSRec }

func (c *auditRLSConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c *auditRLSConn) Close() error                        { return nil }
func (c *auditRLSConn) Begin() (driver.Tx, error)           { return auditRLSTx{}, nil }
func (c *auditRLSConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return auditRLSTx{}, nil
}
func (c *auditRLSConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	c.rec.mu.Lock()
	c.rec.queries = append(c.rec.queries, q)
	c.rec.mu.Unlock()
	return driver.RowsAffected(1), nil
}
func (c *auditRLSConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.rec.mu.Lock()
	c.rec.queries = append(c.rec.queries, q)
	c.rec.mu.Unlock()
	return auditRLSEmptyRows{}, nil
}

type auditRLSTx struct{}

func (auditRLSTx) Commit() error   { return nil }
func (auditRLSTx) Rollback() error { return nil }

type auditRLSEmptyRows struct{}

func (auditRLSEmptyRows) Columns() []string         { return []string{"c1"} }
func (auditRLSEmptyRows) Close() error              { return nil }
func (auditRLSEmptyRows) Next([]driver.Value) error { return io.EOF }

type auditRLSConnector struct{ rec *auditRLSRec }

func (c auditRLSConnector) Connect(context.Context) (driver.Conn, error) { return &auditRLSConn{rec: c.rec}, nil }
func (auditRLSConnector) Driver() driver.Driver                          { return nil }

func TestAppOnlyAuditSkipsSetConfig(t *testing.T) {
	rec := &auditRLSRec{}
	db := sql.OpenDB(auditRLSConnector{rec: rec})
	t.Cleanup(func() { _ = db.Close() })

	mgr, err := NewManager(db, dbport.PostgresDialect, WithRLSMode(dbport.RLSAppOnly))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := mgr.setPGRLS(context.Background(), tx, "t1", "tenant", "t1"); err != nil {
		t.Fatalf("setPGRLS app_only: %v", err)
	}
	for _, q := range rec.queries {
		if strings.Contains(q, "set_config") {
			t.Fatalf("app_only audit must not execute set_config, saw %q", q)
		}
	}

	// Via Dialect.WithRLSMode too:
	mgr2, err := NewManager(db, dbport.PostgresDialect.WithRLSMode(dbport.RLSAppOnly))
	if err != nil {
		t.Fatalf("NewManager2: %v", err)
	}
	if err := mgr2.setPGRLS(context.Background(), tx, "t1", "tenant", "t1"); err != nil {
		t.Fatalf("setPGRLS dialect app_only: %v", err)
	}
	if len(rec.queries) != 0 {
		t.Fatalf("expected 0 queries in app_only setPGRLS, got %v", rec.queries)
	}

	// Enforced default still emits set_config:
	mgrEnforced, err := NewManager(db, dbport.PostgresDialect)
	if err != nil {
		t.Fatalf("NewManager enforced: %v", err)
	}
	if err := mgrEnforced.setPGRLS(context.Background(), tx, "t1", "tenant", "t1"); err != nil {
		t.Fatalf("setPGRLS enforced: %v", err)
	}
	if len(rec.queries) != 1 || !strings.Contains(rec.queries[0], "set_config") {
		t.Fatalf("expected enforced set_config query, got %v", rec.queries)
	}
}
