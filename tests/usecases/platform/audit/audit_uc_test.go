package audit_test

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

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	audithttp "github.com/pangolin-framework/pangolin/platform/audit/http"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_AUD_01_RequiredAuditAtomicWithBusinessTransaction(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		rec := audit.NewRecorder(env.Dialect)
		seqStore := sequence.NewStore(env.Dialect)
		audTbl := env.Observer.Table("pangolin_audit", "records")
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-business-and-audit-commit-together", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := seqStore.Next(work, "aud01-ok", "2026"); err != nil {
					return err
				}
				return rec.Record(work, audit.Record{
					Action: "orders.create", Resource: "order:Inv-1", Result: "ok", Trace: "tr-1",
				})
			})
			if err != nil {
				t.Fatalf("Within: %v", err)
			}
			if env.Observer.Count(t, seqTbl, "name='aud01-ok'") != 1 ||
				env.Observer.Count(t, audTbl, "action='orders.create' AND tenant_id='t-alpha'") != 1 {
				t.Fatal("expected both business and audit rows committed")
			}
		})

		t.Run("negative-audit-write-failure-rolls-back-business", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := seqStore.Next(work, "aud01-fail", "2026"); err != nil {
					return err
				}
				// Invalid empty action causes audit failure.
				return rec.Record(work, audit.Record{Action: "", Resource: "order:1", Result: "ok", Trace: "tr-2"})
			})
			if !errors.Is(err, audit.ErrInvalid) {
				t.Fatalf("err = %v, want audit.ErrInvalid", err)
			}
			if env.Observer.Count(t, seqTbl, "name='aud01-fail'") != 0 {
				t.Fatal("audit failure left business write residue")
			}
		})

		t.Run("boundary-business-rollback-also-rolls-back-audit", func(t *testing.T) {
			errBiz := errors.New("biz-abort")
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if err := rec.Record(work, audit.Record{
					Action: "orders.rb", Resource: "order:rb", Result: "ok", Trace: "tr-3",
				}); err != nil {
					return err
				}
				return errBiz
			})
			if !errors.Is(err, errBiz) {
				t.Fatalf("err = %v, want errBiz", err)
			}
			if env.Observer.Count(t, audTbl, "action='orders.rb'") != 0 {
				t.Fatal("business rollback left audit row")
			}
		})
	})
}

func TestUC_AUD_02_SecurityLogSurvivesRollbackAndRedactsSensitiveFields(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "aud_02")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.AuditMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

	var buf bytes.Buffer
	secLog, err := audit.NewSecurityLog(&buf)
	if err != nil {
		t.Fatalf("NewSecurityLog: %v", err)
	}

	t.Run("happy-denied-op-writes-security-log-unaffected-by-db-rollback", func(t *testing.T) {
		buf.Reset()
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _ = seqStore.Next(work, "sec-log-rb", "2026")
			_ = secLog.Write(work, audit.Record{
				Action: "auth.access.denied", Resource: "order:Inv-1", Result: "denied", Trace: "tr-sec-1",
			})
			return errors.New("denied-rollback")
		})
		if env.Observer.Count(t, seqTbl, "name='sec-log-rb'") != 0 {
			t.Fatal("DB should have rolled back")
		}
		var entry audit.Entry
		if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
			t.Fatalf("decode SecurityLog JSON: %v (raw=%q)", err, buf.String())
		}
		if entry.Record.Action != "auth.access.denied" || entry.Scope.TenantID != "t-alpha" {
			t.Fatalf("unexpected SecurityLog entry: %+v", entry)
		}
	})

	t.Run("negative-raw-secret-or-token-chars-rejected-by-record-validation", func(t *testing.T) {
		// Record structurally rejects spaces/Bearer tokens/SQL strings via identifier regex.
		if err := secLog.Write(ctx, audit.Record{
			Action: "Bearer secret-tok-123", Resource: "r:1", Result: "denied", Trace: "tr-1",
		}); !errors.Is(err, audit.ErrInvalid) {
			t.Fatalf("raw token in Record err = %v, want ErrInvalid", err)
		}
	})

	t.Run("boundary-security-log-with-nil-writer-rejected", func(t *testing.T) {
		if _, err := audit.NewSecurityLog(nil); !errors.Is(err, audit.ErrInvalid) {
			t.Fatalf("NewSecurityLog(nil) err = %v, want ErrInvalid", err)
		}
	})
}

