package database_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	id "github.com/pangolin-framework/pangolin/modules/identity"
	db "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Only the acknowledgement is lost; the real SQLite driver performs Commit.
type lostAckDB struct {
	source driver.Driver
	path   string
}

func (c lostAckDB) Driver() driver.Driver { return c.source }
func (c lostAckDB) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.source.Open(c.path)
	if err != nil {
		return nil, err
	}
	return lostAckConn{conn}, nil
}

type lostAckConn struct{ driver.Conn }

func (c lostAckConn) Begin() (driver.Tx, error) {
	tx, err := c.Conn.Begin()
	if err != nil {
		return nil, err
	}
	return lostAckTx{tx}, nil
}

type lostAckTx struct{ driver.Tx }

var errAckLost = errors.New("commit acknowledgement lost")

func (tx lostAckTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return errAckLost
}

func TestUsernameCaseLostCommitAck(t *testing.T) {
	s, closeDB := openMigratedSQLiteStore(t)
	defer closeDB()
	ctx := t.Context()
	if err := s.CreateAccount(ctx, id.Account{ID: "1", TenantID: "t", Username: "Alice", State: id.StateActive, Revision: 1}, "t"); err != nil {
		t.Fatal(err)
	}
	var path string
	if err := s.DB.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	pool := sql.OpenDB(lostAckDB{s.DB.Driver(), path})
	defer pool.Close()
	o := db.UsernameCaseOptions{Uniqueness: id.UniquenessPerTenant, CaseSensitiveUsername: true}
	before, e := db.InspectUsernameCase(ctx, s.DB, s.Dialect, o)
	if e != nil {
		t.Fatal(e)
	}
	r, e := db.MigrateUsernameCase(ctx, pool, s.Dialect, o, before.Source)
	if !errors.Is(e, uow.ErrCommitUnknown) || !errors.Is(e, errAckLost) || !r.Unknown || r.Committed {
		t.Fatal(r, e)
	}
	after, e := db.InspectUsernameCase(ctx, s.DB, s.Dialect, o)
	if e != nil || after.Source != before.Target || !after.CanApply() || after.Changed != 0 || after.Total != 1 {
		t.Fatal(after, e)
	}
	if _, e = db.MigrateUsernameCase(ctx, s.DB, s.Dialect, o, before.Source); !errors.Is(e, db.ErrUsernamePolicyStale) {
		t.Fatal(e)
	}
}
