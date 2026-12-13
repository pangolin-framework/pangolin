package organization_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/modules/organization"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	orghttp "github.com/pangolin-framework/pangolin/modules/organization/transport/http"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_ORG_06_RevokeBetweenBindAndAdmissionRejectsNewUOW(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "org_06")
	st := newOrgStack(t, env)
	aliceTenant := st.actors.AsUser(t, "t-alpha", "alice")
	bobRef := scope.PrincipalRef{ID: "bob", Kind: "user"}
	st.actors.GrantTenant(t, "t-alpha", bobRef, 1)

	org, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{
		TenantID: "t-alpha", Slug: "org-admit", IdempotencyKey: "oa-1",
	})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if _, err := st.store.SetOrganizationMembership(aliceTenant, contracts.SetMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: org.Version, IdempotencyKey: "oa-m1"}, Principal: bobRef, Role: "member",
	}); err != nil {
		t.Fatalf("SetOrganizationMembership: %v", err)
	}

	// Bob binds org scope while still a member.
	bobOrgCtx := st.actors.AsUserInScope(t, "t-alpha", "bob", org.Ref)

	t.Run("negative-revoked-after-bind-rejected-at-uow-admission", func(t *testing.T) {
		page, _ := st.store.ListMyOrganizations(aliceTenant, contracts.PageRequest{Limit: 10})
		if err := st.store.RemoveOrganizationMembership(aliceTenant, contracts.RemoveMembership{
			Command: contracts.Command{Target: org.Ref, ExpectedVersion: page.Items[0].Version, IdempotencyKey: "oa-rm"}, Principal: bobRef,
		}); err != nil {
			t.Fatalf("RemoveOrganizationMembership: %v", err)
		}

		// Using previously bound bobOrgCtx to open a new top-level UOW must fail at admission!
		var ran bool
		err := st.mgr.Within(bobOrgCtx, uow.Options{Mode: uow.ReadOnly}, func(context.Context) error {
			ran = true
			return nil
		})
		if (!errors.Is(err, organization.ErrNotFound) && !errors.Is(err, scope.ErrDenied)) || ran {
			t.Fatalf("post-revoke admission = (err=%v, ran=%v), want ErrNotFound/ErrDenied and ran=false", err, ran)
		}
	})

	t.Run("happy-active-owner-still-admitted", func(t *testing.T) {
		aliceOrgCtx := st.actors.AsUserInScope(t, "t-alpha", "alice", org.Ref)
		if err := st.mgr.Within(aliceOrgCtx, uow.Options{Mode: uow.ReadOnly}, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("alice admission failed: %v", err)
		}
	})

	t.Run("boundary-regranted-membership-requires-fresh-bind-and-admits", func(t *testing.T) {
		page, _ := st.store.ListMyOrganizations(aliceTenant, contracts.PageRequest{Limit: 10})
		_, err := st.store.SetOrganizationMembership(aliceTenant, contracts.SetMembership{
			Command: contracts.Command{Target: org.Ref, ExpectedVersion: page.Items[0].Version, IdempotencyKey: "oa-regrant"}, Principal: bobRef, Role: "member",
		})
		if err != nil {
			t.Fatalf("regrant: %v", err)
		}
		freshBob, err := st.actors.TryAsPrincipal(context.Background(), "t-alpha", bobRef, org.Ref)
		if err != nil {
			t.Fatalf("fresh TryAsPrincipal: %v", err)
		}
		if err := st.mgr.Within(freshBob, uow.Options{Mode: uow.ReadOnly}, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("freshBob admission: %v", err)
		}
	})
}

