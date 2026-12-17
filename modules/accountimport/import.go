// Package accountimport provides an offline, explicitly authorized importer.
// Each role and each account (including all credentials and assignments)
// owns a separate root transaction. Never pass a live request transaction.
package accountimport

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	id "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	sec "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const PermissionImport = "identity.accounts.import"

// RegisterPermissions declares the tenant-local migration permission.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return id.ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{Name: "accountimport", DisplayName: "Account migration"})
	b.Add(policy.PermissionDefinition{Code: PermissionImport, Group: "accountimport", DisplayName: "Import accounts and credentials", AllowedScopeKinds: []string{"tenant"}})
	return nil
}

type Config struct {
	Manager            uow.UnitOfWorkManager
	Authorizer         policy.Authorizer
	Registry           *policy.Registry
	Accounts           id.Store
	Roles              policy.GrantStore
	Keys               apikey.Store
	Devices            pubkeyauth.Store
	Clock              clock.Clock
	Uniqueness         id.UniquenessMode
	AllowOptionalEmail bool
}
type Service struct{ cfg Config }

func New(cfg Config) (*Service, error) {
	if cfg.Manager == nil || cfg.Authorizer == nil || cfg.Registry == nil || cfg.Accounts == nil || cfg.Roles == nil || cfg.Keys == nil || cfg.Devices == nil ||
		(cfg.Uniqueness != id.UniquenessGlobal && cfg.Uniqueness != id.UniquenessPerTenant) {
		return nil, id.ErrInvalid
	}
	return &Service{cfg: cfg}, nil
}

type Grant struct {
	Permission string
	Decision   policy.Decision
}
type Role struct {
	ID, Name, Description string
	Grants                []Grant
}
type APIKey struct {
	ID, Name, Prefix string
	SHA256           string `json:"-"`
	Mode             apikey.AuthorityMode
	Permissions      []string
	ExpiresAt        *time.Time
}
type Device struct {
	ID, Label string
	PublicKey []byte
}
type Account struct {
	ID, Username, Email, DisplayName string
	PasswordPHC                      string `json:"-"`
	State                            id.AccountState
	RoleIDs                          []string
	Grants                           []Grant
	Keys                             []APIKey
	Devices                          []Device
}

// Batch is tenant-local. The authenticated binding determines the target.
// Each credential's owner is derived from its enclosing account.
type Batch struct {
	Roles    []Role
	Accounts []Account
}
type Status string

const (
	Ready      Status = "ready"
	Imported   Status = "imported"
	Exists     Status = "exists"
	Conflict   Status = "conflict"
	Invalid    Status = "invalid"
	Dependency Status = "dependency_failed"
	Failed     Status = "failed"
	Unknown    Status = "commit_unknown"
)

// Result contains only non-secret source coordinates. Rows are one-based
// within their section. Field is a stable reason, never database text.
type Result struct {
	Section     string
	Row         int
	Status      Status
	Field       string
	OperationID string
}

type run struct {
	*Service
	target    scope.ScopeRef
	dry       bool
	available map[string]Role
	seen      map[string]bool
}

// Run reports validation and uniqueness conflicts per row. Infrastructure,
// authority and unknown-commit failures halt the batch with a partial report.
func (s *Service) Run(ctx context.Context, in Batch, dry bool) ([]Result, error) {
	if ctx == nil || s == nil {
		return nil, id.ErrInvalid
	}
	if err := uow.Check(ctx, false); !errors.Is(err, uow.ErrRequired) {
		if err != nil {
			return nil, err
		}
		return nil, uow.ErrOptionsConflict
	}
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.Kind != "tenant" || b.Ref.ID != b.Ref.TenantID || sec.IsImpersonating(ctx) {
		return nil, scope.ErrDenied
	}
	if method, _, _ := sec.Method(ctx); method == sec.MethodAPIKey {
		return nil, scope.ErrDenied
	}
	if err := policy.Require(ctx, s.cfg.Authorizer, PermissionImport, nil); err != nil {
		return nil, err
	}
	r := run{s, b.Ref, dry, map[string]Role{}, map[string]bool{}}
	report := make([]Result, 0, len(in.Roles)+len(in.Accounts))
	for i, item := range in.Roles {
		res, err := r.one(ctx, "roles", i, func(c context.Context, row *Result) error { return r.role(c, item, row) })
		report = append(report, res)
		if err != nil {
			return report, err
		}
		r.available[item.ID] = Role{}
		if res.Status == Imported || res.Status == Ready || res.Status == Exists {
			r.available[item.ID] = item
		}
	}
	for i, item := range in.Accounts {
		res, err := r.one(ctx, "accounts", i, func(c context.Context, row *Result) error { return r.account(c, item, row) })
		report = append(report, res)
		if err != nil {
			return report, err
		}
	}
	return report, nil
}

func (res *Result) reject(status Status, field string) error {
	res.Status = status
	res.Field = field
	return nil
}

