package accountimport

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	id "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type testManager struct {
	uow.UnitOfWorkManager
	failure error
}

func (m testManager) Within(ctx context.Context, o uow.Options, f func(context.Context) error) error {
	if m.failure != nil {
		return m.failure
	}
	return f(ctx)
}

type unknownCommit struct{}

func (unknownCommit) Code() string    { return uow.ErrCommitUnknown.Error() }
func (unknownCommit) ScopeID() string { return "scope" }

func (unknownCommit) Error() string { return "unknown" }

func (unknownCommit) Unwrap() error { return uow.ErrCommitUnknown }

func (unknownCommit) OperationID() string { return "reconcile-me" }

func (unknownCommit) Outcome() uow.Outcome { return uow.Unknown }

type uniqueFailure struct{ unknownCommit }

func (uniqueFailure) Outcome() uow.Outcome { return uow.RolledBack }
func (uniqueFailure) Unwrap() error        { return id.ErrConflict }
func (uniqueFailure) Code() string         { return "UOW_FAILED" }
func (uniqueFailure) Error() string        { return "conflict" }

type revoked struct{ calls int }

func (a *revoked) Authorize(context.Context, string) error {
	a.calls++
	if a.calls > 1 {
		return scope.ErrDenied
	}
	return nil
}

type failAccount struct{ id.Store }

func (failAccount) CreateAccount(context.Context, id.Account, string) error { return context.Canceled }

type failKey struct{ testKeys }

func (failKey) Create(context.Context, apikey.APIKey) error { return context.Canceled }

type failDevice struct{ testDevices }

func (failDevice) CreateKey(context.Context, pubkeyauth.Key) error { return context.Canceled }

type failGrants struct{ policy.GrantStore }

func (failGrants) SetGrant(context.Context, policy.Grant) error { return context.Canceled }

type allow struct{}

func (allow) Authorize(context.Context, string) error { return nil }

type testKeys struct{ apikey.Store }

func (testKeys) Get(_ context.Context, _ scope.ScopeRef, id string) (apikey.APIKey, error) {
	if id == "taken" {
		return apikey.APIKey{}, nil
	}
	return apikey.APIKey{}, apikey.ErrNotFound
}

func (testKeys) FindBySecretHash(_ context.Context, hash string) (apikey.APIKey, error) {
	if hash == apikey.HashSecret("taken") {
		return apikey.APIKey{}, nil
	}
	return apikey.APIKey{}, apikey.ErrNotFound
}

func (testKeys) ListByCreator(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]apikey.APIKey, error) {
	return nil, nil
}

func (testKeys) Create(context.Context, apikey.APIKey) error { return nil }

type testDevices struct{ pubkeyauth.Store }

func (testDevices) GetKey(_ context.Context, id string) (pubkeyauth.Key, error) {
	if id == "taken" {
		return pubkeyauth.Key{}, nil
	}
	return pubkeyauth.Key{}, pubkeyauth.ErrNotFound
}

func (testDevices) ListKeys(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]pubkeyauth.Key, error) {
	return nil, nil
}

func (testDevices) CreateKey(context.Context, pubkeyauth.Key) error { return nil }