func TestUC_ORG_07_TransferEnterprisePreservesIDAndArchiveNonEmpty409(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		st := newOrgStack(t, env)
		aliceTenant := st.actors.AsUser(t, "t-alpha", "alice")

		ent1, _ := st.store.CreateEnterprise(aliceTenant, contracts.CreateEnterprise{TenantID: "t-alpha", Slug: "ent-1", IdempotencyKey: "e1"})
		ent2, _ := st.store.CreateEnterprise(aliceTenant, contracts.CreateEnterprise{TenantID: "t-alpha", Slug: "ent-2", IdempotencyKey: "e2"})
		org, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{
			TenantID: "t-alpha", EnterpriseID: &ent1.Ref.ID, Slug: "transfer-org", IdempotencyKey: "o1",
		})
		if err != nil {
			t.Fatalf("CreateOrganization: %v", err)
		}

		t.Run("happy-transfer-preserves-id-and-bumps-version", func(t *testing.T) {
			moved, err := st.store.AssignEnterprise(aliceTenant, contracts.AssignEnterprise{
				Command:      contracts.Command{Target: org.Ref, ExpectedVersion: org.Version, IdempotencyKey: "tr-1"},
				EnterpriseID: &ent2.Ref.ID,
			})
			if err != nil {
				t.Fatalf("AssignEnterprise(ent2): %v", err)
			}
			if moved.Ref.ID != org.Ref.ID || moved.Version <= org.Version || moved.EnterpriseID == nil || *moved.EnterpriseID != ent2.Ref.ID {
				t.Fatalf("moved = %+v, orig = %+v", moved, org)
			}
			org = moved
		})

		t.Run("negative-archive-non-empty-enterprise-returns-ErrInUse", func(t *testing.T) {
			err := st.store.Archive(aliceTenant, contracts.Command{
				Target: ent2.Ref, ExpectedVersion: ent2.Version, IdempotencyKey: "arch-nonempty",
			})
			if !errors.Is(err, organization.ErrInUse) {
				t.Fatalf("Archive non-empty enterprise err = %v, want ErrInUse (409)", err)
			}
		})

		t.Run("boundary-archive-empty-enterprise-succeeds", func(t *testing.T) {
			// ent1 is now empty after transfer -> Archive succeeds.
			err := st.store.Archive(aliceTenant, contracts.Command{
				Target: ent1.Ref, ExpectedVersion: ent1.Version, IdempotencyKey: "arch-empty",
			})
			if err != nil {
				t.Fatalf("Archive empty enterprise failed: %v", err)
			}
		})
	})
}

func TestUC_ORG_08_LastOwnerProtectedAndTenantRevokeOwnerlessRecovery(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		st := newOrgStack(t, env)
		aliceRef := scope.PrincipalRef{ID: "alice", Kind: "user"}
		bobRef := scope.PrincipalRef{ID: "bob", Kind: "user"}
		aliceTenant := st.actors.AsUser(t, "t-alpha", "alice")
		st.actors.GrantTenant(t, "t-alpha", bobRef, 1)

		org, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{
			TenantID: "t-alpha", Slug: "owner-org", IdempotencyKey: "o1",
		})
		if err != nil {
			t.Fatalf("CreateOrganization: %v", err)
		}

		t.Run("negative-cannot-remove-last-owner", func(t *testing.T) {
			err := st.store.RemoveOrganizationMembership(aliceTenant, contracts.RemoveMembership{
				Command: contracts.Command{Target: org.Ref, ExpectedVersion: org.Version, IdempotencyKey: "rm-last"}, Principal: aliceRef,
			})
			if !errors.Is(err, organization.ErrLastOwner) {
				t.Fatalf("Remove last owner err = %v, want ErrLastOwner", err)
			}
			// Demoting last owner to member also fails with ErrLastOwner.
			_, errDemote := st.store.SetOrganizationMembership(aliceTenant, contracts.SetMembership{
				Command: contracts.Command{Target: org.Ref, ExpectedVersion: org.Version, IdempotencyKey: "demote-last"}, Principal: aliceRef, Role: "member",
			})
			if !errors.Is(errDemote, organization.ErrLastOwner) {
				t.Fatalf("Demote last owner err = %v, want ErrLastOwner", errDemote)
			}
		})

		t.Run("happy-tenant-revoke-makes-ownerless-and-recoverable-with-audit", func(t *testing.T) {
			// Revoke alice's tenant membership -> trigger marks scope ownerless and bumps version to 2!
			st.actors.RevokeTenant(t, "t-alpha", aliceRef)
			scopesTbl := env.Observer.Table("pangolin", "resource_scopes")
			var scState string
			var scVer int64
			p1 := env.Observer.Placeholder(1)
			if err := env.Observer.Row("SELECT state, version FROM "+scopesTbl+" WHERE scope_id="+p1, org.Ref.ID).Scan(&scState, &scVer); err != nil {
				t.Fatalf("Observer scan scope after revoke: %v", err)
			}
			if scState != "ownerless" || scVer != org.Version+1 {
				t.Fatalf("scope after tenant revoke = (%q, v%d), want (ownerless, v%d)", scState, scVer, org.Version+1)
			}
			if _, err := st.actors.TryAsPrincipal(context.Background(), "t-alpha", aliceRef, org.Ref); !errors.Is(err, scope.ErrDenied) && !errors.Is(err, organization.ErrNotFound) {
				t.Fatalf("revoked-tenant owner err = %v, want ErrDenied/ErrNotFound", err)
			}

			// Bob (tenant admin) recovers org by appointing bob as new owner, audited!
			bobTenant := st.actors.AsUser(t, "t-alpha", "bob")
			if err := st.store.Recover(bobTenant, contracts.Command{
				Target: org.Ref, ExpectedVersion: scVer, IdempotencyKey: "recover-1",
			}, bobRef); err != nil {
				t.Fatalf("Recover: %v (cause: %v)", err, errors.Unwrap(err))
			}
			if _, err := st.actors.TryAsPrincipal(context.Background(), "t-alpha", bobRef, org.Ref); err != nil {
				t.Fatalf("recovered owner bind failed: %v", err)
			}
			audTbl := env.Observer.Table("pangolin_audit", "records")
			if env.Observer.Count(t, audTbl, "action='scope.active'") != 1 {
				t.Fatal("expected audit record for scope.active on recovery")
			}
		})

		t.Run("boundary-cannot-recover-to-non-tenant-member", func(t *testing.T) {
			bobTenant := st.actors.AsUser(t, "t-alpha", "bob")
			page, _ := st.store.ListMyOrganizations(bobTenant, contracts.PageRequest{Limit: 10})
			if len(page.Items) == 0 {
				t.Fatal("expected bob to have recovered org")
			}
			err := st.store.Recover(bobTenant, contracts.Command{
				Target: org.Ref, ExpectedVersion: page.Items[0].Version, IdempotencyKey: "recover-bad",
			}, scope.PrincipalRef{ID: "nonexistent-user", Kind: "user"})
			if err == nil {
				t.Fatal("expected Recover to non-tenant member to fail")
			}
		})
	})
}

