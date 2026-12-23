package options_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

type cfg struct {
	Limit  int
	Keys   []string
	Labels map[string]int
}

type cfgOptions = options.Options[cfg]

func defaultCfg() cfg {
	return cfg{
		Limit:  1,
		Keys:   []string{"a"},
		Labels: map[string]int{"x": 1},
	}
}

func cloneCfg(v cfg) cfg {
	v.Keys = slices.Clone(v.Keys)
	v.Labels = maps.Clone(v.Labels)
	return v
}

func makeSpec(steps ...options.Configure[cfg]) options.Spec[cfg] {
	return options.Spec[cfg]{
		Defaults:  defaultCfg,
		Configure: steps,
		Clone:     cloneCfg,
		Bind: func(r config.Reader, v *cfg) error {
			if raw, ok := r.Lookup("test.limit"); ok {
				n, err := strconv.Atoi(raw)
				if err != nil {
					return err
				}
				v.Limit = n
			}
			return nil
		},
		Validate: func(v cfg) error {
			if v.Limit < 1 {
				return errors.New("sensitive-marker")
			}
			return nil
		},
	}
}

func src(name, val string) config.Source {
	return config.Source{Name: name, Values: map[string]string{"test.limit": val}}
}

type svc struct{ opts cfgOptions }

type ownerMod struct {
	spec      options.Spec[cfg]
	useCustom bool
	steps     []options.Configure[cfg]
	events    []string
	export    bool
	duplicate bool
	reserved  string
	saved     module.RootBuilder
	got       cfg
	mu        sync.Mutex
}

func (o *ownerMod) record(s string) {
	o.mu.Lock()
	o.events = append(o.events, s)
	o.mu.Unlock()
}

func (o *ownerMod) PreConfigure(b module.RootBuilder) error {
	o.record("pre")
	if o.reserved != "" {
		return b.SetDefault("test.limit", o.reserved)
	}
	return nil
}

func (o *ownerMod) Configure(b module.RootBuilder) error {
	o.record("register")
	o.saved = b
	s := makeSpec(o.steps...)
	if o.useCustom {
		s = o.spec
	} else {
		baseDefaults := s.Defaults
		s.Defaults = func() cfg {
			o.record("defaults")
			return baseDefaults()
		}
	}
	if err := options.Add(b, s); err != nil {
		return err
	}
	if o.duplicate {
		return options.Add(b, s)
	}
	if o.export {
		if err := b.Services().Export(module.Contract[cfgOptions]()); err != nil {
			return err
		}
	}
	return module.AddSingleton(b.Services(), func(v cfgOptions) *svc {
		o.record("factory")
		return &svc{opts: v}
	})
}

func (o *ownerMod) PostConfigure(module.RootBuilder) error {
	o.record("post")
	return nil
}

func (o *ownerMod) Start(ctx context.Context, r module.Runtime) error {
	o.record("start")
	x, err := module.Resolve[*svc](ctx, r.Services())
	if err != nil {
		return err
	}
	o.got = x.opts.Value()
	if len(o.got.Keys) > 0 {
		o.got.Keys[0] = "mutated"
	}
	if o.got.Labels != nil {
		o.got.Labels["x"] = 999
	}
	fresh := x.opts.Value()
	if len(fresh.Keys) > 0 && fresh.Keys[0] != "a" {
		return errors.New("slice alias leaked")
	}
	if fresh.Labels != nil && fresh.Labels["x"] != 1 {
		return errors.New("map alias leaked")
	}
	return nil
}

func (o *ownerMod) Stop(context.Context, module.Runtime) error {
	o.record("stop")
	return nil
}

func runOwner(t *testing.T, o *ownerMod, opts ...app.RunOption) error {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	all := append(opts,
		app.StartupChecks(func(ctx context.Context, r module.Runtime) error {
			o.record("check")
			_, err := module.Resolve[cfgOptions](ctx, r.Services())
			return err
		}),
		app.OnReady(func() {
			o.record("ready")
			cancel()
		}),
	)
	return app.Run(ctx, o, all...)
}

