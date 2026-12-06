package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_WF_05_StepBackRewindsOneStep(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		eng, _, actors := setupWF(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		var s2Runs atomic.Int64
		def := workflow.NewDefinition("rewind-wf").
			Step("s1", func(_ context.Context, sc *workflow.StepContext) error {
				return sc.SetData(map[string]int{"val": 10})
			}).
			Next("s1", "s2").
			Step("s2", func(_ context.Context, sc *workflow.StepContext) error {
				s2Runs.Add(1)
				var d map[string]int
				_ = sc.DecodeData(&d)
				d["val"] += 5
				return sc.SetData(d)
			}).
			Next("s2", "s3").
			Step("s3", func(_ context.Context, sc *workflow.StepContext) error {
				var d map[string]int
				_ = sc.DecodeData(&d)
				d["val"] += 100
				return sc.SetData(d)
			})
		if err := eng.Register(def); err != nil {
			t.Fatalf("Register: %v", err)
		}

		t.Run("happy-step-back-restores-checkpoint-and-reruns-step", func(t *testing.T) {
			inst, err := eng.Start(alphaCtx, "rewind-wf", map[string]int{"val": 0})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			inst, err = eng.StepOnce(alphaCtx, "t-alpha", inst.ID) // s1 -> at s2 (val=10)
			if err != nil {
				t.Fatalf("StepOnce s1: %v", err)
			}
			inst, err = eng.StepOnce(alphaCtx, "t-alpha", inst.ID) // s2 -> at s3 (val=15)
			if err != nil || inst.CurrentStep != "s3" {
				t.Fatalf("StepOnce s2 = (%+v, %v), want CurrentStep=s3", inst, err)
			}

			rewound, err := eng.StepBack(alphaCtx, inst.ID)
			if err != nil || rewound.CurrentStep != "s2" || rewound.Status != workflow.StatusRunning {
				t.Fatalf("StepBack = (%+v, %v), want CurrentStep=s2 StatusRunning", rewound, err)
			}
			var state struct {
				Data struct{ Val int } `json:"data"`
			}
			if err := json.Unmarshal([]byte(rewound.StateJSON), &state); err != nil || state.Data.Val != 10 {
				t.Fatalf("rewound checkpoint data = %+v (raw=%s), want val=10", state, rewound.StateJSON)
			}

			// Re-run s2 and s3 to completion.
			inst, err = eng.StepOnce(alphaCtx, "t-alpha", rewound.ID)
			if err != nil {
				t.Fatalf("StepOnce s2 replay: %v", err)
			}
			inst, err = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
			if err != nil || inst.Status != workflow.StatusCompleted || s2Runs.Load() != 2 {
				t.Fatalf("final inst=%+v err=%v s2Runs=%d", inst, err, s2Runs.Load())
			}
			// Completed instance cannot StepBack.
			if _, err := eng.StepBack(alphaCtx, inst.ID); !errors.Is(err, workflow.ErrStateTransition) {
				t.Fatalf("StepBack completed err = %v, want ErrStateTransition", err)
			}
		})

		t.Run("negative-no-checkpoint-and-cross-tenant-rejected", func(t *testing.T) {
			fresh, err := eng.Start(alphaCtx, "rewind-wf", map[string]int{"val": 1})
			if err != nil {
				t.Fatalf("Start fresh: %v", err)
			}
			if _, err := eng.StepBack(alphaCtx, fresh.ID); !errors.Is(err, workflow.ErrNoCheckpoint) {
				t.Fatalf("StepBack without checkpoint err = %v, want ErrNoCheckpoint", err)
			}
			if _, err := eng.StepBack(betaCtx, fresh.ID); !errors.Is(err, workflow.ErrNotFound) {
				t.Fatalf("cross-tenant StepBack err = %v, want ErrNotFound", err)
			}
		})

		t.Run("boundary-empty-id-and-missing-scope-rejected", func(t *testing.T) {
			if _, err := eng.StepBack(alphaCtx, "   "); !errors.Is(err, workflow.ErrInvalid) {
				t.Fatalf("empty id StepBack err = %v, want ErrInvalid", err)
			}
			if _, err := eng.StepBack(context.Background(), "any-id"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("unscoped StepBack err = %v, want scope.ErrDenied", err)
			}
		})
	})
}

