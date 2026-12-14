package apikey

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/security/scope"
)

func FuzzDecodeListCursor(f *testing.F) {
	target := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	binding := cursorBinding(target, PageQuery{})
	valid := encodeCursor(binding, APIKey{ID: "ak_1", CreatedAt: time.Date(2026, 12, 14, 9, 0, 0, 123456000, time.UTC)})
	f.Add(valid)
	f.Add("")
	f.Add("!!")
	f.Add(valid[:len(valid)/2])
	f.Add("eyJ0IjoiIiwiaSI6IiIsImIiOiIifQ")
	f.Fuzz(func(t *testing.T, cursor string) {
		pos, err := decodeCursor(binding, cursor)
		if err != nil {
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("non-ErrInvalid failure: %v", err)
			}
			return
		}
		if pos == nil || pos.ID == "" || strings.TrimSpace(pos.ID) != pos.ID || pos.CreatedAt.Location() != time.UTC {
			t.Fatalf("accepted malformed position %+v from %q", pos, cursor)
		}
		// Round trip: an accepted position re-encodes to an accepted cursor.
		again, err := decodeCursor(binding, encodeCursor(binding, APIKey{ID: pos.ID, CreatedAt: pos.CreatedAt}))
		if err != nil || again.ID != pos.ID || !again.CreatedAt.Equal(pos.CreatedAt) {
			t.Fatalf("round trip %+v -> %+v, %v", pos, again, err)
		}
		// A cursor never validates against another binding.
		if _, err := decodeCursor(cursorBinding(scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}, PageQuery{}), cursor); err == nil {
			t.Fatal("cursor accepted for another scope")
		}
	})
}
