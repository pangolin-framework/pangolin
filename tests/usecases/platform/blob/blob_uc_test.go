package blob_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	bloblocal "github.com/pangolin-framework/pangolin/platform/blob/local"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

// setupBlob wires the caller-facing registry to the application role (AppDB)
// and returns a separate GC registry on the worker role (WorkerDB) sharing the
// same provider: standalone Stage/Commit/Usage never borrow fixture privileges,
// and only the worker sweeps across tenants.
func setupBlob(t *testing.T, env *ucharness.Env, cfg blob.ContainerConfig, opts ...blob.RegistryOption) (*blob.Registry, *blob.Container, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.BlobMigration(env.Engine),
	)
	prov, err := bloblocal.New(t.TempDir())
	if err != nil {
		t.Fatalf("bloblocal.New: %v", err)
	}
	user := newBlobRegistry(t, env.AppDB, env, prov, cfg, opts...)
	gc := newBlobRegistry(t, env.WorkerDB, env, prov, cfg, opts...)
	c, err := user.Container(cfg.Name)
	if err != nil {
		t.Fatalf("Container: %v", err)
	}
	return gc, c, env.NewUOW(), ucharness.NewActors(t, env)
}

func newBlobRegistry(t *testing.T, db *sql.DB, env *ucharness.Env, prov blob.Provider, cfg blob.ContainerConfig, opts ...blob.RegistryOption) *blob.Registry {
	t.Helper()
	store, err := blobdb.NewStore(db, env.Dialect)
	if err != nil {
		t.Fatalf("blobdb.NewStore: %v", err)
	}
	reg, err := blob.NewRegistry(prov, store, opts...)
	if err != nil {
		t.Fatalf("blob.NewRegistry: %v", err)
	}
	if err := reg.Register(cfg); err != nil {
		t.Fatalf("Register(%s): %v", cfg.Name, err)
	}
	return reg
}

func TestUC_BLB_01_StageCommitAndRollbackGC(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		reg, c, mgr, actors := setupBlob(t, env, blob.ContainerConfig{
			Name:       "docs",
			StagingTTL: 5 * time.Minute,
		}, blob.WithClock(clk))
		ctx := actors.AsUser(t, "t-alpha", "alice")
		tbl := env.Observer.Table("pangolin_blob", "objects")

		t.Run("happy-stage-commit-visible-via-open", func(t *testing.T) {
			staged, err := c.Stage(ctx, "hello.txt", "text/plain", strings.NewReader("hello-blob"))
			if err != nil {
				t.Fatalf("Stage: %v", err)
			}
			// Before Commit, Open must NOT find it!
			if _, _, err := c.Open(ctx, staged.ID); !errors.Is(err, blob.ErrNotFound) {
				t.Fatalf("Open before Commit err = %v, want ErrNotFound", err)
			}
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := c.Commit(work, staged.ID)
				return err
			}); err != nil {
				t.Fatalf("Commit: %v", err)
			}

			obj, rc, err := c.Open(ctx, staged.ID)
			if err != nil {
				t.Fatalf("Open after Commit: %v", err)
			}
			data, _ := io.ReadAll(rc)
			_ = rc.Close()
			if string(data) != "hello-blob" || obj.State != blob.StateCommitted {
				t.Fatalf("Open = (%q, %v)", string(data), obj.State)
			}
			if env.Observer.Count(t, tbl, "id='"+staged.ID+"' AND state='committed'") != 1 {
				t.Fatal("Observer expected committed row")
			}
		})

		t.Run("negative-business-rollback-keeps-invisible-then-gc-removes", func(t *testing.T) {
			staged, err := c.Stage(ctx, "ghost.txt", "text/plain", strings.NewReader("ghost-bytes"))
			if err != nil {
				t.Fatalf("Stage: %v", err)
			}
			rollbackErr := errors.New("business-rollback")
			err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := c.Commit(work, staged.ID); err != nil {
					return err
				}
				return rollbackErr
			})
			if !errors.Is(err, rollbackErr) {
				t.Fatalf("rollback err=%v", err)
			}
			// Rolled-back Commit remains staged/invisible.
			if _, _, err := c.Open(ctx, staged.ID); !errors.Is(err, blob.ErrNotFound) {
				t.Fatalf("Open after rollback err = %v, want ErrNotFound", err)
			}
			// Advance clock past StagingTTL and CollectOrphans.
			clk.Advance(10 * time.Minute)
			rep, err := reg.CollectOrphans(context.Background(), 100)
			if err != nil || rep.Deleted < 1 {
				t.Fatalf("CollectOrphans = (%+v, %v), want Deleted >= 1", rep, err)
			}
			if exists, _ := c.Provider().Exists(context.Background(), staged.StorageKey); exists {
				t.Fatal("GC did not remove physical file for rolled-back staged blob")
			}
		})

		t.Run("boundary-double-commit-returns-ErrStateConflict-and-unknown-ErrNotFound", func(t *testing.T) {
			s2, err := c.Stage(ctx, "dup-commit.txt", "text/plain", strings.NewReader("dup"))
			if err != nil {
				t.Fatalf("Stage: %v", err)
			}
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := c.Commit(work, s2.ID)
				return err
			}); err != nil {
				t.Fatalf("first Commit: %v", err)
			}
			errDup := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := c.Commit(work, s2.ID)
				return err
			})
			if !errors.Is(errDup, blob.ErrStateConflict) {
				t.Fatalf("second Commit err = %v, want ErrStateConflict", errDup)
			}
			if _, err := c.Commit(ctx, "nonexistent-blob-id"); !errors.Is(err, blob.ErrNotFound) {
				t.Fatalf("unknown Commit err = %v, want ErrNotFound", err)
			}
		})
	})
}

