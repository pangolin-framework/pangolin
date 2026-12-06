package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	htransport "github.com/pangolin-framework/pangolin/transport/http"
)

type createOrderReq struct {
	Item   string `json:"item"`
	Amount int    `json:"amount"`
}

func (r createOrderReq) Validate() error {
	if strings.TrimSpace(r.Item) == "" || r.Amount <= 0 {
		return errors.New("item and positive amount required")
	}
	return nil
}

type createOrderRes struct {
	Seq  int64  `json:"seq"`
	Item string `json:"item"`
}

func newHTTPTestStack(t *testing.T, env *ucharness.Env, maxBody int64, credExt htransport.CredentialExtractor, res uow.Resource) (*htransport.Endpoints, uow.UnitOfWorkManager, *ucharness.Actors, policy.Authorizer, *atomic.Bool, *atomic.Int64) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
		ucharness.IdempotencyMigration(env.Engine),
	)
	if res == nil {
		res = env.Resource
	}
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

	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
		b.AddGroup(policy.PermissionGroup{Name: "orders", DisplayName: "Orders"})
		b.Add(policy.PermissionDefinition{Code: "orders.create", Group: "orders"})
		b.Add(policy.PermissionDefinition{Code: "orders.read", Group: "orders"})
		return nil
	}))
	if err != nil {
		t.Fatalf("policy.NewRegistry: %v", err)
	}
	store := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: store, Registry: reg}
	alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	aliceKey := policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"})
	_ = store.SetGrant(context.Background(), policy.Grant{
		Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: "orders.create", Decision: policy.Allow,
	})
	_ = store.SetGrant(context.Background(), policy.Grant{
		Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: "orders.read", Decision: policy.Allow,
	})

	var tenantDeny atomic.Bool
	var rejectedCount atomic.Int64

	cfg := htransport.EndpointConfig{
		Timeout:      3 * time.Second,
		MaxBodyBytes: maxBody,
		Manager:      mgr,
		Credentials:  credExt,
		AuthenticateCredential: func(ctx context.Context, c identity.Credential) (context.Context, error) {
			if c.Value == "alice-token" || c.Value == "alice-cookie" {
				return actors.Pipeline.AuthenticateCredential(ctx, identity.Credential{
					Kind:  "uc-test-actor",
					Value: `{"principal_id":"alice","principal_kind":"user","tenant":"t-alpha"}`,
				})
			}
			if c.Value == "bob-token" {
				return actors.Pipeline.AuthenticateCredential(ctx, identity.Credential{
					Kind:  "uc-test-actor",
					Value: `{"principal_id":"bob","principal_kind":"user","tenant":"t-alpha"}`,
				})
			}
			return nil, identity.ErrUnauthenticated
		},
		ResolveTenant: func(ctx context.Context, r *http.Request) (context.Context, error) {
			if tenantDeny.Load() {
				return nil, scope.ErrDenied
			}
			hint := r.Header.Get("X-Tenant-ID")
			return actors.Resolver.Resolve(ctx, hint, "")
		},
		ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			_, tid, ok := tenancy.Identity(ctx)
			if !ok {
				return nil, scope.ErrDenied
			}
			return actors.Registry.Bind(ctx, scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
		},
		Authorize: func(ctx context.Context, perm string) error {
			return policy.Require(ctx, authz, perm, nil)
		},
		Rejected: func(context.Context, error) {
			rejectedCount.Add(1)
		},
	}
	ep, err := htransport.NewEndpoints(cfg)
	if err != nil {
		t.Fatalf("NewEndpoints: %v", err)
	}
	return ep, mgr, actors, authz, &tenantDeny, &rejectedCount
}

func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) (htransport.Problem, string) {
	t.Helper()
	raw := rec.Body.String()
	var p htransport.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("unmarshal problem (%s): %v", raw, err)
	}
	return p, raw
}

