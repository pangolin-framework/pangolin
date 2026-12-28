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
	for _, step := range spec.Steps {
		if step.Kind == "branch" {
			return workflow.ErrInvalid
		}
	}
	return s.publish(ctx, spec.Name, spec.Version, spec, publishedBy, publishedAt)
}

// PublishConditionalDefinition uses the same immutable version sequence as PublishDefinition.
func (s *Store) PublishConditionalDefinition(ctx context.Context, spec workflow.ConditionalDefinitionSpec, publishedBy string, publishedAt time.Time) error {
	return s.publish(ctx, spec.Name, spec.Version, spec, publishedBy, publishedAt)
}

func (s *Store) publish(ctx context.Context, name string, version int64, spec any, publishedBy string, publishedAt time.Time) error {
	if name == "" || version < 1 {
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
	_, err = ex.Exec(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, name, version, string(raw), publishedBy, dbport.TimestampParam(d, publishedAt.UTC()))
	if dbport.IsUniqueViolation(err) {
		return workflow.ErrConflict
	}
	return err
}

func (s *Store) GetDefinition(ctx context.Context, workflowName string, version int64) (workflow.DefinitionSpec, bool, error) {
	return plainDefinition(s.GetConditionalDefinition(ctx, workflowName, version))
}

func (s *Store) GetLatestDefinition(ctx context.Context, workflowName string) (workflow.DefinitionSpec, bool, error) {
	return plainDefinition(s.GetLatestConditionalDefinition(ctx, workflowName))
}

func plainDefinition(spec workflow.ConditionalDefinitionSpec, ok bool, err error) (workflow.DefinitionSpec, bool, error) {
	if !ok || err != nil {
		return workflow.DefinitionSpec{}, false, err
	}
	result := workflow.DefinitionSpec{Name: spec.Name, Version: spec.Version, FirstStep: spec.FirstStep}
	if spec.Steps != nil {
		result.Steps = make([]workflow.StepSpec, len(spec.Steps))
	}
	for i, step := range spec.Steps {
		if step.Kind == "branch" || len(step.Cases) > 0 || step.DefaultNextStep != "" {
			return workflow.DefinitionSpec{}, false, fmt.Errorf("%w: use conditional definition reader", workflow.ErrInvalid)
		}
		result.Steps[i] = step.StepSpec
	}
	return result, true, nil
}

func (s *Store) GetConditionalDefinition(ctx context.Context, name string, version int64) (workflow.ConditionalDefinitionSpec, bool, error) {
	return s.readDefinition(ctx, name, &version)
}

func (s *Store) GetLatestConditionalDefinition(ctx context.Context, name string) (workflow.ConditionalDefinitionSpec, bool, error) {
	return s.readDefinition(ctx, name, nil)
}

func (s *Store) readDefinition(ctx context.Context, workflowName string, version *int64) (workflow.ConditionalDefinitionSpec, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return workflow.ConditionalDefinitionSpec{}, false, scope.ErrDenied
	}
	r, err := s.runner(ctx)
	if err != nil {
		return workflow.ConditionalDefinitionSpec{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT spec_json FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND workflow_name = %s", s.defsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
	args := []any{b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, workflowName}
	if version != nil {
		q += " AND version = " + d.Placeholder(5)
		args = append(args, *version)
	} else {
		q += " ORDER BY version DESC LIMIT 1"
	}
	var raw string
	if err := r.queryRow(ctx, q, args...).Scan(&raw); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return workflow.ConditionalDefinitionSpec{}, false, nil
		}
		return workflow.ConditionalDefinitionSpec{}, false, err
	}
	var spec workflow.ConditionalDefinitionSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return workflow.ConditionalDefinitionSpec{}, false, err
	}
	return spec, true, nil
}

var _ workflow.DefinitionStore = (*Store)(nil)
var _ workflow.ConditionalDefinitionStore = (*Store)(nil)