// DEFECT(UC-AUD-03): audit.Manager.VerifyChain detects tampering in ChainReport (Valid=false, BrokenAtSeq=3) but returns nil error instead of audit.ErrTampered.
func TestUC_AUD_03_ConcurrentHashChainAndTamperDetection(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.AuditChainMigration(env.Engine),
		)
		clk := ucharness.NewDefaultClock()
		mgr, err := audit.NewManager(env.DB, env.Dialect, audit.WithHashChain(true), audit.WithManagerClock(clk.Now))
		if err != nil {
			t.Fatalf("audit.NewManager: %v", err)
		}
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		t.Run("happy-8-concurrent-records-verify-chain-passes", func(t *testing.T) {
			errs := ucharness.RunBarrier(8, func(idx int) error {
				_, err := mgr.Record(ctx, audit.Record{
					Action:   fmt.Sprintf("item.op.%d", idx),
					Resource: fmt.Sprintf("item:%d", idx),
					Result:   "ok",
					Trace:    fmt.Sprintf("tr-%d", idx),
				})
				return err
			})
			if len(errs) > 0 {
				t.Fatalf("concurrent Record errors: %v", errs)
			}
			rep, err := mgr.VerifyChain(ctx, "t-alpha")
			if err != nil || !rep.Valid || rep.VerifiedCount != 8 {
				t.Fatalf("VerifyChain = (%+v, %v), want Valid=true VerifiedCount=8", rep, err)
			}
		})

		var tamperedRep audit.ChainReport
		var tamperedErr error
		t.Run("negative-tamper-detected-in-report", func(t *testing.T) {
			linksTbl := env.Observer.Table("pangolin_audit", "chain_links")
			audTbl := env.Observer.Table("pangolin_audit", "records")
			// Find record_id at seq=3 and tamper its action in records table!
			var recID string
			if err := env.Observer.Row(fmt.Sprintf("SELECT record_id FROM %s WHERE tenant_id='t-alpha' AND seq=3", linksTbl)).Scan(&recID); err != nil {
				t.Fatalf("lookup seq=3: %v", err)
			}
			p1 := env.Observer.Placeholder(1)
			env.Observer.Exec(t, fmt.Sprintf("UPDATE %s SET action='TAMPERED' WHERE id=%s", audTbl, p1), recID)

			tamperedRep, tamperedErr = mgr.VerifyChain(ctx, "t-alpha")
			if tamperedRep.Valid || tamperedRep.BrokenAtSeq != 3 || tamperedRep.Reason == "" {
				t.Fatalf("VerifyChain report = %+v, want Valid=false BrokenAtSeq=3 and non-empty Reason", tamperedRep)
			}
		})

		// DEFECT(UC-AUD-03): detection works in ChainReport, but exported ErrTampered sentinel is never returned (dead API / fail-open for errors.Is callers).
		t.Run("negative-tamper-returns-ErrTampered-sentinel", func(t *testing.T) {
			if !errors.Is(tamperedErr, audit.ErrTampered) {
				t.Fatalf("VerifyChain after tamper err = %v, want ErrTampered", tamperedErr)
			}
		})

		t.Run("boundary-other-tenant-chain-remains-valid-and-isolated", func(t *testing.T) {
			betaCtx := actors.AsUser(t, "t-beta", "bob")
			if _, err := mgr.Record(betaCtx, audit.Record{
				Action: "beta.op", Resource: "b:1", Result: "ok", Trace: "tr-b",
			}); err != nil {
				t.Fatalf("beta Record: %v", err)
			}
			rep, err := mgr.VerifyChain(betaCtx, "t-beta")
			if err != nil || !rep.Valid || rep.VerifiedCount != 1 {
				t.Fatalf("beta VerifyChain = (%+v, %v)", rep, err)
			}
		})
	})
}