func TestPrecedenceAndLifecycleOrder(t *testing.T) {
	for i, want := range []int{3, 4, 5, 6, 7, 8} {
		t.Run(fmt.Sprint(want), func(t *testing.T) {
			o := &ownerMod{
				steps: []options.Configure[cfg]{
					func(c *cfg) error { c.Limit++; return nil },
					func(c *cfg) error { c.Limit++; return nil },
				},
			}
			if i > 0 {
				o.reserved = "4"
			}
			layers := []config.Source{
				src("defaults", "5"),
				src("file", "6"),
				src("environment", "7"),
				src("cli", "8"),
			}[:max(0, i-1)]
			slices.Reverse(layers)
			if err := runOwner(t, o, app.Sources(layers...)); err != nil {
				t.Fatalf("runOwner: %v", err)
			}
			if o.got.Limit != want {
				t.Fatalf("limit = %d, want %d", o.got.Limit, want)
			}
			gotEvents := strings.Join(o.events, ",")
			// Seal eagerly constructs Singleton before StartupChecks.
			wantEvents := "pre,register,post,defaults,factory,check,start,ready,stop"
			if gotEvents != wantEvents {
				t.Fatalf("events = %s, want %s", gotEvents, wantEvents)
			}
			if err := options.Add(o.saved, makeSpec()); err == nil || !strings.Contains(err.Error(), "revoked") {
				t.Fatalf("stashed builder should fail after hook exit, got %v", err)
			}
		})
	}
}

func TestMultipleDefaultsAndSnapshotIsolation(t *testing.T) {
	var retained *cfg
	s := makeSpec(
		func(c *cfg) error {
			retained = c
			c.Limit = 10
			return nil
		},
		func(c *cfg) error {
			c.Limit = 11
			return nil
		},
	)
	baseValidate := s.Validate
	s.Validate = func(v cfg) error {
		v.Keys[0] = "validator-edit"
		v.Labels["x"] = 77
		return baseValidate(v)
	}
	o := &ownerMod{useCustom: true, spec: s}
	if err := runOwner(t, o, app.Sources(src("defaults", "20"), src("defaults", "21"))); err != nil {
		t.Fatalf("runOwner: %v", err)
	}
	retained.Keys[0] = "late-edit"
	retained.Labels["x"] = 88
	if o.got.Limit != 21 {
		t.Fatalf("limit = %d, want 21", o.got.Limit)
	}
}

func TestTwoHostsAndOperationScopesBindOnce(t *testing.T) {
	source := src("environment", "80")
	for _, want := range []int{80, 81} {
		var binds int
		var read [2]int
		m := &scopeCheckMod{
			onBind: func() { binds++ },
			onRead: func(i int, v int) { read[i] = v },
			mutate: func() { source.Values["test.limit"] = "81" },
		}
		ctx, cancel := context.WithCancel(t.Context())
		if err := app.Run(ctx, m, app.Sources(source), app.OnReady(cancel)); err != nil {
			cancel()
			t.Fatalf("run: %v", err)
		}
		cancel()
		if read != [2]int{want, want} || binds != 1 {
			t.Fatalf("read=%v binds=%d want=[%d %d],1", read, binds, want, want)
		}
	}
}

type scopeCheckMod struct {
	onBind func()
	onRead func(int, int)
	mutate func()
}

func (m *scopeCheckMod) Configure(b module.RootBuilder) error {
	s := makeSpec()
	orig := s.Bind
	s.Bind = func(r config.Reader, v *cfg) error {
		m.onBind()
		return orig(r, v)
	}
	return options.Add(b, s)
}

func (m *scopeCheckMod) Start(ctx context.Context, r module.Runtime) error {
	for i := range 2 {
		sc, err := r.OpenScope(ctx)
		if err != nil {
			return err
		}
		v, err := module.Resolve[cfgOptions](ctx, sc)
		if closeErr := errors.Join(err, sc.Close(ctx)); closeErr != nil {
			return closeErr
		}
		m.onRead(i, v.Value().Limit)
		m.mutate()
	}
	return nil
}