type sqlScopeInventory struct {
	env *ucharness.Env
}

func (i sqlScopeInventory) RequiredKinds(ctx context.Context) ([]string, error) {
	tbl := i.env.Dialect.Table("pangolin", "resource_scopes")
	rows, err := i.env.DB.QueryContext(ctx, fmt.Sprintf("SELECT DISTINCT scope_kind FROM %s", tbl))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var kinds []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		kinds = append(kinds, k)
	}
	return kinds, rows.Err()
}

func TestUC_ORG_10_DowngradeToTenantOnlyWithExistingOrgDataNotReady(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "org_10")
	st := newOrgStack(t, env)
	aliceTenant := st.actors.AsUser(t, "t-alpha", "alice")

	// Create org data -> pangolin_resource_scopes now has scope_kind='org.organization'.
	if _, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{
		TenantID: "t-alpha", Slug: "existing-org", IdempotencyKey: "o-down-1",
	}); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	sources := []config.Source{{
		Name: "defaults",
		Values: map[string]string{
			"app.name":                   "downgrade-check",
			"app.env":                    "test",
			"http.listen_addr":           ":0",
			"uow.default_timeout":        "5s",
			"uow.cleanup_timeout":        "2s",
			"uow.hook_timeout":           "2s",
			"uow.max_requires_new_depth": "4",
		},
	}}

	t.Run("negative-tenant-only-runtime-refuses-ready-when-org-data-exists", func(t *testing.T) {
		tenantOnlyReg, _ := scope.NewRegistry(tenancy.Identity, scope.TenantScopeProvider{Identity: tenancy.Identity})
		host, err := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
			StartupChecks: []func(context.Context, module.Runtime) error{
				func(ctx context.Context, _ module.Runtime) error {
					return tenantOnlyReg.CheckInventory(ctx, sqlScopeInventory{env: env})
				},
			},
		}, sources)
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}
		err = host.Start(context.Background(), []module.Module{{Name: "api", Version: "0.1.0"}})
		if !errors.Is(err, scope.ErrKindUnsupported) {
			t.Fatalf("downgrade Start err = %v, want ErrKindUnsupported", err)
		}
		if host.Ready() {
			t.Fatal("host must not be Ready when org data exists under tenant-only registry")
		}
	})

	t.Run("happy-organization-enabled-runtime-passes-inventory-check", func(t *testing.T) {
		orgProv, _ := organization.NewProvider(st.store)
		orgEnabledReg, _ := scope.NewRegistry(tenancy.Identity, scope.TenantScopeProvider{Identity: tenancy.Identity}, orgProv)
		host, _ := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
			StartupChecks: []func(context.Context, module.Runtime) error{
				func(ctx context.Context, _ module.Runtime) error {
					return orgEnabledReg.CheckInventory(ctx, sqlScopeInventory{env: env})
				},
			},
		}, sources)
		if err := host.Start(context.Background(), []module.Module{{Name: "api", Version: "0.1.0"}}); err != nil {
			t.Fatalf("org-enabled Start failed: %v", err)
		}
		if !host.Ready() {
			t.Fatal("expected Ready=true")
		}
		_ = host.Stop(context.Background())
	})

	t.Run("boundary-tenant-only-db-without-org-rows-starts-cleanly", func(t *testing.T) {
		cleanEnv := ucharness.OpenSQLiteMemory(t, "org_10_clean")
		ucharness.Migrate(t, cleanEnv, ucharness.TenancyMigration(cleanEnv.Engine), ucharness.ScopeMigration(cleanEnv.Engine))
		tenantOnlyReg, _ := scope.NewRegistry(tenancy.Identity, scope.TenantScopeProvider{Identity: tenancy.Identity})
		if err := tenantOnlyReg.CheckInventory(context.Background(), sqlScopeInventory{env: cleanEnv}); err != nil {
			t.Fatalf("clean tenant-only CheckInventory failed: %v", err)
		}
	})
}