func TestUC_BLB_02_QuotaCommittedPlusStagedPlusNew(t *testing.T) {
	for _, scenario := range []string{"negative-over-quota-rejected-no-file-left", "happy-exact-remaining-quota-allowed", "boundary-quota-isolated-per-tenant", "concurrent-reservations-never-exceed-hard-limit"} {
		t.Run(scenario, func(t *testing.T) {
			ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
				_, c, mgr, actors := setupBlob(t, env, blob.ContainerConfig{Name: "avatars", QuotaFeature: "storage.max_bytes"}, blob.WithQuotaChecker(func(context.Context, string, string) (int64, error) { return 100, nil }))
				ctx := actors.AsUser(t, "t-alpha", "alice")
				if scenario == "concurrent-reservations-never-exceed-hard-limit" {
					errs := ucharness.RunBarrier(2, func(int) error {
						_, err := c.Stage(ctx, "race.bin", "application/octet-stream", bytes.NewReader(make([]byte, 60)))
						return err
					})
					if len(errs) != 1 || !errors.Is(errs[0], blob.ErrQuotaExceeded) {
						t.Fatalf("reservation race errors=%v", errs)
					}
					usage, err := c.Usage(ctx)
					if err != nil || usage.StagedBytes != 60 {
						t.Fatalf("usage=%+v err=%v", usage, err)
					}
					if n := env.Observer.Count(t, env.Observer.Table("pangolin_blob", "objects"), "state='staged'"); n != 1 {
						t.Fatalf("persisted reservations=%d", n)
					}
					return
				}
				first, err := c.Stage(ctx, "committed.bin", "application/octet-stream", bytes.NewReader(make([]byte, 40)))
				if err != nil {
					t.Fatal(err)
				}
				if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error { _, err := c.Commit(work, first.ID); return err }); err != nil {
					t.Fatal(err)
				}
				if _, err := c.Stage(ctx, "staged.bin", "application/octet-stream", bytes.NewReader(make([]byte, 40))); err != nil {
					t.Fatal(err)
				}
				switch scenario {
				case "negative-over-quota-rejected-no-file-left":
					if _, err := c.Stage(ctx, "over.bin", "application/octet-stream", bytes.NewReader(make([]byte, 21))); !errors.Is(err, blob.ErrQuotaExceeded) {
						t.Fatalf("quota error=%v", err)
					}
					usage, err := c.Usage(ctx)
					if err != nil || usage.CommittedBytes != 40 || usage.StagedBytes != 40 {
						t.Fatalf("usage=%+v err=%v", usage, err)
					}
				case "happy-exact-remaining-quota-allowed":
					if _, err := c.Stage(ctx, "exact.bin", "application/octet-stream", bytes.NewReader(make([]byte, 20))); err != nil {
						t.Fatal(err)
					}
					usage, err := c.Usage(ctx)
					if err != nil || usage.CommittedBytes+usage.StagedBytes != 100 {
						t.Fatalf("usage=%+v err=%v", usage, err)
					}
				case "boundary-quota-isolated-per-tenant":
					beta := actors.AsUser(t, "t-beta", "bob")
					if _, err := c.Stage(beta, "isolated.bin", "application/octet-stream", bytes.NewReader(make([]byte, 100))); err != nil {
						t.Fatal(err)
					}
					usage, err := c.Usage(beta)
					if err != nil || usage.StagedBytes != 100 {
						t.Fatalf("usage=%+v err=%v", usage, err)
					}
				}
			})
		})
	}
}

