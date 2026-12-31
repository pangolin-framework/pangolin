//go:build linux

package oskeyring

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

type fakeCmdRunner struct {
	fn func(ctx context.Context, stdin, name string, args ...string) (string, string, int, error)
}

func (f fakeCmdRunner) run(ctx context.Context, stdin, name string, args ...string) (string, string, int, error) {
	return f.fn(ctx, stdin, name, args...)
}

func TestLinuxBackend(t *testing.T) {
	ctx := context.Background()
	var gotStdin string
	b := &linuxBackend{runner: fakeCmdRunner{fn: func(_ context.Context, stdin, _ string, args ...string) (string, string, int, error) {
		switch args[0] {
		case "store":
			gotStdin = stdin
			return "", "", 0, nil
		case "lookup":
			if args[len(args)-1] == "missing" {
				return "", "", 1, nil
			}
			return "linux-secret\n", "", 0, nil
		case "search":
			return "[/1]\nattribute.service = svc\nattribute.account = a1\nsecret = hidden\n", "", 0, nil
		case "clear":
			return "", "", 0, nil
		default:
			return "", "bad", 2, nil
		}
	}}}
	if err := b.set(ctx, "svc", "a1", "pw"); err != nil || gotStdin != "pw" {
		t.Fatalf("set stdin=%q err=%v", gotStdin, err)
	}
	if v, err := b.get(ctx, "svc", "a1"); err != nil || v != "linux-secret" {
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
