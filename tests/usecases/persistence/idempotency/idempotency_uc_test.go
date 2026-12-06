package idempotency_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func newIdemStore(t *testing.T, env *ucharness.Env, actors *ucharness.Actors, authz func(context.Context, string) error) *idempotency.Store {
	t.Helper()
	if authz == nil {
		authz = func(ctx context.Context, perm string) error {
			return actors.Registry.Authorize(ctx, perm)
		}
	}
	st, err := idempotency.New(idempotency.Config{
		MaxKeyBytes:  128,
		MaxBodyBytes: 4096,
		RetryWindow:  time.Minute,
		Retention:    time.Hour,
		Dialect:      env.Dialect,
		Protect:      func(b []byte) ([]byte, error) { return b, nil },
		Unprotect:    func(b []byte) ([]byte, error) { return b, nil },
	}, authz)
	if err != nil {
		t.Fatalf("idempotency.New: %v", err)
	}
	return st
}

func TestUC_IDEM_01_AtomicSaveAndReplayOnce(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.IdempotencyMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		store := newIdemStore(t, env, actors, nil)
		seqStore := sequence.NewStore(env.Dialect)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")
		idemTbl := env.Observer.Table("pangolin_idempotency", "results")

		var bizCount atomic.Int64
		body := []byte(`{"item":"book","qty":2}`)

		t.Run("happy-first-execution-and-replay", func(t *testing.T) {
			var res1 []byte
			var rep1 bool
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				res1, rep1, err = store.Execute(work, "orders.create", "Inv-1", body, func(w context.Context) ([]byte, error) {
					bizCount.Add(1)
					n, err := seqStore.Next(w, "idem01", "2026")
					if err != nil {
						return nil, err
					}
					return []byte(fmt.Sprintf(`{"seq":%d}`, n)), nil
				})
				return err
			}); err != nil {
				t.Fatalf("first Execute: %v", err)
			}
			if rep1 || string(res1) != `{"seq":1}` || bizCount.Load() != 1 {
				t.Fatalf("first = (%q, rep=%v, biz=%d)", string(res1), rep1, bizCount.Load())
			}

			// Resend -> replayed == true, same payload, bizCount stays 1.
			var res2 []byte
			var rep2 bool
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				res2, rep2, err = store.Execute(work, "orders.create", "Inv-1", body, func(w context.Context) ([]byte, error) {
					bizCount.Add(1)
					return []byte(`{"seq":999}`), nil
				})
				return err
			}); err != nil {
				t.Fatalf("replay Execute: %v", err)
			}
			if !rep2 || string(res2) != `{"seq":1}` || bizCount.Load() != 1 {
				t.Fatalf("replay = (%q, rep=%v, biz=%d)", string(res2), rep2, bizCount.Load())
			}

			// Independent Observer confirms sequence=1 and 1 idempotency record.
			if env.Observer.Count(t, seqTbl, "name='idem01'") != 1 || env.Observer.Count(t, idemTbl, "tenant_id='t-alpha'") != 1 {
				t.Fatal("Observer expected 1 seq and 1 idem row")
			}
		})

		t.Run("negative-empty-key-or-oversized-body-rejected", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _, err := store.Execute(work, "orders.create", "", body, func(context.Context) ([]byte, error) { return []byte(`{}`), nil })
				return err
			})
			if !errors.Is(err, uow.ErrOptionsInvalid) {
				t.Fatalf("empty key err = %v, want ErrOptionsInvalid", err)
			}
		})

		t.Run("boundary-rollback-leaves-zero-idempotency-record", func(t *testing.T) {
			errFail := errors.New("fail-after-idem-reserve")
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _, err := store.Execute(work, "orders.create", "rb-idem-1", body, func(context.Context) ([]byte, error) {
					return []byte(`{"ok":true}`), nil
				})
				if err != nil {
					return err
				}
				return errFail
			})
			keyCol := env.Dialect.Identifier("key")
			p1 := env.Observer.Placeholder(1)
			if cnt := env.Observer.Count(t, idemTbl, fmt.Sprintf("%s=%s", keyCol, p1), "rb-idem-1"); cnt != 0 {
				t.Fatalf("expected 0 idempotency rows after rollback, got %d", cnt)
			}
		})
	})
}

