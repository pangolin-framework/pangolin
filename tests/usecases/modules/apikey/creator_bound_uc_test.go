package apikey_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type ucTenantAuth struct {
	mu     sync.RWMutex
	active map[string]bool
}

func (a *ucTenantAuth) Check(_ context.Context, p scope.PrincipalRef, tenantID string) (string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if !a.active[tenantID+":"+p.Kind+":"+p.ID] {
		return "", scope.ErrDenied
	}
	return "rev-1", nil
}

// TestUC_AK_07_CreatorBoundResourcePolicyOwnershipAndAllowlist verifies AK-008:
// domain-owned ResourcePolicy uses apikey.Service.CurrentKey(ctx) + policy.Require.
// A key allowlist can only narrow, NEVER grant access to a site the creator does
// not currently own, and live ownership transfer revokes access immediately.
func TestUC_AK_07_CreatorBoundResourcePolicyOwnershipAndAllowlist(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ctx := context.Background()
		clk := ucharness.NewDefaultClock()
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.PolicyMigration(env.Engine),
			ucharness.IdentityMigration(env.Engine),
			ucharness.APIKeyMigration(env.Engine),
		)

		akStore, _ := apikeydb.NewStore(env.AppDB, env.Dialect)
		polStore, _ := policydb.NewStore(env.AppDB, env.Dialect)
		polStore.Clock = clk
		idStore, storeErr := identitydb.NewStore(env.AppDB, env.Dialect)
		if storeErr != nil {
			t.Fatal(storeErr)
		}
		krStore, _ := keyring.NewMemoryStore()
		krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
			keyring.PurposeJWTSigning: keyring.AlgEd25519,
		}), keyring.WithClock(clk))
		idSvc, err := modid.NewService(modid.Config{
			Store: idStore, KeyRing: krMgr, Issuer: "https://id.local", Audience: "api", Clock: clk,
			PasswordParams: modid.PasswordParams{MemoryKiB: 16 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		})
		if err != nil {
			t.Fatal(err)
		}
		reg, _ := policy.NewRegistry(
			policy.DefinitionProviderFunc(apikey.RegisterPermissions),
			policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
				b.AddGroup(policy.PermissionGroup{Name: "deployments", DisplayName: "Deployments"})
				b.Add(policy.PermissionDefinition{Code: "deployments.write", Group: "deployments"})
				return nil
			}),
		)
		ga := &policy.GrantAuthorizer{Store: polStore, Registry: reg}
		tAuth := &ucTenantAuth{active: map[string]bool{}}
		sReg, _ := scope.NewRegistry(secid.Identity, tenancy.Provider{Authority: tAuth})
		ca, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
			Liveness: apikey.PrincipalLivenessFunc(func(ctx context.Context, tid string, p scope.PrincipalRef) error {
				if p.Kind != secid.PrincipalUser {
					return errors.Join(scope.ErrDenied, apikey.ErrCreatorInactive)
				}
				return idSvc.CheckAccountActive(ctx, tid, p.ID)
			}),
			Membership:  sReg,
			Permissions: ga,
		})
		if err != nil {
			t.Fatal(err)
		}
		svc, err := apikey.NewService(apikey.Config{
			Store: akStore, DefaultMode: apikey.AuthorityModeCreatorBound, CreatorAuthority: ca, Clock: clk,
		})
		if err != nil {
			t.Fatal(err)
		}
		authz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Base: ga, Restrictions: ga})
		if err != nil {
			t.Fatal(err)
		}

		aliceAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
			TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "StrongPassword123!",
		})
		if err != nil {
			t.Fatal(err)
		}
		bobAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
			TenantID: "t-alpha", Email: "bob@example.com", Username: "bob", Password: "StrongPassword123!",
		})
		if err != nil {
			t.Fatal(err)
		}
		aliceP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: aliceAcc.ID}
		tAuth.active["t-alpha:user:"+aliceAcc.ID] = true
		alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		// Grants are seeded through the fixture's privileged handle (bootstrap/seed
		// duty); every runtime read below runs as the application role.
		seedPol, err := policydb.NewStore(env.MigrationDB(), env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		for _, perm := range []string{apikey.PermissionManage, "deployments.write"} {
			if err := seedPol.SetGrant(ctx, policy.Grant{
				Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
				Permission: perm, Decision: policy.Allow,
			}); err != nil {
				t.Fatalf("seed grant %s: %v", perm, err)
			}
		}

		actors := ucharness.NewActors(t, env)
		aliceCtx := actors.AsUser(t, "t-alpha", aliceAcc.ID)
		issued, err := ucharness.InCommand(env.NewUOW(), aliceCtx, func(work context.Context) (apikey.IssuedKey, error) {
			return svc.Create(work, ga, apikey.CreateRequest{
				Name:        "site-deployer",
				Permissions: []string{"deployments.write"},
			})
		})
		if err != nil {
			t.Fatal(err)
		}

		// Domain-owned tables/state (NOT inside panGOlin framework):
		siteOwners := map[string]string{
			"site-alice-1": aliceAcc.ID,
			"site-alice-2": aliceAcc.ID,
			"site-bob-1":   bobAcc.ID,
		}
		// Allowlist on the key deliberately includes site-bob-1 to prove allowlist CANNOT escalate beyond creator ownership!
		keyAllowlist := map[string][]string{
			issued.Key.ID: {"site-alice-1", "site-bob-1"},
		}
		// Runs where a transport entry policy authorizes: before Within, so the
		// permission store must read the caller's tenant under FORCE RLS itself.
		deploySite := func(callCtx context.Context, siteID string) error {
			return policy.Require(callCtx, authz, "deployments.write", func(rCtx context.Context) error {
				k, err := svc.CurrentKey(rCtx)
				if err != nil {
					return err
				}
				// 1. Live creator ownership check (re-evaluated on every request, never issuance snapshot).
				if siteOwners[siteID] != k.Creator.ID {
					return scope.ErrDenied
				}
				// 2. Key-specific narrowing allowlist (cannot grant access to unowned resources).
				if allowed, hasList := keyAllowlist[k.ID]; hasList && !slices.Contains(allowed, siteID) {
					return scope.ErrDenied
				}
				return nil
			})
		}

		keyCtx := actors.AsService(t, "t-alpha", issued.Key.PrincipalRef().ID)

		t.Run("happy-owned-and-allowlisted", func(t *testing.T) {
			// Owned + in allowlist -> ALLOWED.
			if err := deploySite(keyCtx, "site-alice-1"); err != nil {
				t.Fatalf("owned + allowlisted site denied: %v", err)
			}
		})
		t.Run("negative-allowlist-never-grants-ownership", func(t *testing.T) {
			// Owned + NOT in allowlist -> DENIED (narrowed by key restriction).
			if err := deploySite(keyCtx, "site-alice-2"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("non-allowlisted site = %v, want ErrDenied", err)
			}
			// In allowlist + NOT owned by creator -> DENIED (allowlist cannot create resource permission!).
			if err := deploySite(keyCtx, "site-bob-1"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("allowlist escalation onto bob's site = %v, want ErrDenied", err)
			}
		})
		t.Run("boundary-ownership-transfer-revokes", func(t *testing.T) {
			// Live ownership transfer away from creator -> immediately DENIED on next request!
			siteOwners["site-alice-1"] = bobAcc.ID
			if err := deploySite(keyCtx, "site-alice-1"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("post-transfer site access = %v, want ErrDenied", err)
			}
		})
	})
}

