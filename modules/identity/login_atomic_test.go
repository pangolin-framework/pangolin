package identity_test

import (
	"context"
	"errors"
	"fmt"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"sync"
	"testing"
)

func TestMemoryLoginAtomicity(t *testing.T) {
	ctx := t.Context()
	store := identity.NewMemoryStore()
	sess := identity.Session{MFAVerified: true, ID: "s", TenantID: "t", AccountID: "u", TokenHash: "s-hash", AccountRevision: 1}
	rt := identity.RefreshToken{ID: "r", FamilyID: "f", TenantID: "t", AccountID: "u", SessionID: "s", TokenHash: "r-hash", AccountRevision: 1}
	for _, change := range []func(*identity.RefreshToken){
		func(r *identity.RefreshToken) { r.AccountID = "other" },
		func(r *identity.RefreshToken) { r.TenantID = "other" },
		func(r *identity.RefreshToken) { r.SessionID = "other" },
		func(r *identity.RefreshToken) { r.AccountRevision++ },
		func(r *identity.RefreshToken) { r.Revoked = true },
	} {
		wrong := rt
		change(&wrong)
		if err := store.CreateSessionWithRefreshToken(ctx, sess, wrong); !errors.Is(err, identity.ErrInvalid) {
			t.Fatal(err)
		}
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if err := store.CreateSessionWithRefreshToken(cancelled, sess, rt); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, e := store.GetSession(ctx, "t", "s"); !errors.Is(e, identity.ErrNotFound) {
		t.Fatal("session leaked", e)
	}
	// Different sessions race for a single refresh hash. Secondary indexes
	// must expose exactly the same winner as the primary maps.
	const n = 32
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			s, r := sess, rt
			s.ID = fmt.Sprintf("s-%d", i)
			s.TokenHash = "hash-" + s.ID
			r.SessionID = s.ID
			r.ID = fmt.Sprintf("r-%d", i)
			<-gate
			if err := store.CreateAuthenticatedSession(ctx, s, r, "webauthn"); err != nil && !errors.Is(err, identity.ErrConflict) {
				t.Error(err)
			}
		})
	}
	close(gate)
	wg.Wait()
	sessions, err := store.ListSessions(ctx, "t", "u")
	if err != nil || len(sessions) != 1 {
		t.Fatalf("got %d sessions, err=%v", len(sessions), err)
	}
	winner := sessions[0]
	saved, err := store.GetRefreshTokenByHash(ctx, rt.TokenHash)
	if err != nil || saved.SessionID != winner.ID {
		t.Fatal("inconsistent refresh owner", err)
	}
	for i := range n {
		id := fmt.Sprintf("s-%d", i)
		if ok, e := store.HasSessionAuthentication(ctx, "t", id, "webauthn"); e != nil || ok != (id == winner.ID) {
			t.Fatal("wrong evidence", id, ok, e)
		}
		hash := fmt.Sprintf("hash-s-%d", i)
		found, err := store.GetSessionByTokenHash(ctx, hash)
		if hash == winner.TokenHash {
			if err != nil || found.ID != winner.ID {
				t.Fatal(err)
			}
		} else if !errors.Is(err, identity.ErrNotFound) {
			t.Fatal("losing hash still visible", err)
		}
	}
	if ok, e := store.HasSessionAuthentication(ctx, "other", winner.ID, "webauthn"); e != nil || ok {
		t.Fatal("cross tenant evidence", e)
	}
	rt.SessionID = winner.ID
	rt.TokenHash = "second"
	if err := store.CreateSessionWithRefreshToken(ctx, winner, rt); !errors.Is(err, identity.ErrConflict) {
		t.Fatal(err)
	}
	if _, err := store.GetRefreshTokenByHash(ctx, "second"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatal("refresh leaked", err)
	}
}