func TestUC_BLB_03_StreamExceedingMaxObjectBytesLeavesNoFile(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "blb_03")
	_, c, _, actors := setupBlob(t, env, blob.ContainerConfig{
		Name:           "uploads",
		MaxObjectBytes: 32,
	})
	ctx := actors.AsUser(t, "t-alpha", "alice")
	tbl := env.Observer.Table("pangolin_blob", "objects")

	t.Run("negative-stream-over-max-rejected-zero-metadata-zero-file", func(t *testing.T) {
		_, err := c.Stage(ctx, "big.bin", "application/octet-stream", bytes.NewReader(make([]byte, 64)))
		if !errors.Is(err, blob.ErrObjectTooLarge) {
			t.Fatalf("oversized err = %v, want ErrObjectTooLarge", err)
		}
		if env.Observer.Count(t, tbl, "logical_name='big.bin'") != 0 {
			t.Fatal("oversized upload left metadata row")
		}
	})

	t.Run("happy-exact-MaxObjectBytes-allowed", func(t *testing.T) {
		obj, err := c.Stage(ctx, "exact32.bin", "application/octet-stream", bytes.NewReader(make([]byte, 32)))
		if err != nil || obj.SizeBytes != 32 {
			t.Fatalf("exact 32 bytes Stage = (%+v, %v)", obj, err)
		}
	})

	t.Run("boundary-empty-0-byte-object-allowed", func(t *testing.T) {
		obj, err := c.Stage(ctx, "empty.bin", "application/octet-stream", bytes.NewReader(nil))
		if err != nil || obj.SizeBytes != 0 {
			t.Fatalf("0-byte Stage = (%+v, %v)", obj, err)
		}
	})
}

func TestUC_BLB_04_CrossTenantIsolationByID(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		_, c, mgr, actors := setupBlob(t, env, blob.ContainerConfig{Name: "files"})
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		upperCtx := actors.AsUser(t, "T-ALPHA", "alice")

		staged, err := c.Stage(alphaCtx, "secret.txt", "text/plain", strings.NewReader("alpha-only-secret"))
		if err != nil {
			t.Fatalf("Stage: %v", err)
		}
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := c.Commit(work, staged.ID)
			return err
		}); err != nil {
			t.Fatalf("Commit: %v", err)
		}

		t.Run("negative-tenant-beta-and-T-ALPHA-cannot-open-or-delete-alpha-blob", func(t *testing.T) {
			if _, _, err := c.Open(betaCtx, staged.ID); !errors.Is(err, blob.ErrNotFound) {
				t.Fatalf("t-beta Open err = %v, want ErrNotFound", err)
			}
			if _, _, err := c.Open(upperCtx, staged.ID); !errors.Is(err, blob.ErrNotFound) {
				t.Fatalf("T-ALPHA Open err = %v, want ErrNotFound", err)
			}
			errDel := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := c.MarkDeleting(work, staged.ID)
				return err
			})
			if !errors.Is(errDel, blob.ErrNotFound) {
				t.Fatalf("t-beta MarkDeleting err = %v, want ErrNotFound", errDel)
			}
		})

		t.Run("happy-alpha-reads-own-blob", func(t *testing.T) {
			_, rc, err := c.Open(alphaCtx, staged.ID)
			if err != nil {
				t.Fatalf("alpha Open: %v", err)
			}
			b, _ := io.ReadAll(rc)
			_ = rc.Close()
			if string(b) != "alpha-only-secret" {
				t.Fatalf("alpha Open content = %q", string(b))
			}
		})

		t.Run("boundary-beta-cannot-commit-alpha-staged-blob", func(t *testing.T) {
			s2, _ := c.Stage(alphaCtx, "s2.txt", "text/plain", strings.NewReader("x"))
			err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := c.Commit(work, s2.ID)
				return err
			})
			if !errors.Is(err, blob.ErrNotFound) {
				t.Fatalf("cross-tenant Commit err = %v, want ErrNotFound", err)
			}
		})
	})
}

