package mysql_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_MY_01_OpenEnforcesClientFoundRowsParseTimeUTC(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.MySQL}, func(t *testing.T, env *ucharness.Env) {
		t.Run("happy-open-forces-parseTime-clientFoundRows-UTC-even-when-dsn-overrides", func(t *testing.T) {
			// Attempt to pass parseTime=false&clientFoundRows=false&loc=America/New_York in DSN.
			badParamsDSN := env.TargetDSN
			if strings.Contains(badParamsDSN, "?") {
				badParamsDSN = badParamsDSN[:strings.IndexByte(badParamsDSN, '?')]
			}
			badParamsDSN += "?parseTime=false&clientFoundRows=false&loc=America%2FNew_York"

			res, err := mysql.Open(mysql.Config{DSN: badParamsDSN, MaxOpen: 4, Key: "uc-my-01"})
			if err != nil {
				t.Fatalf("mysql.Open: %v", err)
			}
			defer func() { _ = res.Pool().Close() }()

			// Verify time scans as time.Time in UTC (ParseTime + UTC) and UPDATE matching same value returns RowsAffected=1 (ClientFoundRows).
			var nowVal any
			if err := res.Pool().QueryRowContext(context.Background(), "SELECT UTC_TIMESTAMP(6)").Scan(&nowVal); err != nil {
				t.Fatalf("SELECT UTC_TIMESTAMP: %v", err)
			}
			ts, ok := nowVal.(time.Time)
			if !ok {
				t.Fatalf("expected time.Time from ParseTime=true, got %T", nowVal)
			}
			if ts.Location() != time.UTC {
				t.Fatalf("expected UTC location, got %v", ts.Location())
			}

			ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
			mgr, err := uow.NewManager(res, uow.DefaultOptions{
				DefaultTimeout:      5 * time.Second,
				CleanupTimeout:      2 * time.Second,
				HookTimeout:         time.Second,
				MaxRequiresNewDepth: 4,
				DefaultIsolation:    uow.ReadCommitted,
			})
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			actors := ucharness.NewActors(t, env)
			ctx := actors.AsUser(t, "t-alpha", "alice")

			// Insert row then UPDATE with identical value; ClientFoundRows=true must report RowsAffected=1.
			var affected int64
			err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				exec, _ := database.Current(work)
				if _, err := exec.Exec(work, "INSERT INTO pangolin_sequence_sequences (tenant_id, name, period, value) VALUES ('t-alpha', 'cf-test', '2026', 1)"); err != nil {
					return err
				}
				r, err := exec.Exec(work, "UPDATE pangolin_sequence_sequences SET value=1 WHERE tenant_id='t-alpha' AND name='cf-test' AND period='2026'")
				if err != nil {
					return err
				}
				affected = r.RowsAffected
				return nil
			})
			if err != nil {
				t.Fatalf("Within: %v", err)
			}
			if affected != 1 {
				t.Fatalf("ClientFoundRows expected RowsAffected=1 on no-op update, got %d", affected)
			}
		})

		t.Run("negative-empty-dsn-rejected", func(t *testing.T) {
			if _, err := mysql.Open(mysql.Config{}); err == nil {
				t.Fatal("expected mysql.Open with empty DSN to fail")
			}
		})

		t.Run("boundary-wrap-existing-pool-reports-capabilities-truthfully", func(t *testing.T) {
			wrapped, err := mysql.Wrap(env.DB, "uc-my-wrap")
			if err != nil {
				t.Fatalf("mysql.Wrap: %v", err)
			}
			caps := wrapped.Capabilities()
			if caps.RowLevelSecurity || !caps.TransactionReadOnly {
				t.Fatalf("unexpected MySQL capabilities: %+v", caps)
			}
		})
	})
}

func TestUC_MY_02_CaseSensitiveIDCollation(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.MySQL}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		seqStore := sequence.NewStore(env.Dialect)
		lowerCtx := actors.AsUser(t, "t-alpha", "alice")

		t.Run("happy-abc-and-ABC-are-distinct-keys", func(t *testing.T) {
			var nLower, nUpper int64
			err := mgr.Within(lowerCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				nLower, err = seqStore.Next(work, "abc", "2026")
				if err != nil {
					return err
				}
				nUpper, err = seqStore.Next(work, "ABC", "2026")
				return err
			})
			if err != nil {
				t.Fatalf("Within: %v", err)
			}
			if nLower != 1 || nUpper != 1 {
				t.Fatalf("expected independent counters (1, 1) for abc vs ABC, got (%d, %d)", nLower, nUpper)
			}
			if cnt := env.Observer.Count(t, "pangolin_sequence_sequences", "tenant_id='t-alpha'"); cnt != 2 {
				t.Fatalf("expected 2 distinct rows for abc and ABC, got %d", cnt)
			}
			_ = fmt.Sprint("ok")
		})

		t.Run("negative-same-case-collides-in-unique-constraint", func(t *testing.T) {
			err := mgr.Within(lowerCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				exec, _ := database.Current(work)
				_, err := exec.Exec(work, "INSERT INTO pangolin_sequence_sequences (tenant_id, name, period, value) VALUES ('t-alpha', 'abc', '2026', 99)")
				return err
			})
			if !database.IsUniqueViolation(err) {
				t.Fatalf("duplicate exact-case insert err = %v, want IsUniqueViolation", err)
			}
		})

		t.Run("boundary-case-variant-tenant-ids-t-alpha-vs-T-ALPHA-isolated", func(t *testing.T) {
			upperCtx := actors.AsUser(t, "T-ALPHA", "alice")
			var nUpperTenant int64
			err := mgr.Within(upperCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var e error
				nUpperTenant, e = seqStore.Next(work, "abc", "2026")
				return e
			})
			if err != nil || nUpperTenant != 1 {
				t.Fatalf("T-ALPHA Next = (%d, %v), want (1, nil)", nUpperTenant, err)
			}
		})
	})
}
