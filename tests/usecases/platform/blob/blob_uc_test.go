package blob_test

import (
	"bytes"
	"context"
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

func setupBlob(t *testing.T, env *ucharness.Env, cfg blob.ContainerConfig, opts ...blob.RegistryOption) (*blob.Registry, *blob.Container, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.BlobMigration(env.Engine),
	)
	store, err := blobdb.NewStore(env.DB, env.Dialect)
	if err != nil {
		t.Fatalf("blobdb.NewStore: %v", err)
	}
	prov, err := bloblocal.New(t.TempDir())
	if err != nil {
		t.Fatalf("bloblocal.New: %v", err)
	}
	reg, err := blob.NewRegistry(prov, store, opts...)
	if err != nil {
		t.Fatalf("blob.NewRegistry: %v", err)
	}
	if err := reg.Register(cfg); err != nil {
		t.Fatalf("Register(%s): %v", cfg.Name, err)
	}
	c, err := reg.Container(cfg.Name)
	if err != nil {
		t.Fatalf("Container: %v", err)
	}
	return reg, c, env.NewUOW(), ucharness.NewActors(t, env)
}

func TestUC_BLB_01_StageCommitAndRollbackGC(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		reg, c, mgr, actors := setupBlob(t, env, blob.ContainerConfig{
			Name:       "docs",
			StagingTTL: 5 * time.Minute,
		}, blob.WithClock(clk.Now))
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
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := c.Commit(work, staged.ID); err != nil {
					return err
				}
				return errors.New("business-rollback")
			})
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
	env := ucharness.OpenSQLiteMemory(t, "blb_02")
	_, c, mgr, actors := setupBlob(t, env, blob.ContainerConfig{
		Name:         "avatars",
		QuotaFeature: "storage.max_bytes",
	}, blob.WithQuotaChecker(func(context.Context, string, string) (int64, error) {
		return 100, nil
	}))
	ctx := actors.AsUser(t, "t-alpha", "alice")

	// Commit 40 bytes, stage 40 bytes -> used = 80 bytes (remaining = 20).
	s1, err := c.Stage(ctx, "a.bin", "application/octet-stream", bytes.NewReader(make([]byte, 40)))
	if err != nil {
		t.Fatalf("Stage 40: %v", err)
	}
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		_, err := c.Commit(work, s1.ID)
		return err
	})
	if _, err := c.Stage(ctx, "b.bin", "application/octet-stream", bytes.NewReader(make([]byte, 40))); err != nil {
		t.Fatalf("Stage second 40: %v", err)
	}

	t.Run("negative-over-quota-rejected-no-file-left", func(t *testing.T) {
		_, err := c.Stage(ctx, "over.bin", "application/octet-stream", bytes.NewReader(make([]byte, 21)))
		if !errors.Is(err, blob.ErrQuotaExceeded) {
			t.Fatalf("over quota err = %v, want ErrQuotaExceeded", err)
		}
		u, _ := c.Usage(ctx)
		if u.CommittedBytes != 40 || u.StagedBytes != 40 {
			t.Fatalf("usage after rejected Stage = %+v", u)
		}
	})

	t.Run("happy-exact-remaining-quota-allowed", func(t *testing.T) {
		if _, err := c.Stage(ctx, "exact.bin", "application/octet-stream", bytes.NewReader(make([]byte, 20))); err != nil {
			t.Fatalf("exact quota Stage err = %v", err)
		}
		u, _ := c.Usage(ctx)
		if u.CommittedBytes+u.StagedBytes != 100 {
			t.Fatalf("total usage = %d, want 100", u.CommittedBytes+u.StagedBytes)
		}
	})

	t.Run("boundary-quota-isolated-per-tenant", func(t *testing.T) {
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		if _, err := c.Stage(betaCtx, "beta.bin", "application/octet-stream", bytes.NewReader(make([]byte, 100))); err != nil {
			t.Fatalf("t-beta independent quota Stage err = %v", err)
		}
	})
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