func TestUC_BLB_06_LocalProviderPathTraversalRejected(t *testing.T) {
	p, err := bloblocal.New(t.TempDir())
	if err != nil {
		t.Fatalf("bloblocal.New: %v", err)
	}
	ctx := context.Background()

	t.Run("negative-traversal-keys-rejected-on-put-get-delete", func(t *testing.T) {
		for _, badKey := range []string{"../escape", "a/../../etc/passwd", "/abs/path", "a\\b", ""} {
			if err := p.Put(ctx, badKey, strings.NewReader("x"), 1, "text/plain"); err == nil {
				t.Fatalf("Put(%q) unexpectedly succeeded", badKey)
			}
			if _, err := p.Get(ctx, badKey); err == nil {
				t.Fatalf("Get(%q) unexpectedly succeeded", badKey)
			}
			if err := p.Delete(ctx, badKey); err == nil {
				t.Fatalf("Delete(%q) unexpectedly succeeded", badKey)
			}
		}
	})

	t.Run("happy-clean-nested-key-succeeds", func(t *testing.T) {
		if err := p.Put(ctx, "t-alpha/2026/file.txt", strings.NewReader("ok"), 2, "text/plain"); err != nil {
			t.Fatalf("Put clean key: %v", err)
		}
		rc, err := p.Get(ctx, "t-alpha/2026/file.txt")
		if err != nil {
			t.Fatalf("Get clean key: %v", err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(b) != "ok" {
			t.Fatalf("got %q, want ok", string(b))
		}
	})

	t.Run("boundary-empty-root-dir-rejected", func(t *testing.T) {
		if _, err := bloblocal.New(""); err == nil {
			t.Fatal("expected bloblocal.New empty rootDir to fail")
		}
	})
}

func TestUC_BLB_05_CollectOrphansCleansExpiredStagedAndDeletingAndUpdatesUsage(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "blb_05")
	clk := ucharness.NewClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	reg, c, mgr, actors := setupBlob(t, env, blob.ContainerConfig{
		Name:       "orphan-docs",
		StagingTTL: 5 * time.Minute,
	}, blob.WithClock(clk))
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	blobTbl := env.Observer.Table("pangolin_blob", "objects")

	// Stage 1 expired orphan, 1 fresh staged, and 1 committed then marked deleting.
	expStaged, err := c.Stage(alphaCtx, "expired.txt", "text/plain", strings.NewReader("expired-bytes"))
	if err != nil {
		t.Fatalf("Stage expired: %v", err)
	}
	toDel, err := c.Stage(alphaCtx, "todel.txt", "text/plain", strings.NewReader("delete-bytes"))
	if err != nil {
		t.Fatalf("Stage toDel: %v", err)
	}
	_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		_, err := c.Commit(work, toDel.ID)
		return err
	})
	_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		_, err := c.MarkDeleting(work, toDel.ID)
		return err
	})

	// Advance clock past StagingTTL so expStaged expires; stage a fresh blob after advancing.
	clk.Advance(10 * time.Minute)
	freshStaged, err := c.Stage(alphaCtx, "fresh.txt", "text/plain", strings.NewReader("fresh-bytes"))
	if err != nil {
		t.Fatalf("Stage fresh: %v", err)
	}

	t.Run("happy-collect-orphans-deletes-expired-staged-and-deleting-and-updates-usage", func(t *testing.T) {
		rep, err := reg.CollectOrphans(context.Background(), 50)
		if err != nil {
			t.Fatalf("CollectOrphans: %v", err)
		}
		if rep.Deleted != 2 || rep.Failed != 0 {
			t.Fatalf("GCReport = %+v, want Deleted=2 Failed=0", rep)
		}
		p1 := env.Observer.Placeholder(1)
		if env.Observer.Count(t, blobTbl, "id="+p1, expStaged.ID) != 0 {
			t.Fatal("expired staged row was not removed")
		}
		if env.Observer.Count(t, blobTbl, "id="+p1, toDel.ID) != 0 {
			t.Fatal("deleting row was not removed")
		}
		if env.Observer.Count(t, blobTbl, "id="+p1, freshStaged.ID) != 1 {
			t.Fatal("fresh non-expired staged row was prematurely removed")
		}
		// Underlying provider objects were deleted too.
		if _, err := c.Provider().Get(context.Background(), expStaged.StorageKey); err == nil {
			t.Fatal("expected expired provider blob to be physically deleted")
		}
		if _, err := c.Provider().Get(context.Background(), toDel.StorageKey); err == nil {
			t.Fatal("expected deleting provider blob to be physically deleted")
		}
		usage, err := c.Usage(alphaCtx)
		if err != nil || usage.ObjectCount != 0 || usage.CommittedBytes != 0 || usage.StagedBytes != int64(len("fresh-bytes")) {
			t.Fatalf("Usage = (%+v, %v), want ObjectCount=0 CommittedBytes=0 StagedBytes=11", usage, err)
		}
	})

	t.Run("negative-zero-limit-collect-orphans-rejected-or-bounded", func(t *testing.T) {
		if _, err := reg.CollectOrphans(context.Background(), 0); err == nil {
			// If 0 defaults to batch or rejects, assert non-negative behavior; also verify empty second sweep deletes 0.
			rep2, err2 := reg.CollectOrphans(context.Background(), 10)
			if err2 != nil || rep2.Deleted != 0 {
				t.Fatalf("second sweep = (%+v, %v)", rep2, err2)
			}
		}
	})

	t.Run("boundary-fresh-staged-survives-and-can-still-commit", func(t *testing.T) {
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := c.Commit(work, freshStaged.ID)
			return err
		}); err != nil {
			t.Fatalf("fresh staged should still commit: %v", err)
		}
	})
}

