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
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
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

// Regression(UC-AUD-03): audit.Manager.VerifyChain detects tampering in ChainReport and returns audit.ErrTampered.
func TestUC_AUD_03_ConcurrentHashChainAndTamperDetection(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.AuditChainMigration(env.Engine),
		)
		clk := ucharness.NewDefaultClock()
		mgr, err := audit.NewManager(env.AppDB, env.Dialect, audit.WithHashChain(true), audit.WithManagerClock(clk))
		// Tenant-wide chain verification and archival run as the worker role: the
		// app role sees only its exact scope, and UPDATE/DELETE on the chain is revoked.
		chain, chainErr := audit.NewManager(env.WorkerDB, env.Dialect, audit.WithHashChain(true), audit.WithManagerClock(clk))
		if chainErr != nil {
			t.Fatalf("audit.NewManager(worker): %v", chainErr)
		}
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
			rep, err := chain.VerifyChain(ctx, "t-alpha")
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

			tamperedRep, tamperedErr = chain.VerifyChain(ctx, "t-alpha")
			if tamperedRep.Valid || tamperedRep.BrokenAtSeq != 3 || tamperedRep.Reason == "" {
				t.Fatalf("VerifyChain report = %+v, want Valid=false BrokenAtSeq=3 and non-empty Reason", tamperedRep)
			}
		})

		// Regression(UC-AUD-03): VerifyChain returns ErrTampered alongside ChainReport{Valid: false}.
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
			rep, err := chain.VerifyChain(betaCtx, "t-beta")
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
	mgr, _ := audit.NewManager(env.AppDB, env.Dialect, audit.WithHashChain(true), audit.WithManagerClock(clk))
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

type memArchiveSink struct {
	blobs map[string][]byte
}

func (s *memArchiveSink) Write(_ context.Context, id string, data []byte) error {
	if s.blobs == nil {
		s.blobs = map[string][]byte{}
	}
	s.blobs[id] = append([]byte(nil), data...)
	return nil
}
func (s *memArchiveSink) Read(_ context.Context, id string) ([]byte, error) {
	b, ok := s.blobs[id]
	if !ok {
		return nil, errors.New("archive not found")
	}
	return append([]byte(nil), b...), nil
}

