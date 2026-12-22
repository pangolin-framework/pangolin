package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

type visitorOpts struct {
	Value string
}

type visitorLeaf struct {
	dependsCalls int
	events       *[]string
	opts         options.Options[visitorOpts]
}

func (m *visitorLeaf) ModuleMetadata() module.Metadata { return module.Metadata{Name: "leaf"} }
func (m *visitorLeaf) DependsOn() []module.Ref {
	m.dependsCalls++
	return nil
}
func (m *visitorLeaf) Configure(b module.RootBuilder) error {
	*m.events = append(*m.events, "configure:leaf")
	return options.Add(b, options.Spec[visitorOpts]{
		Defaults: func() visitorOpts { return visitorOpts{Value: "default"} },
		Bind: func(r config.Reader, v *visitorOpts) error {
			if raw, ok := r.Lookup("visitor.value"); ok {
				v.Value = raw
			}
			return nil
		},
		Validate: func(v visitorOpts) error {
			if v.Value == "" {
				return options.NewFieldError("visitor.value", "empty")
			}
			return nil
		},
		Clone: func(v visitorOpts) visitorOpts { return v },
	})
}
func (m *visitorLeaf) Start(ctx context.Context, rt module.Runtime) error {
	*m.events = append(*m.events, "start:leaf")
	o, err := module.Resolve[options.Options[visitorOpts]](ctx, rt.Services())
	if err != nil {
		return err
	}
	m.opts = o
	return nil
}

type visitorRoot struct {
	dependsCalls int
	events       *[]string
	leaf         *visitorLeaf
	started      bool
}

func (m *visitorRoot) ModuleMetadata() module.Metadata { return module.Metadata{Name: "root"} }
func (m *visitorRoot) DependsOn() []module.Ref {
	m.dependsCalls++
	return []module.Ref{module.Of[visitorLeaf]()}
}
func (m *visitorRoot) Configure(module.RootBuilder) error {
	*m.events = append(*m.events, "configure:root")
	return nil
}
func (m *visitorRoot) Start(context.Context, module.Runtime) error {
	m.started = true
	*m.events = append(*m.events, "start:root")
	return nil
}

type visitorCycleA struct{}
type visitorCycleB struct{}

func (*visitorCycleA) ModuleMetadata() module.Metadata { return module.Metadata{Name: "cycle-a"} }
func (*visitorCycleA) DependsOn() []module.Ref         { return []module.Ref{module.Of[visitorCycleB]()} }
func (*visitorCycleB) ModuleMetadata() module.Metadata { return module.Metadata{Name: "cycle-b"} }
func (*visitorCycleB) DependsOn() []module.Ref         { return []module.Ref{module.Of[visitorCycleA]()} }

type stubNoVisitorHost struct{}

func (stubNoVisitorHost) Start(context.Context, []module.Module) error { return nil }
func (stubNoVisitorHost) Ready() bool                                  { return false }
func (stubNoVisitorHost) Stop(context.Context) error                   { return nil }

func visitorTestDefaults(extra map[string]string) []config.Source {
	vals := map[string]string{
		"uow.default_timeout":        "5s",
		"uow.cleanup_timeout":        "2s",
		"uow.hook_timeout":           "1s",
		"uow.max_requires_new_depth": "4",
	}
	for k, v := range extra {
		vals[k] = v
	}
	return []config.Source{{Name: "defaults", Values: vals}}
}