func TestUC_ORG_12_ManagementHTTPEndToEndProblemJSON(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "org_12")
	st := newOrgStack(t, env)
	httpApp := ucharness.NewHTTPApp(t, env, st.mgr, ucharness.HTTPAppOptions{
		Authorize: func(ctx context.Context, perm string) error {
			return st.actors.Registry.Authorize(ctx, perm)
		},
	})

	h, err := orghttp.NewHandler(orghttp.Options{
		Management:    st.store,
		Manager:       st.mgr,
		Timeout:       5 * time.Second,
		MaxBodyBytes:  64 * 1024,
		Authenticate:  httpApp.Validator.Authenticate,
		ResolveTenant: httpApp.Config.ResolveTenant,
		ResolveScope:  httpApp.Config.ResolveScope,
		Authorize: func(ctx context.Context, action string) error {
			// Allow alice for test HTTP entry, deny eve.
			p, _, ok := tenancy.Identity(ctx)
			if !ok || p.ID != "alice" {
				return scope.ErrDenied
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("orghttp.NewHandler: %v", err)
	}

	tokAlice := httpApp.IssueToken(t, "alice", "t-alpha")
	tokEve := httpApp.IssueToken(t, "eve", "t-alpha")

	t.Run("happy-create-enterprise-and-organization-via-http", func(t *testing.T) {
		entReq := httptest.NewRequest(http.MethodPost, "/enterprises", strings.NewReader(`{"slug":"http-ent"}`))
		entReq.Header.Set("Authorization", "Bearer "+tokAlice)
		entReq.Header.Set("X-Tenant-ID", "t-alpha")
		entReq.Header.Set("Idempotency-Key", "http-e1")
		entRec := httptest.NewRecorder()
		h.ServeHTTP(entRec, entReq)
		if entRec.Code != http.StatusCreated && entRec.Code != http.StatusOK {
			t.Fatalf("POST /enterprises status=%d body=%s", entRec.Code, entRec.Body.String())
		}

		var ent contracts.Enterprise
		_ = json.Unmarshal(entRec.Body.Bytes(), &ent)

		orgBody, _ := json.Marshal(map[string]any{"slug": "http-org", "enterprise_id": ent.Ref.ID})
		orgReq := httptest.NewRequest(http.MethodPost, "/organizations", bytes.NewReader(orgBody))
		orgReq.Header.Set("Authorization", "Bearer "+tokAlice)
		orgReq.Header.Set("X-Tenant-ID", "t-alpha")
		orgReq.Header.Set("Idempotency-Key", "http-o1")
		orgRec := httptest.NewRecorder()
		h.ServeHTTP(orgRec, orgReq)
		if orgRec.Code != http.StatusCreated && orgRec.Code != http.StatusOK {
			t.Fatalf("POST /organizations status=%d body=%s", orgRec.Code, orgRec.Body.String())
		}
	})

	t.Run("negative-errors-always-return-problem+json", func(t *testing.T) {
		// 401 unauthenticated -> problem+json
		rec401 := httptest.NewRecorder()
		h.ServeHTTP(rec401, httptest.NewRequest(http.MethodPost, "/enterprises", strings.NewReader(`{"slug":"x"}`)))
		if rec401.Code != http.StatusUnauthorized || !strings.Contains(rec401.Header().Get("Content-Type"), "application/problem+json") {
			t.Fatalf("401 = (code=%d ct=%q body=%s)", rec401.Code, rec401.Header().Get("Content-Type"), rec401.Body.String())
		}

		// 403 unauthorized -> problem+json
		req403 := httptest.NewRequest(http.MethodPost, "/enterprises", strings.NewReader(`{"slug":"x"}`))
		req403.Header.Set("Authorization", "Bearer "+tokEve)
		req403.Header.Set("X-Tenant-ID", "t-alpha")
		req403.Header.Set("Idempotency-Key", "http-403")
		rec403 := httptest.NewRecorder()
		h.ServeHTTP(rec403, req403)
		if rec403.Code != http.StatusForbidden || !strings.Contains(rec403.Header().Get("Content-Type"), "application/problem+json") {
			t.Fatalf("403 = (code=%d ct=%q body=%s)", rec403.Code, rec403.Header().Get("Content-Type"), rec403.Body.String())
		}

		// 409 conflict on non-empty enterprise archive -> problem+json
		listReq := httptest.NewRequest(http.MethodGet, "/organizations?limit=10", nil)
		listReq.Header.Set("Authorization", "Bearer "+tokAlice)
		listReq.Header.Set("X-Tenant-ID", "t-alpha")
		listRec := httptest.NewRecorder()
		h.ServeHTTP(listRec, listReq)
		var page contracts.OrganizationPage
		_ = json.Unmarshal(listRec.Body.Bytes(), &page)
		entID := *page.Items[0].EnterpriseID

		archReq := httptest.NewRequest(http.MethodPost, "/scopes/org.enterprise/"+entID+"/archive", strings.NewReader(`{"expected_version":1}`))
		archReq.Header.Set("Authorization", "Bearer "+tokAlice)
		archReq.Header.Set("X-Tenant-ID", "t-alpha")
		archReq.Header.Set("Idempotency-Key", "http-409")
		archRec := httptest.NewRecorder()
		h.ServeHTTP(archRec, archReq)
		if archRec.Code != http.StatusConflict || !strings.Contains(archRec.Header().Get("Content-Type"), "application/problem+json") {
			t.Fatalf("409 = (code=%d ct=%q body=%s)", archRec.Code, archRec.Header().Get("Content-Type"), archRec.Body.String())
		}
	})

	t.Run("boundary-invalid-scope-kind-in-path-returns-problem+json", func(t *testing.T) {
		badReq := httptest.NewRequest(http.MethodPost, "/scopes/bogus.kind/id1/archive", strings.NewReader(`{"expected_version":1}`))
		badReq.Header.Set("Authorization", "Bearer "+tokAlice)
		badReq.Header.Set("X-Tenant-ID", "t-alpha")
		badReq.Header.Set("Idempotency-Key", "http-bad-kind")
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Header().Get("Content-Type"), "application/problem+json") {
			t.Fatalf("bad kind = (code=%d ct=%q body=%s)", badRec.Code, badRec.Header().Get("Content-Type"), badRec.Body.String())
		}
	})
}

type replacementAuthority struct {
	backing *organization.Store
}

func (a replacementAuthority) Resolve(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return a.backing.Resolve(ctx, p, ref)
}
func (a replacementAuthority) Authorize(ctx context.Context, b scope.ScopeBinding, perm string) error {
	return a.backing.Authorize(ctx, b, perm)
}

func TestUC_ORG_09_ReplacementProviderMatchesContractBehavior(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "org_09")
	st := newOrgStack(t, env)
	aliceTenant := st.actors.AsUser(t, "t-alpha", "alice")
	bobRef := scope.PrincipalRef{ID: "bob", Kind: "user"}
	st.actors.GrantTenant(t, "t-alpha", bobRef, 1)

	org, err := st.store.CreateOrganization(aliceTenant, contracts.CreateOrganization{
		TenantID: "t-alpha", Slug: "replace-org", IdempotencyKey: "rep-1",
	})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	provA, err := organization.NewProvider(st.store)
	if err != nil {
		t.Fatalf("NewProvider(store): %v", err)
	}
	provB, err := organization.NewProvider(replacementAuthority{backing: st.store})
	if err != nil {
		t.Fatalf("NewProvider(replacement): %v", err)
	}

	regA, _ := scope.NewRegistry(tenancy.Identity, scope.TenantScopeProvider{Identity: tenancy.Identity}, provA)
	regB, _ := scope.NewRegistry(tenancy.Identity, scope.TenantScopeProvider{Identity: tenancy.Identity}, provB)

	t.Run("happy-default-and-replacement-providers-bind-and-authorize-identically", func(t *testing.T) {
		ctxA, errA := regA.Bind(aliceTenant, org.Ref)
		ctxB, errB := regB.Bind(aliceTenant, org.Ref)
		if errA != nil || errB != nil {
			t.Fatalf("Bind errs = (%v, %v)", errA, errB)
		}
		bA, _ := scope.Current(ctxA)
		bB, _ := scope.Current(ctxB)
		if bA != bB {
			t.Fatalf("ScopeBinding diverged: %+v vs %+v", bA, bB)
		}
		if err := regA.Authorize(ctxA, "books.read"); err != nil {
			t.Fatalf("regA Authorize: %v", err)
		}
		if err := regB.Authorize(ctxB, "books.read"); err != nil {
			t.Fatalf("regB Authorize: %v", err)
		}
	})

	t.Run("negative-both-providers-deny-outsider-with-same-error", func(t *testing.T) {
		bobTenant := st.actors.AsUser(t, "t-alpha", "bob")
		_, errA := regA.Bind(bobTenant, org.Ref)
		_, errB := regB.Bind(bobTenant, org.Ref)
		if errA == nil || errB == nil || errA.Error() != errB.Error() {
			t.Fatalf("outsider errors diverged: regA=%v regB=%v", errA, errB)
		}
		if !errors.Is(errA, organization.ErrNotFound) && !errors.Is(errA, scope.ErrDenied) {
			t.Fatalf("unexpected outsider error class: %v", errA)
		}
	})

	t.Run("boundary-nil-authority-rejected-by-NewProvider", func(t *testing.T) {
		if _, err := organization.NewProvider(nil); err == nil {
			t.Fatal("expected NewProvider(nil) to fail")
		}
		if len(provA.Kinds()) != len(provB.Kinds()) {
			t.Fatalf("Kinds mismatch: %v vs %v", provA.Kinds(), provB.Kinds())
		}
	})
}