func TestUC_AUD_04_ArchiveBeforePreservesContinuousChainVerification(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.AuditChainMigration(env.Engine),
		)
		clk := ucharness.NewClock(time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC))
		mgr, err := audit.NewManager(env.AppDB, env.Dialect, audit.WithHashChain(true), audit.WithManagerClock(clk))
		// Tenant-wide chain verification and archival run as the worker role: the
		// app role sees only its exact scope, and UPDATE/DELETE on the chain is revoked.
		chain, chainErr := audit.NewManager(env.WorkerDB, env.Dialect, audit.WithHashChain(true), audit.WithManagerClock(clk))
		if chainErr != nil {
			t.Fatalf("audit.NewManager(worker): %v", chainErr)
		}
		if err != nil {
			t.Fatalf("audit.NewManager: %v", err)
		}
		actors := ucharness.NewActors(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		for i := 1; i <= 3; i++ {
			if _, err := mgr.Record(alphaCtx, audit.Record{
				Action: "doc.edit", Resource: fmt.Sprintf("doc-%d", i), Result: "ok", Trace: "tr",
			}); err != nil {
				t.Fatalf("Record old %d: %v", i, err)
			}
			clk.Advance(time.Minute)
		}
		cutoff := clk.Now()
		clk.Advance(time.Minute)
		for i := 4; i <= 5; i++ {
			if _, err := mgr.Record(alphaCtx, audit.Record{
				Action: "doc.edit", Resource: fmt.Sprintf("doc-%d", i), Result: "ok", Trace: "tr",
			}); err != nil {
				t.Fatalf("Record new %d: %v", i, err)
			}
			clk.Advance(time.Minute)
		}
		_, _ = mgr.Record(betaCtx, audit.Record{Action: "beta.keep", Resource: "b1", Result: "ok", Trace: "tb"})

		t.Run("happy-archive-before-deletes-prefix-writes-boundary-and-chain-stays-valid", func(t *testing.T) {
			sink := &memArchiveSink{}
			res, err := chain.ArchiveBefore(context.Background(), "t-alpha", cutoff, sink)
			if err != nil {
				t.Fatalf("ArchiveBefore: %v", err)
			}
			if res.ArchivedCount != 3 || res.FirstSeq != 1 || res.LastSeq != 3 || len(sink.blobs[res.ArchiveID]) == 0 {
				t.Fatalf("ArchiveResult = %+v", res)
			}
			rep, err := chain.VerifyChain(context.Background(), "t-alpha")
			if err != nil || !rep.Valid {
				t.Fatalf("VerifyChain after ArchiveBefore = (%+v, %v), want Valid=true", rep, err)
			}
			// Beta tenant rows remain untouched.
			betaPage, err := mgr.Query(betaCtx, audit.QueryFilter{Limit: 10})
			if err != nil || betaPage.Total != 1 {
				t.Fatalf("beta records affected: (%+v, %v)", betaPage, err)
			}
		})

		t.Run("negative-nil-sink-or-future-zero-match-rejected-or-noop", func(t *testing.T) {
			if _, err := chain.ArchiveBefore(context.Background(), "t-alpha", cutoff, nil); !errors.Is(err, audit.ErrInvalid) {
				t.Fatalf("nil sink err = %v, want ErrInvalid", err)
			}
			noopRes, err := chain.ArchiveBefore(context.Background(), "t-alpha", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), &memArchiveSink{})
			if err != nil || noopRes.ArchivedCount != 0 {
				t.Fatalf("ancient cutoff = (%+v, %v), want count=0", noopRes, err)
			}
		})

		t.Run("boundary-invalid-empty-tenant-rejected", func(t *testing.T) {
			if _, err := chain.ArchiveBefore(context.Background(), "", cutoff, &memArchiveSink{}); !errors.Is(err, audit.ErrInvalid) {
				t.Fatalf("empty tenant err = %v, want ErrInvalid", err)
			}
			_ = database.EngineSQLite
		})
	})
}

func TestUC_AUD_06_TokenAndPasswordFieldsExcludedAndRejected(t *testing.T) {
	var buf bytes.Buffer
	secLog, err := audit.NewSecurityLog(&buf)
	if err != nil {
		t.Fatalf("NewSecurityLog: %v", err)
	}
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("happy-audit-entry-and-stored-record-schema-contain-no-token-or-password-fields", func(t *testing.T) {
		buf.Reset()
		if err := secLog.Write(ctx, audit.Record{
			Action: "auth.login", Resource: "session.main", Result: "ok", Trace: "tr-1",
		}); err != nil {
			t.Fatalf("SecurityLog.Write: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
			t.Fatalf("Unmarshal security log: %v", err)
		}
		recMap, _ := m["record"].(map[string]any)
		for _, forbidden := range []string{"token", "password", "secret", "authorization", "payload"} {
			if _, ok := recMap[forbidden]; ok {
				t.Fatalf("audit Record JSON contains forbidden field %q", forbidden)
			}
		}
	})

	t.Run("negative-raw-bearer-token-or-password-kv-rejected-with-ErrInvalid", func(t *testing.T) {
		for _, bad := range []audit.Record{
			{Action: "auth.login", Resource: "Bearer eyJhbGciOiJSUzI1NiJ9.secret", Result: "ok", Trace: "t1"},
			{Action: "auth.login", Resource: "password=super-secret-pw", Result: "ok", Trace: "t1"},
			{Action: "auth.login", Resource: "https://admin:pw@db.local", Result: "ok", Trace: "t1"},
		} {
			if err := secLog.Write(ctx, bad); !errors.Is(err, audit.ErrInvalid) {
				t.Fatalf("SecurityLog.Write(%+v) err = %v, want ErrInvalid", bad, err)
			}
		}
	})

	t.Run("boundary-nil-writer-rejected-on-NewSecurityLog", func(t *testing.T) {
		if _, err := audit.NewSecurityLog(nil); !errors.Is(err, audit.ErrInvalid) {
			t.Fatalf("NewSecurityLog(nil) err = %v, want ErrInvalid", err)
		}
	})
}
