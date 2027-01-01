package config_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

func TestBuilderOrderedOverrideAndReordering(t *testing.T) {
	ctx := context.Background()
	b := config.NewBuilder().
		Add(config.StaticProvider("base", map[string]string{"a": "base", "b": "base", "c": "base"})).
		AddSource(config.Source{Name: "override", Values: map[string]string{"a": "override", "b": "override"}})

	r, err := b.Build(ctx)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if v, _ := r.Lookup("a"); v != "override" {
		t.Fatalf("a = %q, want override", v)
	}
	if v, _ := r.Lookup("c"); v != "base" {
		t.Fatalf("c = %q, want base", v)
	}

	// Insert higher-precedence provider at end and lower-precedence provider at index 0.
	if err := b.Insert(0, config.StaticProvider("lowest", map[string]string{"a": "lowest", "d": "lowest"})); err != nil {
		t.Fatalf("Insert(0): %v", err)
	}
	if err := b.Insert(len(b.Sources()), config.StaticProvider("highest", map[string]string{"b": "highest"})); err != nil {
		t.Fatalf("Insert(end): %v", err)
	}
	r, err = b.Build(ctx)
	if err != nil {
		t.Fatalf("Build after insert: %v", err)
	}
	for key, want := range map[string]string{"a": "override", "b": "highest", "c": "base", "d": "lowest"} {
		if got, _ := r.Lookup(key); got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}

	// Mutating Sources() slice does not affect builder.
	srcs := b.Sources()
	srcs[0] = config.StaticProvider("mutated", map[string]string{"d": "mutated"})
	r, err = b.Build(ctx)
	if err != nil {
		t.Fatalf("Build after mutating Sources slice: %v", err)
	}
	if got, _ := r.Lookup("d"); got != "lowest" {
		t.Fatalf("d mutated: %q", got)
	}

	// Remove highest and verify fallback.
	if err := b.Remove(len(b.Sources()) - 1); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	r, err = b.Build(ctx)
	if err != nil {
		t.Fatalf("Build after remove: %v", err)
	}
	if got, _ := r.Lookup("b"); got != "override" {
		t.Fatalf("b after remove = %q, want override", got)
	}

	// Clear keeps rules.
	b.AddRules(config.Rule{Key: "req", Required: true})
	clone := b.Clone()
	b.Clear()
	if _, err := b.Build(ctx); err == nil || !strings.Contains(err.Error(), "req") {
		t.Fatalf("expected missing required key after Clear, got %v", err)
	}
	if len(clone.Sources()) == 0 {
		t.Fatal("Clone should be independent from Clear")
	}

	// Nil and out-of-range guards.
	if err := b.Insert(0, nil); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("Insert nil = %v", err)
	}
	if err := b.Insert(-1, config.StaticProvider("x", nil)); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("Insert -1 = %v", err)
	}
	if err := b.Insert(99, config.StaticProvider("x", nil)); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("Insert 99 = %v", err)
	}
	if err := b.Remove(-1); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("Remove -1 = %v", err)
	}
	if err := b.Remove(0); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("Remove 0 empty = %v", err)
	}
	if (*config.Builder)(nil).Clone() != nil {
		t.Fatal("nil Clone must return nil")
	}
	if _, err := (*config.Builder)(nil).Build(ctx); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("nil Build expected ErrInvalidSource")
	}
	if _, err := config.NewBuilder().Build(nil); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("nil ctx Build expected ErrInvalidSource")
	}
	if _, err := config.NewBuilder().Add(nil).Build(ctx); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("nil provider Build expected ErrInvalidSource")
	}
}

