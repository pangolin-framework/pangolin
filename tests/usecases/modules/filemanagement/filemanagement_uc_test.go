package filemanagement_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
	fmdb "github.com/pangolin-framework/pangolin/modules/filemanagement/database"
	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/platform/tabular"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_FM_01_QuotaReservationVisibilityCleanupAndTabular(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.FileManagementMigration(env.Engine),
		)
		clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
		store, err := fmdb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		blobs := blob.NewMemoryProvider()
		mgr := env.NewUOW()
		svc, err := fm.NewService(store, blobs, mgr,
			fm.WithClock(clk),
			fm.WithQuotaLimitFunc(func(context.Context) (int64, error) { return 20, nil }),
		)
		if err != nil {
			t.Fatal(err)
		}
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
		}
		sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

		t.Run("negative-quota-403-and-spoofed-mime-rejected", func(t *testing.T) {
			if _, err := svc.Upload(aCtx, fm.UploadRequest{
				Name: "huge.txt", ContentType: "text/plain", ExpectedMaxSize: 50, Reader: bytes.NewReader([]byte("x")),
			}); !errors.Is(err, fm.ErrQuotaExceeded) {
				t.Fatalf("over quota = %v, want ErrQuotaExceeded", err)
			}
			if _, err := svc.Upload(aCtx, fm.UploadRequest{
				Name: "fake.png", ContentType: "image/png", ExpectedMaxSize: 10, Reader: bytes.NewReader([]byte("not a png")),
			}); !errors.Is(err, fm.ErrScanRejected) {
				t.Fatalf("spoofed mime = %v, want ErrScanRejected", err)
			}
		})

		t.Run("happy-visibility-filter-and-cleanup-purge", func(t *testing.T) {
			dir, err := svc.CreateDirectory(aCtx, "", "Confidential")
			if err != nil {
				t.Fatal(err)
			}
			f, err := svc.Upload(aCtx, fm.UploadRequest{
				ParentID: dir.ID, Name: "report.txt", ContentType: "text/plain", ExpectedMaxSize: 10, Reader: bytes.NewReader([]byte("ok-data")),
			})
			if err != nil {
				t.Fatal(err)
			}
			hiddenSvc, _ := fm.NewService(store, blobs, mgr,
				fm.WithClock(clk),
				fm.WithVisibilityFilter(func(_ context.Context, e fm.Entry) bool { return e.ID != dir.ID }),
			)
			if children, err := hiddenSvc.ListVisibleChildren(aCtx, dir.ID); err != nil || len(children) != 0 {
				t.Fatalf("ListVisibleChildren under hidden parent = (%+v, %v), want empty", children, err)
			}
			if _, err := svc.DeleteSoft(aCtx, dir.ID); err != nil {
				t.Fatal(err)
			}
			clk.Advance(48 * time.Hour)
			rep, err := svc.RunCleanup(aCtx, 24*time.Hour)
			if err != nil || rep.TrashPurged != 2 || rep.BlobsDeleted != 1 {
				t.Fatalf("RunCleanup = (%+v, %v), want purged=2 blobs=1", rep, err)
			}
			if cnt := env.Observer.Count(t, env.Observer.Table("pangolin_filemanagement", "entries"),
				fmt.Sprintf("tenant_id = %s AND id = %s", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2)),
				"t-alpha", f.ID,
			); cnt != 0 {
				t.Fatalf("observer purged file count = %d, want 0", cnt)
			}
		})

		t.Run("boundary-tabular-csv-formula-injection-neutralized", func(t *testing.T) {
			type row struct{ Name string }
			codec := tabular.CSVCodec[row]{
				Columns: []tabular.Column[row]{{
					Header:   "name",
					Required: true,
					Format:   func(r row) string { return r.Name },
					Parse:    func(r *row, v string) error { r.Name = v; return nil },
				}},
			}
			var buf bytes.Buffer
			if err := codec.Export(aCtx, &buf, []row{{Name: "=CMD|' /C calc'!A0"}, {Name: "@SUM(1+1)"}}); err != nil {
				t.Fatal(err)
			}
			csvOut := buf.String()
			if !strings.Contains(csvOut, "'=CMD") || !strings.Contains(csvOut, "'@SUM") {
				t.Fatalf("CSV formula guard missing in output: %q", csvOut)
			}
		})
	})
}
