// Package upstreamoidc connects the optional Identity OIDC client to the OP.
package upstreamoidc

import (
	"context"
	"errors"

	upstream "github.com/pangolin-framework/pangolin/modules/identity/oidc"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
)

// Method binds a trusted upstream provider configuration to the tenant.
// Unbound identities require a separate, explicit account-linking flow.
func Method(s *upstream.Service, tenant, id, label string) op.ExternalMethod {
	if s == nil || tenant == "" || id == "" {
		return op.ExternalMethod{}
	}
	return op.ExternalMethod{
		Label: label,
		Begin: func(ctx context.Context) (string, string, error) {
			start, err := s.BeginAuth(ctx, tenant, id)
			return start.AuthURL, start.State, err
		},
		Complete: func(ctx context.Context, state, code string) (string, error) {
			result, err := s.HandleCallback(ctx, tenant, id, state, code, "", "")
			if err != nil {
				return "", err
			}
			if result.Status != upstream.CallbackAuthenticated || result.ProviderID != id || result.Tokens == nil || result.Tokens.Account.TenantID != tenant || result.Tokens.SessionToken == "" {
				return "", errors.New("oidc: linked local account required")
			}
			return result.Tokens.SessionToken, nil
		},
	}
}
