package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pangolin-framework/pangolin/modules/workflow"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func (s *Store) defsTable() string {
	return s.Dialect.Effective().Table("pangolin_workflow", "definitions")
}

// PublishDefinition persists an immutable versioned DefinitionSpec inside a writable UOW.
func (s *Store) PublishDefinition(ctx context.Context, spec workflow.DefinitionSpec, publishedBy string, publishedAt time.Time) error {
	if spec.Name == "" || spec.Version < 1 {
		return workflow.ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id, scope_kind, scope_id, workflow_name, version, spec_json, published_by, published_at) VALUES (%s)",
		s.defsTable(), d.Placeholders(1, 8),
	)
	_, err = ex.Exec(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, spec.Name, spec.Version, string(raw), publishedBy, dbport.TimestampParam(d, publishedAt.UTC()))
	if dbport.IsUniqueViolation(err) {
		return workflow.ErrConflict
	}
	return err
}

func (s *Store) GetDefinition(ctx context.Context, workflowName string, version int64) (workflow.DefinitionSpec, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return workflow.DefinitionSpec{}, false, scope.ErrDenied
	}
	r, err := s.runner(ctx)
	if err != nil {
		return workflow.DefinitionSpec{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT spec_json FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND workflow_name = %s AND version = %s",
		s.defsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	var raw string
	if err := r.queryRow(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, workflowName, version).Scan(&raw); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return workflow.DefinitionSpec{}, false, nil
		}
		return workflow.DefinitionSpec{}, false, err
	}
	var spec workflow.DefinitionSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return workflow.DefinitionSpec{}, false, err
	}
	return spec, true, nil
}

func (s *Store) GetLatestDefinition(ctx context.Context, workflowName string) (workflow.DefinitionSpec, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return workflow.DefinitionSpec{}, false, scope.ErrDenied
	}
	r, err := s.runner(ctx)
	if err != nil {
		return workflow.DefinitionSpec{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT spec_json FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND workflow_name = %s ORDER BY version DESC LIMIT 1",
		s.defsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var raw string
	if err := r.queryRow(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, workflowName).Scan(&raw); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return workflow.DefinitionSpec{}, false, nil
		}
		return workflow.DefinitionSpec{}, false, err
	}
	var spec workflow.DefinitionSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return workflow.DefinitionSpec{}, false, err
	}
	return spec, true, nil
}

var _ workflow.DefinitionStore = (*Store)(nil)