func TestUC_WF_10_StepOutboxPublishAtomicWithStep(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		eng, mgr, actors := setupWF(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		obxTbl := env.Observer.Table("pangolin_events", "outbox")

		var shouldFail atomic.Bool
		def := workflow.NewDefinition("outbox-wf").
			Step("emit", func(ctx context.Context, sc *workflow.StepContext) error {
				if err := sc.Publish(ctx, map[string]string{"inst": sc.InstanceID}); err != nil {
					return err
				}
				if shouldFail.Load() {
					return errors.New("step-aborted-after-publish")
				}
				return sc.SetData(map[string]bool{"emitted": true})
			})
		if err := eng.Register(def); err != nil {
			t.Fatalf("Register: %v", err)
		}

		t.Run("happy-step-publish-commits-outbox-in-same-transaction", func(t *testing.T) {
			shouldFail.Store(false)
			before := env.Observer.Count(t, obxTbl, "tenant_id='t-alpha'")
			inst, err := eng.Start(alphaCtx, "outbox-wf", nil)
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			inst, err = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
			if err != nil || inst.Status != workflow.StatusCompleted {
				t.Fatalf("StepOnce = (%+v, %v), want StatusCompleted", inst, err)
			}
			after := env.Observer.Count(t, obxTbl, "tenant_id='t-alpha'")
			if after != before+1 {
				t.Fatalf("outbox count delta = %d -> %d, want +1", before, after)
			}
		})

		t.Run("negative-step-failure-rolls-back-outbox-atomically", func(t *testing.T) {
			shouldFail.Store(true)
			before := env.Observer.Count(t, obxTbl, "tenant_id='t-alpha'")
			inst, err := eng.Start(alphaCtx, "outbox-wf", nil)
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			_, _ = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
			after := env.Observer.Count(t, obxTbl, "tenant_id='t-alpha'")
			if after != before {
				t.Fatalf("failed step committed outbox event: count %d -> %d", before, after)
			}
		})

		t.Run("boundary-step-publish-without-outbox-configured-fails-with-ErrInvalid", func(t *testing.T) {
			stNoObx, err := wfdb.NewStore(env.DB, env.Dialect)
			if err != nil {
				t.Fatalf("NewStore: %v", err)
			}
			engNoObx, err := workflow.NewEngine(stNoObx,
				workflow.WithClock(clk.Now),
				workflow.WithLocker(lock.NewMemory(lock.WithClock(clk.Now))),
				workflow.WithUOWManager(mgr),
			)
			if err != nil {
				t.Fatalf("NewEngine without outbox: %v", err)
			}
			var pubErr error
			_ = engNoObx.Register(workflow.NewDefinition("no-obx-wf").Step("emit", func(ctx context.Context, sc *workflow.StepContext) error {
				pubErr = sc.Publish(ctx, map[string]string{"x": "1"})
				return pubErr
			}))
			inst, err := engNoObx.Start(alphaCtx, "no-obx-wf", nil)
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			_, _ = engNoObx.StepOnce(alphaCtx, "t-alpha", inst.ID)
			if !errors.Is(pubErr, workflow.ErrInvalid) {
				t.Fatalf("Publish without outbox err = %v, want ErrInvalid", pubErr)
			}
		})
	})
}

func TestUC_WF_11_NewEngineResumesPersistedV1State(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		eng1, mgr, actors := setupWF(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		var gotStage1 int
		def := workflow.NewDefinition("durable-resume").
			Step("stage1", func(_ context.Context, sc *workflow.StepContext) error {
				return sc.SetData(map[string]int{"stage1": 42})
			}).
			Next("stage1", "stage2").
			Step("stage2", func(_ context.Context, sc *workflow.StepContext) error {
				var d struct{ Stage1 int }
				_ = sc.DecodeData(&d)
				gotStage1 = d.Stage1
				return sc.SetData(map[string]int{"stage1": d.Stage1, "stage2": 99})
			})
		if err := eng1.Register(def); err != nil {
			t.Fatalf("eng1.Register: %v", err)
		}

		var instID string
		t.Run("happy-fresh-engine-continues-pangolin-v1-state-to-completion", func(t *testing.T) {
			inst, err := eng1.Start(alphaCtx, "durable-resume", nil)
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			if inst.StateFormat != workflow.StateFormatV1 {
				t.Fatalf("StateFormat = %q, want %q", inst.StateFormat, workflow.StateFormatV1)
			}
			instID = inst.ID
			inst, err = eng1.StepOnce(alphaCtx, "t-alpha", instID)
			if err != nil || inst.CurrentStep != "stage2" || inst.StateFormat != workflow.StateFormatV1 {
				t.Fatalf("after stage1 inst = (%+v, %v)", inst, err)
			}

			// Construct a brand-new Engine backed by the same persistent DB.
			st2, err := wfdb.NewStore(env.DB, env.Dialect)
			if err != nil {
				t.Fatalf("wfdb.NewStore: %v", err)
			}
			eng2, err := workflow.NewEngine(st2,
				workflow.WithClock(clk.Now),
				workflow.WithLocker(lock.NewMemory(lock.WithClock(clk.Now))),
				workflow.WithUOWManager(mgr),
			)
			if err != nil {
				t.Fatalf("NewEngine eng2: %v", err)
			}
			if err := eng2.Register(def); err != nil {
				t.Fatalf("eng2.Register: %v", err)
			}

			fin, err := eng2.StepOnce(alphaCtx, "t-alpha", instID)
			if err != nil || fin.Status != workflow.StatusCompleted || gotStage1 != 42 {
				t.Fatalf("resumed completion = (%+v, %v) gotStage1=%d", fin, err, gotStage1)
			}
		})

		t.Run("negative-new-engine-without-definition-rejects-StepOnce", func(t *testing.T) {
			inst2, err := eng1.Start(alphaCtx, "durable-resume", nil)
			if err != nil {
				t.Fatalf("Start 2: %v", err)
			}
			st3, _ := wfdb.NewStore(env.DB, env.Dialect)
			eng3, err := workflow.NewEngine(st3, workflow.WithClock(clk.Now), workflow.WithUOWManager(mgr))
			if err != nil {
				t.Fatalf("NewEngine eng3: %v", err)
			}
			if _, err := eng3.StepOnce(alphaCtx, "t-alpha", inst2.ID); !errors.Is(err, workflow.ErrNotFound) {
				t.Fatalf("unregistered definition StepOnce err = %v, want ErrNotFound", err)
			}
		})

		t.Run("boundary-persisted-state-format-is-pangolin-v1-and-tenant-isolated", func(t *testing.T) {
			instTbl := env.Observer.Table("pangolin_workflow", "instances")
			if env.Observer.Count(t, instTbl, "id='"+instID+"' AND state_format='pangolin/v1'") != 1 {
				t.Fatal("expected state_format='pangolin/v1' persisted in instances table")
			}
			if _, err := eng1.Get(betaCtx, instID); !errors.Is(err, workflow.ErrNotFound) {
				t.Fatalf("beta Get alpha instance err = %v, want ErrNotFound", err)
			}
		})
	})
}