func (r *run) one(ctx context.Context, section string, i int, check func(context.Context, *Result) error) (Result, error) {
	// Only the offline importer knows the complete row is replayable.
	// Recheck both authorization and uniqueness after a competing writer.
	const retries = 4
	for attempt := 0; ; attempt++ {
		row, err := r.attempt(ctx, section, i, check)
		var failure uow.Error
		if r.dry || attempt >= retries || row.Status != Failed || !errors.Is(err, database.ErrWriteContention) || !errors.As(err, &failure) || failure.Outcome() != uow.RolledBack {
			return row, err
		}
		if waitErr := clock.EffectiveTimer(r.cfg.Clock).Sleep(ctx, 10*time.Millisecond<<attempt); waitErr != nil {
			return row, errors.Join(waitErr, err)
		}
	}
}

func (r *run) attempt(ctx context.Context, section string, i int, check func(context.Context, *Result) error) (Result, error) {
	row := Result{Section: section, Row: i + 1, Status: Ready}
	mode := uow.ReadWrite
	if r.dry {
		mode = uow.ReadOnly
	}
	err := r.cfg.Manager.Within(ctx, uow.Options{Mode: mode, Transaction: uow.Transactional}, func(c context.Context) error {
		if err := policy.Require(c, r.cfg.Authorizer, PermissionImport, nil); err != nil {
			return err
		}
		return check(c, &row)
	})
	if err != nil {
		row.Status = Failed
		var failure uow.Error
		if errors.As(err, &failure) {
			row.OperationID = failure.OperationID()
			if failure.Outcome() == uow.Unknown || errors.Is(err, uow.ErrCommitUnknown) {
				row.Status = Unknown
			} else if failure.Outcome() == uow.RolledBack && (database.IsUniqueViolation(err) || errors.Is(err, id.ErrConflict) || errors.Is(err, policy.ErrConflict) || errors.Is(err, apikey.ErrConflict) || errors.Is(err, pubkeyauth.ErrConflict)) {
				row.reject(Conflict, "unique_constraint")
				return row, nil
			}
		}
		return row, err
	}
	if row.Status == Ready && !r.dry {
		row.Status = Imported
	}
	return row, nil
}

// PostgreSQL rejects NUL text, and invalid UTF-8 is not portable across engines.
func validText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, '\x00') }

func valid(s string, n int) bool {
	return s != "" && strings.TrimSpace(s) == s && len(s) <= n && validText(s) && !strings.ContainsAny(s, "\r\n")
}

func (r *run) validGrants(gs []Grant) bool {
	seen := map[string]bool{}
	for _, g := range gs {
		if seen[g.Permission] || g.Decision != policy.Allow && g.Decision != policy.Deny || r.cfg.Registry.ValidateForScope(g.Permission, r.target.Kind) != nil {
			return false
		}
		seen[g.Permission] = true
	}
	return true
}

func (r *run) grant(c context.Context, kind policy.ProviderKind, key string, gs []Grant) error {
	for _, g := range gs {
		if err := r.cfg.Roles.SetGrant(c, policy.Grant{Scope: r.target, Provider: kind, ProviderKey: key, Permission: g.Permission, Decision: g.Decision}); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) role(c context.Context, item Role, row *Result) error {
	if !valid(item.ID, 128) || !valid(item.Name, 128) || !validText(item.Description) || !r.validGrants(item.Grants) {
		return row.reject(Invalid, "role")
	}
	name := "role_name:" + strings.ToLower(item.Name)
	if _, dup := r.available[item.ID]; dup || r.seen[name] {
		return row.reject(Conflict, "role")
	}
	store := r.cfg.Roles
	role, e := store.GetRole(c, r.target, item.ID)
	if e == nil {
		field, err := r.matchRole(c, item, role)
		if err != nil {
			return err
		}
		if field != "" {
			return row.reject(Conflict, field)
		}
		return row.reject(Exists, "role_id")
	}
	if !errors.Is(e, policy.ErrNotFound) {
		return e
	}
	_, e = store.GetRoleByName(c, r.target, item.Name)
	if e == nil {
		return row.reject(Conflict, "role_name")
	}
	if !errors.Is(e, policy.ErrNotFound) {
		return e
	}
	// Provider grants can outlive their role, even when GetRole misses.
	grants, e := store.ListGrants(c, r.target, policy.ProviderRole, item.ID)
	if e != nil {
		return e
	}
	if len(grants) > 0 {
		return row.reject(Conflict, "role_grants")
	}
	if r.dry {
		r.seen[name] = true
		return nil
	}
	_, e = store.CreateRole(c, policy.Role{Scope: r.target, ID: item.ID, Name: item.Name, Description: item.Description})
	if e != nil {
		return e
	}
	return r.grant(c, policy.ProviderRole, item.ID, item.Grants)
}

// Role creation and account assignment use separate transactions. Compare
// the live definition again inside the account's transaction.
func (r *run) matchRole(c context.Context, item Role, role policy.Role) (string, error) {
	if role.Name != item.Name || role.IsStatic {
		return "role_id", nil
	}
	gs, e := r.cfg.Roles.ListGrants(c, r.target, policy.ProviderRole, item.ID)
	if e != nil {
		return "", e
	}
	if len(gs) != len(item.Grants) {
		return "role_grants", nil
	}
	existing := map[string]policy.Decision{}
	for _, g := range gs {
		existing[g.Permission] = g.Decision
	}
	for _, g := range item.Grants {
		if existing[g.Permission] != g.Decision {
			return "role_grants", nil
		}
	}
	return "", nil
}
