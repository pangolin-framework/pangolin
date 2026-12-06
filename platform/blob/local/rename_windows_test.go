//go:build windows

package local

import "testing"

func TestWindowsRootConfinementHelper(t *testing.T) {
	if !isWithinRoot("/", "/") || !isWithinRoot("/", "/a/b") {
		t.Fatal("root='/' confinement check failed")
	}
	if isWithinRoot("/tmp/root", "/tmp/root2/x") || isWithinRoot("/tmp/root", "/etc/passwd") || isWithinRoot("relative", "/abs/path") {
		t.Fatal("outside or incompatible path must be rejected")
	}
}
