package http

import (
	"net/http/httptest"
	"testing"
)

func TestRejectMalformedPage(t *testing.T) {
	for _, q := range []string{"limit=2&limit=3", "limit=1&cursor=%zz", "cursor=%zz"} {
		p, e := parsePageRequest(httptest.NewRequest("GET", "/?"+q, nil))
		if e == nil {
			t.Error("accepted", q, p, e)
		}
	}
}