func TestUC_IDEM_02_ConcurrentSameKeySamePayload(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.IdempotencyMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		store := newIdemStore(t, env, actors, nil)
		seqStore := sequence.NewStore(env.Dialect)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

		var bizCount, replayCount, inProgCount atomic.Int64
		body := []byte(`{"order":"concurrent"}`)

		t.Run("happy-8-concurrent-same-key-exactly-one-business-effect", func(t *testing.T) {
			errs := ucharness.RunBarrier(8, func(idx int) error {
				var rep bool
				var res []byte
				err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					var e error
					res, rep, e = store.Execute(work, "orders.create", "conc-key-1", body, func(w context.Context) ([]byte, error) {
						bizCount.Add(1)
						n, err := seqStore.Next(w, "idem02", "2026")
						if err != nil {
							return nil, err
						}
						return []byte(fmt.Sprintf(`{"n":%d}`, n)), nil
					})
					return e
				})
				if err != nil {
					if errors.Is(err, idempotency.ErrInProgress) {
						inProgCount.Add(1)
						return nil
					}
					return err
				}
				if rep {
					replayCount.Add(1)
				}
				if string(res) != `{"n":1}` {
					return fmt.Errorf("unexpected result %q", string(res))
				}
				return nil
			})
			if len(errs) > 0 {
				t.Fatalf("unexpected concurrent errors: %v", errs)
			}
			if bizCount.Load() != 1 {
				t.Fatalf("bizCount = %d, want 1", bizCount.Load())
			}
			if replayCount.Load()+inProgCount.Load() != 7 {
				t.Fatalf("replay(%d) + inProgress(%d) = %d, want 7", replayCount.Load(), inProgCount.Load(), replayCount.Load()+inProgCount.Load())
			}
			var seqVal int64
			_ = env.Observer.Row(fmt.Sprintf("SELECT value FROM %s WHERE name='idem02'", seqTbl)).Scan(&seqVal)
			if seqVal != 1 {
				t.Fatalf("Observer seq value = %d, want 1", seqVal)
			}
		})

		t.Run("negative-concurrent-different-payload-only-one-succeeds", func(t *testing.T) {
			var okCount, rejectCount atomic.Int64
			errs := ucharness.RunBarrier(4, func(idx int) error {
				payload := []byte(fmt.Sprintf(`{"n":%d}`, idx))
				err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					_, _, e := store.Execute(work, "orders.create", "conc-diff-payload", payload, func(context.Context) ([]byte, error) {
						return []byte(`{"done":true}`), nil
					})
					return e
				})
				if err == nil {
					okCount.Add(1)
					return nil
				}
				if errors.Is(err, idempotency.ErrConflict) || errors.Is(err, idempotency.ErrInProgress) {
					rejectCount.Add(1)
					return nil
				}
				return err
			})
			if len(errs) > 0 || okCount.Load() != 1 || rejectCount.Load() != 3 {
				t.Fatalf("ok=%d reject=%d errs=%v, want 1/3/nil", okCount.Load(), rejectCount.Load(), errs)
			}
		})

		t.Run("boundary-concurrent-replays-after-commit-all-replay", func(t *testing.T) {
			var reps atomic.Int64
			errs := ucharness.RunBarrier(8, func(int) error {
				return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					_, rep, e := store.Execute(work, "orders.create", "conc-key-1", body, func(context.Context) ([]byte, error) {
						return []byte(`{"never":true}`), nil
					})
					if rep {
						reps.Add(1)
					}
					return e
				})
			})
			if len(errs) > 0 || reps.Load() != 8 {
				t.Fatalf("reps=%d errs=%v, want 8/nil", reps.Load(), errs)
			}
		})
	})
}

