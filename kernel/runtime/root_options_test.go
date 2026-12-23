package runtime_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
)

type rootOptCfg struct{ Limit int }

type rootOptModule struct {
	events       []string
	failCallback bool
	nilCallback  bool
	saved        module.RootBuilder
	canceled     context.CancelFunc
}

func (m *rootOptModule) Configure(b module.RootBuilder) error {
	m.saved = b
	m.events = append(m.events, "configure")
	type onConfig interface {
		OnConfig(func(config.Reader) error) error
		Owner() string
	}
	oc, ok := b.(onConfig)
	if !ok {
		return errors.New("rootBuilder missing OnConfig")
	}
	if oc.Owner() == "" {
		return errors.New("rootBuilder missing Owner")
	}
	if m.nilCallback {
		return oc.OnConfig(nil)
	}
	if err := options.Add(b, options.Spec[rootOptCfg]{
		Defaults: func() rootOptCfg { return rootOptCfg{Limit: 1} },
		Clone:    func(v rootOptCfg) rootOptCfg { return v },
		Bind: func(r config.Reader, v *rootOptCfg) error {
			m.events = append(m.events, "bind")
			if m.canceled != nil {
				m.canceled()
			}
			if m.failCallback {
				return errors.New("boom")
			}
			return nil
		},
		Validate: func(v rootOptCfg) error { return nil },
	}); err != nil {
		return err
	}
	if m.canceled != nil {
		return oc.OnConfig(func(config.Reader) error {
			m.events = append(m.events, "second_callback")
			return nil
		})
	}
	return nil
}

func (m *rootOptModule) Start(context.Context, module.Runtime) error {
	m.events = append(m.events, "start")
	return nil
}

func newOptHost(t *testing.T) runtime.Host {
	t.Helper()
	h, err := runtime.New(runtime.Options{
		DrainTimeout:   2 * time.Second,
		CleanupTimeout: time.Second,
	}, []config.Source{{
		Name: "defaults",
		Values: map[string]string{
			"uow.default_timeout":        "2s",
			"uow.cleanup_timeout":        "1s",
			"uow.hook_timeout":           "1s",
			"uow.max_requires_new_depth": "2",
		},
	}})
	if err != nil {
		t.Fatalf("runtime.New: %v", err)
	}
	return h
}

func TestStartRootOnConfigLifecycleAndGuards(t *testing.T) {
	t.Run("runs before seal and revokes window", func(t *testing.T) {
		m := &rootOptModule{}
		h := newOptHost(t)
		if err := runtime.StartRoot(t.Context(), h, m); err != nil {
			t.Fatalf("StartRoot: %v", err)
		}
		if got := strings.Join(m.events, ","); got != "configure,bind,start" {
			t.Fatalf("events = %s", got)
		}
		type onConfig interface {
			OnConfig(func(config.Reader) error) error
		}
		if err := m.saved.(onConfig).OnConfig(func(config.Reader) error { return nil }); err == nil {
			t.Fatal("expired OnConfig must fail")
		}
		if err := h.Stop(t.Context()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	})

	t.Run("nil callback rejected", func(t *testing.T) {
		m := &rootOptModule{nilCallback: true}
		h := newOptHost(t)
		if err := runtime.StartRoot(t.Context(), h, m); err == nil {
			t.Fatal("expected nil callback error")
		}
	})

	t.Run("callback error aborts before start", func(t *testing.T) {
		m := &rootOptModule{failCallback: true}
		h := newOptHost(t)
		err := runtime.StartRoot(t.Context(), h, m)
		if !errors.Is(err, options.ErrBind) || h.Ready() {
			t.Fatalf("err=%v ready=%v", err, h.Ready())
		}
		if strings.Contains(strings.Join(m.events, ","), "start") {
			t.Fatalf("start should not run: %v", m.events)
		}
	})

	t.Run("canceled context stops subsequent callbacks", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := &rootOptModule{canceled: cancel}
		h := newOptHost(t)
		err := runtime.StartRoot(ctx, h, m)
		if !errors.Is(err, context.Canceled) || h.Ready() {
			t.Fatalf("err=%v ready=%v", err, h.Ready())
		}
		if strings.Contains(strings.Join(m.events, ","), "second_callback") {
			t.Fatalf("second callback should not run after cancel: %v", m.events)
		}
	})

	t.Run("legacy Start unaffected", func(t *testing.T) {
		h := newOptHost(t)
		started := false
		if err := h.Start(t.Context(), []module.Module{{
			Name:    "legacy",
			Version: "0.1.0",
			Start: func(context.Context, module.Runtime) error {
				started = true
				return nil
			},
		}}); err != nil {
			t.Fatalf("legacy Start: %v", err)
		}
		if !started || !h.Ready() {
			t.Fatalf("started=%v ready=%v", started, h.Ready())
		}
		_ = h.Stop(t.Context())
	})
}
