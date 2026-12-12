package organization_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/modules/organization"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type orgStack struct {
	env       *ucharness.Env
	mgr       uow.UnitOfWorkManager
	store     *organization.Store
	actors    *ucharness.Actors
	pub       *outbox.Publisher
	audRec    audit.Recorder
	denied    map[string]bool // key: principal|action
	auditFail atomic.Bool
	outFail   atomic.Bool
	inUse     atomic.Bool
	events    []organization.Change
}

func newOrgStack(t *testing.T, env *ucharness.Env) *orgStack {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.AuditMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.OrganizationMigration(env.Engine),
		ucharness.EventsMigration(env.Engine),
		ucharness.IdempotencyMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)

	bus, _ := local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4})
	dReg, _ := distributed.NewRegistry(distributed.Schema{Type: "org.changed", Version: 1})
	evStore, _ := eventsdb.NewStore(env.WorkerDB, env.Dialect, outbox.Policy{
		Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second, MaxAttempts: 3,
	})
	pub, _ := outbox.NewPublisher(dReg, evStore)

	res := &eventsdb.Resource{Base: env.Resource, Local: bus, Publisher: pub}
	iso := uow.ReadCommitted
	if env.Engine == ucharness.SQLite {
		iso = uow.Serializable
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    iso,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}

	idem, err := idempotency.New(idempotency.Config{
		MaxKeyBytes:  128,
		MaxBodyBytes: 64 * 1024,
		RetryWindow:  time.Minute,
		Retention:    time.Hour,
		Dialect:      env.Dialect,
		Protect:      func(b []byte) ([]byte, error) { return b, nil },
		Unprotect:    func(b []byte) ([]byte, error) { return b, nil },
	}, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatalf("idempotency.New: %v", err)
	}

	st := &orgStack{
		env:    env,
		mgr:    mgr,
		pub:    pub,
		audRec: audit.NewRecorder(env.Dialect),
		denied: map[string]bool{},
	}

	orgStore, err := organization.NewStore(organization.StoreOptions{
		AuthorityDB: env.WorkerDB,
		Dialect:     env.Dialect,
		Manager:     mgr,
		Identity:    tenancy.Identity,
		Tenants:     tenancydb.Authority{DB: env.WorkerDB, Dialect: env.Dialect},
		Idempotency: idem,
		Permissions: organization.PermissionFunc(func(_ context.Context, snap organization.Snapshot, action string) error {
			if st.denied[snap.Principal.ID+"|"+action] {
				return scope.ErrDenied
			}
			for _, d := range snap.Denied {
				if d == action {
					return scope.ErrDenied
				}
			}
			if snap.Ref.Kind == "tenant" {
				return nil
			}
			if snap.State != "active" {
				return scope.ErrDenied
			}
			if snap.Role == "owner" {
				return nil
			}
			if snap.Role == "member" && (action == "orders.read" || action == "orders.create" || action == "organization.directory") {
				return nil
			}
			return scope.ErrDenied
		}),
		Effects: organization.EffectsFunc(func(ctx context.Context, ch organization.Change) error {
			st.events = append(st.events, ch)
			if st.auditFail.Load() {
				return errors.New("injected-audit-failure")
			}
			if err := st.audRec.Record(ctx, audit.Record{
				Action:   ch.Action,
				Resource: ch.Target.Kind + ":" + ch.Target.ID,
				Result:   "ok",
				Trace:    "org-trace",
			}); err != nil {
				return err
			}
			if st.outFail.Load() {
				return errors.New("injected-outbox-failure")
			}
			envMsg, err := distributed.NewEnvelope(ctx, "modules/organization", "org.changed", 1, map[string]any{
				"action": ch.Action,
				"target": ch.Target.ID,
			})
			if err != nil {
				return err
			}
			return st.pub.Publish(ctx, envMsg)
		}),
		UseChecker: organization.UseCheckerFunc(func(context.Context, scope.ScopeRef) (bool, error) {
			return st.inUse.Load(), nil
		}),
	})
	if err != nil {
		t.Fatalf("organization.NewStore: %v", err)
	}
	st.store = orgStore

	orgProv, err := organization.NewProvider(orgStore)
	if err != nil {
		t.Fatalf("organization.NewProvider: %v", err)
	}
	st.actors = ucharness.NewActors(t, env, ucharness.WithScopeProviders(orgProv))
	return st
}

