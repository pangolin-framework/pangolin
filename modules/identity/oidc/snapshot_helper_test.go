package oidc_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
)

// echoSnapshot returns p carrying the Revision and Incarnation an administrator
// read just before editing, the optimistic-concurrency token every provider
// update must echo. Creates and invalid inputs pass through unchanged.
func echoSnapshot(t *testing.T, svc *oidc.Service, p oidc.ProviderConfig) oidc.ProviderConfig {
	t.Helper()
	if p.TenantID == "" || p.ID == "" {
		return p
	}
	list, err := svc.ListProviders(context.Background(), p.TenantID)
	if err != nil {
		return p
	}
	for _, cur := range list {
		if cur.ID == p.ID {
			p.Revision, p.Incarnation = cur.Revision, cur.Incarnation
		}
	}
	return p
}

// incarnationOf returns the stored incarnation that hand-built pending states
// and tickets must carry to be accepted for providerID.
func incarnationOf(t *testing.T, svc *oidc.Service, tenantID, providerID string) string {
	t.Helper()
	return echoSnapshot(t, svc, oidc.ProviderConfig{TenantID: tenantID, ID: providerID}).Incarnation
}
