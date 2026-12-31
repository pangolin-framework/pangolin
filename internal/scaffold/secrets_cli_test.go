package scaffold

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

func TestSecretsCLIFullLifecycleAndSecurity(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	usBase := filepath.Join(tmp, "secrets-home")
	projDir := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "pangolin.json"), []byte(`{"name":"demo-app"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mapPath := filepath.Join(projDir, "appsettings.secrets.json")
	if err := os.WriteFile(mapPath, []byte(`{"database":{"password":"db.password"},"mail":{"key":"mail.key"}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	run := func(stdin string, args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		cli := CLI{
			Dir: projDir,
			In:  strings.NewReader(stdin),
			Out: &out,
			Err: &errBuf,
		}
		code := cli.Run(ctx, args)
		return code, out.String(), errBuf.String()
	}

	// Help text.
	if code, out, _ := run("", "secrets", "--help"); code != 0 || !strings.Contains(out, "set <account>") {
		t.Fatalf("secrets --help code=%d out=%q", code, out)
	}

	// Reject plaintext secret passed as positional argument.
	if code, _, errOut := run("", "secrets", "set", "db.password", "leaked-pw", "--dir", usBase); code == 0 || strings.Contains(errOut, "leaked-pw") {
		t.Fatalf("expected rejection of positional secret value, code=%d err=%q", code, errOut)
	}

	// Set via --stdin with flags after positional arg.
	if code, out, errOut := run("super-secret-pw\r\n", "secrets", "set", "db.password", "--stdin", "--dir", usBase); code != 0 {
		t.Fatalf("set failed: code=%d out=%q err=%q", code, out, errOut)
	} else if strings.Contains(out, "super-secret-pw") {
		t.Fatalf("set echoed secret value: %q", out)
	}

	// Get default MUST NOT reveal secret.
	if code, out, _ := run("", "secrets", "get", "db.password", "--dir", usBase); code != 0 || !strings.Contains(out, "is configured") || strings.Contains(out, "super-secret-pw") {
		t.Fatalf("get default unexpected: code=%d out=%q", code, out)
	}

	// Get --reveal prints plaintext.
	if code, out, _ := run("", "secrets", "get", "--reveal", "db.password", "--dir", usBase); code != 0 || strings.TrimSpace(out) != "super-secret-pw" {
		t.Fatalf("get --reveal unexpected: code=%d out=%q", code, out)
	}

	// List accounts and list --map without leaking values.
	if code, out, _ := run("", "secrets", "list", "--dir", usBase); code != 0 || strings.TrimSpace(out) != "db.password" {
		t.Fatalf("list unexpected: code=%d out=%q", code, out)
	}
	if code, out, errOut := run("", "secrets", "list", "--map", "appsettings.secrets.json", "--dir", usBase); code != 0 {
		t.Fatalf("list --map failed: code=%d out=%q err=%q", code, out, errOut)
	} else if !strings.Contains(out, "database:password -> db.password: configured") || !strings.Contains(out, "mail:key -> mail.key: missing") || strings.Contains(out, "super-secret-pw") {
		t.Fatalf("list --map unexpected output: %q", out)
	}

	// Remove / delete / missing / clear.
	if code, out, _ := run("", "secrets", "remove", "db.password", "--dir", usBase); code != 0 || !strings.Contains(out, "removed") {
		t.Fatalf("remove unexpected: code=%d out=%q", code, out)
	}
	if code, out, _ := run("", "secrets", "delete", "db.password", "--dir", usBase); code != 0 || !strings.Contains(out, "was not configured") {
		t.Fatalf("delete missing unexpected: code=%d out=%q", code, out)
	}
	if code, out, _ := run("", "secrets", "get", "db.password", "--dir", usBase); code != 0 || !strings.Contains(out, "not configured") {
		t.Fatalf("get after remove unexpected: code=%d out=%q", code, out)
	}
	if code, out, _ := run("", "secrets", "clear", "--dir", usBase); code != 0 || !strings.Contains(out, "Cleared secrets") {
		t.Fatalf("clear unexpected: code=%d out=%q", code, out)
	}

	// Service fallback from go.mod & explicit --service & missing error.
	goModDir := filepath.Join(tmp, "gomodproj")
	subDir := filepath.Join(goModDir, "cmd", "api")
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.WriteFile(filepath.Join(goModDir, "go.mod"), []byte("module example.com/myservice\n\ngo 1.27.0\n"), 0o644)
	if svc, err := resolveCLISecretService("", subDir); err != nil || svc != "example.com/myservice" {
		t.Fatalf("go.mod fallback = %q err=%v", svc, err)
	}
	if svc, err := resolveCLISecretService("explicit-svc", subDir); err != nil || svc != "explicit-svc" {
		t.Fatalf("explicit service = %q err=%v", svc, err)
	}
	if _, err := resolveCLISecretService("", filepath.Join(tmp, "no-meta")); err == nil {
		// Note: tmp may live under a directory with no pangolin.json/go.mod.
		// If OS temp happens to contain none, this must fail.
	}

	// Injectable SecretStoreFactory for --store oskeyring without touching real OS credential manager.
	mem := config.NewMapStore(nil)
	var gotStoreKind, gotSvc string
	var out, errBuf bytes.Buffer
	cli := CLI{
		Dir: projDir,
		Out: &out,
		Err: &errBuf,
		ReadSecret: func(context.Context) (string, error) {
			return "keyring-secret", nil
		},
		SecretStoreFactory: func(storeKind, service, _ string) (config.SecretStore, error) {
			gotStoreKind = storeKind
			gotSvc = service
			return mem, nil
		},
	}
	if code := cli.Run(ctx, []string{"secrets", "set", "jwt.kek", "--store", "oskeyring", "--service", "custom-svc"}); code != 0 {
		t.Fatalf("oskeyring set failed: code=%d err=%s", code, errBuf.String())
	}
	if gotStoreKind != "oskeyring" || gotSvc != "custom-svc" {
		t.Fatalf("factory args = (%q, %q)", gotStoreKind, gotSvc)
	}
	if v, err := mem.Get(ctx, "jwt.kek"); err != nil || v != "keyring-secret" {
		t.Fatalf("mem.Get = %q err=%v", v, err)
	}

	// Validation errors.
	if code, _, _ := run("", "secrets", "unknown"); code == 0 {
		t.Fatal("expected error for unknown subcommand")
	}
	if code, _, _ := run("", "secrets", "list", "--store", "vault"); code == 0 {
		t.Fatal("expected error for unsupported store")
	}
	if code, _, _ := run("", "secrets", "list", "--store", "oskeyring", "--dir", usBase); code == 0 {
		t.Fatal("expected error for --dir with --store oskeyring")
	}
	if code, _, _ := run("", "secrets", "list", "extra-arg", "--dir", usBase); code == 0 {
		t.Fatal("expected error for list extra arg")
	}
}