func TestUC_ORG_01_EnterpriseAndStandaloneOrgHierarchyRules(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		st := newOrgStack(t, env)
		alphaCtx := st.actors.AsUser(t, "t-alpha", "alice")
		betaCtx := st.actors.AsUser(t, "t-beta", "bob")

		var entA contracts.Enterprise
		var orgInEnt, orgSolo contracts.Organization

		t.Run("happy-create-enterprise-standalone-org-and-attach", func(t *testing.T) {
			var err error
			entA, err = st.store.CreateEnterprise(alphaCtx, contracts.CreateEnterprise{
				TenantID: "t-alpha", Slug: "ent-alpha", IdempotencyKey: "ce-1",
			})
			if err != nil {
				t.Fatalf("CreateEnterprise: %v", err)
			}
			orgInEnt, err = st.store.CreateOrganization(alphaCtx, contracts.CreateOrganization{
				TenantID: "t-alpha", EnterpriseID: &entA.Ref.ID, Slug: "org-under-ent", IdempotencyKey: "co-1",
			})
			if err != nil || orgInEnt.EnterpriseID == nil || *orgInEnt.EnterpriseID != entA.Ref.ID {
				t.Fatalf("CreateOrganization(under ent) = (%+v, %v)", orgInEnt, err)
			}
			orgSolo, err = st.store.CreateOrganization(alphaCtx, contracts.CreateOrganization{
				TenantID: "t-alpha", Slug: "org-solo", IdempotencyKey: "co-2",
			})
			if err != nil || orgSolo.EnterpriseID != nil {
				t.Fatalf("CreateOrganization(standalone) = (%+v, %v)", orgSolo, err)
			}

			// Attach standalone org to enterprise.
			attached, err := st.store.AssignEnterprise(alphaCtx, contracts.AssignEnterprise{
				Command:      contracts.Command{Target: orgSolo.Ref, ExpectedVersion: orgSolo.Version, IdempotencyKey: "ae-1"},
				EnterpriseID: &entA.Ref.ID,
			})
			if err != nil || attached.EnterpriseID == nil || *attached.EnterpriseID != entA.Ref.ID {
				t.Fatalf("AssignEnterprise = (%+v, %v)", attached, err)
			}

			orgTbl := env.Observer.Table("pangolin_organization", "organizations")
			if cnt := env.Observer.Count(t, orgTbl, "tenant_id='t-alpha' AND enterprise_id IS NOT NULL"); cnt != 2 {
				t.Fatalf("expected 2 orgs attached in t-alpha, got %d", cnt)
			}
		})

		t.Run("negative-cross-tenant-attach-and-foreign-enterprise-rejected", func(t *testing.T) {
			entBeta, err := st.store.CreateEnterprise(betaCtx, contracts.CreateEnterprise{
				TenantID: "t-beta", Slug: "ent-beta", IdempotencyKey: "ce-beta",
			})
			if err != nil {
				t.Fatalf("beta CreateEnterprise: %v", err)
			}
			// Try creating org in t-alpha referencing t-beta's enterprise.
			_, errCross := st.store.CreateOrganization(alphaCtx, contracts.CreateOrganization{
				TenantID: "t-alpha", EnterpriseID: &entBeta.Ref.ID, Slug: "org-cross-bad", IdempotencyKey: "co-cross",
			})
			if errCross == nil {
				t.Fatal("expected cross-tenant enterprise attach to fail")
			}
			orgTbl := env.Observer.Table("pangolin_organization", "organizations")
			if env.Observer.Count(t, orgTbl, "slug='org-cross-bad'") != 0 {
				t.Fatal("failed cross-tenant create left residue")
			}
		})

		t.Run("boundary-detach-from-enterprise-sets-nil-parent", func(t *testing.T) {
			// Single parent column only: AssignEnterprise(nil) detaches cleanly.
			detached, err := st.store.AssignEnterprise(alphaCtx, contracts.AssignEnterprise{
				Command:      contracts.Command{Target: orgInEnt.Ref, ExpectedVersion: orgInEnt.Version, IdempotencyKey: "detach-1"},
				EnterpriseID: nil,
			})
			if err != nil || detached.EnterpriseID != nil {
				t.Fatalf("detach AssignEnterprise(nil) = (%+v, %v)", detached, err)
			}
		})
	})
}

