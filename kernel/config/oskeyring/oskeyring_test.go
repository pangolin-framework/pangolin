package oskeyring

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

type memBackend struct {
	data map[string]string
	err  error
}

func (m *memBackend) get(_ context.Context, service, account string) (string, error) {
	if m.err != nil {
		return "", m.err
	}
	v, ok := m.data[service+"\x00"+account]
	if !ok {
		return "", config.ErrSecretNotFound
	}
	return v, nil
}

func (m *memBackend) set(_ context.Context, service, account, value string) error {
	if m.err != nil {
		return m.err
	}
	if m.data == nil {
		m.data = map[string]string{}
	}
	m.data[service+"\x00"+account] = value
	return nil
}

func (m *memBackend) del(_ context.Context, service, account string) (bool, error) {
	if m.err != nil {
		return false, m.err
	}
	key := service + "\x00" + account
	_, ok := m.data[key]
	delete(m.data, key)
	return ok, nil
}

func (m *memBackend) list(_ context.Context, service string) ([]string, error) {
	if m.err != nil {
		return nil, m.err
	}
	var out []string
	prefix := service + "\x00"
	for k := range m.data {
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}
	return out, nil
}

func (m *memBackend) clear(_ context.Context, service string) error {
	if m.err != nil {
		return m.err
	}
	prefix := service + "\x00"
	for k := range m.data {
		if strings.HasPrefix(k, prefix) {
			delete(m.data, k)
		}
	}
	return nil
}

func TestStoreContractAndValidation(t *testing.T) {
	ctx := context.Background()
	mb := &memBackend{}
	s, err := newWithBackend("my-service", mb)
	if err != nil {
		t.Fatalf("newWithBackend: %v", err)
	}
	if _, err := New(Options{Service: "   "}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("New blank service = %v", err)
	}
	if _, err := newWithBackend("svc", nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("nil backend = %v", err)
	}
	if err := s.Set(ctx, "db.pass", "super-secret"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if v, err := s.Get(ctx, "db.pass"); err != nil || v != "super-secret" {
		t.Fatalf("Get = %q err=%v", v, err)
	}
	if list, err := s.List(ctx); err != nil || !reflect.DeepEqual(list, []string{"db.pass"}) {
		t.Fatalf("List = %v err=%v", list, err)
	}
	if del, err := s.Delete(ctx, "db.pass"); err != nil || !del {
		t.Fatalf("Delete = %v err=%v", del, err)
	}
	if _, err := s.Get(ctx, "db.pass"); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("Get missing = %v", err)
	}
	if err := s.Set(ctx, "a", "1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear(ctx); err != nil {
		t.Fatalf("Clear: %v", err)
	}

	// Nil/canceled context and control-char rejections.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for _, fn := range []func() error{
		func() error { _, e := s.Get(nil, "a"); return e },
		func() error { return s.Set(nil, "a", "v") },
		func() error { _, e := s.Delete(nil, "a"); return e },
		func() error { _, e := s.List(nil); return e },
		func() error { return s.Clear(nil) },
		func() error { _, e := s.Get(canceled, "a"); return e },
		func() error { _, e := s.Get(ctx, "bad\nkey"); return e },
		func() error { return s.Set(ctx, "bad\x00key", "v") },
		func() error { _, e := s.Delete(ctx, "   "); return e },
	} {
		if err := fn(); err == nil {
			t.Fatal("expected validation/context error")
		}
	}
}

