// Package database implements cross-database persistence for SCIM 2.0 users,
// groups, and group memberships across PostgreSQL (FORCE RLS), MySQL 8.4, and
// SQLite (4970005).
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/scim"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the SCIM SQL migrations for engine.
func MigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		sub, _ := fs.Sub(migrationsMySQL, "migrations_mysql")
		return sub
	case dbport.EngineSQLite:
		sub, _ := fs.Sub(migrationsSQLite, "migrations_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(migrationsPostgres, "migrations_postgres")
		return sub
	}
}

// Store implements scim.Store across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

var _ scim.Store = (*Store)(nil)

// NewStore creates a Store bound to db and dialect.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, scim.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) usersTable() string  { return s.Dialect.Effective().Table("pangolin_scim", "users") }
func (s *Store) groupsTable() string { return s.Dialect.Effective().Table("pangolin_scim", "groups") }
func (s *Store) membersTable() string {
	return s.Dialect.Effective().Table("pangolin_scim", "group_members")
}

var userFilterCols = map[string]scim.FilterColumn{
	"userName":     {Column: "user_name_norm", Lowercase: true},
	"externalId":   {Column: "external_id_norm", Lowercase: true},
	"id":           {Column: "id"},
	"active":       {Column: "active"},
	"displayName":  {Column: "display_name_norm", Lowercase: true},
	"emails.value": {Column: "primary_email_norm", Lowercase: true},
}

var groupFilterCols = map[string]scim.FilterColumn{
	"displayName": {Column: "display_name_norm", Lowercase: true},
	"externalId":  {Column: "external_id_norm", Lowercase: true},
	"id":          {Column: "id"},
}

func requireTenantScope(ctx context.Context, tenantID string) error {
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.TenantID == "" || b.Ref.TenantID != tenantID {
		return scope.ErrDenied
	}
	return nil
}

func (s *Store) readExec(ctx context.Context) (func(string, ...any) dbport.Row, func(string, ...any) (dbport.Rows, error), error) {
	if ex, err := dbport.Current(ctx); err == nil {
		return func(q string, args ...any) dbport.Row { return ex.QueryRow(ctx, q, args...) },
			func(q string, args ...any) (dbport.Rows, error) { return ex.Query(ctx, q, args...) }, nil
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, nil, err
	}
	return func(q string, args ...any) dbport.Row { return s.DB.QueryRowContext(ctx, q, args...) },
		func(q string, args ...any) (dbport.Rows, error) {
			rows, err := s.DB.QueryContext(ctx, q, args...)
			if err != nil {
				return nil, err
			}
			return stdRows{rows}, nil
		}, nil
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

func tsOrZero(t *time.Time) time.Time {
	if t != nil {
		return t.UTC()
	}
	return time.Unix(0, 0).UTC()
}

func (s *Store) CreateUser(ctx context.Context, u scim.UserResource) error {
	if err := requireTenantScope(ctx, u.TenantID); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	primaryEmail := u.PrimaryEmail()
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id, id, account_id, user_name, user_name_norm, external_id, external_id_norm, active, display_name, display_name_norm, primary_email, primary_email_norm, resource_json, version, created_at, updated_at) VALUES (%s)",
		s.usersTable(), d.Placeholders(1, 16),
	)
	_, err = ex.Exec(ctx, q,
		u.TenantID, u.ID, u.AccountID,
		u.UserName, strings.ToLower(u.UserName),
		u.ExternalID, strings.ToLower(u.ExternalID),
		u.IsActive(),
		u.DisplayName, strings.ToLower(u.DisplayName),
		primaryEmail, strings.ToLower(primaryEmail),
		string(raw), u.Version,
		dbport.TimestampParam(d, tsOrZero(u.Meta.Created)),
		dbport.TimestampParam(d, tsOrZero(u.Meta.LastModified)),
	)
	if dbport.IsUniqueViolation(err) {
		return scim.ErrConflict
	}
	return err
}