func TestBuilderCaseInsensitiveAndProviders(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// JSON bytes + JSON file (optional & required) + ParseJSONMap.
	raw := []byte(`{// comment
		"Database": { "Host": "localhost", "Port": 5432, "Tags": ["a", "b"], "Empty": [], "Null": null, "Obj": {} },
		"Enabled": true,
		"Disabled": false,
	}`)
	mapped, err := config.ParseJSONMap(raw, config.JSONOptions{Separator: "."})
	if err != nil {
		t.Fatalf("ParseJSONMap: %v", err)
	}
	if mapped["Database.Host"] != "localhost" || mapped["Database.Tags.1"] != "b" || mapped["Database.Empty"] != "" || mapped["Enabled"] != "True" || mapped["Disabled"] != "False" {
		t.Fatalf("unexpected ParseJSONMap output: %+v", mapped)
	}
	if _, ok := mapped["Database.Null"]; ok {
		t.Fatal("null should be omitted")
	}
	if _, ok := mapped["Database.Obj"]; ok {
		t.Fatal("empty object should be omitted")
	}

	jsonPath := filepath.Join(tmp, "appsettings.json")
	if err := os.WriteFile(jsonPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	missingPath := filepath.Join(tmp, "appsettings.missing.json")

	// KeyPerFile directory.
	kpfDir := filepath.Join(tmp, "kpf")
	if err := os.MkdirAll(filepath.Join(kpfDir, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kpfDir, "Database__Password"), []byte("pw-from-file\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kpfDir, ".hidden"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kpfDir, "ignore_me"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}

	b := config.NewBuilder(
		config.Rule{Key: "database:password", Required: true},
	).SetCaseInsensitive(true).
		Add(
			config.JSONBytesProvider("", []byte(`{"Database":{"Host":"bytes","Password":"weak"}}`), config.JSONOptions{}),
			config.JSONFileProvider(jsonPath, false, config.JSONOptions{}),
			config.JSONFileProvider(missingPath, true, config.JSONOptions{}),
			config.KeyPerFileProvider(kpfDir, config.KeyPerFileOptions{IgnorePrefix: "ignore_"}),
			config.KeyPerFileProvider(filepath.Join(tmp, "missing-dir"), config.KeyPerFileOptions{Optional: true}),
			config.EnvSliceProvider([]string{"APP__Database__Host=env-host"}, config.EnvOptions{Prefix: "APP__", Style: config.EnvStyleDotNet}),
		)

	r, err := b.Build(ctx)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got, ok := r.Lookup("DATABASE:HOST"); !ok || got != "env-host" {
		t.Fatalf("DATABASE:HOST = (%q, %v), want env-host", got, ok)
	}
	if got, ok := r.Lookup("database:password"); !ok || got != "pw-from-file" {
		t.Fatalf("database:password = (%q, %v), want pw-from-file", got, ok)
	}
	if _, ok := r.Lookup(".hidden"); ok {
		t.Fatal("hidden file should be skipped")
	}
	if _, ok := r.Lookup("ignore_me"); ok {
		t.Fatal("ignore_ prefix file should be skipped")
	}

	// Required missing JSON file fails closed.
	if _, err := config.NewBuilder().Add(config.JSONFileProvider(missingPath, false, config.JSONOptions{})).Build(ctx); err == nil {
		t.Fatal("expected error for missing required JSON file")
	}
	if _, err := config.NewBuilder().Add(config.JSONFileProvider("", false, config.JSONOptions{})).Build(ctx); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("empty JSON path = %v", err)
	}

	// KeyPerFile oversized file and collision detection.
	if err := os.WriteFile(filepath.Join(kpfDir, "big"), []byte("1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.NewBuilder().Add(config.KeyPerFileProvider(kpfDir, config.KeyPerFileOptions{MaxFileBytes: 4})).Build(ctx); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("oversized key-per-file = %v", err)
	}
	collDir := filepath.Join(tmp, "kpf-coll")
	if err := os.MkdirAll(collDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(collDir, "a__b"), []byte("1"), 0o600)
	_ = os.WriteFile(filepath.Join(collDir, "a-b"), []byte("2"), 0o600)
	if _, err := config.NewBuilder().Add(config.KeyPerFileProvider(collDir, config.KeyPerFileOptions{Separator: "-"})).Build(ctx); !errors.Is(err, config.ErrDuplicateKey) {
		t.Fatalf("key-per-file collision = %v", err)
	}

	// KeepTrailingNewline & EnvProvider from OS.
	t.Setenv("PANGOLIN_BUILDER_TEST__FOO", "bar")
	keepSrc, err := config.NewBuilder().Add(
		config.KeyPerFileProvider(kpfDir, config.KeyPerFileOptions{KeepTrailingNewline: true, IgnorePrefix: "big"}),
		config.EnvProvider(config.EnvOptions{Prefix: "PANGOLIN_BUILDER_TEST__", Style: config.EnvStyleDotNet}),
	).Build(ctx)
	if err != nil {
		t.Fatalf("keep newline + EnvProvider Build: %v", err)
	}
	if got, _ := keepSrc.Lookup("Database:Password"); got != "pw-from-file\r\n" {
		t.Fatalf("expected preserved CRLF, got %q", got)
	}
	if got, _ := keepSrc.Lookup("FOO"); got != "bar" {
		t.Fatalf("expected FOO=bar from EnvProvider, got %q", got)
	}

	// Blank key rejected & canceled context rejected.
	if _, err := config.NewBuilder().Add(config.StaticProvider("", map[string]string{"   ": "x"})).Build(ctx); err == nil {
		t.Fatal("expected blank key rejection")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := config.NewBuilder().Add(config.StaticProvider("x", nil)).Build(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Provider Name() checks and canceled-context branches.
	for _, p := range []config.SourceProvider{
		config.StaticProvider("", nil),
		config.JSONBytesProvider("", []byte(`{}`), config.JSONOptions{}),
		config.JSONFileProvider(jsonPath, false, config.JSONOptions{}),
		config.EnvProvider(config.EnvOptions{}),
		config.EnvSliceProvider(nil, config.EnvOptions{}),
		config.KeyPerFileProvider(kpfDir, config.KeyPerFileOptions{}),
		config.SecretProvider(nil, config.NewMapStore(nil), config.SecretProviderOptions{}),
		config.SecretFileProvider(missingPath, config.NewMapStore(nil), config.SecretProviderOptions{OptionalFile: true}),
	} {
		if p.Name() == "" {
			t.Fatalf("provider %T returned empty Name()", p)
		}
		if _, err := p.Load(canceled); !errors.Is(err, context.Canceled) {
			t.Fatalf("provider %s ignored canceled ctx: %v", p.Name(), err)
		}
	}
	if _, err := config.NewBuilder().Add(config.KeyPerFileProvider("", config.KeyPerFileOptions{})).Build(ctx); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("empty KeyPerFile dir = %v", err)
	}
	if _, err := config.NewBuilder().Add(config.KeyPerFileProvider(filepath.Join(tmp, "req-missing-dir"), config.KeyPerFileOptions{})).Build(ctx); err == nil {
		t.Fatal("expected error for required missing KeyPerFile dir")
	}
}

func TestBuilderRejectsFoldedDuplicatesWithinProvider(t *testing.T) {
	b := config.NewBuilder().SetCaseInsensitive(true).Add(config.StaticProvider("env", map[string]string{"PORT": "1", "Port": "2"}))
	if _, err := b.Build(context.Background()); !errors.Is(err, config.ErrInvalidSource) {
		t.Fatalf("ambiguous keys: %v", err)
	}
	b.Clear().Add(config.StaticProvider("defaults", map[string]string{"PORT": "1"}), config.StaticProvider("env", map[string]string{"Port": "2"}))
	r, err := b.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := r.Lookup("port"); v != "2" {
		t.Fatalf("override = %q", v)
	}
}
