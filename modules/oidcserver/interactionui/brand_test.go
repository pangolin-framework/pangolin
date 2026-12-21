package interactionui

import (
	"testing"
)

func TestBrandIdentifiers(t *testing.T) {
	for _, b := range []Brand{{Logo: "//evil"}, {Palette: "red;"}, {Background: "url()"}, {Language: "../bad"}} {
		if _, err := b.Normalize(); err == nil {
			t.Fatal("invalid brand")
		}
	}
	if b, e := (Brand{}).Normalize(); e != nil || b != (Brand{}) {
		t.Fatal("renderer defaults in transport")
	}
}
