package database_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	id "github.com/pangolin-framework/pangolin/modules/identity"
	db "github.com/pangolin-framework/pangolin/modules/identity/database"
)

func TestUsernameCaseGuardAndRollback(t *testing.T) {
	s, closeDB := openMigratedSQLiteStore(t)
	defer closeDB()
	ctx := t.Context()
	pool, d := s.DB, s.Dialect
	exec := func(q string) {
		t.Helper()
		if _, err := pool.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	opts := db.UsernameCaseOptions{Uniqueness: id.UniquenessPerTenant, CaseSensitiveUsername: true}
	inspect := func() db.UsernameCaseReport {
		t.Helper()
		r, e := db.InspectUsernameCase(ctx, pool, d, opts)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	if _, e := db.NewStoreWithUsernameCase(ctx, pool, d, true); !errors.Is(e, id.ErrUsernamePolicyMismatch) {
		t.Fatal(e)
	}
	bare := &db.Store{DB: pool, Dialect: d}
	if _, e := bare.FindAccountByIdentifier(ctx, "t", "a"); !errors.Is(e, id.ErrUsernamePolicyInvalid) {
		t.Fatal(e)
	}
	if e := bare.CreateAccount(ctx, id.Account{Username: "a"}, "t"); !errors.Is(e, id.ErrUsernamePolicyInvalid) {
		t.Fatal(e)
	}
	a := id.Account{ID: "1", TenantID: "t", Username: " ", State: id.StateActive, Revision: 1}
	if e := s.CreateAccount(ctx, a, "t"); !errors.Is(e, id.ErrInvalid) {
		t.Fatal(e)
	}
	a.Username = " Alice "
	if e := s.CreateAccount(ctx, a, "t"); e != nil {
		t.Fatal(e)
	}
	a.ID = "2"
	a.Username = "Bob"
	if e := s.CreateAccount(ctx, a, "t"); e != nil {
		t.Fatal(e)
	}
	report := inspect()
	if report.Total != 2 || report.Changed != 2 || !report.CanApply() {
		t.Fatal(report)
	}
	opts.MaxAccounts = 1
	if _, e := db.InspectUsernameCase(ctx, pool, d, opts); !errors.Is(e, db.ErrUsernamePolicyLimit) {
		t.Fatal(e)
	}
	opts.MaxAccounts = 0
	opts.MaxBytes = 1
	if _, e := db.MigrateUsernameCase(ctx, pool, d, opts, report.Source); !errors.Is(e, db.ErrUsernamePolicyLimit) {
		t.Fatal(e)
	}
	opts.MaxBytes = 0
	exec("CREATE TRIGGER fail_second BEFORE UPDATE OF username_norm ON pangolin_identity_accounts WHEN OLD.id='2' BEGIN SELECT RAISE(ABORT,'fault'); END")
	if _, e := db.MigrateUsernameCase(ctx, pool, d, opts, report.Source); e == nil || !strings.Contains(e.Error(), "fault") {
		t.Fatal(e)
	}
	if r := inspect(); r.Source != report.Source || r.Changed != 2 || !r.CanApply() {
		t.Fatal(r)
	}
	exec("DROP TRIGGER fail_second")
	exec("UPDATE pangolin_identity_accounts SET username_norm='drift' WHERE id='1'")
	if r := inspect(); r.CanApply() || r.Invalid != 1 {
		t.Fatal(r)
	}
	if _, e := db.MigrateUsernameCase(ctx, pool, d, opts, report.Source); !errors.Is(e, id.ErrUsernamePolicyInvalid) {
		t.Fatal(e)
	}
	exec("UPDATE pangolin_identity_accounts SET username_norm='alice' WHERE id='1'")
	opts.Uniqueness = id.UniquenessGlobal
	if r := inspect(); r.Invalid != 2 {
		t.Fatal(r)
	}
	opts.Uniqueness = id.UniquenessPerTenant
	r, e := db.MigrateUsernameCase(ctx, pool, d, opts, report.Source)
	if e != nil || r.Updated != 2 {
		t.Fatal(r, e)
	}
	x, e := db.NewStoreWithUsernameCase(ctx, pool, d, true)
	if e != nil {
		t.Fatal(e)
	}
	a.ID = "3"
	a.Username = "alice"
	if e = x.CreateAccount(ctx, a, "t"); e != nil {
		t.Fatal(e)
	}
	opts.CaseSensitiveUsername = false
	r = inspect()
	if r.CanApply() || r.ConflictGroups != 1 || len(r.Issues) != 2 {
		t.Fatal(r)
	}
	if _, e = db.MigrateUsernameCase(ctx, pool, d, opts, r.Source); !errors.Is(e, id.ErrConflict) {
		t.Fatal(e)
	}
	if e = x.DeleteAccount(ctx, "t", "3"); e != nil {
		t.Fatal(e)
	}
	if _, e = db.MigrateUsernameCase(ctx, pool, d, opts, r.Source); e != nil {
		t.Fatal(e)
	}
	if _, e = db.MigrateUsernameCase(ctx, pool, d, opts, report.Source); !errors.Is(e, db.ErrUsernamePolicyStale) {
		t.Fatal(e)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = db.NewStoreWithUsernameCase(canceled, pool, d, false); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = db.InspectUsernameCase(ctx, pool, d, db.UsernameCaseOptions{}); !errors.Is(e, id.ErrInvalid) {
		t.Fatal(e)
	}
	exec("DELETE FROM pangolin_identity_username_policy")
	if _, e = db.NewStore(pool, d); !errors.Is(e, id.ErrUsernamePolicyInvalid) {
		t.Fatal(e)
	}
	exec("DROP TABLE pangolin_identity_username_policy")
	if _, e = db.NewStore(pool, d); !errors.Is(e, id.ErrUsernamePolicyInvalid) {
		t.Fatal(e)
	}
}

func TestUsernameCaseCorruptPolicyAndBoundedReport(t *testing.T) {
	s, closeDB := openMigratedSQLiteStore(t)
	defer closeDB()
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	opts := db.UsernameCaseOptions{Uniqueness: id.UniquenessPerTenant, CaseSensitiveUsername: true}
	for n := 0; n < 101; n++ {
		a := id.Account{ID: strconv.Itoa(n), TenantID: "t", Username: "Name" + strconv.Itoa(n), State: id.StateSuspended, Revision: 1}
		if err := s.CreateAccount(ctx, a, "t"); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE pangolin_identity_accounts SET username=username || ' '")
	r, err := db.InspectUsernameCase(ctx, s.DB, s.Dialect, opts)
	if err != nil || r.CanApply() || r.Invalid != 101 || !r.Truncated || len(r.Issues) != 100 || r.Issues[0].Reason != "name" {
		t.Fatal("incorrect bounded report", err)
	}
	exec("DROP TABLE pangolin_identity_username_policy")
	exec("CREATE TABLE pangolin_identity_username_policy(singleton INTEGER,case_sensitive INTEGER,generation INTEGER)")
	for _, rows := range []string{"(1,0,1),(1,0,1)", "(1,2,1)", "(1,0,0)", "(2,1,1)", "(1,NULL,1)"} {
		exec("DELETE FROM pangolin_identity_username_policy")
		exec("INSERT INTO pangolin_identity_username_policy VALUES " + rows)
		if _, err = db.NewStore(s.DB, s.Dialect); !errors.Is(err, id.ErrUsernamePolicyInvalid) {
			t.Fatalf("invalid policy %s accepted: %v", rows, err)
		}
	}
}

func TestUsernameCasePrecommitReconciliation(t *testing.T) {
	s, closeDB := openMigratedSQLiteStore(t)
	defer closeDB()
	ctx := t.Context()
	if err := s.CreateAccount(ctx, id.Account{ID: "a", TenantID: "t", Username: "Alice", State: id.StatePending, Revision: 1}, "t"); err != nil {
		t.Fatal(err)
	}
	opts := db.UsernameCaseOptions{Uniqueness: id.UniquenessPerTenant, CaseSensitiveUsername: true}
	pre, err := db.InspectUsernameCase(ctx, s.DB, s.Dialect, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, fault := range []string{
		"UPDATE pangolin_identity_accounts SET username='Changed' WHERE id='a'",
		"DELETE FROM pangolin_identity_accounts WHERE id='a'",
		"UPDATE pangolin_identity_username_policy SET generation=900",
	} {
		if _, err = s.DB.ExecContext(ctx, "CREATE TRIGGER after_update AFTER UPDATE OF username_norm ON pangolin_identity_accounts BEGIN "+fault+"; END"); err != nil {
			t.Fatal(err)
		}
		r, err := db.MigrateUsernameCase(ctx, s.DB, s.Dialect, opts, pre.Source)
		if err == nil || r.Committed || r.Unknown {
			t.Fatalf("failed to detect %s", fault)
		}
		if _, err = s.DB.ExecContext(ctx, "DROP TRIGGER after_update"); err != nil {
			t.Fatal(err)
		}
		after, err := db.InspectUsernameCase(ctx, s.DB, s.Dialect, opts)
		if err != nil || after.Source != pre.Source || !after.CanApply() || after.Changed != 1 {
			t.Fatal(after, err)
		}
	}
}
