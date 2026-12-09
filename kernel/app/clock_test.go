package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

type appClockMod struct {
	got time.Time
}

func (*appClockMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "appclock", Version: "0.1.0"}
}

func (m *appClockMod) Start(ctx context.Context, rt module.Runtime) error {
	clk, err := module.Resolve[clock.Clock](ctx, rt.Services())
	if err != nil {
		return err
	}
	m.got = clk.Now()
	return nil
}

func TestAppWithClockAndOnReady(t *testing.T) {
	fake := clock.NewSentinelFake()
	mod := &appClockMod{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- app.Run(ctx, mod,
			app.WithClock(fake),
			app.OnReady(func() { close(ready) }),
		)
	}()

	<-ready
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("app.Run: %v", err)
	}
	if !mod.got.Equal(clock.SentinelTime) {
		t.Fatalf("module observed %v, want %v", mod.got, clock.SentinelTime)
	}
}