func TestStartRootWithVisitorSinglePassOrdering(t *testing.T) {
	var events []string
	leaf := &visitorLeaf{events: &events}
	root := &visitorRoot{events: &events, leaf: leaf}
	var hostRef Host
	hostRef, err := New(Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		StartupChecks: []func(context.Context, module.Runtime) error{
			func(context.Context, module.Runtime) error {
				events = append(events, "check")
				if hostRef.Ready() {
					return errors.New("host ready during startup check")
				}
				return nil
			},
		},
	}, visitorTestDefaults(map[string]string{"visitor.value": "from-config"}))
	if err != nil {
		t.Fatal(err)
	}
	var visited []string
	err = StartRootWithVisitor(t.Context(), hostRef, func(ctx context.Context, owner string, inst any) error {
		if hostRef.Ready() {
			t.Fatal("host must not be ready during visitor")
		}
		events = append(events, "visit:"+owner)
		visited = append(visited, owner)
		if owner == "leaf" && inst != leaf {
			t.Fatalf("unexpected leaf instance: %T", inst)
		}
		if owner == "root" && inst != root {
			t.Fatalf("unexpected root instance: %T", inst)
		}
		return nil
	}, root, leaf)
	if err != nil {
		t.Fatal(err)
	}
	if !hostRef.Ready() || !root.started {
		t.Fatal("expected ready host and started root")
	}
	if root.dependsCalls != 1 || leaf.dependsCalls != 1 {
		t.Fatalf("expected single-pass DependsOn, got root=%d leaf=%d", root.dependsCalls, leaf.dependsCalls)
	}
	if leaf.opts.Value().Value != "from-config" {
		t.Fatalf("expected materialized option value, got %q", leaf.opts.Value().Value)
	}
	wantEvents := "configure:leaf,configure:root,visit:leaf,visit:root,check,start:leaf,start:root"
	if got := strings.Join(events, ","); got != wantEvents {
		t.Fatalf("events mismatch:\ngot:  %s\nwant: %s", got, wantEvents)
	}
	if got := strings.Join(visited, ","); got != "leaf,root" {
		t.Fatalf("visited=%s want leaf,root", got)
	}
	if err := hostRef.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestStartRootWithVisitorFailuresAndGuards(t *testing.T) {
	// Nil host, typed-nil host, nil visitor, unsupported custom host.
	var typedNil *host
	for _, tc := range []struct {
		name  string
		h     Host
		visit RootVisitor
	}{
		{"nil-host", nil, func(context.Context, string, any) error { return nil }},
		{"typed-nil-host", typedNil, func(context.Context, string, any) error { return nil }},
		{"nil-visitor", stubNoVisitorHost{}, nil},
		{"unsupported-host", stubNoVisitorHost{}, func(context.Context, string, any) error { return nil }},
	} {
		if err := StartRootWithVisitor(t.Context(), tc.h, tc.visit, &visitorRoot{events: new([]string)}); err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
	}
	// Direct StartRootWithVisitor on concrete host rejects nil visitor without marking attempted.
	h, err := New(Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, visitorTestDefaults(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.(VisitingRootHost).StartRootWithVisitor(t.Context(), nil, []any{&visitorRoot{events: new([]string)}}); err == nil {
		t.Fatal("expected error for nil visitor")
	}

	// Invalid graph produces zero visitor calls.
	called := 0
	if err := StartRootWithVisitor(t.Context(), h, func(context.Context, string, any) error {
		called++
		return nil
	}, &visitorCycleA{}); err == nil {
		t.Fatal("expected cycle error")
	}
	if called != 0 || h.Ready() {
		t.Fatalf("expected 0 visitor calls and not ready, got called=%d ready=%v", called, h.Ready())
	}

	// Visitor error aborts before StartupChecks and Start, preserving errors.Is.
	sentinel := errors.New("boom")
	var events []string
	leaf := &visitorLeaf{events: &events}
	root := &visitorRoot{events: &events}
	checkRan := false
	h2, err := New(Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		StartupChecks: []func(context.Context, module.Runtime) error{
			func(context.Context, module.Runtime) error {
				checkRan = true
				return nil
			},
		},
	}, visitorTestDefaults(nil))
	if err != nil {
		t.Fatal(err)
	}
	err = StartRootWithVisitor(t.Context(), h2, func(ctx context.Context, owner string, _ any) error {
		if owner == "root" {
			return sentinel
		}
		return nil
	}, root, leaf)
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel cause, got %v", err)
	}
	if checkRan || root.started || h2.Ready() {
		t.Fatalf("expected no checks/start/ready on visitor error: check=%v start=%v ready=%v", checkRan, root.started, h2.Ready())
	}

	// Context cancellation between visitor calls aborts startup.
	ctx, cancel := context.WithCancel(t.Context())
	events = nil
	leaf2 := &visitorLeaf{events: &events}
	root2 := &visitorRoot{events: &events}
	h3, err := New(Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, visitorTestDefaults(nil))
	if err != nil {
		t.Fatal(err)
	}
	visits := 0
	err = StartRootWithVisitor(ctx, h3, func(context.Context, string, any) error {
		visits++
		cancel()
		return nil
	}, root2, leaf2)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if visits != 1 || root2.started || h3.Ready() {
		t.Fatalf("unexpected state after cancel: visits=%d started=%v ready=%v", visits, root2.started, h3.Ready())
	}

	// Visitor panic cleans up and rethrows unchanged.
	events = nil
	leaf3 := &visitorLeaf{events: &events}
	root3 := &visitorRoot{events: &events}
	h4, err := New(Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, visitorTestDefaults(nil))
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if rec := recover(); rec != "visit-panic" {
				t.Fatalf("expected visit-panic, got %v", rec)
			}
		}()
		_ = StartRootWithVisitor(t.Context(), h4, func(context.Context, string, any) error {
			panic("visit-panic")
		}, root3, leaf3)
	}()
	if h4.Ready() || root3.started {
		t.Fatal("host must not start or become ready after visitor panic")
	}

	// StartRoot rejects typed-nil host cleanly too.
	if err := StartRoot(t.Context(), typedNil, &visitorRoot{events: new([]string)}); err == nil {
		t.Fatal("expected error for typed-nil host in StartRoot")
	}
}
