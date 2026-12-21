package upstreamoidc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	upstream "github.com/pangolin-framework/pangolin/modules/identity/oidc"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stateStore struct {
	tenant  string
	manager uow.UnitOfWorkManager
	db      op.Store
}

// NewStateStore shares pending upstream logins between OP replicas. Use the
// same encrypted Store, tenant and UOW manager as the local OP. Operations
// require the OP service binding outside a transaction. Identity validates
// expiry and provider generation after the atomic take.
func NewStateStore(tenant string, manager uow.UnitOfWorkManager, db op.Store) (upstream.StateStore, error) {
	if scope.Validate(scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant}) != nil || manager == nil || db == nil {
		return nil, errors.New("upstreamoidc: invalid state store")
	}
	return &stateStore{tenant, manager, db}, nil
}

func (s *stateStore) within(ctx context.Context, key string, mode uow.AccessMode, f func(context.Context, string) error) error {
	b, ok := scope.Current(ctx)
	if _, attached := uow.Current(ctx); attached || !ok || key == "" || b.Ref != (scope.ScopeRef{TenantID: s.tenant, Kind: "tenant", ID: s.tenant}) || b.Principal != (scope.PrincipalRef{Kind: "service", ID: "oidcserver"}) {
		return scope.ErrDenied
	}
	sum := sha256.Sum256([]byte(key))
	return s.manager.Within(ctx, uow.Options{Mode: mode}, func(c context.Context) error { return f(c, hex.EncodeToString(sum[:])) })
}

func (s *stateStore) put(ctx context.Context, category, key, tenant string, v any) error {
	if tenant != s.tenant {
		return scope.ErrDenied
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.within(ctx, key, uow.ReadWrite, func(c context.Context, id string) error { return s.db.Write(c, category, id, 0, raw) })
}

func readState[T any](ctx context.Context, s *stateStore, category, key string, take bool) (T, bool, error) {
	var v, zero T
	var found bool
	mode := uow.ReadOnly
	if take {
		mode = uow.ReadWrite
	}
	err := s.within(ctx, key, mode, func(c context.Context, id string) error {
		if take {
			if err := s.db.Lock(c, category, id); err != nil {
				return err
			}
		}
		raw, rev, err := s.db.Read(c, category, id)
		if err != nil || rev == 0 {
			return err
		}
		if err = json.Unmarshal(raw, &v); err != nil {
			return err
		}
		if take {
			deleted, err := s.db.Delete(c, category, id, rev)
			if err != nil {
				return err
			}
			if !deleted {
				return nil
			}
		}
		found = true
		return nil
	})
	if err != nil || !found {
		return zero, false, err
	}
	return v, true, nil
}
func (s *stateStore) PutState(ctx context.Context, key string, v upstream.AuthState) error {
	return s.put(ctx, "upstream_state", key, v.TenantID, v)
}
func (s *stateStore) TakeState(ctx context.Context, key string) (upstream.AuthState, bool, error) {
	return readState[upstream.AuthState](ctx, s, "upstream_state", key, true)
}
func (s *stateStore) PutTicket(ctx context.Context, key string, v upstream.LinkTicket) error {
	return s.put(ctx, "upstream_ticket", key, v.TenantID, v)
}
func (s *stateStore) PeekTicket(ctx context.Context, key string) (upstream.LinkTicket, bool, error) {
	return readState[upstream.LinkTicket](ctx, s, "upstream_ticket", key, false)
}
func (s *stateStore) TakeTicket(ctx context.Context, key string) (upstream.LinkTicket, bool, error) {
	return readState[upstream.LinkTicket](ctx, s, "upstream_ticket", key, true)
}
