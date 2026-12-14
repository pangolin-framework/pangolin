package database

import (
	"context"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// ListPage pages API keys in the database: owner and filter predicates bind
// the full scope, ordering is the total order created_at DESC, id ASC, and the
// keyset continuation is expanded without row-value comparisons so the same
// SQL shape runs on PostgreSQL, MySQL and SQLite.
func (s *Store) ListPage(ctx context.Context, target scope.ScopeRef, q apikey.PageQuery) ([]apikey.APIKey, int64, error) {
	if q.Limit <= 0 || q.Offset < 0 || !q.Status.Valid() || (q.Mode != "" && !q.Mode.Valid()) {
		return nil, 0, apikey.ErrInvalid
	}
	if err := scope.Validate(target); err != nil {
		return nil, 0, apikey.ErrInvalid
	}
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, 0, err
	}
	d := s.Dialect.Effective()
	var conds []string
	var args []any
	add := func(cond string, values ...any) {
		for _, v := range values {
			cond = strings.Replace(cond, "?", "\x00", 1)
			cond = strings.Replace(cond, "\x00", d.Placeholder(len(args)+1), 1)
			args = append(args, v)
		}
		conds = append(conds, cond)
	}
	add("tenant_id = ?", target.TenantID)
	add("scope_kind = ?", target.Kind)
	add("scope_id = ?", target.ID)
	if q.Creator != nil {
		add("creator_kind = ?", q.Creator.Kind)
		add("creator_id = ?", q.Creator.ID)
	}
	if q.Mode != "" {
		add("authority_mode = ?", string(q.Mode))
	}
	now := dbport.TimestampParam(d, q.Now)
	switch q.Status {
	case apikey.StatusActive:
		add("revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)", now)
	case apikey.StatusExpired:
		add("revoked_at IS NULL AND expires_at IS NOT NULL AND expires_at <= ?", now)
	case apikey.StatusRevoked:
		add("revoked_at IS NOT NULL")
	}

	countSQL := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.table(), strings.Join(conds, " AND "))
	var total int64
	if err := exec.queryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	if q.After != nil {
		at := dbport.TimestampParam(d, q.After.CreatedAt)
		add("(created_at < ? OR (created_at = ? AND id > ?))", at, at, q.After.ID)
	}
	query := fmt.Sprintf("SELECT %s FROM %s WHERE %s ORDER BY created_at DESC, id ASC LIMIT %s",
		apiKeyCols, s.table(), strings.Join(conds, " AND "), d.Placeholder(len(args)+1))
	args = append(args, q.Limit)
	if q.Offset > 0 {
		query += " OFFSET " + d.Placeholder(len(args)+1)
		args = append(args, q.Offset)
	}
	rows, err := exec.query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]apikey.APIKey, 0, q.Limit)
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}