func TestValidationAndPanicSafety(t *testing.T) {
	cases := []struct {
		name      string
		o         *ownerMod
		sources   []config.Source
		wantKind  error
		wantStage options.Stage
		wantField string
		wantCode  string
	}{
		{
			name:      "bind error redacted",
			o:         &ownerMod{},
			sources:   []config.Source{src("cli", "sensitive-marker")},
			wantKind:  options.ErrBind,
			wantStage: options.StageBind,
		},
		{
			name:      "validate error redacted",
			o:         &ownerMod{},
			sources:   []config.Source{src("file", "0")},
			wantKind:  options.ErrValidate,
			wantStage: options.StageValidate,
		},
		{
			name: "validate field error safe",
			o: &ownerMod{useCustom: true, spec: func() options.Spec[cfg] {
				s := makeSpec()
				s.Validate = func(v cfg) error { return options.NewFieldError("test.limit", "out_of_range") }
				return s
			}()},
			wantKind:  options.ErrValidate,
			wantStage: options.StageValidate,
			wantField: "test.limit",
			wantCode:  "out_of_range",
		},
		{
			name:      "configure error redacted",
			o:         &ownerMod{steps: []options.Configure[cfg]{func(*cfg) error { return errors.New("sensitive-marker") }}},
			wantKind:  options.ErrConfigure,
			wantStage: options.StageConfigure,
		},
		{
			name:      "configure panic redacted",
			o:         &ownerMod{steps: []options.Configure[cfg]{func(*cfg) error { panic("sensitive-marker") }}},
			wantKind:  options.ErrConfigure,
			wantStage: options.StageConfigure,
			wantCode:  "panic",
		},
		{
			name: "defaults panic redacted",
			o: &ownerMod{useCustom: true, spec: func() options.Spec[cfg] {
				s := makeSpec()
				s.Defaults = func() cfg { panic("sensitive-marker") }
				return s
			}()},
			wantKind:  options.ErrFreeze,
			wantStage: options.StageDefaults,
			wantCode:  "panic",
		},
		{
			name: "bind panic redacted",
			o: &ownerMod{useCustom: true, spec: func() options.Spec[cfg] {
				s := makeSpec()
				s.Bind = func(config.Reader, *cfg) error { panic("sensitive-marker") }
				return s
			}()},
			wantKind:  options.ErrBind,
			wantStage: options.StageBind,
			wantCode:  "panic",
		},
		{
			name: "validate panic redacted",
			o: &ownerMod{useCustom: true, spec: func() options.Spec[cfg] {
				s := makeSpec()
				s.Validate = func(cfg) error { panic("sensitive-marker") }
				return s
			}()},
			wantKind:  options.ErrValidate,
			wantStage: options.StageValidate,
			wantCode:  "panic",
		},
		{
			name:      "duplicate add",
			o:         &ownerMod{duplicate: true},
			wantKind:  nil,
			wantStage: "",
		},
		{
			name:     "kernel rule failure",
			o:        &ownerMod{},
			sources:  []config.Source{{Name: "cli", Values: map[string]string{"uow.default_timeout": "sensitive-marker"}}},
			wantKind: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := runOwner(t, tc.o, app.Sources(tc.sources...))
			if err == nil {
				t.Fatal("expected error")
			}
			if strings.Contains(fmt.Sprintf("%+v", err), "sensitive-marker") {
				t.Fatalf("error leaked sensitive data: %+v", err)
			}
			if tc.wantKind != nil {
				if !errors.Is(err, tc.wantKind) {
					t.Fatalf("err=%v want %v", err, tc.wantKind)
				}
				var optErr *options.Error
				if !errors.As(err, &optErr) {
					t.Fatalf("expected *options.Error, got %T", err)
				}
				if optErr.Stage != tc.wantStage || optErr.Field != tc.wantField || optErr.Code != tc.wantCode {
					t.Fatalf("unexpected Error metadata: %+v", optErr)
				}
			}
			for _, forbidden := range []string{"factory", "check", "start", "ready", "stop"} {
				if slices.Contains(tc.o.events, forbidden) {
					t.Fatalf("should not reach %s, events=%v", forbidden, tc.o.events)
				}
			}
		})
	}
}

type plainRootBuilder struct{}

func (*plainRootBuilder) SetDefault(string, string) error { return nil }
func (*plainRootBuilder) Services() module.Services       { return nil }
func (*plainRootBuilder) Provide(di.Provider) error       { return nil }
func (*plainRootBuilder) Replace(di.Provider, string) error {
	return nil
}