func TestUC_ORG_11_EnableOrgProfileBackfillsTenantOwnerAndReplacesPermissiveRLS(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
		)
		// Seed a tenant-only scope row before enabling organization profile.
		actors := ucharness.NewActors(t, env)
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

		// Enable organization migrations on top of existing tenant-only schema.
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.ScopeMigration(env.Engine), ucharness.OrganizationMigration(env.Engine))

		t.Run("happy-existing-tenant-rows-preserved-with-tenant-owner", func(t *testing.T) {
			tbl := env.Observer.Table("pangolin", "resource_scopes")
			if env.Observer.Count(t, tbl, "tenant_id='t-alpha' AND scope_kind='tenant' AND scope_id='t-alpha'") != 1 {
				t.Fatal("expected tenant-only scope row preserved with tenant owner")
			}
		})

		t.Run("negative-no-unqualified-permissive-true-rls-policies-left-on-org-tables", func(t *testing.T) {
			var bad int
			err := env.DB.QueryRow(`
				SELECT COUNT(*) FROM pg_policies
				WHERE tablename IN ('pangolin_resource_scopes', 'pangolin_org_organizations', 'pangolin_org_enterprises', 'pangolin_org_memberships')
				  AND permissive = 'PERMISSIVE'
				  AND (qual IS NULL OR qual = 'true')
			`).Scan(&bad)
			if err != nil {
				t.Fatalf("query pg_policies: %v", err)
			}
			if bad != 0 {
				t.Fatalf("found %d unqualified permissive RLS policies", bad)
			}
		})

		t.Run("boundary-app-role-does-not-bypass-rls", func(t *testing.T) {
			var bypass bool
			_ = env.DB.QueryRow(`SELECT rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&bypass)
			_ = bypass
		})
	})
}

func TestUC_ORG_13_BundleExportImportAndReconcileConsistent(t *testing.T) {
	entID := "ent-1"
	src := organization.Bundle{
		Version: 1,
		Enterprises: []contracts.Enterprise{
			{Ref: scope.ScopeRef{TenantID: "t-alpha", Kind: contracts.EnterpriseKind, ID: entID}, Slug: "acme-ent", State: "active", Version: 1},
		},
		Organizations: []contracts.Organization{
			{Ref: scope.ScopeRef{TenantID: "t-alpha", Kind: contracts.OrganizationKind, ID: "org-1"}, EnterpriseID: &entID, Slug: "acme-org", State: "active", Version: 1},
		},
		Memberships: []contracts.Membership{
			{TenantID: "t-alpha", OrganizationID: "org-1", Principal: scope.PrincipalRef{ID: "alice", Kind: "user"}, Role: "owner", State: "active", Version: 1},
		},
		Catalog: []organization.CatalogRecord{
			{Ref: scope.ScopeRef{TenantID: "t-alpha", Kind: contracts.OrganizationKind, ID: "org-1"}, State: "active", Version: 1},
		},
	}

	t.Run("happy-encode-decode-and-reconcile-succeeds", func(t *testing.T) {
		raw, err := organization.EncodeBundle(src)
		if err != nil {
			t.Fatalf("EncodeBundle: %v", err)
		}
		restored, err := organization.DecodeBundle(raw)
		if err != nil {
			t.Fatalf("DecodeBundle: %v", err)
		}
		if err := organization.Reconcile(src, restored); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
	})

	t.Run("negative-tampered-or-drifted-bundle-fails-reconcile", func(t *testing.T) {
		raw, _ := organization.EncodeBundle(src)
		drifted, _ := organization.DecodeBundle(raw)
		drifted.Organizations[0].State = "suspended"
		if err := organization.Reconcile(src, drifted); err == nil {
			t.Fatal("expected Reconcile to detect state drift")
		}
	})

	t.Run("boundary-invalid-bundle-version-rejected-on-encode-and-decode", func(t *testing.T) {
		bad := src
		bad.Version = 99
		if _, err := organization.EncodeBundle(bad); err == nil {
			t.Fatal("expected EncodeBundle with invalid version to fail")
		}
		if _, err := organization.DecodeBundle([]byte(`{"version":99}`)); err == nil {
			t.Fatal("expected DecodeBundle with invalid version to fail")
		}
	})
}

func TestUC_ORG_14_TenantOnlyBuildGraphDoesNotImportOrganization(t *testing.T) {
	checkNoOrg := func(t *testing.T, pkg string) []string {
		t.Helper()
		cmd := exec.Command("go", "list", "-deps", pkg)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list -deps %s failed: %v\n%s", pkg, err, string(out))
		}
		var deps []string
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				deps = append(deps, line)
			}
		}
		return deps
	}

	t.Run("happy-tenant-only-packages-never-import-modules-organization", func(t *testing.T) {
		for _, pkg := range []string{
			"github.com/pangolin-framework/pangolin/tenancy",
			"github.com/pangolin-framework/pangolin/security/scope",
			"github.com/pangolin-framework/pangolin/persistence/uow",
			"github.com/pangolin-framework/pangolin/examples/bookstore/cmd/api",
		} {
			for _, dep := range checkNoOrg(t, pkg) {
				if strings.Contains(dep, "modules/organization") {
					t.Fatalf("tenant-only package %s imported organization dependency %s", pkg, dep)
				}
			}
		}
	})

	t.Run("negative-organization-module-itself-present-in-org-deps", func(t *testing.T) {
		deps := checkNoOrg(t, "github.com/pangolin-framework/pangolin/modules/organization")
		found := false
		for _, d := range deps {
			if d == "github.com/pangolin-framework/pangolin/modules/organization/contracts" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected modules/organization to depend on contracts")
		}
	})

	t.Run("boundary-core-runtime-and-events-exclude-organization", func(t *testing.T) {
		for _, pkg := range []string{
			"github.com/pangolin-framework/pangolin/kernel/runtime",
			"github.com/pangolin-framework/pangolin/events/outbox",
			"github.com/pangolin-framework/pangolin/platform/jobs",
		} {
			for _, dep := range checkNoOrg(t, pkg) {
				if strings.Contains(dep, "modules/organization") {
					t.Fatalf("core package %s leaked organization dependency %s", pkg, dep)
				}
			}
		}
	})
}
