package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

type visitorAppLeaf struct{}

func (*visitorAppLeaf) ModuleMetadata() module.Metadata { return module.Metadata{Name: "leaf"} }

type visitorAppRoot struct {
	events *[]string
}

func (*visitorAppRoot) ModuleMetadata() module.Metadata { return module.Metadata{Name: "root"} }
func (*visitorAppRoot) DependsOn() []module.Ref         { return []module.Ref{module.Of[visitorAppLeaf]()} }
func (r *visitorAppRoot) Start(context.Context, module.Runtime) error {
	*r.events = append(*r.events, "start")
	return nil
}

func TestWithRootVisitor(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var events []string
	var visited []string
	err := Run(ctx, &visitorAppRoot{events: &events},
		WithRootVisitor(func(ctx context.Context, owner string, inst any) error {
			events = append(events, "visit:"+owner)
			visited = append(visited, owner)
			return nil
		}),
		StartupChecks(func(context.Context, module.Runtime) error {
			events = append(events, "check")
			return nil
		}),
		OnReady(cancel),
	)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(visited, ",") != "leaf,root" {
		t.Fatalf("visited=%v", visited)
	}
	if got := strings.Join(events, ","); got != "visit:leaf,visit:root,check,start" {
		t.Fatalf("events=%s", got)
	}

	// Nil visitor rejected.
	if err := Run(t.Context(), &visitorAppRoot{events: &events}, WithRootVisitor(nil)); err == nil {
		t.Fatal("expected error for nil visitor")
	}

	// Duplicate WithRootVisitor rejected.
	noop := func(context.Context, string, any) error { return nil }
	if err := Run(t.Context(), &visitorAppRoot{events: &events}, WithRootVisitor(noop), WithRootVisitor(noop)); err == nil {
		t.Fatal("expected error for duplicate WithRootVisitor")
	}

	// Error returned by visitor aborts Run before start.
	sentinel := errors.New("bad-resource")
	events = nil
	err = Run(t.Context(), &visitorAppRoot{events: &events}, WithRootVisitor(func(context.Context, string, any) error {
		return sentinel
	}))
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel, got %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("expected no start events, got %v", events)
	}
}