func (s *Store) GetUser(ctx context.Context, tenantID, id string) (scim.UserResource, bool, error) {
	if err := requireTenantScope(ctx, tenantID); err != nil {
		return scim.UserResource{}, false, err
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return scim.UserResource{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT tenant_id, account_id, resource_json, version FROM %s WHERE tenant_id = %s AND id = %s", s.usersTable(), d.Placeholder(1), d.Placeholder(2))
	var u scim.UserResource
	var tid, aid, raw string
	var ver int64
	if err := qr(q, tenantID, id).Scan(&tid, &aid, &raw, &ver); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return scim.UserResource{}, false, nil
		}
		return scim.UserResource{}, false, err
	}
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		return scim.UserResource{}, false, err
	}
	u.TenantID, u.AccountID, u.Version = tid, aid, ver
	return u, true, nil
}

func (s *Store) UpdateUser(ctx context.Context, u scim.UserResource, expectedVersion int64) error {
	if err := requireTenantScope(ctx, u.TenantID); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	primaryEmail := u.PrimaryEmail()
	q := fmt.Sprintf(
		"UPDATE %s SET account_id = %s, user_name = %s, user_name_norm = %s, external_id = %s, external_id_norm = %s, active = %s, display_name = %s, display_name_norm = %s, primary_email = %s, primary_email_norm = %s, resource_json = %s, version = %s, updated_at = %s WHERE tenant_id = %s AND id = %s AND version = %s",
		s.usersTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10),
		d.Placeholder(11), d.Placeholder(12), d.Placeholder(13),
		d.Placeholder(14), d.Placeholder(15), d.Placeholder(16),
	)
	res, err := ex.Exec(ctx, q,
		u.AccountID,
		u.UserName, strings.ToLower(u.UserName),
		u.ExternalID, strings.ToLower(u.ExternalID),
		u.IsActive(),
		u.DisplayName, strings.ToLower(u.DisplayName),
		primaryEmail, strings.ToLower(primaryEmail),
		string(raw), u.Version, dbport.TimestampParam(d, tsOrZero(u.Meta.LastModified)),
		u.TenantID, u.ID, expectedVersion,
	)
	if dbport.IsUniqueViolation(err) {
		return scim.ErrConflict
	}
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return scim.ErrVersionConflict
	}
	return nil
}

func (s *Store) DeleteUser(ctx context.Context, tenantID, id string, version int64, cleanup func() error) error {
	if err := s.deleteResource(ctx, s.usersTable(), tenantID, id, version); err != nil {
		return err
	}
	if cleanup != nil {
		return uow.Fail(ctx, cleanup())
	}
	return nil
}

func (s *Store) deleteResource(ctx context.Context, table, tenantID, id string, version int64) error {
	if err := requireTenantScope(ctx, tenantID); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND id = %s AND version = %s", table, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
	res, err := ex.Exec(ctx, q, tenantID, id, version)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return scim.ErrVersionConflict
	}
	if table == s.groupsTable() {
		// Also clean up when SQLite foreign-key enforcement is disabled.
		_, err = ex.Exec(ctx, fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND group_id = %s", s.membersTable(), d.Placeholder(1), d.Placeholder(2)), tenantID, id)
	}
	return err
}

