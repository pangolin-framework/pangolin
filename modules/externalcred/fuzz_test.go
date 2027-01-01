package externalcred_test

import (
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/externalcred"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func FuzzExternalCredStateAndValidation(f *testing.F) {
	f.Add("bad.state", "t1", "gitea", "https://git.example.com", string(externalcred.AuthTypeOAuth2PKCE))
	f.Add("", "t1:bad", "gitea", "http://example.com", string(externalcred.AuthTypeMachineToken))
	f.Add("a.b.c", "t1", "conn", "https://api.example.com", "unknown")
	var key [32]byte
	key[0] = 7
	clk := clock.NewSentinelFake()
	f.Fuzz(func(t *testing.T, state, tenantID, connID, baseURL, authType string) {
		_, _ = externalcred.VerifyOAuthState(key, clk, state)
		_ = externalcred.ValidateConnection(externalcred.Connection{
			TenantID:     tenantID,
			ConnectionID: connID,
			Name:         "test",
			AuthType:     externalcred.AuthType(authType),
			APIBaseURL:   baseURL,
			AuthorizeURL: baseURL,
			TokenURL:     baseURL,
			ClientID:     "cid",
		})
		_ = externalcred.ValidatePrincipalToken(externalcred.PrincipalToken{
			TenantID:       tenantID,
			ConnectionID:   connID,
			Principal:      scope.PrincipalRef{Kind: "user", ID: "u1"},
			AccessTokenEnc: "enc",
			State:          externalcred.TokenStateActive,
		})
	})
}