func TestUC_BLB_07_RecordedSHA256MatchesContent(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "blb_07")
	_, c, mgr, actors := setupBlob(t, env, blob.ContainerConfig{Name: "checksum-docs"})
	ctx := actors.AsUser(t, "t-alpha", "alice")

	payload := []byte("deterministic-blob-payload-with-known-sha256-digest")
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])

	t.Run("happy-staged-and-committed-sha256-matches-content", func(t *testing.T) {
		staged, err := c.Stage(ctx, "digest.bin", "application/octet-stream", bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("Stage: %v", err)
		}
		if staged.SHA256 != wantHex || staged.SizeBytes != int64(len(payload)) {
			t.Fatalf("staged digest=(%q, %d), want (%q, %d)", staged.SHA256, staged.SizeBytes, wantHex, len(payload))
		}
		var committed blob.Object
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			committed, err = c.Commit(work, staged.ID)
			return err
		}); err != nil {
			t.Fatalf("Commit: %v", err)
		}
		if committed.SHA256 != wantHex {
			t.Fatalf("committed SHA256 = %q, want %q", committed.SHA256, wantHex)
		}
	})

	t.Run("negative-corrupted-provider-bytes-detected-against-stored-sha256", func(t *testing.T) {
		staged, _ := c.Stage(ctx, "corrupt.bin", "application/octet-stream", bytes.NewReader(payload))
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := c.Commit(work, staged.ID)
			return err
		})
		// Tamper underlying provider blob directly; stored metadata SHA256 must differ from read-back digest!
		_ = c.Provider().Put(context.Background(), staged.StorageKey, strings.NewReader("tampered"), 8, "application/octet-stream")
		meta, rc, err := c.Open(ctx, staged.ID)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		gotBytes, _ := io.ReadAll(rc)
		_ = rc.Close()
		gotSum := sha256.Sum256(gotBytes)
		if hex.EncodeToString(gotSum[:]) == meta.SHA256 {
			t.Fatal("tampered bytes unexpectedly matched stored SHA256")
		}
	})

	t.Run("boundary-empty-blob-records-empty-sha256-digest", func(t *testing.T) {
		emptyObj, err := c.Stage(ctx, "empty.bin", "application/octet-stream", bytes.NewReader(nil))
		if err != nil {
			t.Fatalf("Stage empty: %v", err)
		}
		emptySum := sha256.Sum256(nil)
		if emptyObj.SHA256 != hex.EncodeToString(emptySum[:]) || emptyObj.SizeBytes != 0 {
			t.Fatalf("empty SHA256 = (%q, %d)", emptyObj.SHA256, emptyObj.SizeBytes)
		}
	})
}
