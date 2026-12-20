package interactionui

import (
	"testing"
	"testing/fstest"
)

func TestIncompleteTemplateSetFailsAtStartup(t *testing.T) {
	for _, files := range []fstest.MapFS{
		{},
		{"frame.html": {Data: []byte("{{template \"body\" .}}")}},
		{"frame.html": {Data: []byte("{{")}, "login.html": {Data: []byte("Login")}},
	} {
		if _, err := newPages(files, nil); err == nil {
			t.Fatal("bad template set accepted")
		}
	}
}
