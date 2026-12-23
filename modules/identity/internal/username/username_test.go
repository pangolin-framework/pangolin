package username

import (
	"strings"
	"testing"
)

func TestKey(t *testing.T) {
	for _, s := range []string{"", " a", "x\x00", "x\n", "\xff", strings.Repeat("a", 256)} {
		if Valid(s) {
			t.Errorf("accepted %q", s)
		}
	}
	if !Valid(strings.Repeat("a", 255)) || Key(" É ", true) != "É" || Key(" É ", false) != "é" || Key("A@B", true) != "a@b" {
		t.Fatal("identifier rules")
	}
}