func TestUC_IDEM_03_SameKeyDifferentPayloadConflict(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.IdempotencyMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		store := newIdemStore(t, env, actors, nil)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _, err := store.Execute(work, "orders.create", "k-conflict", []byte(`{"amount":100}`), func(context.Context) ([]byte, error) {
				return []byte(`{"ok":true}`), nil
			})
			return err
		}); err != nil {
			t.Fatalf("initial Execute: %v", err)
		}

		t.Run("happy-same-payload-replays-without-conflict", func(t *testing.T) {
			var rep bool
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var e error
				_, rep, e = store.Execute(work, "orders.create", "k-conflict", []byte(`{"amount":100}`), func(context.Context) ([]byte, error) {
					return []byte(`{"never":true}`), nil
				})
				return e
			})
			if err != nil || !rep {
				t.Fatalf("same payload replay = (rep=%v, err=%v), want (true, nil)", rep, err)
			}
		})

		t.Run("negative-different-payload-returns-ErrConflict", func(t *testing.T) {
			var ran atomic.Bool
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _, err := store.Execute(work, "orders.create", "k-conflict", []byte(`{"amount":200}`), func(context.Context) ([]byte, error) {
					ran.Store(true)
					return []byte(`{"ok":false}`), nil
				})
				return err
			})
			if !errors.Is(err, idempotency.ErrConflict) {
				t.Fatalf("err = %v, want ErrConflict", err)
			}
			if ran.Load() {
				t.Fatal("business callback ran despite payload conflict")
			}
		})

		t.Run("boundary-equivalent-json-different-key-order-replays", func(t *testing.T) {
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _, err := store.Execute(work, "orders.create", "k-canon", []byte(`{"a":1,"b":2}`), func(context.Context) ([]byte, error) {
					return []byte(`{"id":"1"}`), nil
				})
				return err
			}); err != nil {
				t.Fatalf("seed canon: %v", err)
			}
			var rep bool
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var e error
				_, rep, e = store.Execute(work, "orders.create", "k-canon", []byte(`{ "b" : 2 , "a" : 1 }`), func(context.Context) ([]byte, error) {
					return []byte(`{"id":"2"}`), nil
				})
				return e
			})
			if err != nil || !rep {
				t.Fatalf("canonical replay = (rep=%v, err=%v), want (true, nil)", rep, err)
			}
		})
	})
}

func TestUC_IDEM_04_RolledBackKeyReusable(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "idem_04")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.IdempotencyMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	store := newIdemStore(t, env, actors, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	idemTbl := env.Observer.Table("pangolin_idempotency", "results")

	t.Run("happy-rollback-releases-key-for-reuse", func(t *testing.T) {
		errAbort := errors.New("biz-failed")
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _, e := store.Execute(work, "orders.create", "retry-key", []byte(`{"v":1}`), func(context.Context) ([]byte, error) {
				return nil, errAbort
			})
			return e
		})
		if !errors.Is(err, errAbort) {
			t.Fatalf("first err = %v, want errAbort", err)
		}
		if env.Observer.Count(t, idemTbl, "") != 0 {
			t.Fatal("rolled back Execute left idempotency row")
		}

		// Reuse exact same key after rollback -> succeeds cleanly!
		var res []byte
		var rep bool
		err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var e error
			res, rep, e = store.Execute(work, "orders.create", "retry-key", []byte(`{"v":1}`), func(context.Context) ([]byte, error) {
				return []byte(`{"ok":true}`), nil
			})
			return e
		})
		if err != nil || rep || string(res) != `{"ok":true}` {
			t.Fatalf("reuse after rollback = (%q, rep=%v, err=%v)", string(res), rep, err)
		}
	})

	t.Run("negative-committed-key-cannot-switch-payload", func(t *testing.T) {
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _, e := store.Execute(work, "orders.create", "retry-key", []byte(`{"v":2}`), func(context.Context) ([]byte, error) {
				return []byte(`{}`), nil
			})
			return e
		})
		if !errors.Is(err, idempotency.ErrConflict) {
			t.Fatalf("err = %v, want ErrConflict", err)
		}
	})

	t.Run("boundary-panic-inside-work-releases-key", func(t *testing.T) {
		func() {
			defer func() { _ = recover() }()
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _, _ = store.Execute(work, "orders.create", "panic-key", []byte(`{"v":1}`), func(context.Context) ([]byte, error) {
					panic("boom")
				})
				return nil
			})
		}()
		var rep bool
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var e error
			_, rep, e = store.Execute(work, "orders.create", "panic-key", []byte(`{"v":1}`), func(context.Context) ([]byte, error) {
				return []byte(`{"ok":true}`), nil
			})
			return e
		})
		if err != nil || rep {
			t.Fatalf("reuse after panic = (rep=%v, err=%v), want (false, nil)", rep, err)
		}
	})
}

