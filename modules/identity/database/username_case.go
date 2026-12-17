package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	id "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/internal/username"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

var (
	ErrUsernamePolicyStale = errors.New("IDENTITY_USERNAME_POLICY_STALE")
	ErrUsernamePolicyLimit = errors.New("IDENTITY_USERNAME_POLICY_LIMIT")
)

// UsernamePolicy identifies a deployment-wide mode. Generations start at 1.
type UsernamePolicy struct {
	CaseSensitiveUsername bool
	Generation            int64
}

// CaseSensitiveUsername implements identity.UsernameCaseProvider.
func (s *Store) CaseSensitiveUsername() bool { return s.policy.CaseSensitiveUsername }

// NewStoreWithUsernameCase verifies the persisted mode before opening a Store.
// Run the deployment migrations first. No settings are written at startup.
func NewStoreWithUsernameCase(ctx context.Context, db *sql.DB, dialect dbport.Dialect, exact bool) (*Store, error) {
	if db == nil || ctx == nil {
		return nil, id.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	d := dialect.Effective()
	p, err := readPolicy(ctx, db, d)
	if err != nil {
		return nil, err
	}
	if p.CaseSensitiveUsername != exact {
		return nil, fmt.Errorf("%w: requested=%t persisted=%t generation=%d", id.ErrUsernamePolicyMismatch, exact, p.CaseSensitiveUsername, p.Generation)
	}
	return &Store{DB: db, Dialect: d, policy: p}, nil
}

type policyReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readPolicy(ctx context.Context, q policyReader, d dbport.Dialect) (UsernamePolicy, error) {
	rows, err := q.QueryContext(ctx, "SELECT singleton,case_sensitive,generation FROM "+d.Table("pangolin_identity", "username_policy")+" LIMIT 2")
	if err != nil {
		return UsernamePolicy{}, errors.Join(id.ErrUsernamePolicyInvalid, err)
	}
	defer rows.Close()
	var pk, mode int
	var p UsernamePolicy
	if !rows.Next() {
		return p, errors.Join(id.ErrUsernamePolicyInvalid, rows.Err())
	}
	if err = rows.Scan(&pk, &mode, &p.Generation); err != nil {
		return p, errors.Join(id.ErrUsernamePolicyInvalid, err)
	}
	if pk != 1 || mode < 0 || mode > 1 || p.Generation < 1 || rows.Next() || rows.Err() != nil {
		return p, errors.Join(id.ErrUsernamePolicyInvalid, rows.Err())
	}
	p.CaseSensitiveUsername = mode == 1
	return p, nil
}

// UsernameCaseOptions describes an offline operation. Uniqueness must be explicit.
// Zero limits default to 100,000 accounts and 64 MiB of identifier payload.
// LockKey defaults to migration.LockKey. Set it to the deployment runner's key.
type UsernameCaseOptions struct {
	Uniqueness            id.UniquenessMode
	CaseSensitiveUsername bool
	MaxAccounts           int
	MaxBytes              int64
	LockKey               int64
}

// UsernameCaseIssue identifies an affected account for authorized operators.
// Do not include this list in general logs or HTTP responses.
type UsernameCaseIssue struct{ TenantID, AccountID, Reason string }

// UsernameCaseReport contains no names, credentials or email addresses.
// Updated counts committed changes. Unknown means the commit must be reconciled.
// When Committed is true a subsequent error requires verification, not a retry.
type UsernameCaseReport struct {
	Source                                           UsernamePolicy
	Target                                           UsernamePolicy
	Total, Changed, Updated, Invalid, ConflictGroups int
	Issues                                           []UsernameCaseIssue
	Truncated, Committed, Unknown                    bool
}

// CanApply describes a successful inspection. Always check the error first.
func (r UsernameCaseReport) CanApply() bool {
	return r.Source.Generation > 0 && r.Target.Generation > 0 && r.Invalid == 0 && r.ConflictGroups == 0 && !r.Unknown
}

type nameIdentity struct{ tenant, account, scope, name, key string }
type nameRow struct {
	nameIdentity
	old string
}

func (r *UsernameCaseReport) issue(a nameRow, reason string) {
	if len(r.Issues) >= 100 {
		r.Truncated = true
		return
	}
	r.Issues = append(r.Issues, UsernameCaseIssue{a.tenant, a.account, reason})
}

func (o *UsernameCaseOptions) defaults() error {
	if o.Uniqueness != id.UniquenessPerTenant && o.Uniqueness != id.UniquenessGlobal || o.MaxAccounts < 0 || o.MaxBytes < 0 {
		return id.ErrInvalid
	}
	if o.MaxAccounts == 0 {
		o.MaxAccounts = 100000
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 64 << 20
	}
	if o.LockKey == 0 {
		o.LockKey = migration.LockKey
	}
	return nil
}

// Finish reading and close the cursor before writing on this connection.
func scanNames(ctx context.Context, q policyReader, d dbport.Dialect, o UsernameCaseOptions, r *UsernameCaseReport) ([]nameRow, error) {
	rows, err := q.QueryContext(ctx, "SELECT tenant_id,id,unique_scope,username,username_norm FROM "+d.Table("pangolin_identity", "accounts")+" ORDER BY tenant_id,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []nameRow
	seen := make(map[[2]string]int)
	for rows.Next() {
		var a nameRow
		if err := rows.Scan(&a.tenant, &a.account, &a.scope, &a.name, &a.old); err != nil {
			return nil, err
		}
		a.key = username.Key(a.name, o.CaseSensitiveUsername)
		o.MaxBytes -= int64(len(a.tenant) + len(a.account) + len(a.scope) + len(a.name) + len(a.old) + len(a.key))
		if len(all) >= o.MaxAccounts || o.MaxBytes < 0 {
			return nil, ErrUsernamePolicyLimit
		}
		expected := a.tenant
		if o.Uniqueness == id.UniquenessGlobal {
			expected = "__global__"
		}
		switch {
		case a.scope != expected:
			r.Invalid++
			r.issue(a, "scope")
		case !username.Valid(a.name):
			r.Invalid++
			r.issue(a, "name")
		case a.old != username.Key(a.name, r.Source.CaseSensitiveUsername):
			r.Invalid++
			r.issue(a, "source_key")
		}
		k := [2]string{a.scope, a.key}
		if i, ok := seen[k]; ok {
			if i >= 0 {
				r.ConflictGroups++
				r.issue(all[i], "collision")
				seen[k] = -1
			}
			r.issue(a, "collision")
		} else {
			seen[k] = len(all)
		}
		if a.old != a.key {
			r.Changed++
		}
		all = append(all, a)
	}
	r.Total = len(all)
	return all, rows.Err()
}

func targetPolicy(from UsernamePolicy, exact bool) UsernamePolicy {
	if from.CaseSensitiveUsername != exact {
		from.Generation++
		from.CaseSensitiveUsername = exact
	}
	return from
}

// InspectUsernameCase performs a read-only preflight. Stop all readers and writers
// before migration. Inspect again after an uncertain commit on the authority DB.
func InspectUsernameCase(ctx context.Context, db *sql.DB, d dbport.Dialect, o UsernameCaseOptions) (r UsernameCaseReport, err error) {
	if ctx == nil || db == nil || o.defaults() != nil {
		return r, id.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if !errors.Is(uow.Check(ctx, false), uow.ErrRequired) {
		return r, id.ErrInvalid
	}
	r.Source, err = readPolicy(ctx, db, d)
	if err != nil {
		return r, err
	}
	r.Target = targetPolicy(r.Source, o.CaseSensitiveUsername)
	if r.Target.Generation < 1 {
		return r, id.ErrUsernamePolicyInvalid
	}
	_, err = scanNames(ctx, db, d, o, &r)
	if err != nil {
		return r, err
	}
	// Detect a conversion committed during the scan, including a round trip.
	return r, checkPolicy(ctx, db, d, r.Source)
}

func checkPolicy(ctx context.Context, q policyReader, d dbport.Dialect, want UsernamePolicy) error {
	p, err := readPolicy(ctx, q, d)
	if err != nil {
		return err
	}
	if p != want {
		return ErrUsernamePolicyStale
	}
	return nil
}

// MigrateUsernameCase is a deployment-only operation. Stop every client first.
// Pass the Source from a successful InspectUsernameCase and the same options.
// A commit error wraps uow.ErrCommitUnknown. Reconcile before any retry.
func MigrateUsernameCase(ctx context.Context, db *sql.DB, d dbport.Dialect, o UsernameCaseOptions, expected UsernamePolicy) (r UsernameCaseReport, err error) {
	if ctx == nil || db == nil || o.defaults() != nil || expected.Generation < 1 {
		return r, id.ErrInvalid
	}
	if !errors.Is(uow.Check(ctx, false), uow.ErrRequired) {
		return r, id.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	d = d.Effective()
	lock, err := migration.AcquireDeploymentLock(ctx, db, d, o.LockKey)
	if err != nil {
		return r, err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		err = errors.Join(err, lock.Release(cleanup))
	}()
	r.Source = expected
	r.Target = targetPolicy(expected, o.CaseSensitiveUsername)
	if r.Target.Generation < 1 {
		return r, id.ErrUsernamePolicyInvalid
	}
	//archguard:allow-raw-sql reason=offline deployment under the migration lock, after application drain
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return r, err
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			err = errors.Join(err, e)
		}
	}()
	if r.Target != expected {
		// First write claims the generation before reading the account set.
		stmt := "UPDATE " + d.Table("pangolin_identity", "username_policy") + " SET case_sensitive=" + d.Placeholder(1) + ",generation=generation+1 WHERE singleton=1 AND case_sensitive=" + d.Placeholder(2) + " AND generation=" + d.Placeholder(3)
		mode := 0
		if o.CaseSensitiveUsername {
			mode = 1
		}
		if err = updateOne(ctx, tx, stmt, mode, 1-mode, expected.Generation); err != nil {
			return r, err
		}
	}
	if err = checkPolicy(ctx, tx, d, r.Target); err != nil {
		return r, err
	}
	all, err := scanNames(ctx, tx, d, o, &r)
	if err != nil {
		return r, err
	}
	if r.Invalid != 0 {
		return r, id.ErrUsernamePolicyInvalid
	}
	if r.ConflictGroups != 0 {
		return r, id.ErrConflict
	}
	if r.Source == r.Target {
		return r, nil
	}
	stmt := "UPDATE " + d.Table("pangolin_identity", "accounts") + " SET username_norm=" + d.Placeholder(1) + " WHERE tenant_id=" + d.Placeholder(2) + " AND id=" + d.Placeholder(3) + " AND username_norm=" + d.Placeholder(4)
	for _, a := range all {
		if a.old == a.key {
			continue
		}
		if err = updateOne(ctx, tx, stmt, a.key, a.tenant, a.account, a.old); err != nil {
			return r, err
		}
	}
	if err = verifyNames(ctx, tx, d, r.Target, all); err != nil {
		return r, err
	}
	if err = ctx.Err(); err != nil {
		return r, err
	}
	if err = tx.Commit(); err != nil {
		r.Unknown = true
		return r, errors.Join(uow.ErrCommitUnknown, err)
	}
	r.Committed = true
	r.Updated = r.Changed
	return r, verifyNames(ctx, db, d, r.Target, all)
}

func updateOne(ctx context.Context, tx *sql.Tx, stmt string, args ...any) error {
	res, err := tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		if dbport.IsUniqueViolation(err) {
			return errors.Join(id.ErrConflict, err)
		}
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrUsernamePolicyStale
	}
	return nil
}

func verifyNames(ctx context.Context, q policyReader, d dbport.Dialect, p UsernamePolicy, all []nameRow) error {
	if err := checkPolicy(ctx, q, d, p); err != nil {
		return err
	}
	rows, err := q.QueryContext(ctx, "SELECT tenant_id,id,unique_scope,username,username_norm FROM "+d.Table("pangolin_identity", "accounts")+" ORDER BY tenant_id,id")
	if err != nil {
		return err
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var a nameIdentity
		if err := rows.Scan(&a.tenant, &a.account, &a.scope, &a.name, &a.key); err != nil {
			return err
		}
		if i >= len(all) {
			return id.ErrUsernamePolicyInvalid
		}
		if a != all[i].nameIdentity {
			return id.ErrUsernamePolicyInvalid
		}
		i++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if i != len(all) {
		return id.ErrUsernamePolicyInvalid
	}
	return nil
}