func TestUC_HTTP_01_CommandEndpointSequenceAndPostCommit2xx(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ep, _, actors, _, tenantDeny, rejectedCount := newHTTPTestStack(t, env, 64, nil, nil)
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "bob", Kind: "user"}, 1)

		seqStore := sequence.NewStore(env.Dialect)
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")
		var handlerCalls atomic.Int64
		var insideUOWReadOnly bool

		h, err := htransport.CommandEndpoint(ep, func(ctx context.Context, in htransport.Input[createOrderReq]) (createOrderRes, error) {
			handlerCalls.Add(1)
			u, ok := uow.Current(ctx)
			insideUOWReadOnly = !ok || u.Options().Mode != uow.ReadWrite
			n, err := seqStore.Next(ctx, "http-01", "2026")
			if err != nil {
				return createOrderRes{}, err
			}
			return createOrderRes{Seq: n, Item: in.Body.Item}, nil
		}, htransport.WithPermission("orders.create"), htransport.WithStatus(http.StatusCreated))
		if err != nil {
			t.Fatalf("CommandEndpoint: %v", err)
		}

		t.Run("happy-authenticated-authorized-commits-before-201-response", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"item":"book","amount":2}`))
			req.Header.Set("Authorization", "Bearer alice-token")
			req.Header.Set("X-Tenant-ID", "t-alpha")
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusCreated {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			if insideUOWReadOnly {
				t.Fatal("expected ReadWrite UOW inside CommandEndpoint")
			}
			var res createOrderRes
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.Seq != 1 || res.Item != "book" {
				t.Fatalf("unexpected response: %s (%v)", rec.Body.String(), err)
			}
			if env.Observer.Count(t, seqTbl, "name='http-01' AND value=1") != 1 {
				t.Fatal("sequence not committed in DB")
			}
		})

		t.Run("negative-auth-401-before-decode-tenant-fail-and-missing-perm-403-and-body-413", func(t *testing.T) {
			beforeCalls := handlerCalls.Load()
			// 1. Auth fails before body decoding (even with invalid JSON and oversized body).
			req401 := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(strings.Repeat("{", 128)))
			req401.Header.Set("Authorization", "Bearer bad-token")
			rec401 := httptest.NewRecorder()
			h.ServeHTTP(rec401, req401)
			if rec401.Code != http.StatusUnauthorized || handlerCalls.Load() != beforeCalls {
				t.Fatalf("401 check status=%d calls=%d", rec401.Code, handlerCalls.Load())
			}

			// 2. Tenant resolution failure blocks before handler/UOW.
			tenantDeny.Store(true)
			reqTen := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"item":"pen","amount":1}`))
			reqTen.Header.Set("Authorization", "Bearer alice-token")
			reqTen.Header.Set("X-Tenant-ID", "t-alpha")
			recTen := httptest.NewRecorder()
			h.ServeHTTP(recTen, reqTen)
			tenantDeny.Store(false)
			if recTen.Code < 400 || recTen.Code >= 500 || handlerCalls.Load() != beforeCalls {
				t.Fatalf("tenant fail status=%d calls=%d", recTen.Code, handlerCalls.Load())
			}

			// 3. Missing permission -> 403 problem+json and Rejected hook called.
			prevRej := rejectedCount.Load()
			req403 := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"item":"pen","amount":1}`))
			req403.Header.Set("Authorization", "Bearer bob-token")
			req403.Header.Set("X-Tenant-ID", "t-alpha")
			rec403 := httptest.NewRecorder()
			h.ServeHTTP(rec403, req403)
			if rec403.Code != http.StatusForbidden || rejectedCount.Load() <= prevRej || handlerCalls.Load() != beforeCalls {
				t.Fatalf("403 check status=%d rej=%d calls=%d", rec403.Code, rejectedCount.Load(), handlerCalls.Load())
			}

			// 4. Oversized body -> 413 before handler.
			req413 := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"item":"`+strings.Repeat("x", 100)+`","amount":1}`))
			req413.Header.Set("Authorization", "Bearer alice-token")
			req413.Header.Set("X-Tenant-ID", "t-alpha")
			rec413 := httptest.NewRecorder()
			h.ServeHTTP(rec413, req413)
			if rec413.Code != http.StatusRequestEntityTooLarge || handlerCalls.Load() != beforeCalls {
				t.Fatalf("413 check status=%d calls=%d", rec413.Code, handlerCalls.Load())
			}
		})

		t.Run("boundary-invalid-json-unknown-field-and-validation-return-400-or-422-problem+json", func(t *testing.T) {
			beforeCalls := handlerCalls.Load()
			// Unknown field (strict JSON) -> 400 problem+json.
			reqUnk := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"item":"book","amount":1,"extra":true}`))
			reqUnk.Header.Set("Authorization", "Bearer alice-token")
			reqUnk.Header.Set("X-Tenant-ID", "t-alpha")
			recUnk := httptest.NewRecorder()
			h.ServeHTTP(recUnk, reqUnk)
			pUnk, _ := decodeProblem(t, recUnk)
			if recUnk.Code != http.StatusBadRequest || !strings.Contains(recUnk.Header().Get("Content-Type"), "application/problem+json") || pUnk.Code == "" {
				t.Fatalf("unknown field: status=%d ct=%q problem=%+v", recUnk.Code, recUnk.Header().Get("Content-Type"), pUnk)
			}

			// Validation failure -> 400 or 422 problem+json, handler not executed, zero DB side effect.
			reqVal := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"item":"","amount":0}`))
			reqVal.Header.Set("Authorization", "Bearer alice-token")
			reqVal.Header.Set("X-Tenant-ID", "t-alpha")
			recVal := httptest.NewRecorder()
			h.ServeHTTP(recVal, reqVal)
			pVal, _ := decodeProblem(t, recVal)
			if (recVal.Code != http.StatusBadRequest && recVal.Code != http.StatusUnprocessableEntity) || pVal.Code == "" || handlerCalls.Load() != beforeCalls {
				t.Fatalf("validation fail: status=%d problem=%+v calls=%d", recVal.Code, pVal, handlerCalls.Load())
			}
			// Sequence must still be 1 (no extra allocations).
			if env.Observer.Count(t, seqTbl, "name='http-01' AND value=1") != 1 {
				t.Fatal("failed validation altered sequence")
			}
		})
	})
}