func TestImportReports(t *testing.T) {
	ctx := t.Context()
	if _, err := New(Config{}); err == nil || RegisterPermissions(nil) == nil {
		t.Fatal("invalid config")
	}
	b := policy.NewDefinitionBuilder()
	if err := RegisterPermissions(b); err != nil {
		t.Fatal(err)
	}
	b.Add(policy.PermissionDefinition{Code: "records.read", Group: "accountimport"})
	registry, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Manager: testManager{}, Authorizer: allow{}, Registry: registry, Accounts: id.NewMemoryStore(), Roles: policy.NewMemoryGrantStore(), Keys: testKeys{}, Devices: testDevices{}, Uniqueness: id.UniquenessGlobal})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Run(ctx, Batch{}, false); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err = s.Run(nil, Batch{}, true); !errors.Is(err, id.ErrInvalid) {
		t.Fatal(err)
	}
	target := scope.ScopeRef{TenantID: "t", Kind: "tenant", ID: "t"}
	ctx, err = scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t", true
	}).Bind(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	phc, err := id.HashPassword("password", id.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1})
	if err != nil {
		t.Fatal(err)
	}
	a := Account{ID: "one", Username: "alice", Email: "a@example.org", PasswordPHC: phc}
	grant := Grant{"records.read", policy.Allow}
	key := APIKey{ID: "key", Name: "source", Mode: apikey.AuthorityModeCreatorBound, Permissions: []string{"records.read"}, SHA256: apikey.HashSecret("example")}
	publicKey, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dev := Device{ID: "phone", Label: "source", PublicKey: publicKey}
	role := Role{ID: "r", Name: "reader", Grants: []Grant{grant}}
	for _, tc := range []struct {
		field  string
		change func(*Account)
	}{
		{"account", func(a *Account) { a.ID = "" }},
		{"password_format", func(a *Account) { a.PasswordPHC = "bcrypt" }},
		{"identifier", func(a *Account) { a.Email = "bad" }},
		{"state", func(a *Account) { a.State = "invalid" }},
		{"inactive_credentials", func(a *Account) { a.State = id.StateSuspended; a.Keys = []APIKey{key} }},
		{"role_id", func(a *Account) { a.RoleIDs = []string{"missing"} }},
		{"grants", func(a *Account) { a.Grants = []Grant{grant, grant} }},
		{"api_key", func(a *Account) { a.Keys = []APIKey{{}} }},
		{"api_permission", func(a *Account) { k := key; k.Permissions = []string{"unknown"}; a.Keys = []APIKey{k} }},
		{"key_id", func(a *Account) { a.Keys = []APIKey{key, key} }},
		{"key_id", func(a *Account) { k := key; k.ID = "taken"; a.Keys = []APIKey{k} }},
		{"key_digest", func(a *Account) { k := key; k.SHA256 = apikey.HashSecret("taken"); a.Keys = []APIKey{k} }},
		{"device", func(a *Account) { a.Devices = []Device{{}} }},
		{"device_id", func(a *Account) { k := dev; k.ID = "taken"; a.Devices = []Device{k} }},
		{"device_id", func(a *Account) { a.Devices = []Device{dev, dev} }},
	} {
		item := a
		tc.change(&item)
		res, e := s.Run(ctx, Batch{Accounts: []Account{item}}, true)
		if e != nil || len(res) != 1 || res[0].Field != tc.field {
			t.Fatalf("%s: %+v %v", tc.field, res, e)
		}
	}
	a.RoleIDs = []string{"r"}
	a.Grants = []Grant{grant}
	a.Keys = []APIKey{key}
	a.Devices = []Device{dev}
	batch := Batch{Roles: []Role{role}, Accounts: []Account{a, a}}
	raw, _ := json.Marshal(batch)
	if strings.Contains(string(raw), phc) || strings.Contains(string(raw), key.SHA256) {
		t.Fatal("credential serialized")
	}
	for _, tc := range []struct {
		dry           bool
		first, second Status
	}{{true, Ready, Conflict}, {false, Imported, Exists}, {false, Exists, Exists}} {
		res, e := s.Run(ctx, batch, tc.dry)
		if e != nil || len(res) != 3 || res[0].Status != tc.first || res[1].Status != tc.first || res[2].Status != tc.second {
			t.Fatal(res, e)
		}
	}
	other := role
	other.Name = "different"
	changed := role
	changed.Grants = nil
	for _, bad := range []Role{{}, other, changed, {ID: "other", Name: role.Name}} {
		res, e := s.Run(ctx, Batch{Roles: []Role{bad}, Accounts: []Account{{ID: "two", Email: "b@example.org", Username: "bob", PasswordPHC: phc, RoleIDs: []string{"r"}}}}, true)
		if e != nil || res[0].Status == Ready || res[1].Status != Dependency {
			t.Fatal(res, e)
		}
	}
	otherGrant := role
	otherGrant.Grants = []Grant{{"records.read", policy.Deny}}
	res, e := s.Run(ctx, Batch{Roles: []Role{otherGrant, role}}, true)
	if e != nil || res[0].Status != Conflict || res[1].Status != Conflict {
		t.Fatal(res, e)
	}
	s.cfg.AllowOptionalEmail = true
	orphan := scope.PrincipalRef{Kind: "user", ID: "abandoned"}
	if e = s.cfg.Roles.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(orphan), Permission: grant.Permission, Decision: grant.Decision}); e != nil {
		t.Fatal(e)
	}
	res, e = s.Run(ctx, Batch{Accounts: []Account{
		{ID: "abandoned", Username: "old", PasswordPHC: phc},
		{ID: "one", Username: "new", PasswordPHC: phc},
		{ID: "two", Username: "alice", PasswordPHC: phc},
		{ID: "three", Username: "bob", Email: "b@example.org", PasswordPHC: phc},
		{ID: "four", Username: "fred", Email: "b@example.org", PasswordPHC: phc},
	}}, true)
	if e != nil || res[0].Field != "existing_authority" || res[1].Field != "account_id" || res[2].Field != "identifier" || res[3].Status != Ready || res[4].Field != "email" {
		t.Fatal(res, e)
	}
	for _, inject := range []func(*Config){
		func(c *Config) { c.Accounts = failAccount{c.Accounts} },
		func(c *Config) { c.Keys = failKey{} },
		func(c *Config) { c.Devices = failDevice{} },
		func(c *Config) { c.Roles = failGrants{c.Roles} },
	} {
		cfg := s.cfg
		cfg.Accounts = id.NewMemoryStore()
		cfg.Roles = policy.NewMemoryGrantStore()
		inject(&cfg)
		svc, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		result, err := svc.Run(ctx, Batch{Roles: []Role{{ID: role.ID, Name: role.Name}}, Accounts: batch.Accounts}, false)
		if !errors.Is(err, context.Canceled) || len(result) != 2 || result[1].Status != Failed {
			t.Fatal(result, err)
		}
	}
	s.cfg.Authorizer = &revoked{calls: 1}
	if _, e = s.Run(ctx, batch, true); !errors.Is(e, scope.ErrDenied) {
		t.Fatal(e)
	}
	s.cfg.Authorizer = &revoked{}
	if _, e = s.Run(ctx, batch, true); !errors.Is(e, scope.ErrDenied) {
		t.Fatal(e)
	}
	s.cfg.Authorizer = allow{}
	s.cfg.Manager = testManager{failure: uniqueFailure{}}
	res, e = s.Run(ctx, batch, false)
	if e != nil || len(res) != 3 || res[2].Status != Conflict {
		t.Fatal(res, e)
	}
	s.cfg.Manager = testManager{failure: unknownCommit{}}
	res, e = s.Run(ctx, batch, false)
	if !errors.Is(e, uow.ErrCommitUnknown) || len(res) != 1 || res[0].Status != Unknown || res[0].OperationID != "reconcile-me" {
		t.Fatal(res, e)
	}
	s.cfg.Manager = testManager{failure: context.Canceled}
	res, e = s.Run(ctx, Batch{Accounts: batch.Accounts}, false)
	if !errors.Is(e, context.Canceled) || len(res) != 1 || res[0].Status != Failed {
		t.Fatal(res, e)
	}
}

