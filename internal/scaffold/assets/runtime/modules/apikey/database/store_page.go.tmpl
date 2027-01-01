package database

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// ListPage pages API keys in the database: owner and filter predicates bind
// the full scope, ordering is the total order created_at DESC, id ASC, and the
// keyset continuation is expanded via WhereBuilder.KeysetAfter without row-value
// comparisons so the same SQL shape runs on PostgreSQL, MySQL and SQLite.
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
	wb := dbport.NewWhereBuilder(d, "")
	wb.Eq("tenant_id", target.TenantID).
		Eq("scope_kind", target.Kind).
		Eq("scope_id", target.ID)
	if q.Creator != nil {
		wb.Eq("creator_kind", q.Creator.Kind).
			Eq("creator_id", q.Creator.ID)
	}
	if q.Mode != "" {
		wb.Eq("authority_mode", string(q.Mode))
	}
	now := dbport.TimestampParam(d, q.Now)
	switch q.Status {
	case apikey.StatusActive:
		wb.IsNull("revoked_at").Or(
			func(sub *dbport.WhereBuilder) { sub.IsNull("expires_at") },
			func(sub *dbport.WhereBuilder) { sub.Gt("expires_at", now) },
		)
	case apikey.StatusExpired:
		wb.IsNull("revoked_at").IsNotNull("expires_at").Lte("expires_at", now)
	case apikey.StatusRevoked:
		wb.IsNotNull("revoked_at")
	}

	countWhere, countArgs, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	countSQL := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.table(), countWhere)
	var total int64
	if err := exec.queryRow(ctx, countSQL, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}

	if q.After != nil {
		wb.KeysetAfter(
			dbport.KeysetBound{Field: "created_at", Desc: true, Value: q.After.CreatedAt},
			dbport.KeysetBound{Field: "id", Desc: false, Value: q.After.ID},
		)
	}
	whereSQL, args, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	query := fmt.Sprintf("SELECT %s FROM %s WHERE %s ORDER BY created_at DESC, id ASC LIMIT %s",
		apiKeyCols, s.table(), whereSQL, d.Placeholder(len(args)+1))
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