func TestUC_ORG_02_MultiOrgIndependentRolesAndRevocation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		st := newOrgStack(t, env)
		aliceTenant := st.actors.AsUser(t, "t-alpha", "alice")
		st.actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "bob", Kind: "user"}, 1)

		org1, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{TenantID: "t-alpha", Slug: "org-1", IdempotencyKey: "o1"})
		if err != nil {
			t.Fatalf("create org1: %v", err)
		}
		org2, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{TenantID: "t-alpha", Slug: "org-2", IdempotencyKey: "o2"})
		if err != nil {
			t.Fatalf("create org2: %v", err)
		}
		bobRef := scope.PrincipalRef{ID: "bob", Kind: "user"}

		// Add bob as owner in org1 and member in org2.
		if _, err := st.store.SetOrganizationMembership(aliceTenant, contracts.SetMembership{
			Command: contracts.Command{Target: org1.Ref, ExpectedVersion: org1.Version, IdempotencyKey: "m1"}, Principal: bobRef, Role: "owner",
		}); err != nil {
			t.Fatalf("set bob owner in org1: %v", err)
		}
		if _, err := st.store.SetOrganizationMembership(aliceTenant, contracts.SetMembership{
			Command: contracts.Command{Target: org2.Ref, ExpectedVersion: org2.Version, IdempotencyKey: "m2"}, Principal: bobRef, Role: "member",
		}); err != nil {
			t.Fatalf("set bob member in org2: %v", err)
		}

		t.Run("happy-distinct-roles-per-org", func(t *testing.T) {
			bobOrg1 := st.actors.AsUserInScope(t, "t-alpha", "bob", org1.Ref)
			bobOrg2 := st.actors.AsUserInScope(t, "t-alpha", "bob", org2.Ref)

			if err := st.actors.Registry.Authorize(bobOrg1, "organization.membership.set"); err != nil {
				t.Fatalf("bob owner in org1 denied: %v", err)
			}
			if err := st.actors.Registry.Authorize(bobOrg2, "organization.membership.set"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("bob member in org2 unexpectedly allowed admin action: %v", err)
			}
			if err := st.actors.Registry.Authorize(bobOrg2, "orders.read"); err != nil {
				t.Fatalf("bob member in org2 denied orders.read: %v", err)
			}
		})

		t.Run("negative-removing-membership-in-org1-leaves-org2-intact", func(t *testing.T) {
			// Re-fetch org1 version (Wait: SetOrganizationMembership bumped or kept? Let's reload org1 via ListMyOrganizations or use version).
			page, _ := st.store.ListMyOrganizations(aliceTenant, contracts.PageRequest{Limit: 10})
			var v1 int64
			for _, o := range page.Items {
				if o.Ref.ID == org1.Ref.ID {
					v1 = o.Version
				}
			}
			if err := st.store.RemoveOrganizationMembership(aliceTenant, contracts.RemoveMembership{
				Command: contracts.Command{Target: org1.Ref, ExpectedVersion: v1, IdempotencyKey: "rm-bob-1"}, Principal: bobRef,
			}); err != nil {
				t.Fatalf("RemoveOrganizationMembership: %v", err)
			}

			if _, err := st.actors.TryAsPrincipal(context.Background(), "t-alpha", bobRef, org1.Ref); !errors.Is(err, organization.ErrNotFound) && !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("revoked bob in org1 err = %v, want ErrNotFound/ErrDenied", err)
			}
			// org2 still works!
			bobOrg2, err := st.actors.TryAsPrincipal(context.Background(), "t-alpha", bobRef, org2.Ref)
			if err != nil {
				t.Fatalf("bob in org2 failed after org1 removal: %v", err)
			}
			if err := st.actors.Registry.Authorize(bobOrg2, "orders.read"); err != nil {
				t.Fatalf("bob in org2 orders.read failed: %v", err)
			}
		})

		t.Run("boundary-user-not-member-of-t-beta-org-denied", func(t *testing.T) {
			if _, err := st.actors.TryAsPrincipal(context.Background(), "t-beta", bobRef, org2.Ref); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("cross-tenant org bind err = %v, want ErrDenied", err)
			}
		})
	})
}

