package config_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

type countingStore struct {
	mu    sync.Mutex
	calls map[string]int
	inner config.SecretStore
	err   error
}

func (c *countingStore) Get(ctx context.Context, ref string) (string, error) {
	c.mu.Lock()
	if c.calls == nil {
		c.calls = make(map[string]int)
	}
	c.calls[ref]++
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return "", err
	}
	return c.inner.Get(ctx, ref)
}

func TestLoaderFiveLayerSecretsPrecedence(t *testing.T) {
	loader := config.NewLoader(nil)
	all := []config.Source{
		{Name: "cli", Values: map[string]string{"k": "cli"}},
		{Name: "environment", Values: map[string]string{"k": "environment"}},
		{Name: "secrets", Values: map[string]string{"k": "secrets"}},
		{Name: "file", Values: map[string]string{"k": "file"}},
		{Name: "defaults", Values: map[string]string{"k": "defaults"}},
	}
	for i, want := range []string{"cli", "environment", "secrets", "file", "defaults"} {
		r, err := loader.Load(all[i:])
		if err != nil {
			t.Fatalf("Load[%d]: %v", i, err)
		}
		if got, _ := r.Lookup("k"); got != want {
			t.Fatalf("Load[%d] k = %q, want %q", i, got, want)
		}
	}
}

func TestParseSecretMapJSONAndFile(t *testing.T) {
	raw := []byte(`{
		// comments supported
		"database": { "password": "db.password" },
		"endpoints": ["ep.primary", "ep.secondary"],
	}`)
	m, err := config.ParseSecretMapJSON(raw, config.SecretMapOptions{})
	if err != nil {
		t.Fatalf("ParseSecretMapJSON: %v", err)
	}
	if m["database:password"] != "db.password" || m["endpoints:0"] != "ep.primary" || m["endpoints:1"] != "ep.secondary" {
		t.Fatalf("unexpected mapping: %+v", m)
	}
	dotted, err := config.ParseSecretMapJSON(raw, config.SecretMapOptions{Separator: "."})
	if err != nil || dotted["database.password"] != "db.password" {
		t.Fatalf("dotted mapping = %+v err=%v", dotted, err)
	}

	// Empty root object is allowed.
	empty, err := config.ParseSecretMapJSON([]byte(`{}`), config.SecretMapOptions{})
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty root object = %+v err=%v", empty, err)
	}

	// Reject non-string leaves, empty refs, empty nested objects/arrays, blank keys, duplicates, invalid JSON, and depth > 64.
	for _, bad := range []string{
		`{"a": 123}`,
		`{"a": true}`,
		`{"a": null}`,
		`{"a": ""}`,
		`{"a": "   "}`,
		`{"a": {}}`,
		`{"a": []}`,
		`{"   ": "ref"}`,
		`{"a": "x", "A": "y"}`,
		`[]`,
		`{"a":"x"} {}`,
		`{"a":`,
		strings.Repeat(`{"a":`, 65) + `"ref"` + strings.Repeat(`}`, 65),
	} {
		if _, err := config.ParseSecretMapJSON([]byte(bad), config.SecretMapOptions{}); err == nil {
			t.Fatalf("expected error for invalid secret map %q", bad)
		}
	}

	// File helper.
	tmp := t.TempDir()
	p := filepath.Join(tmp, "secrets.map.json")
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	fm, err := config.ParseSecretMapJSONFile(p, config.SecretMapOptions{})
	if err != nil || fm["database:password"] != "db.password" {
		t.Fatalf("ParseSecretMapJSONFile = %+v err=%v", fm, err)
	}
	if _, err := config.ParseSecretMapJSONFile("", config.SecretMapOptions{}); !errors.Is(err, config.ErrSecretInvalidMap) {
		t.Fatalf("empty path = %v", err)
	}
}

