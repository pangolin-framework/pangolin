package scaffold

import (
	"fmt"
	"path/filepath"
	"strings"
)

func nextCRUDMigrationVersion(projectDir string) int64 {
	maxVer, _ := maxProjectModuleMigrationVersion(projectDir)
	return maxVer + 1
}

func (c CLI) writeCRUDModule(target, name string, p Project, dependencies []string) error {
	entity := pascalName(name)
	modulePath := "example.com/" + p.Name

	var depImports strings.Builder
	var depRefs strings.Builder
	depRefs.WriteString("module.Of[foundation.Module]()")
	for _, dep := range dependencies {
		if dep == "realtime" && p.Realtime {
			depImports.WriteString("\t\"github.com/pangolin-framework/pangolin/modules/realtime\"\n")
			depRefs.WriteString(", module.Of[realtime.Module]()")
			continue
		}
		if dep == "persistence" || dep == "authorization" || (dep == "organization" && p.Profile == "organization-enabled") || dep == name {
			continue
		}
		if namePattern.MatchString(dep) {
			depImports.WriteString(fmt.Sprintf("\tm_%s %q\n", dep, modulePath+"/modules/"+dep))
			depRefs.WriteString(fmt.Sprintf(", module.Of[m_%s.Module]()", dep))
		}
	}

	migVersion := nextCRUDMigrationVersion(c.Dir)

	files := map[string]string{
		"module.go": fmt.Sprintf(`package %s

import (
	pangolinapp "github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/uid"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"%s/foundation"
%s	"%s/modules/%s/application"
	"%s/modules/%s/contracts"
	"%s/modules/%s/infrastructure"
)

// Module implements the %s CRUD vertical slice.
type Module struct{}

func (m *Module) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: %q, Version: %q, RequiredScopeKinds: foundation.ScopeKinds()}
}

func (m *Module) DependsOn() []module.Ref {
	return []module.Ref{%s}
}

func newRunner(units uow.UnitOfWorkManager, scopes foundation.ScopeAccess, idem *idempotency.Store) (*pangolinapp.Runner, error) {
	return pangolinapp.NewRunner(units, scopes, idem)
}

func newService(repo application.Repository, runner *pangolinapp.Runner, scopes foundation.ScopeAccess, clk clock.Clock, uids uid.Generator) *application.Service {
	return application.NewService(repo, runner, scopes, clk, uids)
}

func (m *Module) Configure(b module.RootBuilder) error {
	return module.Register(b.Services()).
		Singleton(infrastructure.NewRepository, module.As(module.Contract[application.Repository]())).
		Singleton(newRunner).
		Singleton(newService, module.As(module.Contract[contracts.Service]())).
		Export(module.Contract[contracts.Service]()).
		Err()
}
`, name, modulePath, depImports.String(), modulePath, name, modulePath, name, modulePath, name, name, name, Version, depRefs.String()),

		"permissions.go": fmt.Sprintf(`package %s

import (
	"github.com/pangolin-framework/pangolin/security/policy"
	"%s/foundation"
)

// ModulePermissions returns all authoritative permission codes for %s.
func ModulePermissions() []policy.PermissionDefinition {
	return []policy.PermissionDefinition{
		{Code: "%s.read", Group: "%s", DisplayName: "Read %s"},
		{Code: "%s.create", Group: "%s", DisplayName: "Create %s"},
		{Code: "%s.update", Group: "%s", DisplayName: "Update own %s"},
		{Code: "%s.update.any", Group: "%s", DisplayName: "Update any %s"},
		{Code: "%s.delete", Group: "%s", DisplayName: "Delete own %s"},
		{Code: "%s.delete.any", Group: "%s", DisplayName: "Delete any %s"},
	}
}

func init() {
	foundation.RegisterModulePermissions(ModulePermissions()...)
}
`, name, modulePath, name,
			name, name, name,
			name, name, name,
			name, name, name,
			name, name, name,
			name, name, name,
			name, name, name),

		"contracts/contracts.go": fmt.Sprintf(`package contracts

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pangolin-framework/pangolin/application/paging"
)

var ErrInvalid = errors.New("VALIDATION_FAILED")

// %s is the public DTO returned by modules/%s.
type %s struct {
	ID        string    `+"`json:\"id\"`"+`
	Name      string    `+"`json:\"name\"`"+`
	CreatorID string    `+"`json:\"creator_id\"`"+`
	Version   int64     `+"`json:\"version\"`"+`
	CreatedAt time.Time `+"`json:\"created_at\"`"+`
	UpdatedAt time.Time `+"`json:\"updated_at\"`"+`
}

// Create%sRequest validates input for creating a %s.
type Create%sRequest struct {
	Name string `+"`json:\"name\"`"+`
}

func (r Create%sRequest) Validate() error {
	if strings.TrimSpace(r.Name) == "" || utf8.RuneCountInString(r.Name) > 200 {
		return ErrInvalid
	}
	return nil
}

// Update%sRequest validates input for optimistic-locked updates.
type Update%sRequest struct {
	Name            string `+"`json:\"name\"`"+`
	ExpectedVersion int64  `+"`json:\"expected_version\"`"+`
}

func (r Update%sRequest) Validate() error {
	if strings.TrimSpace(r.Name) == "" || utf8.RuneCountInString(r.Name) > 200 || r.ExpectedVersion <= 0 {
		return ErrInvalid
	}
	return nil
}

// List%sQuery validates pagination and prefix filtering for listing %s rows.
type List%sQuery struct {
	paging.PageRequest
	NamePrefix string `+"`query:\"name_prefix\"`"+`
}

func (r List%sQuery) Validate() error {
	if utf8.RuneCountInString(strings.TrimSpace(r.NamePrefix)) > 200 {
		return ErrInvalid
	}
	return nil
}

// Service is the exported application contract of modules/%s.
type Service interface {
	Create(ctx context.Context, req Create%sRequest, idempotencyKey string) (%s, error)
	Get(ctx context.Context, id string) (%s, error)
	List(ctx context.Context, req List%sQuery) (paging.PageResult[%s], error)
	Update(ctx context.Context, id string, req Update%sRequest, idempotencyKey string) (%s, error)
	Delete(ctx context.Context, id string, expectedVersion int64, idempotencyKey string) error
}
`, entity, name, entity,
			entity, name, entity, entity,
			entity, entity, entity,
			entity, name, entity, entity,
			name, entity, entity, entity, entity, entity, entity, entity),

		"domain/" + name + ".go": fmt.Sprintf(`package domain

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	fwdomain "github.com/pangolin-framework/pangolin/domain"
)

var ErrInvalid = errors.New("VALIDATION_FAILED")

// %s is the domain entity with auditing and optimistic locking starting at version 1.
type %s struct {
	fwdomain.Audited
	fwdomain.Versioned
	ID        string
	Name      string
	CreatorID string
}

func New%s(id, name, creatorID string, now time.Time) (%s, error) {
	item := %s{
		ID:        strings.TrimSpace(id),
		Name:      strings.TrimSpace(name),
		CreatorID: strings.TrimSpace(creatorID),
	}
	fwdomain.StampNewVersion(&item.Versioned)
	if err := item.StampCreated(now, creatorID); err != nil {
		return %s{}, err
	}
	if err := item.Validate(); err != nil {
		return %s{}, err
	}
	return item, nil
}

func (e %s) Validate() error {
	if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.CreatorID) == "" ||
		strings.TrimSpace(e.Name) == "" || utf8.RuneCountInString(e.Name) > 200 {
		return ErrInvalid
	}
	return nil
}

func (e *%s) ApplyUpdate(name, actor string, expectedVersion int64, now time.Time) error {
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 200 {
		return ErrInvalid
	}
	if err := e.Advance(expectedVersion); err != nil {
		return err
	}
	e.Name = strings.TrimSpace(name)
	return e.StampUpdated(now, actor)
}
`, entity, entity, entity, entity, entity, entity, entity, entity, entity),

		"infrastructure/repository.go": fmt.Sprintf(`package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	fwdomain "github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"%s/modules/%s/domain"
)

const timestampLayout = "2006-01-02T15:04:05.000000000Z"

var entityMeta = database.MustEntityMeta[domain.%s](database.EntityConfig{
	Table:     "%s",
	OwnerMode: database.OwnerModeScopeAware,
	AllowedSorts: map[string]string{
		"created_at": "created_at",
		"id":         "id",
		"name":       "name",
	},
	MaxLimit:  101,
	MaxOffset: database.DefaultMaxOffset,
})

// Repository persists %s rows across PostgreSQL, MySQL, and SQLite via the active UOW executor.
type Repository struct {
	dialect database.Dialect
}

func NewRepository() *Repository {
	return &Repository{dialect: database.PostgresDialect}
}

func NewRepositoryWithDialect(dialect database.Dialect) *Repository {
	return &Repository{dialect: dialect.Effective()}
}

func (r *Repository) Insert(ctx context.Context, item domain.%s) error {
	ex, owner, err := database.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := r.dialect.Effective()
	query := fmt.Sprintf(
		"INSERT INTO %s(tenant_id,scope_kind,scope_id,id,name,creator_id,version,created_at,updated_at) VALUES(%%s)",
		d.Placeholders(1, 9),
	)
	_, err = ex.Exec(ctx, query,
		owner.TenantID, owner.Kind, owner.ID,
		item.ID, item.Name, item.CreatorID, item.Version,
		item.CreatedAt.UTC().Format(timestampLayout),
		item.UpdatedAt.UTC().Format(timestampLayout),
	)
	return err
}

func (r *Repository) Get(ctx context.Context, id string) (domain.%s, error) {
	ex, owner, err := database.CurrentWithScope(ctx)
	if err != nil {
		return domain.%s{}, err
	}
	d := r.dialect.Effective()
	query := fmt.Sprintf(
		"SELECT id,name,creator_id,version,created_at,updated_at FROM %s WHERE tenant_id=%%s AND scope_kind=%%s AND scope_id=%%s AND id=%%s",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var item domain.%s
	var createdRaw, updatedRaw string
	err = ex.QueryRow(ctx, query, owner.TenantID, owner.Kind, owner.ID, id).
		Scan(&item.ID, &item.Name, &item.CreatorID, &item.Version, &createdRaw, &updatedRaw)
	if err != nil {
		return domain.%s{}, err
	}
	createdAt, _ := time.Parse(time.RFC3339Nano, createdRaw)
	updatedAt, _ := time.Parse(time.RFC3339Nano, updatedRaw)
	item.CreatedAt = createdAt.UTC()
	item.UpdatedAt = updatedAt.UTC()
	item.CreatedBy = item.CreatorID
	item.UpdatedBy = item.CreatorID
	return item, nil
}

// ListPage queries a bounded page of %s rows ordered by (created_at DESC, id ASC).
func (r *Repository) ListPage(
	ctx context.Context,
	namePrefix string,
	limit, offset int,
	afterCreatedAt time.Time,
	afterID string,
	hasAfter bool,
) ([]domain.%s, int64, error) {
	if limit <= 0 || offset < 0 {
		return nil, 0, domain.ErrInvalid
	}
	ex, _, err := database.CurrentWithScope(ctx)
	if err != nil {
		return nil, 0, err
	}
	d := r.dialect.Effective()
	var whereFn func(*database.WhereBuilder)
	if namePrefix != "" {
		whereFn = func(wb *database.WhereBuilder) {
			wb.MatchLiteral("name", "startsWith", namePrefix)
		}
	}
	countSQL, countArgs, err := entityMeta.BuildCount(ctx, d, whereFn)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := ex.QueryRow(ctx, countSQL, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	sel := entityMeta.
		Select("id", "name", "creator_id", "version", "created_at", "updated_at").
		Where(whereFn).
		OrderBy("created_at", true).
		OrderBy("id", false).
		Page(limit, offset)
	if hasAfter {
		sel.After(
			database.KeysetBound{Field: "created_at", Desc: true, Value: afterCreatedAt.UTC().Format(timestampLayout)},
			database.KeysetBound{Field: "id", Desc: false, Value: afterID},
		)
	}
	querySQL, queryArgs, err := sel.Build(ctx, d)
	if err != nil {
		return nil, 0, err
	}
	rows, err := ex.Query(ctx, querySQL, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]domain.%s, 0, limit)
	for rows.Next() {
		var item domain.%s
		var createdRaw, updatedRaw string
		if err := rows.Scan(&item.ID, &item.Name, &item.CreatorID, &item.Version, &createdRaw, &updatedRaw); err != nil {
			return nil, 0, err
		}
		createdAt, _ := time.Parse(time.RFC3339Nano, createdRaw)
		updatedAt, _ := time.Parse(time.RFC3339Nano, updatedRaw)
		item.CreatedAt = createdAt.UTC()
		item.UpdatedAt = updatedAt.UTC()
		item.CreatedBy = item.CreatorID
		item.UpdatedBy = item.CreatorID
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func (r *Repository) Update(ctx context.Context, item domain.%s, expectedVersion int64) error {
	if err := fwdomain.ValidateExpectedVersion(expectedVersion); err != nil {
		return err
	}
	ex, owner, err := database.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := r.dialect.Effective()
	query := fmt.Sprintf(
		"UPDATE %s SET name=%%s,version=%%s,updated_at=%%s WHERE tenant_id=%%s AND scope_kind=%%s AND scope_id=%%s AND id=%%s AND version=%%s",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	res, err := ex.Exec(ctx, query,
		item.Name, item.Version, item.UpdatedAt.UTC().Format(timestampLayout),
		owner.TenantID, owner.Kind, owner.ID, item.ID, expectedVersion,
	)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return fwdomain.ErrVersionConflict
	}
	return nil
}

func (r *Repository) Delete(ctx context.Context, id string, expectedVersion int64) error {
	if err := fwdomain.ValidateExpectedVersion(expectedVersion); err != nil {
		return err
	}
	ex, owner, err := database.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := r.dialect.Effective()
	query := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id=%%s AND scope_kind=%%s AND scope_id=%%s AND id=%%s AND version=%%s",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := ex.Exec(ctx, query, owner.TenantID, owner.Kind, owner.ID, id, expectedVersion)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return errors.Join(database.ErrNoRows, fwdomain.ErrVersionConflict)
	}
	return nil
}
`, modulePath, name, entity, name, name,
			entity, name,
			entity, entity, name, entity, entity,
			name, entity, entity, entity,
			entity, name,
			name),

		"application/service.go": fmt.Sprintf(`package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	pangolinapp "github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/uid"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"%s/modules/%s/contracts"
	"%s/modules/%s/domain"
)

type Repository interface {
	Insert(ctx context.Context, item domain.%s) error
	Get(ctx context.Context, id string) (domain.%s, error)
	ListPage(ctx context.Context, namePrefix string, limit, offset int, afterCreatedAt time.Time, afterID string, hasAfter bool) ([]domain.%s, int64, error)
	Update(ctx context.Context, item domain.%s, expectedVersion int64) error
	Delete(ctx context.Context, id string, expectedVersion int64) error
}

type listCursor struct {
	CreatedAt time.Time `+"`json:\"t\"`"+`
	ID        string    `+"`json:\"i\"`"+`
}

type Service struct {
	repo   Repository
	runner *pangolinapp.Runner
	authz  policy.Authorizer
	clk    clock.Clock
	uids   uid.Generator
}

var _ contracts.Service = (*Service)(nil)

func NewService(repo Repository, runner *pangolinapp.Runner, authz policy.Authorizer, clk clock.Clock, uids uid.Generator) *Service {
	return &Service{repo: repo, runner: runner, authz: authz, clk: clk, uids: uids}
}

func toDTO(item domain.%s) contracts.%s {
	return contracts.%s{
		ID:        item.ID,
		Name:      item.Name,
		CreatorID: item.CreatorID,
		Version:   item.Version,
		CreatedAt: item.CreatedAt,
		UpdatedAt: item.UpdatedAt,
	}
}

func (s *Service) checkOwnerOrPrivilege(ctx context.Context, creatorID, privilegePermission string) error {
	principal, _, ok := identity.Identity(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if creatorID == principal.ID {
		return nil
	}
	return policy.Require(ctx, s.authz, privilegePermission, nil)
}

func (s *Service) Create(ctx context.Context, req contracts.Create%sRequest, key string) (contracts.%s, error) {
	if err := req.Validate(); err != nil {
		return contracts.%s{}, err
	}
	fp, err := json.Marshal(req)
	if err != nil {
		return contracts.%s{}, err
	}
	return pangolinapp.RunCommand(ctx, s.runner, pangolinapp.CommandSpec{
		Permission:     "%s.create",
		IdempotencyOp:  "%s.create",
		IdempotencyKey: key,
		Fingerprint:    fp,
	}, func(c context.Context) (contracts.%s, error) {
		principal, _, ok := identity.Identity(c)
		if !ok {
			return contracts.%s{}, scope.ErrDenied
		}
		id, err := uid.Effective(s.uids, s.clk).NewUUID()
		if err != nil {
			return contracts.%s{}, err
		}
		item, err := domain.New%s(id.String(), req.Name, principal.ID, clock.Effective(s.clk).Now())
		if err != nil {
			return contracts.%s{}, err
		}
		if err := s.repo.Insert(c, item); err != nil {
			return contracts.%s{}, err
		}
		return toDTO(item), nil
	})
}

func (s *Service) Get(ctx context.Context, id string) (contracts.%s, error) {
	return pangolinapp.RunQuery(ctx, s.runner, pangolinapp.QuerySpec{
		Permission: "%s.read",
	}, func(c context.Context) (contracts.%s, error) {
		item, err := s.repo.Get(c, id)
		if err != nil {
			return contracts.%s{}, err
		}
		return toDTO(item), nil
	})
}

func (s *Service) List(ctx context.Context, req contracts.List%sQuery) (paging.PageResult[contracts.%s], error) {
	if err := req.Validate(); err != nil {
		return paging.PageResult[contracts.%s]{}, err
	}
	return pangolinapp.RunQuery(ctx, s.runner, pangolinapp.QuerySpec{
		Permission: "%s.read",
	}, func(c context.Context) (paging.PageResult[contracts.%s], error) {
		norm, err := (paging.Config{
			DefaultLimit: 20,
			MaxLimit:     100,
			MaxOffset:    paging.DefaultMaxOffset,
		}).Normalize(req.PageRequest)
		if err != nil {
			return paging.PageResult[contracts.%s]{}, err
		}
		b, ok := scope.Current(c)
		if !ok {
			return paging.PageResult[contracts.%s]{}, scope.ErrDenied
		}
		prefix := strings.TrimSpace(req.NamePrefix)
		binding := paging.NewBinding().
			Add("module", "%s").
			Add("tenant", b.Ref.TenantID).
			Add("scope_kind", b.Ref.Kind).
			Add("scope_id", b.Ref.ID).
			Add("name_prefix", prefix).
			Digest()
		var afterCreatedAt time.Time
		var afterID string
		var hasAfter bool
		if norm.UsingCursor() {
			cur, err := paging.DecodeCursor[listCursor](norm.Cursor, binding, nil, paging.DefaultMaxCursorLength)
			if err != nil {
				return paging.PageResult[contracts.%s]{}, err
			}
			if cur.CreatedAt.IsZero() || strings.TrimSpace(cur.ID) == "" || strings.TrimSpace(cur.ID) != cur.ID {
				return paging.PageResult[contracts.%s]{}, paging.ErrCursorInvalid
			}
			afterCreatedAt = cur.CreatedAt.UTC()
			afterID = cur.ID
			hasAfter = true
		}
		rows, total, err := s.repo.ListPage(c, prefix, norm.FetchLimit(), norm.Offset, afterCreatedAt, afterID, hasAfter)
		if err != nil {
			return paging.PageResult[contracts.%s]{}, err
		}
		domPage, err := paging.BuildPage(rows, total, norm, func(last domain.%s) (string, error) {
			return paging.EncodeCursor(listCursor{CreatedAt: last.CreatedAt.UTC(), ID: last.ID}, binding, nil)
		})
		if err != nil {
			return paging.PageResult[contracts.%s]{}, err
		}
		return paging.MapPage(domPage, toDTO), nil
	})
}

func (s *Service) Update(ctx context.Context, id string, req contracts.Update%sRequest, key string) (contracts.%s, error) {
	if err := req.Validate(); err != nil {
		return contracts.%s{}, err
	}
	fp, err := json.Marshal(struct {
		ID  string
		Req contracts.Update%sRequest
	}{ID: id, Req: req})
	if err != nil {
		return contracts.%s{}, err
	}
	return pangolinapp.RunCommand(ctx, s.runner, pangolinapp.CommandSpec{
		Permission:     "%s.update",
		IdempotencyOp:  "%s.update",
		IdempotencyKey: key,
		Fingerprint:    fp,
	}, func(c context.Context) (contracts.%s, error) {
		principal, _, ok := identity.Identity(c)
		if !ok {
			return contracts.%s{}, scope.ErrDenied
		}
		item, err := s.repo.Get(c, id)
		if err != nil {
			return contracts.%s{}, err
		}
		if err := s.checkOwnerOrPrivilege(c, item.CreatorID, "%s.update.any"); err != nil {
			return contracts.%s{}, err
		}
		if err := item.ApplyUpdate(req.Name, principal.ID, req.ExpectedVersion, clock.Effective(s.clk).Now()); err != nil {
			return contracts.%s{}, err
		}
		if err := s.repo.Update(c, item, req.ExpectedVersion); err != nil {
			return contracts.%s{}, err
		}
		return toDTO(item), nil
	})
}

func (s *Service) Delete(ctx context.Context, id string, expectedVersion int64, key string) error {
	fp := []byte(fmt.Sprintf("%%s:%%d", id, expectedVersion))
	_, err := pangolinapp.RunCommand(ctx, s.runner, pangolinapp.CommandSpec{
		Permission:     "%s.delete",
		IdempotencyOp:  "%s.delete",
		IdempotencyKey: key,
		Fingerprint:    fp,
	}, func(c context.Context) (struct{}, error) {
		item, err := s.repo.Get(c, id)
		if err != nil {
			return struct{}{}, err
		}
		if err := s.checkOwnerOrPrivilege(c, item.CreatorID, "%s.delete.any"); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, s.repo.Delete(c, id, expectedVersion)
	})
	return err
}
`, modulePath, name, modulePath, name,
			entity, entity, entity, entity,
			entity, entity, entity,
			entity, entity, entity, entity, name, name, entity, entity, entity, entity, entity, entity,
			entity, name, entity, entity,
			entity, entity, entity, name, entity, entity, entity, name, entity, entity, entity, entity, entity,
			entity, entity, entity, entity, entity, name, name, entity, entity, entity, name, entity, entity, entity,
			name, name, name),

		"http/routes.go": fmt.Sprintf(`package http

import (
	"context"
	"net/http"
	"strconv"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/persistence/database"
	transport "github.com/pangolin-framework/pangolin/transport/http"
	"%s/modules/%s/contracts"
)

func mapError(err error) error {
	switch {
	case database.IsConflict(err):
		return transport.NewProblemError(http.StatusConflict, "CONFLICT", err)
	case database.IsNotFound(err):
		return transport.NewProblemError(http.StatusNotFound, "NOT_FOUND", err)
	default:
		return err
	}
}

// RegisterRoutes mounts the protected CRUD endpoints onto mux.
func RegisterRoutes(mux *http.ServeMux, ep *transport.Endpoints, svc contracts.Service) error {
	createH, err := transport.CommandEndpoint(ep, func(ctx context.Context, in transport.Input[contracts.Create%sRequest]) (contracts.%s, error) {
		res, err := svc.Create(ctx, in.Body, in.IdempotencyKey)
		return res, mapError(err)
	}, transport.WithPermission("%s.create"), transport.WithIdempotencyHeader("Idempotency-Key", true))
	if err != nil {
		return err
	}
	getH, err := transport.QueryEndpoint(ep, func(ctx context.Context, in transport.QueryInput) (contracts.%s, error) {
		res, err := svc.Get(ctx, in.Request.PathValue("id"))
		return res, mapError(err)
	}, transport.WithPermission("%s.read"))
	if err != nil {
		return err
	}
	listH, err := transport.TypedQueryEndpoint(ep, func(ctx context.Context, in transport.TypedQueryInput[contracts.List%sQuery]) (paging.PageResult[contracts.%s], error) {
		res, err := svc.List(ctx, in.Query)
		return res, mapError(err)
	}, transport.WithPermission("%s.read"))
	if err != nil {
		return err
	}
	updateH, err := transport.CommandEndpoint(ep, func(ctx context.Context, in transport.Input[contracts.Update%sRequest]) (contracts.%s, error) {
		res, err := svc.Update(ctx, in.Request.PathValue("id"), in.Body, in.IdempotencyKey)
		return res, mapError(err)
	}, transport.WithPermission("%s.update"), transport.WithIdempotencyHeader("Idempotency-Key", true))
	if err != nil {
		return err
	}
	deleteH, err := transport.CommandEndpoint(ep, func(ctx context.Context, in transport.Input[struct{}]) (struct{}, error) {
		ver, _ := strconv.ParseInt(in.Request.URL.Query().Get("version"), 10, 64)
		return struct{}{}, mapError(svc.Delete(ctx, in.Request.PathValue("id"), ver, in.IdempotencyKey))
	}, transport.WithPermission("%s.delete"), transport.WithIdempotencyHeader("Idempotency-Key", true))
	if err != nil {
		return err
	}
	mux.Handle("POST /%s", createH)
	mux.Handle("GET /%s", listH)
	mux.Handle("GET /%s/{id}", getH)
	mux.Handle("PUT /%s/{id}", updateH)
	mux.Handle("DELETE /%s/{id}", deleteH)
	return nil
}
`, modulePath, name, entity, entity, name, entity, name, entity, entity, name, entity, entity, name, name, name, name, name, name, name),

		fmt.Sprintf("migrations/%d_%s.sql", migVersion, name): fmt.Sprintf(`-- +goose Up
CREATE TABLE %s (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  id text NOT NULL,
  name text NOT NULL,
  creator_id text NOT NULL,
  version bigint NOT NULL DEFAULT 1,
  created_at text NOT NULL,
  updated_at text NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id),
  FOREIGN KEY (tenant_id, scope_kind, scope_id) REFERENCES pangolin.resource_scopes(tenant_id, scope_kind, scope_id)
);
ALTER TABLE %s ENABLE ROW LEVEL SECURITY;
ALTER TABLE %s FORCE ROW LEVEL SECURITY;
CREATE POLICY exact_owner ON %s TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
GRANT SELECT, INSERT, UPDATE, DELETE ON %s TO pangolin_app;
-- +goose Down
DROP TABLE IF EXISTS %s;
`, name, name, name, name, name, name),

		"module_test.go": fmt.Sprintf(`package %s_test

import (
	"errors"
	"testing"
	"testing/fstest"
	"time"

	pangolinapp "github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/uid"
	"github.com/pangolin-framework/pangolin/pangolintest"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/scope"
	m_%s "%s/modules/%s"
	"%s/modules/%s/application"
	"%s/modules/%s/contracts"
	"%s/modules/%s/infrastructure"
)

func Test%sCRUDAndResourcePolicy(t *testing.T) {
	migFS := fstest.MapFS{
		"%s/5000001_%s.sql": {Data: []byte(`+"`-- +goose Up\nCREATE TABLE %s (\n  tenant_id TEXT NOT NULL,\n  scope_kind TEXT NOT NULL,\n  scope_id TEXT NOT NULL,\n  id TEXT NOT NULL,\n  name TEXT NOT NULL,\n  creator_id TEXT NOT NULL,\n  version INTEGER NOT NULL DEFAULT 1,\n  created_at TEXT NOT NULL,\n  updated_at TEXT NOT NULL,\n  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)\n);\n-- +goose Down\nDROP TABLE %s;\n`"+`)},
	}
	clk := clock.NewFake(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	h := pangolintest.New(t, pangolintest.Options{
		MigrationFS: migFS,
		Migrations:  []migration.ModuleMigrations{{Module: "%s", DependsOn: []string{"tenancy"}, Directory: "%s"}},
		Permissions: m_%s.ModulePermissions(),
		Clock:       clk,
		UID:         uid.NewSequentialFake(1),
	})
	copyBytes := func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
	idem, err := idempotency.New(idempotency.Config{
		MaxKeyBytes:  128,
		MaxBodyBytes: 1 << 20,
		RetryWindow:  24 * time.Hour,
		Retention:    168 * time.Hour,
		Protect:      copyBytes,
		Unprotect:    copyBytes,
		Dialect:      h.Dialect(),
		Clock:        h.Clock(),
	}, h.Authorizer().Authorize)
	if err != nil {
		t.Fatalf("idempotency.New: %%v", err)
	}
	runner, err := pangolinapp.NewRunner(h.UOW(), h.ScopeRegistry(), idem)
	if err != nil {
		t.Fatalf("NewRunner: %%v", err)
	}
	svc := application.NewService(infrastructure.NewRepositoryWithDialect(h.Dialect()), runner, h.Authorizer(), h.Clock(), h.UID())

	aliceCtx := h.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID: "alice",
		TenantID:    "t1",
		Grants:      []string{"%s.create", "%s.read", "%s.update"},
	})
	created, err := svc.Create(aliceCtx, contracts.Create%sRequest{Name: "first"}, "k1")
	if err != nil || created.Version != 1 || created.CreatorID != "alice" {
		t.Fatalf("Create: item=%%+v err=%%v", created, err)
	}
	// Owner can update without *.update.any.
	updated, err := svc.Update(aliceCtx, created.ID, contracts.Update%sRequest{Name: "second", ExpectedVersion: 1}, "k2")
	if err != nil || updated.Version != 2 || updated.Name != "second" {
		t.Fatalf("owner Update: item=%%+v err=%%v", updated, err)
	}
	// Tenant isolation.
	otherTenantCtx := h.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID: "alice",
		TenantID:    "t2",
		Grants:      []string{"%s.read"},
	})
	if _, err := svc.Get(otherTenantCtx, created.ID); err == nil {
		t.Fatal("expected cross-tenant isolation")
	}
	// Non-creator without *.update.any is denied.
	bobCtx := h.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID: "bob",
		TenantID:    "t1",
		Grants:      []string{"%s.update"},
	})
	if _, err := svc.Update(bobCtx, created.ID, contracts.Update%sRequest{Name: "steal", ExpectedVersion: 2}, "k3"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected non-creator denied without *.update.any, got %%v", err)
	}
	// Non-creator WITH *.update.any succeeds.
	adminCtx := h.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID: "sup",
		TenantID:    "t1",
		Grants:      []string{"%s.update", "%s.update.any"},
	})
	if _, err := svc.Update(adminCtx, created.ID, contracts.Update%sRequest{Name: "override", ExpectedVersion: 2}, "k4"); err != nil {
		t.Fatalf("privileged Update: %%v", err)
	}
	// Pagination: same-timestamp tie-breaking + advanced timestamp + prefix filter + cursor replay protection.
	if _, err := svc.Create(aliceCtx, contracts.Create%sRequest{Name: "pref-a"}, "k5"); err != nil {
		t.Fatalf("Create pref-a: %%v", err)
	}
	clk.Advance(time.Minute)
	if _, err := svc.Create(aliceCtx, contracts.Create%sRequest{Name: "pref-b"}, "k6"); err != nil {
		t.Fatalf("Create pref-b: %%v", err)
	}
	if _, err := svc.Create(aliceCtx, contracts.Create%sRequest{Name: "pref-c"}, "k7"); err != nil {
		t.Fatalf("Create pref-c: %%v", err)
	}
	p1, err := svc.List(aliceCtx, contracts.List%sQuery{PageRequest: paging.PageRequest{Limit: 2}})
	if err != nil || p1.Total != 4 || !p1.HasMore || len(p1.Items) != 2 || p1.NextCursor == "" {
		t.Fatalf("List p1: %%+v err=%%v", p1, err)
	}
	p2, err := svc.List(aliceCtx, contracts.List%sQuery{PageRequest: paging.PageRequest{Limit: 2, Cursor: p1.NextCursor}})
	if err != nil || p2.HasMore || len(p2.Items) != 2 {
		t.Fatalf("List p2: %%+v err=%%v", p2, err)
	}
	seen := map[string]bool{}
	for _, it := range append(p1.Items, p2.Items...) {
		if seen[it.ID] {
			t.Fatalf("duplicate id across cursor pages: %%s", it.ID)
		}
		seen[it.ID] = true
	}
	pOff, err := svc.List(aliceCtx, contracts.List%sQuery{PageRequest: paging.PageRequest{Limit: 2, Offset: 2}})
	if err != nil || len(pOff.Items) != 2 || pOff.Items[0].ID != p2.Items[0].ID || pOff.Items[1].ID != p2.Items[1].ID {
		t.Fatalf("List offset mismatch: %%+v want=%%+v err=%%v", pOff.Items, p2.Items, err)
	}
	pPref, err := svc.List(aliceCtx, contracts.List%sQuery{PageRequest: paging.PageRequest{Limit: 2}, NamePrefix: "pref-"})
	if err != nil || pPref.Total != 3 || !pPref.HasMore || len(pPref.Items) != 2 {
		t.Fatalf("List prefix: %%+v err=%%v", pPref, err)
	}
	if _, err := svc.List(aliceCtx, contracts.List%sQuery{PageRequest: paging.PageRequest{Cursor: p1.NextCursor}, NamePrefix: "pref-"}); !errors.Is(err, paging.ErrCursorMismatch) {
		t.Fatalf("expected cross-filter cursor rejected, got %%v", err)
	}
	if _, err := svc.List(otherTenantCtx, contracts.List%sQuery{PageRequest: paging.PageRequest{Cursor: p1.NextCursor}}); !errors.Is(err, paging.ErrCursorMismatch) {
		t.Fatalf("expected cross-tenant cursor rejected, got %%v", err)
	}
}
`, name, name, modulePath, name, modulePath, name, modulePath, name, modulePath, name,
			entity, name, name, name, name, name, name, name,
			name, name, name, entity, entity, name, name, entity, name, name, entity,
			entity, entity, entity, entity, entity, entity, entity, entity, entity),

		"README.md": fmt.Sprintf("# %s\n\nCRUD module generated by `pangolin module add %s --preset crud`.\n\n- Exports only `contracts.Service`.\n- Exposes paginated `GET /%s` using `application/paging`, `persistence/database.EntityMeta` keyset pagination, and `transport.TypedQueryEndpoint`.\n- Uses fine-grained permissions (`%s.read`, `%s.create`, `%s.update`, `%s.update.any`, `%s.delete`, `%s.delete.any`) with dual-permission `ResourcePolicy`.\n- Uses composite owner keys without `CHECK(scope_kind='tenant')` so custom/parallel scope hierarchies work without `ALTER TABLE`.\n- Tested with real SQLite via `pangolintest`.\n", name, name, name, name, name, name, name, name, name),
	}

	for rel, raw := range files {
		formatted, err := formatGeneratedGo(rel, []byte(raw))
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(target, filepath.FromSlash(rel)), formatted); err != nil {
			return err
		}
	}
	return nil
}