func TestCrossPlatformParsersAndEscaping(t *testing.T) {
	// Windows target escaping & round-trip with wildcard/delimiter chars.
	svc := "org:app%1*?/"
	acct := "db:pass*1?%/"
	target := winTargetName(svc, acct)
	if strings.ContainsAny(strings.TrimPrefix(target, "pangolin:"), "*?/") {
		t.Fatalf("escaped target still contains wildcards: %s", target)
	}
	got, ok := parseWinTargetAccount(svc, target)
	if !ok || got != acct {
		t.Fatalf("parseWinTargetAccount = (%q, %v), want %q", got, ok, acct)
	}
	if _, ok := parseWinTargetAccount("other", target); ok {
		t.Fatal("wrong service should not match target")
	}
	if _, ok := unescapeWinSegment("bad%ZZ"); ok {
		t.Fatal("invalid hex escape should fail")
	}
	if _, ok := unescapeWinSegment("trunc%2"); ok {
		t.Fatal("truncated hex escape should fail")
	}
	if gotLow, ok := unescapeWinSegment("a%2fb%3A"); !ok || gotLow != "a/b:" {
		t.Fatalf("lowercase hex unescape = (%q, %v)", gotLow, ok)
	}
	if _, ok := parseDarwinBlobAttr(`"acct"<blob>=0xZZ`, "acct"); ok {
		t.Fatal("invalid hex darwin blob should fail")
	}
	if _, ok := parseDarwinBlobAttr(`"acct"<blob>=<NULL>`, "acct"); ok {
		t.Fatal("non-quoted non-hex darwin blob should fail")
	}
	if err := classifySecretToolErr(-1, "", errors.New("spawn failed")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("generic exec err mapping = %v", err)
	}
	if out, _, code, err := (osCmdRunner{}).run(context.Background(), "", "go", "env", "GOVERSION"); err != nil || code != 0 || !strings.HasPrefix(strings.TrimSpace(out), "go") {
		t.Fatalf("osCmdRunner success = code=%d err=%v out=%q", code, err, out)
	}

	// macOS interactive stdin script never exposes raw secret value when non-empty.
	script := formatDarwinAddInteractive(`svc "1"`, `acct\1`, "secret-中文-value")
	if strings.Contains(script, "secret-中文-value") || !strings.Contains(script, "-X ") {
		t.Fatalf("unexpected darwin script: %s", script)
	}
	if emptyScript := formatDarwinAddInteractive("svc", "acct", ""); !strings.Contains(emptyScript, `-w ""`) {
		t.Fatalf("unexpected empty darwin script: %s", emptyScript)
	}

	// macOS dump-keychain parser (quoted + hex + unrelated service + non-genp class).
	dump := `keychain: "/Users/me/Library/Keychains/login.keychain-db"
class: "genp"
attributes:
    "acct"<blob>="db.password"
    "svce"<blob>="pangolin-demo"
class: "genp"
attributes:
    "acct"<blob>=0x6170692e6b6579  "api.key"
    "svce"<blob>=0x70616e676f6c696e2d64656d6f  "pangolin-demo"
class: "genp"
attributes:
    "acct"<blob>="other.secret"
    "svce"<blob>="unrelated-service"
class: "inet"
attributes:
    "acct"<blob>="ignored.inet"
    "svce"<blob>="pangolin-demo"
`
	accts := parseDarwinDumpKeychain(dump, "pangolin-demo")
	if !reflect.DeepEqual(accts, []string{"api.key", "db.password"}) {
		t.Fatalf("parseDarwinDumpKeychain = %v", accts)
	}

	// Linux secret-tool parser discards secret lines.
	searchOut := `[/org/freedesktop/secrets/collection/login/1]
label = pangolin:demo:db.pass
attribute.service = demo
attribute.account = db.pass
secret = SHOULD_NOT_APPEAR
[/org/freedesktop/secrets/collection/login/2]
attribute.service = demo
attribute.account = api.key
[/org/freedesktop/secrets/collection/login/3]
attribute.service = other
attribute.account = foreign.key
`
	linuxAccts := parseSecretToolSearchAccounts(searchOut, "demo")
	if !reflect.DeepEqual(linuxAccts, []string{"api.key", "db.pass"}) {
		t.Fatalf("parseSecretToolSearchAccounts = %v", linuxAccts)
	}

	// classifySecretToolErr & stripSingleTrailingNewline.
	if err := classifySecretToolErr(-1, "", exec.ErrNotFound); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ErrNotFound mapping = %v", err)
	}
	if err := classifySecretToolErr(-1, "", context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("Canceled mapping = %v", err)
	}
	if err := classifySecretToolErr(1, "", nil); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("exit 1 empty stderr mapping = %v", err)
	}
	if err := classifySecretToolErr(1, "Cannot autolaunch D-Bus", nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("D-Bus error mapping = %v", err)
	}
	if err := classifySecretToolErr(2, "unexpected raw secret text", nil); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "secret text") {
		t.Fatalf("unknown error must not leak stderr: %v", err)
	}
	if stripSingleTrailingNewline("abc\r\n") != "abc" || stripSingleTrailingNewline("abc\n") != "abc" {
		t.Fatal("stripSingleTrailingNewline mismatch")
	}

	// osCmdRunner smoke test with harmless command failure (nonexistent binary).
	_, _, code, err := (osCmdRunner{}).run(context.Background(), "in", "nonexistent-pangolin-cmd-xyz")
	if err == nil || code != -1 {
		t.Fatalf("expected exec error, got code=%d err=%v", code, err)
	}
}