type contended struct {
	unknownCommit
	outcome uow.Outcome
}

func (e contended) Outcome() uow.Outcome { return e.outcome }
func (e contended) Unwrap() error        { return database.ErrWriteContention }

type failingManager struct {
	uow.UnitOfWorkManager
	calls   int
	failure error
}

func (m *failingManager) Within(context.Context, uow.Options, func(context.Context) error) error {
	m.calls++
	return m.failure
}

func TestImporterRetryBoundary(t *testing.T) {
	for _, tc := range []struct {
		outcome     uow.Outcome
		dry, cancel bool
		want        int
	}{{uow.RolledBack, false, false, 5}, {uow.Unknown, false, false, 1}, {uow.NotStarted, false, false, 1}, {uow.RolledBack, true, false, 1}, {uow.RolledBack, false, true, 1}} {
		m := &failingManager{failure: contended{outcome: tc.outcome}}
		r := run{Service: &Service{cfg: Config{Manager: m}}, dry: tc.dry}
		c, stop := context.WithCancel(t.Context())
		if tc.cancel {
			stop()
		}
		row, err := r.one(c, "roles", 0, nil)
		stop()
		if m.calls != tc.want || !errors.Is(err, database.ErrWriteContention) || tc.cancel && !errors.Is(err, context.Canceled) || tc.outcome == uow.Unknown && row.Status != Unknown {
			t.Fatal(tc, m.calls, row, err)
		}
	}
}