func TestSecretSourceDedupSkipFailAndProviders(t *testing.T) {
	ctx := context.Background()
	base := config.NewMapStore(map[string]string{"shared": "top-secret-val"})
	cs := &countingStore{inner: base}
	mapping := map[string]string{
		"a":       "shared",
		"b":       "shared",
		"missing": "absent",
		"miss2":   "absent",
	}

	src, err := config.SecretSource(ctx, mapping, cs, config.SecretProviderOptions{})
	if err != nil {
		t.Fatalf("SecretSource: %v", err)
	}
	if src.Name != "secrets" || src.Values["a"] != "top-secret-val" || src.Values["b"] != "top-secret-val" {
		t.Fatalf("unexpected source: %+v", src)
	}
	if _, ok := src.Values["missing"]; ok {
		t.Fatal("missing ref should be skipped by default")
	}
	if cs.calls["shared"] != 1 || cs.calls["absent"] != 1 {
		t.Fatalf("expected deduped store calls, got %+v", cs.calls)
	}

	// Fail on missing.
	if _, err := config.SecretSource(ctx, mapping, cs, config.SecretProviderOptions{MissingBehavior: config.MissingSecretFail}); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("MissingSecretFail = %v", err)
	}

	// Backend fault fails closed with ErrSecretBackend and never echoes secret value.
	csFault := &countingStore{inner: base, err: errors.New("vault unavailable")}
	_, err = config.SecretSource(ctx, mapping, csFault, config.SecretProviderOptions{})
	if !errors.Is(err, config.ErrSecretBackend) || strings.Contains(err.Error(), "top-secret-val") {
		t.Fatalf("backend error = %v", err)
	}

	// Invalid options.
	if _, err := config.SecretSource(nil, mapping, base, config.SecretProviderOptions{}); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("nil ctx = %v", err)
	}
	if _, err := config.SecretSource(ctx, mapping, nil, config.SecretProviderOptions{}); !errors.Is(err, config.ErrSecretBackend) {
		t.Fatalf("nil store = %v", err)
	}
	if _, err := config.SecretSource(ctx, mapping, base, config.SecretProviderOptions{MissingBehavior: "bogus"}); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("invalid behavior = %v", err)
	}
	if _, err := config.SecretSource(ctx, mapping, base, config.SecretProviderOptions{Name: "   "}); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("blank name = %v", err)
	}
	if _, err := config.SecretSource(ctx, map[string]string{"": "shared"}, base, config.SecretProviderOptions{}); !errors.Is(err, config.ErrSecretInvalidMap) {
		t.Fatalf("blank key = %v", err)
	}
	if _, err := config.SecretSource(ctx, map[string]string{"k": ""}, base, config.SecretProviderOptions{}); !errors.Is(err, config.ErrSecretInvalidMap) {
		t.Fatalf("blank ref = %v", err)
	}

	// Optional missing map file + SecretProvider + SecretFileProvider integration with Builder.
	tmp := t.TempDir()
	missingFile := filepath.Join(tmp, "absent.secrets.json")
	mapFile := filepath.Join(tmp, "app.secrets.json")
	if err := os.WriteFile(mapFile, []byte(`{"db:pass":"shared"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	emptySrc, err := config.SecretFileSource(ctx, missingFile, base, config.SecretProviderOptions{OptionalFile: true})
	if err != nil || len(emptySrc.Values) != 0 {
		t.Fatalf("optional missing SecretFileSource = %+v err=%v", emptySrc, err)
	}
	r, err := config.NewBuilder().Add(
		config.SecretProvider(map[string]string{"inline": "shared"}, base, config.SecretProviderOptions{Name: "inline-secrets"}),
		config.SecretFileProvider(mapFile, base, config.SecretProviderOptions{}),
	).Build(ctx)
	if err != nil {
		t.Fatalf("Builder with SecretProviders: %v", err)
	}
	if v, _ := r.Lookup("db:pass"); v != "top-secret-val" {
		t.Fatalf("db:pass = %q", v)
	}
	if v, _ := r.Lookup("inline"); v != "top-secret-val" {
		t.Fatalf("inline = %q", v)
	}
}

func TestMapChainRouterDirAndUserSecretsStores(t *testing.T) {
	ctx := context.Background()

	// MapStore CRUD.
	m := config.NewMapStore(map[string]string{"b": "2", "a": "1"})
	keys, err := m.List(ctx)
	if err != nil || strings.Join(keys, ",") != "a,b" {
		t.Fatalf("MapStore.List = %v err=%v", keys, err)
	}
	if err := m.Set(ctx, "c", "3"); err != nil {
		t.Fatalf("MapStore.Set: %v", err)
	}
	if del, err := m.Delete(ctx, "a"); err != nil || !del {
		t.Fatalf("MapStore.Delete = %v err=%v", del, err)
	}
	if err := m.Clear(ctx); err != nil {
		t.Fatalf("MapStore.Clear: %v", err)
	}
	if _, err := m.Get(ctx, "b"); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("MapStore.Get after Clear = %v", err)
	}

	// ChainStore.
	s1 := config.NewMapStore(map[string]string{"k1": "from-s1"})
	s2 := config.NewMapStore(map[string]string{"k1": "from-s2", "k2": "from-s2"})
	chain, err := config.NewChainStore(s1, s2)
	if err != nil {
		t.Fatalf("NewChainStore: %v", err)
	}
	if v, _ := chain.Get(ctx, "k1"); v != "from-s1" {
		t.Fatalf("chain k1 = %q", v)
	}
	if v, _ := chain.Get(ctx, "k2"); v != "from-s2" {
		t.Fatalf("chain k2 = %q", v)
	}
	if _, err := chain.Get(ctx, "missing"); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("chain missing = %v", err)
	}
	if _, err := config.NewChainStore(); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("empty NewChainStore = %v", err)
	}
	if _, err := config.NewChainStore(nil); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("nil NewChainStore = %v", err)
	}

	// RouterStore.
	router, err := config.NewRouterStore(map[string]config.SecretStore{
		"File": s1,
		"env":  s2,
	}, s2)
	if err != nil {
		t.Fatalf("NewRouterStore: %v", err)
	}
	if v, err := router.Get(ctx, "file://k1"); err != nil || v != "from-s1" {
		t.Fatalf("router file://k1 = %q err=%v", v, err)
	}
	if v, err := router.Get(ctx, "k2"); err != nil || v != "from-s2" {
		t.Fatalf("router default k2 = %q err=%v", v, err)
	}
	if _, err := router.Get(ctx, "vault://k1"); !errors.Is(err, config.ErrSecretUnknownScheme) {
		t.Fatalf("router unknown scheme = %v", err)
	}
	if _, err := router.Get(ctx, "file://   "); !errors.Is(err, config.ErrSecretInvalidMap) {
		t.Fatalf("router empty rest = %v", err)
	}
	if _, err := config.NewRouterStore(map[string]config.SecretStore{"1bad": s1}, nil); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("router invalid scheme = %v", err)
	}
	if _, err := config.NewRouterStore(map[string]config.SecretStore{"a": s1, "A": s2}, nil); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("router duplicate case scheme = %v", err)
	}
	if _, err := config.NewRouterStore(nil, nil); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("router empty = %v", err)
	}

	// DirStore.
	tmp := t.TempDir()
	secDir := filepath.Join(tmp, "secrets")
	if err := os.MkdirAll(filepath.Join(secDir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(secDir, "db_pass"), []byte("dir-pw\n"), 0o600)
	_ = os.WriteFile(filepath.Join(secDir, "nested", "api_key"), []byte("dir-key\r\n"), 0o600)
	_ = os.WriteFile(filepath.Join(secDir, ".hidden"), []byte("skip"), 0o600)
	dirStore, err := config.NewDirStore(secDir, config.DirStoreOptions{})
	if err != nil {
		t.Fatalf("NewDirStore: %v", err)
	}
	if v, err := dirStore.Get(ctx, "db_pass"); err != nil || v != "dir-pw" {
		t.Fatalf("DirStore db_pass = %q err=%v", v, err)
	}
	if v, err := dirStore.Get(ctx, "nested/api_key"); err != nil || v != "dir-key" {
		t.Fatalf("DirStore nested/api_key = %q err=%v", v, err)
	}
	if _, err := dirStore.Get(ctx, "nope"); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("DirStore nope = %v", err)
	}
	listed, err := dirStore.List(ctx)
	if err != nil || strings.Join(listed, ",") != "db_pass,nested/api_key" {
		t.Fatalf("DirStore.List = %v err=%v", listed, err)
	}
	optDir, err := config.NewDirStore(filepath.Join(tmp, "absent-dir"), config.DirStoreOptions{Optional: true})
	if err != nil {
		t.Fatalf("optional NewDirStore: %v", err)
	}
	if _, err := optDir.Get(ctx, "x"); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("optional DirStore.Get = %v", err)
	}
	if items, err := optDir.List(ctx); err != nil || len(items) != 0 {
		t.Fatalf("optional DirStore.List = %v err=%v", items, err)
	}

	// UserSecretsStore.
	usBase := filepath.Join(tmp, "user-secrets")
	us, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "MyOrg/Api:v1", BaseDir: usBase})
	if err != nil {
		t.Fatalf("NewUserSecretsStore: %v", err)
	}
	if !strings.HasSuffix(us.Path(), "secrets.json") {
		t.Fatalf("unexpected path: %s", us.Path())
	}
	if err := us.Set(ctx, "db.pass", "local-dev-pw"); err != nil {
		t.Fatalf("UserSecretsStore.Set: %v", err)
	}
	if v, err := us.Get(ctx, "db.pass"); err != nil || v != "local-dev-pw" {
		t.Fatalf("UserSecretsStore.Get = %q err=%v", v, err)
	}
	if list, err := us.List(ctx); err != nil || strings.Join(list, ",") != "db.pass" {
		t.Fatalf("UserSecretsStore.List = %v err=%v", list, err)
	}
	if del, err := us.Delete(ctx, "missing"); err != nil || del {
		t.Fatalf("UserSecretsStore.Delete missing = %v err=%v", del, err)
	}
	if del, err := us.Delete(ctx, "db.pass"); err != nil || !del {
		t.Fatalf("UserSecretsStore.Delete db.pass = %v err=%v", del, err)
	}
	if _, err := us.Get(ctx, "db.pass"); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("UserSecretsStore.Get after delete = %v", err)
	}
	if err := us.Set(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	if err := us.Clear(ctx); err != nil {
		t.Fatalf("UserSecretsStore.Clear: %v", err)
	}
	if list, err := us.List(ctx); err != nil || len(list) != 0 {
		t.Fatalf("UserSecretsStore.List after Clear = %v err=%v", list, err)
	}
}

func TestConfigSecretsAdversarialSecurity(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. ChainStore MUST fail closed on non-NotFound backend errors and never fall through.
	fallback := config.NewMapStore(map[string]string{"db.pass": "stale-dev-pw"})
	failing := &countingStore{inner: fallback, err: errors.New("backend unreachable")}
	chain, err := config.NewChainStore(failing, fallback)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chain.Get(ctx, "db.pass"); err == nil || strings.Contains(err.Error(), "stale-dev-pw") {
		t.Fatalf("ChainStore must fail closed without leaking fallback secret: %v", err)
	}

	// 2. RouterStore rejects scheme-less refs without default store.
	noDefaultRouter, err := config.NewRouterStore(map[string]config.SecretStore{"file": fallback}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noDefaultRouter.Get(ctx, "db.pass"); !errors.Is(err, config.ErrSecretUnknownScheme) {
		t.Fatalf("expected ErrSecretUnknownScheme for scheme-less ref, got %v", err)
	}

	// 3. DirStore blocks path traversal, absolute paths, backslashes, control chars, hidden files, and escaping symlinks.
	outside := filepath.Join(tmp, "outside.txt")
	_ = os.WriteFile(outside, []byte("top-secret-outside"), 0o600)
	secDir := filepath.Join(tmp, "sec")
	_ = os.MkdirAll(secDir, 0o700)
	_ = os.WriteFile(filepath.Join(secDir, "big"), []byte(strings.Repeat("x", 64)), 0o600)
	dirStore, err := config.NewDirStore(secDir, config.DirStoreOptions{MaxBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../outside.txt", "a/../../outside.txt", "/etc/passwd", `\windows\win.ini`, "a\\b", ".hidden", "sub/.env", "a\x00b", ""} {
		if _, err := dirStore.Get(ctx, bad); err == nil {
			t.Fatalf("DirStore should reject traversal/invalid ref %q", bad)
		}
	}
	if _, err := dirStore.Get(ctx, "big"); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("DirStore oversized file = %v", err)
	}
	// Best-effort symlink escape check if OS permits creating symlinks without elevation.
	linkPath := filepath.Join(secDir, "escape")
	if os.Symlink(outside, linkPath) == nil {
		if _, err := dirStore.Get(ctx, "escape"); err == nil || strings.Contains(err.Error(), "top-secret-outside") {
			t.Fatalf("DirStore must block escaping symlink without leaking contents: %v", err)
		}
	}

	// 4. UserSecretsStore refuses corrupted JSON without overwriting existing file.
	us, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "corrupt-svc", BaseDir: filepath.Join(tmp, "us")})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(us.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	corruptRaw := []byte(`{"db.pass": 12345}`)
	if err := os.WriteFile(us.Path(), corruptRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := us.Get(ctx, "db.pass"); !errors.Is(err, config.ErrSecretBackend) {
		t.Fatalf("corrupted UserSecretsStore.Get = %v", err)
	}
	if err := us.Set(ctx, "db.pass", "overwrite"); !errors.Is(err, config.ErrSecretBackend) {
		t.Fatalf("corrupted UserSecretsStore.Set = %v", err)
	}
	after, _ := os.ReadFile(us.Path())
	if string(after) != string(corruptRaw) {
		t.Fatal("corrupted secrets.json must not be overwritten")
	}

	// 5. Validation & service-name injection rejections.
	if _, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "bad\nservice", BaseDir: tmp}); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("control char service should fail: %v", err)
	}
	if _, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "   ", BaseDir: tmp}); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("blank service should fail: %v", err)
	}
	// Two distinct services that normalize similarly must never collide.
	u1, _ := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "My/App", BaseDir: tmp})
	u2, _ := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "My:App", BaseDir: tmp})
	if u1.Path() == u2.Path() {
		t.Fatalf("distinct services collided on same path: %s", u1.Path())
	}

	// 6. Extra edge coverage across SecretFileSource, MapStore, ChainStore, RouterStore, DirStore, and UserSecretsStore.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := config.SecretFileSource(nil, filepath.Join(tmp, "x"), fallback, config.SecretProviderOptions{}); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("SecretFileSource nil ctx = %v", err)
	}
	if _, err := config.SecretFileSource(canceled, filepath.Join(tmp, "x"), fallback, config.SecretProviderOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("SecretFileSource canceled ctx = %v", err)
	}
	if _, err := config.SecretFileSource(ctx, filepath.Join(tmp, "x"), fallback, config.SecretProviderOptions{Name: "   "}); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("SecretFileSource blank name = %v", err)
	}
	if _, err := config.SecretFileSource(ctx, filepath.Join(tmp, "missing-nonopt.json"), fallback, config.SecretProviderOptions{}); err == nil {
		t.Fatal("expected error for missing non-optional SecretFileSource")
	}
	if _, err := config.SecretProvider(map[string]string{"a": "missing"}, config.NewMapStore(nil), config.SecretProviderOptions{MissingBehavior: config.MissingSecretFail}).Load(ctx); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("SecretProvider Load fail = %v", err)
	}
	if _, err := config.SecretFileProvider(filepath.Join(tmp, "missing-nonopt.json"), fallback, config.SecretProviderOptions{}).Load(ctx); err == nil {
		t.Fatal("SecretFileProvider missing non-optional should fail")
	}

	ms := config.NewMapStore(nil)
	for _, fn := range []func() error{
		func() error { _, e := ms.Get(nil, "a"); return e },
		func() error { _, e := ms.Get(canceled, "a"); return e },
		func() error { _, e := ms.Get(ctx, ""); return e },
		func() error { return ms.Set(nil, "a", "v") },
		func() error { return ms.Set(canceled, "a", "v") },
		func() error { return ms.Set(ctx, "", "v") },
		func() error { _, e := ms.Delete(nil, "a"); return e },
		func() error { _, e := ms.Delete(canceled, "a"); return e },
		func() error { _, e := ms.Delete(ctx, ""); return e },
		func() error { return ms.Clear(nil) },
		func() error { return ms.Clear(canceled) },
		func() error { _, e := ms.List(nil); return e },
		func() error { _, e := ms.List(canceled); return e },
	} {
		if err := fn(); err == nil {
			t.Fatal("expected MapStore guard error")
		}
	}

	if _, err := chain.Get(nil, "a"); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("ChainStore nil ctx = %v", err)
	}
	if _, err := chain.Get(canceled, "a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("ChainStore canceled ctx = %v", err)
	}
	if _, err := noDefaultRouter.Get(nil, "file://a"); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("RouterStore nil ctx = %v", err)
	}
	if _, err := noDefaultRouter.Get(canceled, "file://a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("RouterStore canceled ctx = %v", err)
	}
	if _, err := config.NewRouterStore(map[string]config.SecretStore{"": fallback}, nil); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("RouterStore empty scheme = %v", err)
	}
	if _, err := config.NewRouterStore(map[string]config.SecretStore{"ok": nil}, nil); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("RouterStore nil store = %v", err)
	}
	withDef, _ := config.NewRouterStore(nil, fallback)
	if _, err := withDef.Get(ctx, ""); !errors.Is(err, config.ErrSecretInvalidMap) {
		t.Fatalf("RouterStore default invalid ref = %v", err)
	}

	if _, err := config.NewDirStore("", config.DirStoreOptions{}); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("DirStore empty dir = %v", err)
	}
	if _, err := config.NewDirStore(filepath.Join(tmp, "does-not-exist"), config.DirStoreOptions{}); !errors.Is(err, config.ErrSecretBackend) {
		t.Fatalf("DirStore missing non-optional dir = %v", err)
	}
	_ = os.MkdirAll(filepath.Join(secDir, "sub"), 0o700)
	if _, err := dirStore.Get(ctx, "sub"); !errors.Is(err, config.ErrSecretBackend) {
		t.Fatalf("DirStore directory target = %v", err)
	}
	if _, err := dirStore.Get(nil, "sub"); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("DirStore nil ctx = %v", err)
	}
	if _, err := dirStore.Get(canceled, "sub"); !errors.Is(err, context.Canceled) {
		t.Fatalf("DirStore canceled ctx = %v", err)
	}
	if _, err := dirStore.List(nil); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("DirStore.List nil ctx = %v", err)
	}
	if _, err := dirStore.List(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("DirStore.List canceled ctx = %v", err)
	}
	_ = os.WriteFile(filepath.Join(secDir, "sub", "k"), []byte("v"), 0o600)
	_ = os.MkdirAll(filepath.Join(secDir, ".hiddendir"), 0o700)
	_ = os.WriteFile(filepath.Join(secDir, ".hiddendir", "x"), []byte("v"), 0o600)
	if _, err := os.Lstat(linkPath); err == nil {
		if _, err := dirStore.List(ctx); err == nil {
			t.Fatal("DirStore.List must fail closed on escaping symlink")
		}
		_ = os.Remove(linkPath)
	}
	if items, err := dirStore.List(ctx); err != nil || len(items) == 0 {
		t.Fatalf("DirStore.List skipping hidden dir = %v err=%v", items, err)
	}

	// UserSecretsStore corrupted JSON variants & context guards.
	for _, fn := range []func() error{
		func() error { _, e := us.Get(nil, "a"); return e },
		func() error { _, e := us.Get(canceled, "a"); return e },
		func() error { _, e := us.Get(ctx, ""); return e },
		func() error { return us.Set(nil, "a", "v") },
		func() error { return us.Set(canceled, "a", "v") },
		func() error { return us.Set(ctx, "", "v") },
		func() error { _, e := us.Delete(nil, "a"); return e },
		func() error { _, e := us.Delete(canceled, "a"); return e },
		func() error { _, e := us.Delete(ctx, ""); return e },
		func() error { return us.Clear(nil) },
		func() error { return us.Clear(canceled) },
		func() error { _, e := us.List(nil); return e },
		func() error { _, e := us.List(canceled); return e },
	} {
		if err := fn(); err == nil {
			t.Fatal("expected UserSecretsStore guard error")
		}
	}
	for _, badJSON := range []string{"", "[]", `{"a":"b"}{}`, `{"a":`, `{"a":"b"`} {
		_ = os.WriteFile(us.Path(), []byte(badJSON), 0o600)
		if _, err := us.List(ctx); !errors.Is(err, config.ErrSecretBackend) {
			t.Fatalf("corrupt JSON %q should fail with ErrSecretBackend, got %v", badJSON, err)
		}
	}
	// Default UserConfigDir constructor path.
	t.Setenv("APPDATA", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	if defUS, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "___"}); err != nil || defUS.Path() == "" {
		t.Fatalf("default UserSecretsStore = %v err=%v", defUS, err)
	}
}

func TestConfigBuilderAndSecretsConcurrentRaceAndFault(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	mapStore := config.NewMapStore(map[string]string{"db.pass": "race-secret", "api.key": "key-1"})
	us, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "race-svc", BaseDir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	router, err := config.NewRouterStore(map[string]config.SecretStore{"mem": mapStore, "user": us}, mapStore)
	if err != nil {
		t.Fatal(err)
	}
	builder := config.NewBuilder(config.Rule{Key: "db:pass", Required: true}).
		Add(
			config.StaticProvider("defaults", map[string]string{"mode": "dev"}),
			config.SecretProvider(map[string]string{"db:pass": "mem://db.pass", "api:key": "mem://api.key"}, router, config.SecretProviderOptions{}),
		)

	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers*4)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			for j := 0; j < 10; j++ {
				if id%4 == 0 {
					if err := mapStore.Set(ctx, "api.key", fmt.Sprintf("key-%d-%d", id, j)); err != nil {
						errs <- err
					}
					continue
				}
				if id%4 == 1 {
					if err := us.Set(ctx, fmt.Sprintf("k-%d", id), fmt.Sprintf("v-%d", j)); err != nil {
						errs <- err
					}
					if _, err := us.Get(ctx, fmt.Sprintf("k-%d", id)); err != nil {
						errs <- err
					}
					continue
				}
				if id%4 == 2 {
					canceled, cancel := context.WithCancel(ctx)
					cancel()
					if _, err := builder.Clone().Build(canceled); !errors.Is(err, context.Canceled) {
						errs <- fmt.Errorf("expected Canceled, got %v", err)
					}
					continue
				}
				r, err := builder.Clone().Build(ctx)
				if err != nil {
					errs <- err
					continue
				}
				if v, ok := r.Lookup("db:pass"); !ok || v != "race-secret" {
					errs <- fmt.Errorf("unexpected db:pass %q (%v)", v, ok)
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent error: %v", err)
	}
}

func FuzzParseSecretMapJSONAndRouterRef(f *testing.F) {
	f.Add(`{"database":{"password":"file://db_pass"}}`, "file://db_pass")
	f.Add(`{"a":["x","y"]}`, "env://SECRET_KEY")
	f.Add(`{"a":123}`, "invalid://")
	f.Add(`{"a":""}`, "plain-ref")
	f.Add(`// comment\n{"k":"v",}`, "FILE://k")

	store := config.NewMapStore(map[string]string{"db_pass": "val", "k": "v"})
	router, _ := config.NewRouterStore(map[string]config.SecretStore{"file": store, "env": store}, store)
	ctx := context.Background()

	f.Fuzz(func(t *testing.T, doc, ref string) {
		_, _ = config.ParseSecretMapJSON([]byte(doc), config.SecretMapOptions{})
		_, _ = router.Get(ctx, ref)
	})
}

func BenchmarkConfigBuilderAndSecrets(b *testing.B) {
	ctx := context.Background()
	store := config.NewMapStore(map[string]string{"db.pass": "bench-secret", "api.key": "bench-key"})
	router, err := config.NewRouterStore(map[string]config.SecretStore{"mem": store}, store)
	if err != nil {
		b.Fatal(err)
	}
	builder := config.NewBuilder(config.Rule{Key: "db:pass", Required: true}).
		Add(
			config.StaticProvider("defaults", map[string]string{"service": "bench", "port": "8080"}),
			config.SecretProvider(map[string]string{"db:pass": "mem://db.pass", "api:key": "mem://api.key"}, router, config.SecretProviderOptions{}),
		)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := builder.Build(ctx); err != nil {
			b.Fatal(err)
		}
	}
}
