//go:build darwin

package oskeyring

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

type fakeDarwinRunner struct {
	fn func(ctx context.Context, stdin, name string, args ...string) (string, string, int, error)
}

func (f fakeDarwinRunner) run(ctx context.Context, stdin, name string, args ...string) (string, string, int, error) {
	return f.fn(ctx, stdin, name, args...)
}

func TestDarwinBackend(t *testing.T) {
	ctx := context.Background()
	var gotStdin string
	b := &darwinBackend{runner: fakeDarwinRunner{fn: func(_ context.Context, stdin, _ string, args ...string) (string, string, int, error) {
		switch args[0] {
		case "-i":
			gotStdin = stdin
			return "", "", 0, nil
		case "find-generic-password":
			if args[4] == "missing" {
				return "", "", 44, nil
			}
			return "mac-secret\n", "", 0, nil
		case "delete-generic-password":
			if args[4] == "missing" {
				return "", "", 44, nil
			}
			return "", "", 0, nil
		case "dump-keychain":
			return "class: \"genp\"\n\"acct\"<blob>=\"a1\"\n\"svce\"<blob>=\"svc\"\n", "", 0, nil
		default:
			return "", "", 1, nil
		}
	}}}
	if err := b.set(ctx, "svc", "a1", "pw"); err != nil || strings.Contains(gotStdin, "pw") {
		t.Fatalf("set stdin=%q err=%v", gotStdin, err)
	}
	if v, err := b.get(ctx, "svc", "a1"); err != nil || v != "mac-secret" {
		t.Fatalf("get=%q err=%v", v, err)
	}
	if _, err := b.get(ctx, "svc", "missing"); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("get missing=%v", err)
	}
	if list, err := b.list(ctx, "svc"); err != nil || !reflect.DeepEqual(list, []string{"a1"}) {
		t.Fatalf("list=%v err=%v", list, err)
	}
	if del, err := b.del(ctx, "svc", "missing"); err != nil || del {
		t.Fatalf("del missing=%v err=%v", del, err)
	}
	if del, err := b.del(ctx, "svc", "a1"); err != nil || !del {
		t.Fatalf("del a1=%v err=%v", del, err)
	}
	if err := b.clear(ctx, "svc"); err != nil {
		t.Fatalf("clear=%v", err)
	}
}