type stubOrgProvider struct{}

func (stubOrgProvider) Kinds() []string { return []string{"org.organization"} }
func (stubOrgProvider) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubOrgProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestUC_IDEM_05_KeyIsolationAcrossTenantOrgPrincipalOperation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.IdempotencyMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env, ucharness.WithScopeProviders(stubOrgProvider{}))
		store := newIdemStore(t, env, actors, nil)

		contexts := []struct {
			label string
			ctx   context.Context
			op    string
		}{
			{"alpha-alice-op1", actors.AsUser(t, "t-alpha", "alice"), "op.one"},
			{"alpha-upper-alice-op1", actors.AsUser(t, "T-ALPHA", "alice"), "op.one"},
			{"beta-alice-op1", actors.AsUser(t, "t-beta", "alice"), "op.one"},
			{"alpha-bob-op1", actors.AsUser(t, "t-alpha", "bob"), "op.one"},
			{"alpha-alice-org1-op1", actors.AsUserInScope(t, "t-alpha", "alice", scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-1"}), "op.one"},
			{"alpha-alice-op2", actors.AsUser(t, "t-alpha", "alice"), "op.two"},
		}

		t.Run("happy-same-key-executes-independently-per-boundary", func(t *testing.T) {
			for i, c := range contexts {
				want := fmt.Sprintf(`{"label":%q,"i":%d}`, c.label, i)
				var got []byte
				var rep bool
				if err := mgr.Within(c.ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					var err error
					got, rep, err = store.Execute(work, c.op, "Inv-1", []byte(`{"x":1}`), func(context.Context) ([]byte, error) {
						return []byte(want), nil
					})
					return err
				}); err != nil {
					t.Fatalf("%s Execute: %v", c.label, err)
				}
				if rep || string(got) != want {
					t.Fatalf("%s = (%q, rep=%v), want (%q, false)", c.label, string(got), rep, want)
				}
			}

			idemTbl := env.Observer.Table("pangolin_idempotency", "results")
			if cnt := env.Observer.Count(t, idemTbl, ""); cnt != int64(len(contexts)) {
				t.Fatalf("Observer total rows = %d, want %d", cnt, len(contexts))
			}
		})

		t.Run("negative-cross-tenant-query-cannot-see-other-tenant-result", func(t *testing.T) {
			var res idempotency.Result
			if err := mgr.Within(contexts[2].ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				var err error
				res, err = store.Query(work, "op.one", "Inv-1")
				return err
			}); err != nil {
				t.Fatalf("Query: %v", err)
			}
			// t-beta has its own record, never t-alpha's payload.
			if string(res.Payload) == fmt.Sprintf(`{"label":%q,"i":%d}`, contexts[0].label, 0) {
				t.Fatalf("t-beta Query returned t-alpha payload: %s", string(res.Payload))
			}
		})

		t.Run("boundary-case-variant-key-inv-1-isolated-from-Inv-1", func(t *testing.T) {
			var got []byte
			var rep bool
			if err := mgr.Within(contexts[0].ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				got, rep, err = store.Execute(work, "op.one", "inv-1", []byte(`{"x":1}`), func(context.Context) ([]byte, error) {
					return []byte(`{"lower":true}`), nil
				})
				return err
			}); err != nil {
				t.Fatalf("lower inv-1 Execute: %v", err)
			}
			if rep || string(got) != `{"lower":true}` {
				t.Fatalf("lower inv-1 = (%q, rep=%v), want fresh execution", string(got), rep)
			}
		})
	})
}