func TestUC_ORG_03_EnterpriseOwnerCannotReadOrgContent(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "org_03")
	st := newOrgStack(t, env)
	aliceTenant := st.actors.AsUser(t, "t-alpha", "alice")
	st.actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "ent-boss", Kind: "user"}, 1)
	bossTenant := st.actors.AsUser(t, "t-alpha", "ent-boss")

	ent, err := st.store.CreateEnterprise(aliceTenant, contracts.CreateEnterprise{TenantID: "t-alpha", Slug: "ent", IdempotencyKey: "e1"})
	if err != nil {
		t.Fatalf("CreateEnterprise: %v", err)
	}
	org, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{TenantID: "t-alpha", EnterpriseID: &ent.Ref.ID, Slug: "org", IdempotencyKey: "o1"})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	// Make ent-boss enterprise owner (not org member!).
	if err := st.store.SetEnterpriseRole(aliceTenant, contracts.SetEnterpriseRole{
		Command: contracts.Command{Target: ent.Ref, ExpectedVersion: ent.Version, IdempotencyKey: "er1"}, Principal: scope.PrincipalRef{ID: "ent-boss", Kind: "user"}, Role: "owner",
	}); err != nil {
		t.Fatalf("SetEnterpriseRole: %v", err)
	}

	// Alice writes business data in org scope.
	aliceOrg := st.actors.AsUserInScope(t, "t-alpha", "alice", org.Ref)
	seqStore := sequence.NewStore(env.Dialect)
	if err := st.mgr.Within(aliceOrg, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		_, err := seqStore.Next(work, "org-secret", "2026")
		return err
	}); err != nil {
		t.Fatalf("aliceOrg write: %v", err)
	}

	t.Run("negative-enterprise-owner-denied-binding-to-child-org", func(t *testing.T) {
		if _, err := st.actors.TryAsPrincipal(context.Background(), "t-alpha", scope.PrincipalRef{ID: "ent-boss", Kind: "user"}, org.Ref); !errors.Is(err, organization.ErrNotFound) && !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("enterprise owner bind to child org err = %v, want ErrNotFound/ErrDenied", err)
		}
	})

	t.Run("happy-enterprise-owner-can-bind-enterprise-scope-itself", func(t *testing.T) {
		bossEnt, err := st.actors.TryAsPrincipal(context.Background(), "t-alpha", scope.PrincipalRef{ID: "ent-boss", Kind: "user"}, ent.Ref)
		if err != nil {
			t.Fatalf("enterprise owner bind to enterprise failed: %v", err)
		}
		if err := st.actors.Registry.Authorize(bossEnt, "enterprise.organizations.list"); err != nil {
			t.Fatalf("enterprise owner authorize failed: %v", err)
		}
	})

	t.Run("boundary-explicit-JoinAsOwner-grants-audited-access", func(t *testing.T) {
		if err := st.store.JoinAsOwner(bossTenant, contracts.Command{
			Target: org.Ref, ExpectedVersion: org.Version, IdempotencyKey: "join-1",
		}); err != nil {
			t.Fatalf("JoinAsOwner: %v", err)
		}
		if _, err := st.actors.TryAsPrincipal(context.Background(), "t-alpha", scope.PrincipalRef{ID: "ent-boss", Kind: "user"}, org.Ref); err != nil {
			t.Fatalf("after JoinAsOwner bind failed: %v", err)
		}
	})
}