func (s *Store) ListUsers(ctx context.Context, tenantID string, lq scim.ListQuery) ([]scim.UserResource, int, error) {
	if err := requireTenantScope(ctx, tenantID); err != nil {
		return nil, 0, err
	}
	qr, qfn, err := s.readExec(ctx)
	if err != nil {
		return nil, 0, err
	}
	d := s.Dialect.Effective()
	wb := dbport.NewWhereBuilder(d, "")
	wb.Eq("tenant_id", tenantID)
	if lq.Filter != nil {
		fn, err := scim.CompileFilterSQL(lq.Filter, userFilterCols)
		if err != nil {
			return nil, 0, err
		}
		fn(wb)
	}
	whereSQL, args, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	var total int
	cntQ := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.usersTable(), whereSQL)
	if err := qr(cntQ, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if lq.Count == 0 {
		return []scim.UserResource{}, total, nil
	}
	offset := lq.StartIndex - 1
	if offset < 0 {
		offset = 0
	}
	nextIdx := len(args) + 1
	pageQ := fmt.Sprintf(
		"SELECT tenant_id, account_id, resource_json, version FROM %s WHERE %s ORDER BY id ASC LIMIT %s OFFSET %s",
		s.usersTable(), whereSQL, d.Placeholder(nextIdx), d.Placeholder(nextIdx+1),
	)
	pageArgs := append(append([]any(nil), args...), lq.Count, offset)
	rows, err := qfn(pageQ, pageArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []scim.UserResource{}
	for rows.Next() {
		var u scim.UserResource
		var tid, aid, raw string
		var ver int64
		if err := rows.Scan(&tid, &aid, &raw, &ver); err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal([]byte(raw), &u); err != nil {
			return nil, 0, err
		}
		u.TenantID, u.AccountID, u.Version = tid, aid, ver
		out = append(out, u)
	}
	return out, total, rows.Err()
}

func (s *Store) syncGroupMembersTx(ctx context.Context, ex dbport.Executor, g scim.GroupResource) error {
	d := s.Dialect.Effective()
	delQ := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND group_id = %s", s.membersTable(), d.Placeholder(1), d.Placeholder(2))
	if _, err := ex.Exec(ctx, delQ, g.TenantID, g.ID); err != nil {
		return err
	}
	insQ := fmt.Sprintf("INSERT INTO %s (tenant_id, group_id, user_id, display, member_type) VALUES (%s)", s.membersTable(), d.Placeholders(1, 5))
	for _, m := range g.Members {
		if _, err := ex.Exec(ctx, insQ, g.TenantID, g.ID, m.Value, m.Display, m.Type); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateGroup(ctx context.Context, g scim.GroupResource) error {
	if err := requireTenantScope(ctx, g.TenantID); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	roles := g.RoleIDs
	if roles == nil {
		roles = []string{}
	}
	rolesRaw, err := json.Marshal(roles)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id, id, display_name, display_name_norm, external_id, external_id_norm, role_ids_json, resource_json, version, created_at, updated_at) VALUES (%s)",
		s.groupsTable(), d.Placeholders(1, 11),
	)
	_, err = ex.Exec(ctx, q,
		g.TenantID, g.ID,
		g.DisplayName, strings.ToLower(g.DisplayName),
		g.ExternalID, strings.ToLower(g.ExternalID),
		string(rolesRaw), string(raw), g.Version,
		dbport.TimestampParam(d, tsOrZero(g.Meta.Created)),
		dbport.TimestampParam(d, tsOrZero(g.Meta.LastModified)),
	)
	if dbport.IsUniqueViolation(err) {
		return scim.ErrConflict
	}
	if err != nil {
		return err
	}
	return s.syncGroupMembersTx(ctx, ex, g)
}

func (s *Store) GetGroup(ctx context.Context, tenantID, id string) (scim.GroupResource, bool, error) {
	if err := requireTenantScope(ctx, tenantID); err != nil {
		return scim.GroupResource{}, false, err
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return scim.GroupResource{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT tenant_id, role_ids_json, resource_json, version FROM %s WHERE tenant_id = %s AND id = %s", s.groupsTable(), d.Placeholder(1), d.Placeholder(2))
	var g scim.GroupResource
	var tid, rolesRaw, raw string
	var ver int64
	if err := qr(q, tenantID, id).Scan(&tid, &rolesRaw, &raw, &ver); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return scim.GroupResource{}, false, nil
		}
		return scim.GroupResource{}, false, err
	}
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return scim.GroupResource{}, false, err
	}
	_ = json.Unmarshal([]byte(rolesRaw), &g.RoleIDs)
	g.TenantID, g.Version = tid, ver
	return g, true, nil
}

func (s *Store) UpdateGroup(ctx context.Context, g scim.GroupResource, expectedVersion int64) error {
	if err := requireTenantScope(ctx, g.TenantID); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	roles := g.RoleIDs
	if roles == nil {
		roles = []string{}
	}
	rolesRaw, err := json.Marshal(roles)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET display_name = %s, display_name_norm = %s, external_id = %s, external_id_norm = %s, role_ids_json = %s, resource_json = %s, version = %s, updated_at = %s WHERE tenant_id = %s AND id = %s AND version = %s",
		s.groupsTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
		d.Placeholder(9), d.Placeholder(10), d.Placeholder(11),
	)
	res, err := ex.Exec(ctx, q,
		g.DisplayName, strings.ToLower(g.DisplayName),
		g.ExternalID, strings.ToLower(g.ExternalID),
		string(rolesRaw), string(raw), g.Version,
		dbport.TimestampParam(d, tsOrZero(g.Meta.LastModified)),
		g.TenantID, g.ID, expectedVersion,
	)
	if dbport.IsUniqueViolation(err) {
		return scim.ErrConflict
	}
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return scim.ErrVersionConflict
	}
	return s.syncGroupMembersTx(ctx, ex, g)
}