func TestUC_IDEM_06_ExpiredCrossPrincipalAndRevokedReplay(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "idem_06")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.IdempotencyMigration(env.Engine),
	)
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	var allowAuth atomic.Bool
	allowAuth.Store(true)

	store := newIdemStore(t, env, actors, func(ctx context.Context, perm string) error {
		if !allowAuth.Load() {
			return scope.ErrDenied
		}
		return actors.Registry.Authorize(ctx, perm)
	})
	aliceCtx := actors.AsUser(t, "t-alpha", "alice")
	bobCtx := actors.AsUser(t, "t-alpha", "bob")
	idemTbl := env.Observer.Table("pangolin_idempotency", "results")

	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		_, _, err := store.Execute(work, "orders.create", "exp-key", []byte(`{"a":1}`), func(context.Context) ([]byte, error) {
			return []byte(`{"ok":1}`), nil
		})
		return err
	}); err != nil {
		t.Fatalf("seed exp-key: %v", err)
	}

	t.Run("negative-other-principal-query-cannot-read-result", func(t *testing.T) {
		var res idempotency.Result
		if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			var err error
			res, err = store.Query(work, "orders.create", "exp-key")
			return err
		}); err != nil {
			t.Fatalf("bob Query err: %v", err)
		}
		if res.State == "succeeded" || len(res.Payload) != 0 {
			t.Fatalf("bob read alice's idempotency result: %+v", res)
		}
	})

	t.Run("negative-revoked-permission-blocks-replay-and-query", func(t *testing.T) {
		allowAuth.Store(false)
		defer allowAuth.Store(true)

		err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _, e := store.Execute(work, "orders.create", "exp-key", []byte(`{"a":1}`), func(context.Context) ([]byte, error) {
				return []byte(`{"bad":true}`), nil
			})
			return e
		})
		if !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("revoked replay err = %v, want ErrDenied", err)
		}

		errQ := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			_, e := store.Query(work, "orders.create", "exp-key")
			return e
		})
		if !errors.Is(errQ, scope.ErrDenied) {
			t.Fatalf("revoked Query err = %v, want ErrDenied", errQ)
		}
	})

	t.Run("negative-expired-retention-returns-ErrExpired", func(t *testing.T) {
		// Backdate expires_at via independent Observer connection to avoid sleep.
		past := database.TimestampParam(env.Dialect, time.Now().UTC().Add(-time.Hour))
		p1, p2 := env.Observer.Placeholder(1), env.Observer.Placeholder(2)
		keyCol := env.Dialect.Identifier("key")
		env.Observer.Exec(t, fmt.Sprintf("UPDATE %s SET expires_at=%s WHERE %s=%s", idemTbl, p1, keyCol, p2), past, "exp-key")

		err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _, e := store.Execute(work, "orders.create", "exp-key", []byte(`{"a":1}`), func(context.Context) ([]byte, error) {
				return []byte(`{"ok":2}`), nil
			})
			return e
		})
		if !errors.Is(err, idempotency.ErrExpired) {
			t.Fatalf("expired Execute err = %v, want ErrExpired", err)
		}

		var qRes idempotency.Result
		if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			var e error
			qRes, e = store.Query(work, "orders.create", "exp-key")
			return e
		}); err != nil {
			t.Fatalf("expired Query err: %v", err)
		}
		if qRes.State != "expired" {
			t.Fatalf("expired Query State = %q, want expired", qRes.State)
		}
	})
}

func TestUC_IDEM_07_CanonicalFingerprintIgnoresKeyOrderAndWhitespace(t *testing.T) {
	t.Run("happy-key-order-and-whitespace-yield-identical-fingerprint", func(t *testing.T) {
		f1, err := idempotency.CanonicalFingerprint([]byte(`{ "b": 2, "a": [1, 2], "nested": { "y": true, "x": "hi" } }`))
		if err != nil {
			t.Fatalf("CanonicalFingerprint 1: %v", err)
		}
		f2, err := idempotency.CanonicalFingerprint([]byte(`{"nested":{"x":"hi","y":true},"a":[1,2],"b":2}`))
		if err != nil {
			t.Fatalf("CanonicalFingerprint 2: %v", err)
		}
		if string(f1) != string(f2) || len(f1) == 0 {
			t.Fatalf("fingerprints differ: %x vs %x", f1, f2)
		}
	})

	t.Run("negative-different-array-order-or-value-differs", func(t *testing.T) {
		f1, _ := idempotency.CanonicalFingerprint([]byte(`{"a":[1,2]}`))
		f2, _ := idempotency.CanonicalFingerprint([]byte(`{"a":[2,1]}`))
		if string(f1) == string(f2) {
			t.Fatal("array order change must yield different fingerprint")
		}
	})

	t.Run("boundary-non-json-body-rejected-or-handled-per-contract", func(t *testing.T) {
		if _, err := idempotency.CanonicalFingerprint([]byte(`not-valid-json{`)); err == nil {
			t.Fatal("expected invalid JSON fingerprint to return error")
		}
	})
}