// TestUC_AK_08_AsyncWorkerCredentialRevalidationAndAuditRedaction verifies AK-010 and AK-013:
// An API-key-enqueued delegated job fails final activation when the key is revoked,
// the creator is suspended, or the creator's Allow grant is removed before commit,
// across worker restarts; neither job documents nor audit logs ever contain the raw secret.
func TestUC_AK_08_AsyncWorkerCredentialRevalidationAndAuditRedaction(t *testing.T) {
	ctx := context.Background()
	env := ucharness.OpenSQLiteMemory(t, "ak_07_worker")
	clk := ucharness.NewDefaultClock()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.AuditMigration(env.Engine),
		ucharness.AuditChainMigration(env.Engine),
		ucharness.JobsMigration(env.Engine),
		ucharness.PolicyMigration(env.Engine),
		ucharness.IdentityMigration(env.Engine),
		ucharness.APIKeyMigration(env.Engine),
	)
	if _, err := env.DB.ExecContext(ctx,
		`INSERT INTO pangolin_resource_scopes(tenant_id, scope_kind, scope_id, state, version) VALUES('t-alpha','tenant','t-alpha','active',1)`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS uc_deployments (id TEXT PRIMARY KEY, status TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}

	akStore, _ := apikeydb.NewStore(env.AppDB, env.Dialect)
	polStore, _ := policydb.NewStore(env.AppDB, env.Dialect)
	polStore.Clock = clk
	idStore, storeErr := identitydb.NewStore(env.AppDB, env.Dialect)
	if storeErr != nil {
		t.Fatal(storeErr)
	}
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
	}), keyring.WithClock(clk))
	idSvc, _ := modid.NewService(modid.Config{
		Store: idStore, KeyRing: krMgr, Issuer: "https://id.local", Audience: "api", Clock: clk,
		PasswordParams: modid.PasswordParams{MemoryKiB: 16 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	reg, _ := policy.NewRegistry(
		policy.DefinitionProviderFunc(apikey.RegisterPermissions),
		policy.DefinitionProviderFunc(modid.RegisterPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{Name: "deployments", DisplayName: "Deployments"})
			b.Add(policy.PermissionDefinition{Code: "deployments.write", Group: "deployments"})
			b.Add(policy.PermissionDefinition{Code: "jobs.enqueue", Group: "deployments"})
			return nil
		}),
	)
	ga := &policy.GrantAuthorizer{Store: polStore, Registry: reg}
	tAuth := &ucTenantAuth{active: map[string]bool{}}
	sReg, _ := scope.NewRegistry(secid.Identity, tenancy.Provider{Authority: tAuth})
	ca, _ := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness: apikey.PrincipalLivenessFunc(func(ctx context.Context, tid string, p scope.PrincipalRef) error {
			if p.Kind != secid.PrincipalUser {
				return errors.Join(scope.ErrDenied, apikey.ErrCreatorInactive)
			}
			return idSvc.CheckAccountActive(ctx, tid, p.ID)
		}),
		Membership:  sReg,
		Permissions: ga,
	})
	akSvc, _ := apikey.NewService(apikey.Config{
		Store: akStore, DefaultMode: apikey.AuthorityModeCreatorBound, CreatorAuthority: ca, Clock: clk,
	})
	authz, _ := akSvc.NewAuthorizer(apikey.AuthorizerConfig{Base: ga, Restrictions: ga})
	auditRec := audit.NewRecorder(env.Dialect)
	auditRec.Clock = clk
	uowMgr := env.NewUOW()

	aliceAcc, _ := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "StrongPassword123!",
	})
	aliceP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: aliceAcc.ID}
	adminP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin"}
	tAuth.active["t-alpha:user:"+aliceAcc.ID] = true
	tAuth.active["t-alpha:user:admin"] = true
	alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	for _, perm := range []string{apikey.PermissionManage, "deployments.write", "jobs.enqueue"} {
		_ = polStore.SetGrant(ctx, policy.Grant{
			Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
			Permission: perm, Decision: policy.Allow,
		})
	}
	for _, perm := range []string{apikey.PermissionManage, modid.PermissionAccountsManage} {
		_ = polStore.SetGrant(ctx, policy.Grant{
			Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(adminP),
			Permission: perm, Decision: policy.Allow,
		})
	}

	actors := ucharness.NewActors(t, env)
	aliceCtx := actors.AsUser(t, "t-alpha", aliceAcc.ID)
	adminCtx := actors.AsUser(t, "t-alpha", "admin")

	var beforeFinal func()
	// Job handler revalidates credential inside final ReadWrite UOW with LockRow: true AND records non-secret audit!
	jobReg, err := jobs.NewRegistry(1024, jobs.Definition{
		Type:     "deploy.activate",
		Version:  1,
		Validate: func(json.RawMessage) error { return nil },
		Handle: func(hCtx context.Context, j jobs.Job) error {
			if beforeFinal != nil {
				beforeFinal()
			}
			return uowMgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
				reval, err := akSvc.Revalidate(txCtx, apikey.RevalidateRequest{
					Target:       j.Owner,
					KeyID:        j.CredentialID,
					Permission:   "deployments.write",
					LockRow:      true,
					Restrictions: ga,
				})
				if err != nil {
					return err
				}
				if err := auditRec.Record(txCtx, audit.Record{
					Action:   "deploy.activated",
					Resource: "deployment:" + j.ID,
					Result:   "succeeded",
					Trace:    "trace-" + j.ID,
					Extra: domain.NewExtraProperties(map[string]any{
						"key_ref":    reval.Key.ID,
						"creator_id": reval.Key.Creator.ID,
					}),
				}); err != nil {
					return err
				}
				ex, err := dbport.Current(txCtx)
				if err != nil {
					return err
				}
				_, err = ex.Exec(txCtx, `INSERT INTO uc_deployments(id, status) VALUES(?, 'active')`, j.ID)
				return err
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	jPol := jobs.Policy{
		Lease: 10 * time.Second, ExecutionTimeout: 4 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: 100 * time.Millisecond, RetryMax: time.Second,
		MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 20, Retention: time.Hour,
	}
	jobStore, err := jobsdb.NewStore(env.WorkerDB, env.Dialect, jobReg, jPol, func(c context.Context, p string) error {
		return authz.Authorize(c, p)
	}, jobsdb.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}

	newWorker := func(name string) *jobs.Worker {
		w, err := jobs.NewWorker(
			jobStore, jobReg, jPol, name,
			func(bCtx context.Context, j jobs.Job) (context.Context, error) {
				return actors.AsService(t, j.Owner.TenantID, name), nil
			},
			func(aCtx context.Context, j jobs.Job) error {
				_, err := akSvc.Revalidate(aCtx, apikey.RevalidateRequest{
					Target:       j.Owner,
					KeyID:        j.CredentialID,
					Permission:   "deployments.write",
					Restrictions: ga,
				})
				return err
			},
			nil,
			jobs.WithWorkerClock(clk),
		)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}

	enqueueWithKey := func(jobID string, issued apikey.IssuedKey) {
		t.Helper()
		keyCtx := actors.AsService(t, "t-alpha", issued.Key.PrincipalRef().ID)
		err := uowMgr.Within(keyCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
			return jobStore.Enqueue(txCtx, jobs.Job{
				ID:           jobID,
				Type:         "deploy.activate",
				Version:      1,
				Owner:        alphaScope,
				Actor:        issued.Key.PrincipalRef(),
				Delegated:    true,
				CredentialID: issued.Key.ID,
				Payload:      json.RawMessage(`{"site":"s1"}`),
				DueAt:        clk.Now(),
				Deadline:     clk.Now().Add(time.Hour),
			})
		})
		if err != nil {
			t.Fatalf("Enqueue %s: %v", jobID, err)
		}
	}

	t.Run("negative-key-revoked-after-enqueue", func(t *testing.T) {
		// Subcase A: Key revoked after enqueue -> worker 1 AND restarted worker 2 reject activation!
		kA, err := akSvc.Create(aliceCtx, ga, apikey.CreateRequest{Name: "job-key-a", Permissions: []string{"deployments.write", "jobs.enqueue"}})
		if err != nil {
			t.Fatal(err)
		}
		enqueueWithKey("dep-revoke", kA)
		if err := akSvc.Revoke(aliceCtx, ga, kA.Key.ID); err != nil {
			t.Fatal(err)
		}
		if ok, err := newWorker("worker-1").Process(ctx); ok || !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("AK-010 revoke worker-1 = (%v, %v), want (false, ErrDenied)", ok, err)
		}
		clk.Advance(2 * time.Second) // Advance past retry backoff; second worker retries -> MUST still reject!
		if ok, err := newWorker("worker-2").Process(ctx); ok || !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("AK-010 revoke worker-2 = (%v, %v), want (false, ErrDenied)", ok, err)
		}

	})
	t.Run("negative-grant-removed-after-enqueue", func(t *testing.T) {
		// Subcase B: Creator's Allow grant removed after enqueue -> worker rejects activation!
		kB, err := akSvc.Create(aliceCtx, ga, apikey.CreateRequest{Name: "job-key-b", Permissions: []string{"deployments.write", "jobs.enqueue"}})
		if err != nil {
			t.Fatal(err)
		}
		enqueueWithKey("dep-grant-removed", kB)
		_ = polStore.SetGrant(ctx, policy.Grant{
			Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
			Permission: "deployments.write", Decision: policy.Abstain,
		})
		if ok, err := newWorker("worker-3").Process(ctx); ok || !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("AK-010 grant-removed worker-3 = (%v, %v), want (false, ErrDenied)", ok, err)
		}

	})
	t.Run("boundary-creator-suspended-and-restarted-workers", func(t *testing.T) {
		// Subcase C: Creator suspended after enqueue -> worker rejects activation!
		_ = polStore.SetGrant(ctx, policy.Grant{
			Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
			Permission: "deployments.write", Decision: policy.Allow,
		})
		kC, err := akSvc.Create(aliceCtx, ga, apikey.CreateRequest{Name: "job-key-c", Permissions: []string{"deployments.write", "jobs.enqueue"}})
		if err != nil {
			t.Fatal(err)
		}
		enqueueWithKey("dep-suspended", kC)
		if _, err := idSvc.SuspendAccount(adminCtx, ga, aliceAcc.ID, "suspended before activate"); err != nil {
			t.Fatal(err)
		}
		if ok, err := newWorker("worker-4").Process(ctx); ok || !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("AK-010 suspended worker-4 = (%v, %v), want (false, ErrDenied)", ok, err)
		}
		// Exhaust retries for earlier blocked jobs while still denied so they move to dead state.
		for i := 0; i < 4; i++ {
			clk.Advance(2 * time.Second)
			_, _ = newWorker("worker-drain").Process(ctx)
		}

		// None of the blocked deployments may be marked active!
		var activeCount int
		if err := env.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM uc_deployments`).Scan(&activeCount); err != nil || activeCount != 0 {
			t.Fatalf("blocked deployments activated = %d (err=%v), want 0", activeCount, err)
		}

	})
	t.Run("happy-valid-key-activates-with-redacted-audit", func(t *testing.T) {
		var activeCount int
		// Subcase D: Valid key activates cleanly AND audit/job records preserve key.ID + creator with ZERO raw secret (AK-013)!
		_, _ = idSvc.ActivateAccount(adminCtx, ga, aliceAcc.ID)
		kOK, err := akSvc.Create(aliceCtx, ga, apikey.CreateRequest{Name: "job-key-ok", Permissions: []string{"deployments.write", "jobs.enqueue"}})
		if err != nil {
			t.Fatal(err)
		}
		enqueueWithKey("dep-ok", kOK)
		if ok, err := newWorker("worker-ok").Process(ctx); !ok || err != nil {
			t.Fatalf("dep-ok worker-ok = (%v, %v), want (true, nil)", ok, err)
		}
		if err := env.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM uc_deployments WHERE id = 'dep-ok' AND status = 'active'`).Scan(&activeCount); err != nil || activeCount != 1 {
			t.Fatalf("dep-ok active count = %d (err=%v), want 1", activeCount, err)
		}

		// AK-013: Assert ZERO raw secrets appear in pangolin_jobs_jobs.document or pangolin_audit_entries.
		var docBytes []byte
		if err := env.DB.QueryRowContext(ctx, `SELECT document FROM pangolin_jobs_jobs WHERE id = 'dep-ok'`).Scan(&docBytes); err != nil {
			t.Fatal(err)
		}
		docStr := string(docBytes)
		if strings.Contains(docStr, kOK.Secret) || !strings.Contains(docStr, kOK.Key.ID) {
			t.Fatalf("AK-013 job document violated redaction/attribution: containsSecret=%v containsKeyID=%v", strings.Contains(docStr, kOK.Secret), strings.Contains(docStr, kOK.Key.ID))
		}
		var auditExtra string
		if err := env.DB.QueryRowContext(ctx, `SELECT extra_properties FROM pangolin_audit_records WHERE resource = 'deployment:dep-ok'`).Scan(&auditExtra); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(auditExtra, kOK.Secret) || !strings.Contains(auditExtra, kOK.Key.ID) || !strings.Contains(auditExtra, aliceAcc.ID) {
			t.Fatalf("AK-013 audit entry violated redaction/attribution: %s", auditExtra)
		}
	})
	t.Run("boundary-grant-removal-between-admission-and-final-guard", func(t *testing.T) {
		issued, err := akSvc.Create(aliceCtx, ga, apikey.CreateRequest{Name: "race-key", Permissions: []string{"deployments.write", "jobs.enqueue"}})
		if err != nil {
			t.Fatal(err)
		}
		enqueueWithKey("dep-grant-race", issued)
		entered := make(chan struct{})
		release := make(chan struct{})
		done := make(chan error, 1)
		beforeFinal = func() { close(entered); <-release }
		go func() { _, err := newWorker("worker-grant-race").Process(ctx); done <- err }()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("worker never reached final guard")
		}
		grantErr := polStore.SetGrant(ctx, policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP), Permission: "deployments.write", Decision: policy.Abstain})
		close(release)
		select {
		case err := <-done:
			if !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("stale creator admission authorized final activation: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("worker final guard stuck")
		}
		beforeFinal = nil
		if grantErr != nil {
			t.Fatal(grantErr)
		}
		if count := env.Observer.Count(t, "uc_deployments", "id='dep-grant-race'"); count != 0 {
			t.Fatalf("revoked grant activated deployment: %d", count)
		}
	})

}