func TestInvalidSpecsAndHelpers(t *testing.T) {
	if err := options.Add[cfg](nil, makeSpec()); !errors.Is(err, options.ErrUnsupportedBuilder) {
		t.Fatalf("nil builder: %v", err)
	}
	var typedNil *plainRootBuilder
	if err := options.Add[cfg](typedNil, makeSpec()); !errors.Is(err, options.ErrUnsupportedBuilder) {
		t.Fatalf("typed nil builder: %v", err)
	}
	if err := options.Add[cfg](&plainRootBuilder{}, makeSpec()); !errors.Is(err, options.ErrUnsupportedBuilder) {
		t.Fatalf("unsupported builder: %v", err)
	}
	if _, err := options.NewStatic(defaultCfg(), nil); !errors.Is(err, options.ErrInvalidSpec) {
		t.Fatalf("nil clone: %v", err)
	}
	st, err := options.NewStatic(defaultCfg(), cloneCfg)
	if err != nil {
		t.Fatalf("NewStatic: %v", err)
	}
	v1 := st.Value()
	v1.Keys[0] = "changed"
	if st.Value().Keys[0] != "a" {
		t.Fatal("NewStatic did not isolate clone")
	}
	var zero cfgOptions
	if zero.Value().Limit != 0 {
		t.Fatal("zero options should return zero value")
	}
	var nilErr *options.Error
	if nilErr.Error() == "" || nilErr.Unwrap() != nil {
		t.Fatal("nil *options.Error contract failed")
	}
	var nilField *options.FieldError
	if nilField.Error() == "" {
		t.Fatal("nil *options.FieldError contract failed")
	}
	if options.NewFieldError("a", "").Error() != "field=a" ||
		options.NewFieldError("", "bad").Error() != "code=bad" ||
		options.NewFieldError("a", "bad").Error() != "field=a code=bad" ||
		options.NewFieldError("", "").Error() != "invalid field" {
		t.Fatal("unexpected FieldError formatting")
	}
	// Missing spec fields and nil Configure element inside Configure hook.
	badSpecs := []struct {
		name  string
		spec  options.Spec[cfg]
		field string
	}{
		{"defaults", func() options.Spec[cfg] { s := makeSpec(); s.Defaults = nil; return s }(), "defaults"},
		{"bind", func() options.Spec[cfg] { s := makeSpec(); s.Bind = nil; return s }(), "bind"},
		{"validate", func() options.Spec[cfg] { s := makeSpec(); s.Validate = nil; return s }(), "validate"},
		{"clone", func() options.Spec[cfg] { s := makeSpec(); s.Clone = nil; return s }(), "clone"},
		{"nil configure", makeSpec(nil), "configure[0]"},
	}
	for _, tc := range badSpecs {
		t.Run(tc.name, func(t *testing.T) {
			o := &ownerMod{useCustom: true, spec: tc.spec}
			err := runOwner(t, o)
			var optErr *options.Error
			if !errors.Is(err, options.ErrInvalidSpec) || !errors.As(err, &optErr) || optErr.Field != tc.field {
				t.Fatalf("got err=%v optErr=%+v want field=%s", err, optErr, tc.field)
			}
		})
	}
}

type consumerMod struct {
	direct  bool
	replace bool
	reason  string
	got     int
}

func (m *consumerMod) DependsOn() []module.Ref {
	if m.direct {
		return []module.Ref{module.Of[ownerMod]()}
	}
	return nil
}

type consumerSvc struct{ v cfgOptions }

var errReplaced = errors.New("replacement reached")

func (m *consumerMod) PostConfigure(b module.RootBuilder) error {
	if m.replace {
		return b.Services().Replace(func() (cfgOptions, error) {
			return cfgOptions{}, errReplaced
		}, m.reason, module.Singleton())
	}
	return module.AddSingleton(b.Services(), func(v cfgOptions) *consumerSvc { return &consumerSvc{v: v} })
}

func (m *consumerMod) Start(ctx context.Context, r module.Runtime) error {
	if !m.replace {
		s, err := module.Resolve[*consumerSvc](ctx, r.Services())
		if err != nil {
			return err
		}
		m.got = s.v.Value().Limit
	}
	return nil
}

func TestVisibilityAndReplacement(t *testing.T) {
	cases := []struct {
		name                    string
		export, direct, replace bool
		reason                  string
		wantOK                  bool
		wantErr                 error
	}{
		{"private", false, true, false, "", false, nil},
		{"no direct edge", true, false, false, "", false, nil},
		{"exported with edge", true, true, false, "", true, nil},
		{"private replace denied", false, true, true, "approved", false, nil},
		{"replace missing reason", true, true, true, "", false, nil},
		{"replace no edge", true, false, true, "approved", false, nil},
		{"replace allowed", true, true, true, "probe", false, errReplaced},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := &ownerMod{export: tc.export}
			c := &consumerMod{direct: tc.direct, replace: tc.replace, reason: tc.reason}
			err := runOwner(t, o, app.Roots(c))
			if tc.wantOK {
				if err != nil || c.got != 1 {
					t.Fatalf("err=%v got=%d", err, c.got)
				}
				return
			}
			if err == nil {
				t.Fatal("expected error")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err=%v want %v", err, tc.wantErr)
			}
		})
	}
}

func TestConcurrentValueReads(t *testing.T) {
	st, err := options.NewStatic(defaultCfg(), cloneCfg)
	if err != nil {
		t.Fatalf("NewStatic: %v", err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for range 32 {
		wg.Go(func() {
			<-start
			v := st.Value()
			if v.Limit != 1 || v.Keys[0] != "a" || v.Labels["x"] != 1 {
				errCh <- errors.New("corrupted snapshot")
				return
			}
			v.Keys[0] = "changed"
			v.Labels["x"] = 42
		})
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if st.Value().Keys[0] != "a" || st.Value().Labels["x"] != 1 {
		t.Fatal("snapshot mutated under concurrency")
	}
}

func ExampleAdd() {
	type myCfg struct{ Limit int }
	type myMod struct{}
	_ = myMod{}
	static, err := options.NewStatic(myCfg{Limit: 10}, func(v myCfg) myCfg { return v })
	if err != nil {
		panic(err)
	}
	fmt.Println(static.Value().Limit)
	// Output: 10
}