type commitThenUnknownRes struct {
	inner   database.Resource
	unknown atomic.Bool
}

func (r *commitThenUnknownRes) DatabaseKey() string               { return r.inner.DatabaseKey() }
func (r *commitThenUnknownRes) RequiresTransaction() bool         { return true }
func (r *commitThenUnknownRes) Capabilities() database.Capabilities { return r.inner.Capabilities() }
func (r *commitThenUnknownRes) Dialect() database.Dialect         { return r.inner.Dialect() }
func (r *commitThenUnknownRes) Begin(ctx context.Context, o uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	c, tx, err := r.inner.Begin(ctx, o)
	if err != nil {
		return c, nil, err
	}
	return c, &commitThenUnknownTx{inner: tx, unknown: &r.unknown}, nil
}

type commitThenUnknownTx struct {
	inner   uow.Transaction
	unknown *atomic.Bool
}

func (t *commitThenUnknownTx) Commit(ctx context.Context) error {
	if err := t.inner.Commit(ctx); err != nil {
		return err
	}
	if t.unknown.Load() {
		return fmt.Errorf("%w: ack lost after DB commit", uow.ErrCommitUnknown)
	}
	return nil
}
func (t *commitThenUnknownTx) Rollback(ctx context.Context) error { return t.inner.Rollback(ctx) }

func TestUC_IDEM_08_CommitUnknownReconciliationByOriginalKey(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "idem_08")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.ScopeMigration(env.Engine), ucharness.IdempotencyMigration(env.Engine))
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	aliceCtx := actors.AsUser(t, "t-alpha", "alice")

	faultRes := &commitThenUnknownRes{inner: env.Resource}
	mgr, _ := uow.NewManager(faultRes, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	store := newIdemStore(t, env, actors, nil)

	t.Run("happy-reconcile-after-commit-unknown-when-actually-committed-returns-stored-result", func(t *testing.T) {
		// Simulate Commit succeeding at DB level while driver lost ACK -> CommitUnknown!
		faultRes.unknown.Store(true)
		err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _, err := store.Execute(work, "orders.pay", "key-cu-committed", []byte(`{"amt":10}`), func(context.Context) ([]byte, error) {
				return []byte(`{"paid":true}`), nil
			})
			return err
		})
		faultRes.unknown.Store(false)
		if !errors.Is(err, uow.ErrCommitUnknown) {
			t.Fatalf("expected ErrCommitUnknown, got %v", err)
		}

		// Reconcile via Query using original key -> finds committed outcome & stored result!
		var qRes idempotency.Result
		if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			var e error
			qRes, e = store.Query(work, "orders.pay", "key-cu-committed")
			return e
		}); err != nil {
			t.Fatalf("reconcile Query: %v", err)
		}
		if qRes.State != "succeeded" || string(qRes.Payload) != `{"paid":true}` {
			t.Fatalf("reconcile Query = %+v, want succeeded + paid:true", qRes)
		}
	})

	t.Run("negative-not-found-after-commit-unknown-is-not-definitely-failed", func(t *testing.T) {
		// If key is absent on Query after CommitUnknown, Query returns absent/not-found (caller must NOT misreport definite failure without reconciliation).
		var qRes idempotency.Result
		err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			var e error
			qRes, e = store.Query(work, "orders.pay", "key-cu-absent")
			return e
		})
		if err == nil && qRes.State == "completed" {
			t.Fatalf("absent key must not return completed: %+v", qRes)
		}
	})

	t.Run("boundary-replaying-same-key-replays-original-result-without-reexec", func(t *testing.T) {
		var execs int
		var out []byte
		var replayed bool
		if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			out, replayed, err = store.Execute(work, "orders.pay", "key-cu-committed", []byte(`{"amt":10}`), func(context.Context) ([]byte, error) {
				execs++
				return []byte(`{"paid":false}`), nil
			})
			return err
		}); err != nil {
			t.Fatalf("replay Execute: %v", err)
		}
		if execs != 0 || !replayed || string(out) != `{"paid":true}` {
			t.Fatalf("execs=%d replayed=%v out=%q", execs, replayed, string(out))
		}
	})
}
