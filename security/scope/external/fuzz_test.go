package external

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func FuzzExternalSnapshotVerifyAndClassify(f *testing.F) {
	f.Add("abc.def", http.StatusNotFound, "t1", "git.repo", "r1")
	f.Add("badtoken", http.StatusServiceUnavailable, "t1", "git.repo", "r1")
	f.Add("", http.StatusUnauthorized, "", "", "")
	var key [32]byte
	key[0] = 7
	clk := clock.NewSentinelFake()
	f.Fuzz(func(t *testing.T, rev string, status int, tenantID, kind, id string) {
		_, _ = verifyBinding(key, clk, scope.ScopeBinding{
			Ref:               scope.ScopeRef{TenantID: tenantID, Kind: kind, ID: id},
			Principal:         scope.PrincipalRef{Kind: "user", ID: "u1"},
			AuthorityRevision: rev,
		})
		err := ClassifyUpstreamError(status, nil)
		if err == nil {
			t.Fatalf("ClassifyUpstreamError must always fail closed for status=%d", status)
		}
		_ = time.Second
		_ = context.Background()
	})
}
