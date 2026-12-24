package app_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/uid"
)

type appUIDMod struct {
	got uid.UUID
}

func (*appUIDMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "appuid", Version: "0.1.0"}
}

func (m *appUIDMod) Start(ctx context.Context, rt module.Runtime) error {
	gen, err := module.Resolve[uid.Generator](ctx, rt.Services())
	if err != nil {
		return err
	}
	m.got, err = gen.NewUUID()
	return err
}

func TestAppWithUID(t *testing.T) {
	seed := uid.MustParse("deadbeef-dead-7eef-8ead-beefdeadbeef")
	mod := &appUIDMod{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- app.Run(ctx, mod,
			app.WithUID(uid.NewFake(seed)),
			app.OnReady(func() { close(ready) }),
		)
	}()

	<-ready
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("app.Run: %v", err)
	}
	if mod.got != seed {
		t.Fatalf("module observed %s, want %s", mod.got, seed)
	}
}
