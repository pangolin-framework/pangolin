package archguard_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func writeMiddlewareFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func testGoMod() string {
	repoRoot, _ := filepath.Abs(filepath.Join("..", ".."))
	data, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		panic(err)
	}
	var b strings.Builder
	b.WriteString("module example.com/mwtest\n\n")
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "module ") || strings.HasPrefix(line, "retract ") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString("\nrequire github.com/pangolin-framework/pangolin v0.0.0\n")
	b.WriteString("replace github.com/pangolin-framework/pangolin => " + filepath.ToSlash(repoRoot) + "\n")
	return b.String()
}

func copyRootGoSum(t *testing.T, dir string) {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(repoRoot, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckMiddlewareOrderDetectsProvenConflicts(t *testing.T) {
	dir := writeMiddlewareFixture(t, map[string]string{
		"go.mod": testGoMod(),
		"app/bad.go": `package app

import (
	"net/http"

	fe "github.com/pangolin-framework/pangolin/platform/features"
	rl "github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/scope"
	pg "github.com/pangolin-framework/pangolin/transport/http"
	pr "github.com/pangolin-framework/pangolin/transport/http/propagation"
)

func BuildBadRateLimit(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	rules := []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}}
	eng, err := rl.NewEngine(store, rules)
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	if err := a.Use(rl.Middleware(eng)); err != nil {
		return nil, err
	}
	g := a.Group()
	if err := g.Use(pg.ClientMiddleware(resolver)); err != nil {
		return nil, err
	}
	if err := g.Handle("GET /items", http.NotFoundHandler()); err != nil {
		return nil, err
	}
	return a.Build()
}

func BuildBadFeature(reg *fe.Registry, store fe.EditionStore, signer *pr.Signer, sr scope.ScopeResolver) (http.Handler, error) {
	eval, err := fe.NewPlanEvaluator(reg, store, nil)
	if err != nil {
		return nil, err
	}
	cfg := pr.MiddlewareConfig{Signer: signer, ScopeResolver: sr}
	pmw, err := pr.Middleware(cfg)
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	if err := a.Use(fe.RequireFeatureMiddleware(eval, "beta")); err != nil {
		return nil, err
	}
	if err := a.Use(pmw); err != nil {
		return nil, err
	}
	return a.BuildAround(http.NotFoundHandler())
}

func BuildBadFeatureRequireTrue(eval *fe.PlanEvaluator, signer *pr.Signer, sr scope.ScopeResolver) (http.Handler, error) {
	if eval == nil {
		return nil, nil
	}
	pmw, err := pr.Middleware(pr.MiddlewareConfig{Signer: signer, ScopeResolver: sr, AllowMissingHeader: true, RequireHeader: true})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	if err := a.Use(fe.RequireFeatureMiddleware(eval, "beta")); err != nil {
		return nil, err
	}
	if err := a.Use(pmw); err != nil {
		return nil, err
	}
	return a.BuildAround(http.NotFoundHandler())
}
`,
	})

	copyRootGoSum(t, dir)
	report, err := archguard.CheckMiddlewareOrder(archguard.MiddlewareOrderConfig{RootDir: dir})
	if err != nil {
		t.Fatalf("CheckMiddlewareOrder: %v", err)
	}
	if len(report.Unanalyzed) != 0 {
		t.Fatalf("unexpected unanalyzed packages: %+v", report.Unanalyzed)
	}
	if len(report.Warnings) != 3 {
		t.Fatalf("expected 3 warnings, got %d: %+v", len(report.Warnings), report.Warnings)
	}
	gotRules := map[string]int{}
	for _, w := range report.Warnings {
		gotRules[w.Rule]++
		if w.ConsumerLine <= 0 || w.ProducerLine <= w.ConsumerLine || w.Chain == "" || w.MissingData == "" || w.Impact == "" || !strings.Contains(w.String(), w.Rule) {
			t.Fatalf("incomplete warning: %+v", w)
		}
	}
	if gotRules[archguard.RuleMiddlewareRateLimitBeforeClient] != 1 || gotRules[archguard.RuleMiddlewareFeatureBeforePropagation] != 2 {
		t.Fatalf("unexpected rule counts: %+v", gotRules)
	}

	// Ensure blocking archguard.Check reports ZERO violations on these advisory warnings.
	vs, err := archguard.Check(archguard.Config{RootDir: dir, ModulePath: "example.com/mwtest"})
	if err != nil {
		t.Fatalf("archguard.Check: %v", err)
	}
	if len(vs) != 0 {
		t.Fatalf("ordering warnings must not become archguard violations: %+v", vs)
	}
}

func TestCheckMiddlewareOrderAvoidsFalsePositives(t *testing.T) {
	dir := writeMiddlewareFixture(t, map[string]string{
		"go.mod": testGoMod(),
		"app/ok.go": `package app

import (
	"net/http"

	fe "github.com/pangolin-framework/pangolin/platform/features"
	rl "github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/scope"
	pg "github.com/pangolin-framework/pangolin/transport/http"
	pr "github.com/pangolin-framework/pangolin/transport/http/propagation"
)

// Correct order: ClientMiddleware before ratelimit.
func CorrectOrder(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	eng, err := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	g := a.Group()
	// Child registered BEFORE parent provider; runtime still runs parent first.
	if err := g.Use(rl.Middleware(eng)); err != nil {
		return nil, err
	}
	if err := g.Handle("GET /a", http.NotFoundHandler()); err != nil {
		return nil, err
	}
	if err := a.Use(pg.ClientMiddleware(resolver)); err != nil {
		return nil, err
	}
	return a.Build()
}

// Global-only rule does not depend on ClientInfo.
func GlobalOnlyRule(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	eng, err := rl.NewEngine(store, []rl.Rule{{Name: "global", Dimension: rl.DimensionGlobal, Limit: 5}})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Use(rl.Middleware(eng))
	_ = a.Use(pg.ClientMiddleware(resolver))
	return a.BuildAround(http.NotFoundHandler())
}

// AllowMissingHeader propagation is NOT guaranteed to bind scope.
func OptionalPropagation(reg *fe.Registry, store fe.EditionStore, signer *pr.Signer, sr scope.ScopeResolver) (http.Handler, error) {
	eval, err := fe.NewPlanEvaluator(reg, store, nil)
	if err != nil {
		return nil, err
	}
	pmw, err := pr.Middleware(pr.MiddlewareConfig{Signer: signer, ScopeResolver: sr, AllowMissingHeader: true})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Use(fe.RequireFeatureMiddleware(eval, "beta"))
	_ = a.Use(pmw)
	return a.BuildAround(http.NotFoundHandler())
}

// Sibling groups are separate chains.
func SiblingGroups(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	eng, err := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	g1 := a.Group()
	g2 := a.Group()
	_ = g1.Use(rl.Middleware(eng))
	_ = g1.Handle("GET /1", http.NotFoundHandler())
	_ = g2.Use(pg.ClientMiddleware(resolver))
	_ = g2.Handle("GET /2", http.NotFoundHandler())
	return a.Build()
}

// Earlier valid provider suppresses warning.
func EarlierProvider(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	eng, err := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Use(pg.ClientMiddleware(resolver))
	_ = a.Use(rl.Middleware(eng))
	_ = a.Use(pg.ClientMiddleware(resolver))
	return a.BuildAround(http.NotFoundHandler())
}

// Escaped Application is skipped.
func Escape(a *pg.Application) {}
func EscapedApp(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	eng, err := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Use(rl.Middleware(eng))
	Escape(a)
	_ = a.Use(pg.ClientMiddleware(resolver))
	return a.BuildAround(http.NotFoundHandler())
}

// Dynamic rules slice (mutated via append) is skipped.
func DynamicRules(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	rules := []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}}
	rules = append(rules, rl.Rule{Name: "g", Dimension: rl.DimensionGlobal, Limit: 10})
	eng, err := rl.NewEngine(store, rules)
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Use(rl.Middleware(eng))
	_ = a.Use(pg.ClientMiddleware(resolver))
	return a.BuildAround(http.NotFoundHandler())
}

// Outer unknown wrapper hides outer context so no warning is emitted.
func UnknownWrap(h http.Handler) http.Handler { return h }
func WrappedUnknown(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	eng, err := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Use(rl.Middleware(eng))
	_ = a.Use(pg.ClientMiddleware(resolver))
	h, err := a.BuildAround(http.NotFoundHandler())
	if err != nil {
		return nil, err
	}
	h = UnknownWrap(h)
	return h, nil
}

// Outer known ClientMiddleware suppresses warning.
func WrappedKnownProducer(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	eng, err := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Use(rl.Middleware(eng))
	_ = a.Use(pg.ClientMiddleware(resolver))
	h, err := a.BuildAround(http.NotFoundHandler())
	if err != nil {
		return nil, err
	}
	h = pg.ClientMiddleware(resolver)(h)
	return h, nil
}

// Dynamic AllowMissingHeader is uncertain and skipped.
func DynamicPropagation(reg *fe.Registry, store fe.EditionStore, signer *pr.Signer, sr scope.ScopeResolver, allow bool) (http.Handler, error) {
	eval, err := fe.NewPlanEvaluator(reg, store, nil)
	if err != nil {
		return nil, err
	}
	pmw, err := pr.Middleware(pr.MiddlewareConfig{Signer: signer, ScopeResolver: sr, AllowMissingHeader: allow})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Use(fe.RequireFeatureMiddleware(eval, "beta"))
	_ = a.Use(pmw)
	return a.BuildAround(http.NotFoundHandler())
}

// Missing producer emits no warning.
func MissingProducer(store rl.Store) (http.Handler, error) {
	eng, err := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Use(rl.Middleware(eng))
	return a.BuildAround(http.NotFoundHandler())
}

// Unanalyzed broken file is reported under Unanalyzed, not Warnings.
`,
		"broken/bad.go": `package broken
import "github.com/pangolin-framework/pangolin/transport/http"
func Broken( {
`,
	})
	copyRootGoSum(t, dir)

	report, err := archguard.CheckMiddlewareOrder(archguard.MiddlewareOrderConfig{RootDir: dir})
	if err != nil {
		t.Fatalf("CheckMiddlewareOrder: %v", err)
	}
	if len(report.Warnings) != 0 {
		t.Fatalf("expected 0 false-positive warnings, got %+v", report.Warnings)
	}
	if len(report.Unanalyzed) != 1 || report.Unanalyzed[0].Dir != "broken" {
		t.Fatalf("expected broken package in Unanalyzed, got %+v", report.Unanalyzed)
	}
}

func TestCheckMiddlewareOrderCoverageCases(t *testing.T) {
	if _, err := archguard.CheckMiddlewareOrder(archguard.MiddlewareOrderConfig{}); err == nil {
		t.Fatal("expected error on empty RootDir")
	}
	dir := writeMiddlewareFixture(t, map[string]string{
		"go.mod": testGoMod(),
		"app/cases.go": `package app

import (
	"net/http"

	fe "github.com/pangolin-framework/pangolin/platform/features"
	rl "github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/scope"
	pg "github.com/pangolin-framework/pangolin/transport/http"
	pr "github.com/pangolin-framework/pangolin/transport/http/propagation"
)

func VarDeclAndReturn(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	var eng, err = rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	if err != nil {
		return nil, err
	}
	var a = pg.NewApplication()
	if err := a.Use(rl.Middleware(eng)); err != nil {
		return nil, err
	}
	if err := a.Use(pg.ClientMiddleware(resolver)); err != nil {
		return nil, err
	}
	h, err := a.BuildAround(http.NotFoundHandler())
	if err != nil {
		return nil, err
	}
	return pg.ClientMiddleware(resolver)(h), nil
}

func MutatedConfigAndBranch(reg *fe.Registry, store fe.EditionStore, signer *pr.Signer, sr scope.ScopeResolver, flag bool) (*pg.Application, http.Handler, error) {
	var eval *fe.PlanEvaluator
	if nil == eval {
		return nil, nil, nil
	}
	cfg := pr.MiddlewareConfig{Signer: signer, ScopeResolver: sr}
	cfg.AllowMissingHeader = true
	pmw, err := pr.Middleware(cfg)
	if err != nil {
		return nil, nil, err
	}
	a := pg.NewApplication()
	if flag {
		_ = a.Use(fe.RequireFeatureMiddleware(eval, "beta"))
	} else {
		_ = a.Use(pmw)
	}
	for range 1 {
		_ = a
	}
	rules := []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}}
	rules[0].Limit = 10
	eng, _ := rl.NewEngine(nil, rules)
	_ = a.Use(rl.Middleware(eng))
	h, err := a.BuildAround(http.NotFoundHandler())
	if err != nil {
		return nil, nil, err
	}
	return a, UnknownWrap(h), nil
}

func UnknownWrap(h http.Handler) http.Handler { return h }

func CompositeEscape(store rl.Store, resolver *pg.ClientResolver) http.Handler {
	eng, _ := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	a := pg.NewApplication()
	_ = a.Use(rl.Middleware(eng))
	_ = []*pg.Application{a}
	_ = a.Use(pg.ClientMiddleware(resolver))
	h, _ := a.BuildAround(http.NotFoundHandler())
	return h
}

func ParamAppAndFuncLit(a *pg.Application, store rl.Store, resolver *pg.ClientResolver) {
	eng, _ := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	_ = a.Use(rl.Middleware(eng))
	_ = a.Use(pg.ClientMiddleware(resolver))
	_, _ = a.BuildAround(http.NotFoundHandler())
	fn := func() (http.Handler, error) {
		b := pg.NewApplication()
		_ = b.Use(rl.Middleware(eng))
		_ = b.Use(pg.ClientMiddleware(resolver))
		return b.BuildAround(http.NotFoundHandler())
	}
	_, _ = fn()
}

func SwitchRangeSelect(ch chan int, flag bool) {
	a := pg.NewApplication()
	switch flag {
	case true:
		_ = a
	}
	var x any = flag
	switch x.(type) {
	case bool:
		_ = a
	}
	select {
	case <-ch:
		_ = a
	default:
	}
	for i := 0; i < 1; i++ {
		_ = a
	}
}

func DirectRouteMiddleware(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	eng, err := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 5}})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Handle("GET /r", http.NotFoundHandler(), rl.Middleware(eng), pg.ClientMiddleware(resolver))
	_ = a.Handle("GET /r2", http.NotFoundHandler(), rl.Middleware(eng), pg.ClientMiddleware(resolver))
	return a.Build()
}

func SkipsLocalTestApp(store rl.Store, resolver *pg.ClientResolver) {
	_ = store
	_ = resolver
	var _ = func() {
		a := pg.NewApplication()
		_ = a.Build
	}
}
`,
		"typefail/fail.go": `package typefail
import "github.com/pangolin-framework/pangolin/transport/http"
func Bad() { _ = http.DoesNotExist }
`,
		"skipped/skip.go": `package skipped
func Hi() {}
`,
		"submod/go.mod": "module example.com/submod\n\ngo 1.24\n",
		"submod/x.go":   "package submod\n",
	})
	copyRootGoSum(t, dir)
	report, err := archguard.CheckMiddlewareOrder(archguard.MiddlewareOrderConfig{
		RootDir:  dir,
		SkipDirs: []string{"skipped"},
	})
	if err != nil {
		t.Fatalf("CheckMiddlewareOrder: %v", err)
	}
	if len(report.Warnings) != 2 {
		t.Fatalf("expected 2 warnings from DirectRouteMiddleware, got %d: %+v", len(report.Warnings), report.Warnings)
	}
	if len(report.Unanalyzed) != 1 || report.Unanalyzed[0].Dir != "typefail" {
		t.Fatalf("expected typefail in Unanalyzed, got %+v", report.Unanalyzed)
	}
	// Passing missing exports file reports Unanalyzed without failing CheckMiddlewareOrder.
	r2, err := archguard.CheckMiddlewareOrder(archguard.MiddlewareOrderConfig{
		RootDir: dir,
		Exports: filepath.Join(dir, "missing.exports"),
	})
	if err != nil || len(r2.Unanalyzed) < 2 {
		t.Fatalf("missing exports: err=%v unanalyzed=%+v", err, r2.Unanalyzed)
	}
}