func (s *Store) DeleteGroup(ctx context.Context, tenantID, id string, version int64) error {
	return s.deleteResource(ctx, s.groupsTable(), tenantID, id, version)
}

func (s *Store) ListGroups(ctx context.Context, tenantID string, lq scim.ListQuery) ([]scim.GroupResource, int, error) {
	if err := requireTenantScope(ctx, tenantID); err != nil {
		return nil, 0, err
	}
	qr, qfn, err := s.readExec(ctx)
	if err != nil {
		return nil, 0, err
	}
	d := s.Dialect.Effective()
	wb := dbport.NewWhereBuilder(d, "")
	wb.Eq("tenant_id", tenantID)
	if lq.Filter != nil {
		fn, err := scim.CompileFilterSQL(lq.Filter, groupFilterCols)
		if err != nil {
			return nil, 0, err
		}
		fn(wb)
	}
	whereSQL, args, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	var total int
	cntQ := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.groupsTable(), whereSQL)
	if err := qr(cntQ, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if lq.Count == 0 {
		return []scim.GroupResource{}, total, nil
	}
	offset := lq.StartIndex - 1
	if offset < 0 {
		offset = 0
	}
	nextIdx := len(args) + 1
	pageQ := fmt.Sprintf(
		"SELECT tenant_id, role_ids_json, resource_json, version FROM %s WHERE %s ORDER BY id ASC LIMIT %s OFFSET %s",
		s.groupsTable(), whereSQL, d.Placeholder(nextIdx), d.Placeholder(nextIdx+1),
	)
	pageArgs := append(append([]any(nil), args...), lq.Count, offset)
	rows, err := qfn(pageQ, pageArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []scim.GroupResource{}
	for rows.Next() {
		var g scim.GroupResource
		var tid, rolesRaw, raw string
		var ver int64
		if err := rows.Scan(&tid, &rolesRaw, &raw, &ver); err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal([]byte(raw), &g); err != nil {
			return nil, 0, err
		}
		_ = json.Unmarshal([]byte(rolesRaw), &g.RoleIDs)
		g.TenantID, g.Version = tid, ver
		out = append(out, g)
	}
	return out, total, rows.Err()
}

func (s *Store) ListUserGroups(ctx context.Context, tenantID, userID string) ([]scim.GroupResource, error) {
	if err := requireTenantScope(ctx, tenantID); err != nil {
		return nil, err
	}
	_, qfn, err := s.readExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT g.tenant_id, g.role_ids_json, g.resource_json, g.version FROM %s g JOIN %s m ON g.tenant_id = m.tenant_id AND g.id = m.group_id WHERE m.tenant_id = %s AND m.user_id = %s ORDER BY g.id ASC",
		s.groupsTable(), s.membersTable(), d.Placeholder(1), d.Placeholder(2),
	)
	rows, err := qfn(q, tenantID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scim.GroupResource
	for rows.Next() {
		var g scim.GroupResource
		var tid, rolesRaw, raw string
		var ver int64
		if err := rows.Scan(&tid, &rolesRaw, &raw, &ver); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &g); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(rolesRaw), &g.RoleIDs)
		g.TenantID, g.Version = tid, ver
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) RemoveUserFromAllGroups(ctx context.Context, tenantID, userID string) error {
	if err := requireTenantScope(ctx, tenantID); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	groups, err := s.ListUserGroups(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	for _, g := range groups {
		filtered := make([]scim.GroupMember, 0, len(g.Members))
		for _, m := range g.Members {
			if m.Value != userID {
				filtered = append(filtered, m)
			}
		}
		expected := g.Version
		g.Members = filtered
		g.Version++
		g.Meta.Version = fmt.Sprintf(`W/"%d"`, g.Version)
		if err := s.UpdateGroup(ctx, g, expected); err != nil {
			return err
		}
	}
	return nil
}
