package externalcred_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/externalcred"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func BenchmarkAcquireAccessTokenWarm(b *testing.B) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	store := externalcred.NewMemoryStore(clk)
	memRing, _ := keyring.NewMemoryStore()
	ring, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
	enc, _ := keyring.NewAESGCMEncryptor(ring, true)
	svc, _ := externalcred.NewService(externalcred.Config{Store: store, Encryptor: enc, Clock: clk})
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	_, _ = svc.CreateConnection(ctx, externalcred.ConnectionInput{
		TenantID: "t1", ConnectionID: "gitea", Name: "Gitea", AuthType: externalcred.AuthTypeOAuth2PKCE,
		AuthorizeURL: "https://git.example.com/auth", TokenURL: "https://git.example.com/tok",
		APIBaseURL: "https://git.example.com/api", ClientID: "cid", Enabled: true,
	})
	_, _ = svc.BindToken(ctx, externalcred.BindTokenInput{
		TenantID: "t1", ConnectionID: "gitea", Principal: alice,
		AccessToken: keyring.NewSecretBytes([]byte("tok-bench")),
	})
	for b.Loop() {
		tok, err := svc.AcquireAccessToken(ctx, "t1", "gitea", alice)
		if err != nil {
			b.Fatal(err)
		}
		tok.Token.Zero()
	}
}