func TestUC_HTTP_02_CommitFailureRollbackAndCommitUnknownNeverReturn2xx(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		faultRes := ucharness.NewFaultResource(env.Resource)
		ep, _, actors, _, _, _ := newHTTPTestStack(t, env, 1024, nil, faultRes)
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)
		seqStore := sequence.NewStore(env.Dialect)
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

		var failHandler atomic.Bool
		h, err := htransport.CommandEndpoint(ep, func(ctx context.Context, in htransport.Input[createOrderReq]) (createOrderRes, error) {
			n, err := seqStore.Next(ctx, "http-02", "2026")
			if err != nil {
				return createOrderRes{}, err
			}
			if failHandler.Load() {
				return createOrderRes{}, errors.New("business-abort")
			}
			return createOrderRes{Seq: n, Item: in.Body.Item}, nil
		}, htransport.WithPermission("orders.create"))
		if err != nil {
			t.Fatalf("CommandEndpoint: %v", err)
		}

		sendReq := func() *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"item":"widget","amount":1}`))
			req.Header.Set("Authorization", "Bearer alice-token")
			req.Header.Set("X-Tenant-ID", "t-alpha")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec
		}

		t.Run("negative-handler-rollback-returns-non-2xx-and-zero-db-residue", func(t *testing.T) {
			failHandler.Store(true)
			rec := sendReq()
			failHandler.Store(false)
			p, _ := decodeProblem(t, rec)
			if rec.Code >= 200 && rec.Code < 300 || p.Code == "" {
				t.Fatalf("rollback returned status=%d problem=%+v", rec.Code, p)
			}
			if env.Observer.Count(t, seqTbl, "name='http-02'") != 0 {
				t.Fatal("rolled back request left DB row")
			}
		})

		t.Run("negative-commit-failure-returns-non-2xx-and-zero-db-residue", func(t *testing.T) {
			faultRes.InjectCommitErr(errors.New("io-commit-error"))
			rec := sendReq()
			faultRes.InjectCommitErr(nil)
			p, _ := decodeProblem(t, rec)
			if rec.Code >= 200 && rec.Code < 300 || p.Code == "" {
				t.Fatalf("commit fail returned status=%d problem=%+v", rec.Code, p)
			}
			if env.Observer.Count(t, seqTbl, "name='http-02'") != 0 {
				t.Fatal("failed commit left DB row")
			}
		})

		t.Run("boundary-commit-unknown-returns-identifiable-UOW_COMMIT_UNKNOWN-code", func(t *testing.T) {
			faultRes.InjectCommitUnknown(true)
			rec := sendReq()
			faultRes.InjectCommitUnknown(false)
			p, raw := decodeProblem(t, rec)
			if rec.Code >= 200 && rec.Code < 300 {
				t.Fatalf("CommitUnknown must NEVER return 2xx, got %d (%s)", rec.Code, raw)
			}
			if p.Code != "UOW_COMMIT_UNKNOWN" {
				t.Fatalf("CommitUnknown Problem.Code = %q, want UOW_COMMIT_UNKNOWN (raw=%s)", p.Code, raw)
			}
		})
	})
}

func TestUC_HTTP_03_QueryEndpointIsAlwaysReadOnly(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ep, _, actors, _, _, _ := newHTTPTestStack(t, env, 1024, nil, nil)
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "bob", Kind: "user"}, 1)
		seqStore := sequence.NewStore(env.Dialect)

		var seenMode = uow.ReadWrite
		var nextCalls atomic.Int64
		var forceIllegalWrite atomic.Bool
		qh, err := htransport.QueryEndpoint(ep, func(ctx context.Context, _ htransport.QueryInput) (map[string]any, error) {
			nextCalls.Add(1)
			u, ok := uow.Current(ctx)
			if !ok {
				return nil, errors.New("missing UOW")
			}
			seenMode = u.Options().Mode
			if forceIllegalWrite.Load() {
				if _, werr := seqStore.Next(ctx, "illegal-query-write", "2026"); werr != nil {
					return nil, werr
				}
			}
			return map[string]any{"readOnly": seenMode == uow.ReadOnly}, nil
		}, htransport.WithPermission("orders.read"))
		if err != nil {
			t.Fatalf("QueryEndpoint: %v", err)
		}

		t.Run("happy-query-runs-in-readonly-uow-and-blocks-writes", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/orders", nil)
			req.Header.Set("Authorization", "Bearer alice-token")
			req.Header.Set("X-Tenant-ID", "t-alpha")
			rec := httptest.NewRecorder()
			qh.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || seenMode != uow.ReadOnly {
				t.Fatalf("status=%d mode=%v body=%s", rec.Code, seenMode, rec.Body.String())
			}

			// Attempt write inside QueryEndpoint -> rejected & zero DB rows!
			forceIllegalWrite.Store(true)
			reqW := httptest.NewRequest(http.MethodGet, "/orders", nil)
			reqW.Header.Set("Authorization", "Bearer alice-token")
			reqW.Header.Set("X-Tenant-ID", "t-alpha")
			recW := httptest.NewRecorder()
			qh.ServeHTTP(recW, reqW)
			forceIllegalWrite.Store(false)
			if recW.Code < 400 || env.Observer.Count(t, env.Observer.Table("pangolin_sequence", "sequences"), "name='illegal-query-write'") != 0 {
				t.Fatalf("illegal write in QueryEndpoint status=%d body=%s", recW.Code, recW.Body.String())
			}
		})

		t.Run("negative-missing-permission-returns-403", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/orders", nil)
			req.Header.Set("Authorization", "Bearer bob-token")
			req.Header.Set("X-Tenant-ID", "t-alpha")
			rec := httptest.NewRecorder()
			qh.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status=%d, want 403", rec.Code)
			}
		})

		t.Run("boundary-unauthenticated-returns-401", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/orders", nil)
			req.Header.Set("X-Tenant-ID", "t-alpha")
			rec := httptest.NewRecorder()
			qh.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status=%d, want 401", rec.Code)
			}
		})
	})
}

func TestUC_HTTP_04_IdempotencyHeaderRequiredAndReplay(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ep, _, actors, _, _, _ := newHTTPTestStack(t, env, 1024, nil, nil)
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)

		idemSvc, err := idempotency.New(idempotency.Config{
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

		seqStore := sequence.NewStore(env.Dialect)
		var execCount atomic.Int64
		h, err := htransport.CommandEndpoint(ep, func(ctx context.Context, in htransport.Input[createOrderReq]) (createOrderRes, error) {
			rawReq, _ := json.Marshal(in.Body)
			rawRes, _, err := idemSvc.Execute(ctx, "orders.create", in.IdempotencyKey, rawReq, func(work context.Context) ([]byte, error) {
				execCount.Add(1)
				n, err := seqStore.Next(work, "http-04", "2026")
				if err != nil {
					return nil, err
				}
				return json.Marshal(createOrderRes{Seq: n, Item: in.Body.Item})
			})
			if errors.Is(err, idempotency.ErrConflict) {
				return createOrderRes{}, htransport.NewProblemError(http.StatusConflict, "IDEMPOTENCY_CONFLICT", err)
			}
			if err != nil {
				return createOrderRes{}, err
			}
			var res createOrderRes
			_ = json.Unmarshal(rawRes, &res)
			return res, nil
		}, htransport.WithPermission("orders.create"), htransport.WithIdempotencyHeader("Idempotency-Key", true))
		if err != nil {
			t.Fatalf("CommandEndpoint: %v", err)
		}

		post := func(key, body string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer alice-token")
			req.Header.Set("X-Tenant-ID", "t-alpha")
			if key != "" {
				req.Header.Set("Idempotency-Key", key)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec
		}

		t.Run("negative-missing-required-idempotency-header-returns-400-before-uow", func(t *testing.T) {
			rec := post("", `{"item":"book","amount":1}`)
			p, _ := decodeProblem(t, rec)
			if rec.Code != http.StatusBadRequest || p.Code != "MALFORMED_REQUEST" || execCount.Load() != 0 {
				t.Fatalf("status=%d problem=%+v exec=%d", rec.Code, p, execCount.Load())
			}
		})

		t.Run("happy-replay-with-same-key-returns-original-result-without-reexec", func(t *testing.T) {
			r1 := post("key-http-1", `{"item":"book","amount":1}`)
			r2 := post("key-http-1", `{"item":"book","amount":1}`)
			if r1.Code != http.StatusOK || r2.Code != http.StatusOK {
				t.Fatalf("r1=%d (%s), r2=%d (%s)", r1.Code, r1.Body.String(), r2.Code, r2.Body.String())
			}
			if execCount.Load() != 1 || r1.Body.String() != r2.Body.String() {
				t.Fatalf("execCount=%d r1=%s r2=%s", execCount.Load(), r1.Body.String(), r2.Body.String())
			}
		})

		t.Run("boundary-same-key-different-body-returns-409-conflict", func(t *testing.T) {
			r3 := post("key-http-1", `{"item":"laptop","amount":9}`)
			p, _ := decodeProblem(t, r3)
			if r3.Code != http.StatusConflict || p.Code != "IDEMPOTENCY_CONFLICT" {
				t.Fatalf("status=%d problem=%+v", r3.Code, p)
			}
		})
	})
}

func TestUC_HTTP_05_ProblemJSONNeverLeaksDSNOrSQLOrStackTrace(t *testing.T) {
	sensitiveErr := fmt.Errorf("pq: relation \"secret_tbl\" failed at SELECT * FROM users WHERE pw='s3cr3t' dsn=postgres://admin:topsecret@10.0.0.5:5432/prod goroutine 42 [running]: /app/internal/secret.go:99")

	t.Run("negative-internal-sql-and-dsn-error-is-redacted-in-problem-json", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/leak-test", nil)
		rec := httptest.NewRecorder()
		htransport.WriteError(rec, req, sensitiveErr)

		_, raw := decodeProblem(t, rec)
		for _, forbidden := range []string{"postgres://", "topsecret", "SELECT", "users", "goroutine", "secret.go", "secret_tbl", "s3cr3t"} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("Problem JSON leaked %q: %s", forbidden, raw)
			}
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status=%d, want 500", rec.Code)
		}
	})

	t.Run("happy-problem-error-exposes-safe-code-without-cause-leak", func(t *testing.T) {
		wrapped := htransport.NewProblemError(http.StatusConflict, "ORDER_ALREADY_PAID", sensitiveErr)
		req := httptest.NewRequest(http.MethodPost, "/pay", nil)
		rec := httptest.NewRecorder()
		htransport.WriteError(rec, req, wrapped)

		p, raw := decodeProblem(t, rec)
		if rec.Code != http.StatusConflict || p.Code != "ORDER_ALREADY_PAID" {
			t.Fatalf("status=%d problem=%+v", rec.Code, p)
		}
		if strings.Contains(raw, "postgres://") || strings.Contains(raw, "SELECT") || strings.Contains(raw, "secret.go") {
			t.Fatalf("ProblemError leaked cause: %s", raw)
		}
	})

	t.Run("boundary-out-of-range-status-and-empty-code-fail-closed", func(t *testing.T) {
		bad := htransport.NewProblemError(200, "   ", sensitiveErr)
		req := httptest.NewRequest(http.MethodGet, "/edge", nil)
		rec := httptest.NewRecorder()
		htransport.WriteError(rec, req, bad)
		p, _ := decodeProblem(t, rec)
		if rec.Code != http.StatusInternalServerError || p.Code != "INTERNAL" {
			t.Fatalf("status=%d problem=%+v, want 500/INTERNAL", rec.Code, p)
		}
	})
}

func TestUC_HTTP_10_ClientResolverTrustedProxyVsSpoofedXFF(t *testing.T) {
	resolver, err := htransport.NewClientResolver(
		[]string{"10.0.0.0/8", "127.0.0.1/32"},
		htransport.WithTrustForwardedProto(true),
		htransport.WithTrustForwardedHost(true),
	)
	if err != nil {
		t.Fatalf("NewClientResolver: %v", err)
	}

	var seen htransport.ClientInfo
	mw := htransport.ClientMiddleware(resolver)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = htransport.ClientFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	t.Run("happy-trusted-proxy-honors-xff-and-forwarded-proto", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://internal.local/test", nil)
		req.RemoteAddr = "10.1.2.3:54321"
		req.Header.Set("X-Forwarded-For", "203.0.113.50, 10.1.2.1")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", "api.example.com")
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)

		if !seen.Trusted || seen.IP.String() != "203.0.113.50" || seen.Scheme != "https" || seen.Host != "api.example.com" {
			t.Fatalf("unexpected trusted ClientInfo: %+v", seen)
		}
	})

	t.Run("negative-untrusted-peer-spoofing-xff-is-ignored", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://internal.local/test", nil)
		req.RemoteAddr = "198.51.100.7:12345"
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", "evil.example.com")
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)

		if seen.Trusted || seen.IP.String() != "198.51.100.7" || seen.Scheme != "http" || seen.Host == "evil.example.com" {
			t.Fatalf("untrusted peer spoofed ClientInfo: %+v", seen)
		}
	})

	t.Run("boundary-invalid-proxy-cidr-rejected-at-construction", func(t *testing.T) {
		if _, err := htransport.NewClientResolver([]string{"not-a-cidr"}); !errors.Is(err, htransport.ErrInvalidProxyConfig) {
			t.Fatalf("err = %v, want ErrInvalidProxyConfig", err)
		}
	})
}

func TestUC_HTTP_12_AmbiguousBearerAndCookieRejected(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		credExt := htransport.OneCredential(
			htransport.BearerCredentials(),
			htransport.CookieCredentials("sid"),
		)
		ep, _, actors, _, _, _ := newHTTPTestStack(t, env, 1024, credExt, nil)
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)

		var handlerCalls atomic.Int64
		qh, err := htransport.QueryEndpoint(ep, func(context.Context, htransport.QueryInput) (map[string]string, error) {
			handlerCalls.Add(1)
			return map[string]string{"ok": "yes"}, nil
		}, htransport.WithPermission("orders.read"))
		if err != nil {
			t.Fatalf("QueryEndpoint: %v", err)
		}

		t.Run("negative-both-bearer-and-cookie-returns-AMBIGUOUS_CREDENTIAL", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/orders", nil)
			req.Header.Set("Authorization", "Bearer alice-token")
			req.AddCookie(&http.Cookie{Name: "sid", Value: "alice-cookie"})
			req.Header.Set("X-Tenant-ID", "t-alpha")
			rec := httptest.NewRecorder()
			qh.ServeHTTP(rec, req)

			p, raw := decodeProblem(t, rec)
			if rec.Code != http.StatusBadRequest || p.Code != "AMBIGUOUS_CREDENTIAL" || handlerCalls.Load() != 0 {
				t.Fatalf("status=%d problem=%+v calls=%d raw=%s", rec.Code, p, handlerCalls.Load(), raw)
			}
		})

		t.Run("happy-single-bearer-succeeds", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/orders", nil)
			req.Header.Set("Authorization", "Bearer alice-token")
			req.Header.Set("X-Tenant-ID", "t-alpha")
			rec := httptest.NewRecorder()
			qh.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || handlerCalls.Load() != 1 {
				t.Fatalf("status=%d calls=%d body=%s", rec.Code, handlerCalls.Load(), rec.Body.String())
			}
		})

		t.Run("boundary-cookie-on-unsafe-POST-rejected-by-CookieCredentials", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/orders", bytes.NewReader([]byte("{}")))
			req.AddCookie(&http.Cookie{Name: "sid", Value: "alice-cookie"})
			if _, ok, err := credExt(req); ok || !errors.Is(err, htransport.ErrCookieUnsafeMethod) {
				t.Fatalf("CookieCredentials POST = (%v, %v), want ErrCookieUnsafeMethod", ok, err)
			}
		})
	})
}

var _ = database.SQLiteDialect
var _ = i18n.NormalizeLocale