func TestUC_AUD_05_HTTPQueryExportPermissionsAndTenantIsolation(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "aud_05")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.AuditMigration(env.Engine),
		ucharness.AuditChainMigration(env.Engine),
	)
	clk := ucharness.NewDefaultClock()
	mgr, _ := audit.NewManager(env.DB, env.Dialect, audit.WithHashChain(true), audit.WithManagerClock(clk.Now))
	actors := ucharness.NewActors(t, env)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	betaCtx := actors.AsUser(t, "t-beta", "bob")

	for i := 0; i < 3; i++ {
		_, _ = mgr.Record(alphaCtx, audit.Record{Action: "alpha.ev", Resource: fmt.Sprintf("r:%d", i), Result: "ok", Trace: "ta"})
	}
	_, _ = mgr.Record(betaCtx, audit.Record{Action: "beta.ev", Resource: "r:beta", Result: "ok", Trace: "tb"})

	var allowRead atomic.Bool
	allowRead.Store(true)
	authz := stubAuditAuthz{fn: func(_ context.Context, perm string) error {
		if allowRead.Load() {
			return nil
		}
		return scope.ErrDenied
	}}
	h, err := audithttp.NewHandler(mgr, authz)
	if err != nil {
		t.Fatalf("audithttp.NewHandler: %v", err)
	}

	t.Run("happy-query-pagination-filter-and-tenant-isolation", func(t *testing.T) {
		allowRead.Store(true)
		req := httptest.NewRequest(http.MethodGet, "/audit/records?action=alpha.ev&limit=2&offset=0", nil).WithContext(alphaCtx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /audit/records status=%d body=%s", rec.Code, rec.Body.String())
		}
		var page audit.QueryPage
		_ = json.Unmarshal(rec.Body.Bytes(), &page)
		if len(page.Records) != 2 || page.Total != 3 {
			t.Fatalf("page = (len=%d total=%d), want (2, 3)", len(page.Records), page.Total)
		}
		for _, r := range page.Records {
			if r.TenantID != "t-alpha" || r.Action != "alpha.ev" {
				t.Fatalf("unexpected record leaked: %+v", r)
			}
		}

		// Export JSONL never includes t-beta records.
		expReq := httptest.NewRequest(http.MethodGet, "/audit/export?format=jsonl", nil).WithContext(alphaCtx)
		expRec := httptest.NewRecorder()
		h.ServeHTTP(expRec, expReq)
		if expRec.Code != http.StatusOK || strings.Contains(expRec.Body.String(), "beta.ev") {
			t.Fatalf("export status=%d body=%s", expRec.Code, expRec.Body.String())
		}
	})

	t.Run("negative-missing-audit-records-read-returns-403", func(t *testing.T) {
		allowRead.Store(false)
		req := httptest.NewRequest(http.MethodGet, "/audit/records", nil).WithContext(alphaCtx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("unauthorized GET /audit/records status=%d, want 403", rec.Code)
		}
	})

	t.Run("boundary-invalid-limit-query-param-returns-400", func(t *testing.T) {
		allowRead.Store(true)
		req := httptest.NewRequest(http.MethodGet, "/audit/records?limit=-5", nil).WithContext(alphaCtx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("negative limit status=%d, want 400", rec.Code)
		}
	})
}

type stubAuditAuthz struct {
	fn func(context.Context, string) error
}

func (a stubAuditAuthz) Authorize(ctx context.Context, p string) error { return a.fn(ctx, p) }
