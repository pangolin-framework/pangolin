package local

import (
	"errors"
	"os"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/blob"
)

func TestInternalRootHelpers(t *testing.T) {
	if !isWithinRoot("/", "/") || !isWithinRoot("/", "/a/b") {
		t.Fatal("root='/' confinement check failed")
	}
	if isWithinRoot("/tmp/root", "/tmp/root2/x") || isWithinRoot("/tmp/root", "/etc/passwd") || isWithinRoot("relative", "/abs/path") {
		t.Fatal("outside or incompatible path must be rejected")
	}
	prov, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenRoot(prov.root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := prov.renameConfined(r, "missing-dir", "missing-dir/tmp", "missing-dir/dst"); err == nil {
		t.Fatalf("renameConfined missing dir expected error")
	}
	if wrapEscapeErr(nil) != nil {
		t.Fatal("nil err must stay nil")
	}
	if !errors.Is(wrapEscapeErr(errors.New("openat x: path escapes from parent")), blob.ErrInvalid) {
		t.Fatal("escape err must wrap blob.ErrInvalid")
	}
	other := errors.New("other")
	if !errors.Is(wrapEscapeErr(other), other) {
		t.Fatal("non-escape err must be preserved")
	}
}
