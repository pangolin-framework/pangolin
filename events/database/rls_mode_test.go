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
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/events/outbox"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
)

type evRLSRec struct {
	mu      sync.Mutex
	queries []string
}

type evRLSConn struct{ rec *evRLSRec }

func (c *evRLSConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c *evRLSConn) Close() error                        { return nil }
func (c *evRLSConn) Begin() (driver.Tx, error)           { return evRLSTx{}, nil }
func (c *evRLSConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return evRLSTx{}, nil
}
func (c *evRLSConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	c.rec.mu.Lock()
	c.rec.queries = append(c.rec.queries, q)
	c.rec.mu.Unlock()
	return driver.RowsAffected(1), nil
}
func (c *evRLSConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.rec.mu.Lock()
	c.rec.queries = append(c.rec.queries, q)
	c.rec.mu.Unlock()
	return evRLSEmptyRows{}, nil
}

type evRLSTx struct{}

func (evRLSTx) Commit() error   { return nil }
func (evRLSTx) Rollback() error { return nil }

type evRLSEmptyRows struct{}

func (evRLSEmptyRows) Columns() []string         { return []string{"c1"} }
func (evRLSEmptyRows) Close() error              { return nil }
func (evRLSEmptyRows) Next([]driver.Value) error { return io.EOF }

type evRLSConnector struct{ rec *evRLSRec }

func (c evRLSConnector) Connect(context.Context) (driver.Conn, error) { return &evRLSConn{rec: c.rec}, nil }
func (evRLSConnector) Driver() driver.Driver                          { return nil }

func TestAppOnlyEventsRetrySkipsSetConfig(t *testing.T) {
	rec := &evRLSRec{}
	db := sql.OpenDB(evRLSConnector{rec: rec})
	t.Cleanup(func() { _ = db.Close() })

	pol := outbox.Policy{
		Lease:        5 * time.Second,
		SendTimeout:  2 * time.Second,
		MaxAttempts:  3,
		RetryInitial: time.Second,
		RetryMax:     5 * time.Second,
	}
	store, err := NewStore(db, dbport.PostgresDialect, pol, WithRLSMode(dbport.RLSAppOnly))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cand := inbox.Candidate{
		Group:       "g1",
		ID:          "e1",
		Version:     1,
		Fingerprint: []byte("fp"),
		Envelope:    distributed.Envelope{ID: "e1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1"},
	}
	if err := store.Retry(context.Background(), cand, 3, time.Second); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	for _, q := range rec.queries {
		if strings.Contains(q, "set_config") {
			t.Fatalf("app_only events Retry must not execute set_config, saw %q", q)
		}
	}
}