func TestUC_ORG_04_AuthzMatrixAndNoSelfEscalation(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "org_04")
	st := newOrgStack(t, env)
	aliceTenant := st.actors.AsUser(t, "t-alpha", "alice")
	st.actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "member-bob", Kind: "user"}, 1)

	ent, _ := st.store.CreateEnterprise(aliceTenant, contracts.CreateEnterprise{TenantID: "t-alpha", Slug: "ent", IdempotencyKey: "e1"})
	org, _ := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{TenantID: "t-alpha", EnterpriseID: &ent.Ref.ID, Slug: "org", IdempotencyKey: "o1"})
	bobRef := scope.PrincipalRef{ID: "member-bob", Kind: "user"}
	_, _ = st.store.SetOrganizationMembership(aliceTenant, contracts.SetMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: org.Version, IdempotencyKey: "m1"}, Principal: bobRef, Role: "member",
	})
	bobOrg := st.actors.AsUserInScope(t, "t-alpha", "member-bob", org.Ref)

	t.Run("happy-member-allowed-read-denied-admin", func(t *testing.T) {
		if err := st.actors.Registry.Authorize(bobOrg, "orders.read"); err != nil {
			t.Fatalf("member orders.read failed: %v", err)
		}
		if err := st.actors.Registry.Authorize(bobOrg, "organization.membership.set"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("member admin action err = %v, want ErrDenied", err)
		}
	})

	t.Run("negative-explicit-deny-overrides-allow-and-member-cannot-self-escalate", func(t *testing.T) {
		st.denied["member-bob|orders.read"] = true
		defer delete(st.denied, "member-bob|orders.read")
		if err := st.actors.Registry.Authorize(bobOrg, "orders.read"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("explicit deny failed to block orders.read: %v", err)
		}

		// Bob tries to escalate himself to owner via SetOrganizationMembership.
		bobTenant := st.actors.AsUser(t, "t-alpha", "member-bob")
		page, _ := st.store.ListMyOrganizations(aliceTenant, contracts.PageRequest{Limit: 10})
		_, err := st.store.SetOrganizationMembership(bobTenant, contracts.SetMembership{
			Command: contracts.Command{Target: org.Ref, ExpectedVersion: page.Items[0].Version, IdempotencyKey: "esc-1"}, Principal: bobRef, Role: "owner",
		})
		if !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("self-escalation err = %v, want ErrDenied", err)
		}
	})

	t.Run("boundary-enterprise-owner-cannot-administer-org-without-org-owner-role", func(t *testing.T) {
		st.actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "ent-mgr", Kind: "user"}, 1)
		_ = st.store.SetEnterpriseRole(aliceTenant, contracts.SetEnterpriseRole{
			Command: contracts.Command{Target: ent.Ref, ExpectedVersion: ent.Version, IdempotencyKey: "er1"}, Principal: scope.PrincipalRef{ID: "ent-mgr", Kind: "user"}, Role: "owner",
		})
		if _, err := st.actors.TryAsPrincipal(context.Background(), "t-alpha", scope.PrincipalRef{ID: "ent-mgr", Kind: "user"}, org.Ref); !errors.Is(err, organization.ErrNotFound) && !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("ent owner bind org err = %v, want ErrNotFound/ErrDenied", err)
		}
	})
}

func TestUC_ORG_05_GovernanceAuditOutboxAtomicAndStageFailures(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		st := newOrgStack(t, env)
		aliceTenant := st.actors.AsUser(t, "t-alpha", "alice")
		audTbl := env.Observer.Table("pangolin_audit", "records")
		outTbl := env.Observer.Table("pangolin_events", "outbox")
		orgTbl := env.Observer.Table("pangolin_organization", "organizations")

		t.Run("happy-governance-change-commits-org-audit-and-outbox-atomically", func(t *testing.T) {
			org, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{
				TenantID: "t-alpha", Slug: "atomic-org", IdempotencyKey: "at-1",
			})
			if err != nil {
				t.Fatalf("CreateOrganization: %v", err)
			}
			if env.Observer.Count(t, orgTbl, "id='"+org.Ref.ID+"'") != 1 ||
				env.Observer.Count(t, audTbl, "action='organization.created'") != 1 ||
				env.Observer.Count(t, outTbl, "tenant_id='t-alpha'") != 1 {
				t.Fatalf("expected org + audit + outbox committed atomically (org=%d aud=%d out=%d)",
					env.Observer.Count(t, orgTbl, "id='"+org.Ref.ID+"'"),
					env.Observer.Count(t, audTbl, "action='organization.created'"),
					env.Observer.Count(t, outTbl, "tenant_id='t-alpha'"))
			}
		})

		t.Run("negative-audit-failure-rolls-back-org-and-outbox", func(t *testing.T) {
			st.auditFail.Store(true)
			defer st.auditFail.Store(false)
			_, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{
				TenantID: "t-alpha", Slug: "audit-fail-org", IdempotencyKey: "at-aud-fail",
			})
			if err == nil {
				t.Fatal("expected audit failure error")
			}
			if env.Observer.Count(t, orgTbl, "slug='audit-fail-org'") != 0 ||
				env.Observer.Count(t, outTbl, "tenant_id='t-alpha'") != 1 {
				t.Fatal("audit failure left org or outbox residue")
			}
		})

		t.Run("negative-outbox-failure-rolls-back-org-and-audit", func(t *testing.T) {
			st.outFail.Store(true)
			defer st.outFail.Store(false)
			_, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{
				TenantID: "t-alpha", Slug: "outbox-fail-org", IdempotencyKey: "at-obx-fail",
			})
			if err == nil {
				t.Fatal("expected outbox failure error")
			}
			if env.Observer.Count(t, orgTbl, "slug='outbox-fail-org'") != 0 ||
				env.Observer.Count(t, audTbl, "action='organization.created'") != 1 {
				t.Fatal("outbox failure left org or audit residue")
			}
			_ = fmt.Sprint("ok")
			_ = json.RawMessage(nil)
		})
	})
}
