package realtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/modules/realtime"
	"github.com/pangolin-framework/pangolin/modules/realtime/signalr"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type rtmCredVerifier struct{}

func (rtmCredVerifier) Kind() string { return identity.BearerKind }

func (rtmCredVerifier) Verify(_ context.Context, c identity.Credential) (identity.Result, error) {
	switch c.Value {
	case "alice-t-alpha":
		return identity.Result{Status: identity.StatusAuthenticated, Principal: scope.PrincipalRef{ID: "alice", Kind: identity.PrincipalUser}, Tenant: "t-alpha", Method: identity.MethodJWT}, nil
	case "bob-t-beta":
		return identity.Result{Status: identity.StatusAuthenticated, Principal: scope.PrincipalRef{ID: "bob", Kind: identity.PrincipalUser}, Tenant: "t-beta", Method: identity.MethodJWT}, nil
	default:
		return identity.Result{}, identity.ErrUnauthenticated
	}
}

func setupRealtime(t *testing.T, env *ucharness.Env, permFn func(context.Context, scope.ScopeBinding, string) error) (*realtime.Hub, *signalr.Endpoint, uow.UnitOfWorkManager, *ucharness.Actors, *outbox.Publisher) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.EventsMigration(env.Engine),
	)
	dReg, _ := distributed.NewRegistry(realtime.Schema())
	evStore, _ := eventsdb.NewStore(env.WorkerDB, env.Dialect, outbox.Policy{
		Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second, MaxAttempts: 3,
	})
	pub, _ := outbox.NewPublisher(dReg, evStore)
	res := &eventsdb.Resource{Base: env.Resource, Publisher: pub}
	iso := uow.ReadCommitted
	if env.Engine == ucharness.SQLite {
		iso = uow.Serializable
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso,
	})

	var actorOpts []ucharness.ActorsOption
	if permFn != nil {
		actorOpts = append(actorOpts, ucharness.WithPermissionFunc(permFn))
	}
	actors := ucharness.NewActors(t, env, actorOpts...)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)
	actors.GrantTenant(t, "t-beta", scope.PrincipalRef{ID: "bob", Kind: "user"}, 1)

	pipe, _ := identity.NewPipeline(rtmCredVerifier{})
	hub, err := realtime.New(realtime.Options{
		Producer:         "api-node-1",
		Connect:          realtime.Access{Permission: "rt.connect"},
		MaxConnections:   16,
		MaxSubscriptions: 8,
		QueueSize:        16,
		MaxPayload:       16 * 1024,
		MaxOperations:    16,
		OperationTimeout: 2 * time.Second,
		Channels: []realtime.Channel{{
			Name:      "orders",
			Target:    "orderUpdated",
			Kinds:     []string{"tenant"},
			Publish:   realtime.Access{Permission: "rt.publish"},
			Subscribe: realtime.Access{Permission: "rt.sub"},
			Receive:   realtime.Access{Permission: "rt.recv"},
		}},
		Methods: []realtime.Method{{
			Name:   "echo",
			Access: realtime.Access{Permission: "rt.echo"},
			Invoke: func(_ context.Context, args []json.RawMessage) (any, error) {
				if len(args) == 0 {
					return nil, realtime.ErrInvalid
				}
				return json.RawMessage(args[0]), nil
			},
		}},
	}, pipe, actors.Resolver, actors.Registry, pub)
	if err != nil {
		t.Fatalf("realtime.New: %v", err)
	}

	ep, err := signalr.New(hub, signalr.Options{
		Path:                 "/hubs/orders",
		Origins:              []string{"https://app.example.com"},
		NegotiationLimit:     16,
		HandshakeConcurrency: 8,
		NegotiationTTL:       time.Minute,
		HandshakeTimeout:     time.Second,
		ReadTimeout:          5 * time.Second,
		WriteTimeout:         time.Second,
		KeepAlive:            time.Second,
		MaxMessage:           16 * 1024,
	})
	if err != nil {
		t.Fatalf("signalr.New: %v", err)
	}
	return hub, ep, mgr, actors, pub
}

func TestUC_RTM_01_SignalRNegotiateOneTimeTokenAndOriginAllowlist(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "rtm_01")
	_, ep, _, _, _ := setupRealtime(t, env, nil)

	t.Run("happy-negotiate-with-allowed-origin-issues-one-time-connectionToken", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/hubs/orders/negotiate?negotiateVersion=1", nil)
		req.Host = "api.example.com"
		req.Header.Set("Origin", "https://app.example.com")
		req.Header.Set("Authorization", "Bearer alice-t-alpha")
		rec := httptest.NewRecorder()
		ep.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("negotiate=%d (%s)", rec.Code, rec.Body.String())
		}
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		tok, _ := body["connectionToken"].(string)
		if tok == "" {
			t.Fatalf("expected non-empty connectionToken: %+v", body)
		}
		// Reusing the one-time token on non-upgrade or second attempt fails!
		req2 := httptest.NewRequest(http.MethodGet, "/hubs/orders?id="+tok, nil)
		req2.Host = "api.example.com"
		req2.Header.Set("Origin", "https://app.example.com")
		rec2 := httptest.NewRecorder()
		ep.ServeHTTP(rec2, req2)
		if rec2.Code == http.StatusOK {
			t.Fatal("expected non-WebSocket upgrade with connectionToken to be rejected")
		}
	})

	t.Run("negative-disallowed-origin-rejected-with-403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/hubs/orders/negotiate?negotiateVersion=1", nil)
		req.Host = "api.example.com"
		req.Header.Set("Origin", "https://evil.example.com")
		req.Header.Set("Authorization", "Bearer alice-t-alpha")
		rec := httptest.NewRecorder()
		ep.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("disallowed origin negotiate=%d, want 403", rec.Code)
		}
	})

	t.Run("boundary-negotiate-rejects-get-and-malformed-version", func(t *testing.T) {
		for _, tc := range []struct {
			method, path string
			status       int
		}{
			{http.MethodGet, "/hubs/orders/negotiate?negotiateVersion=1", http.StatusMethodNotAllowed},
			{http.MethodPost, "/hubs/orders/negotiate?negotiateVersion=%zz", http.StatusBadRequest},
		} {
			request := httptest.NewRequest(tc.method, tc.path, nil)
			request.Host = "api.example.com"
			request.Header.Set("Origin", "https://app.example.com")
			request.Header.Set("Authorization", "Bearer alice-t-alpha")
			recorder := httptest.NewRecorder()
			ep.ServeHTTP(recorder, request)
			if recorder.Code != tc.status {
				t.Fatalf("%s %s status=%d want=%d", tc.method, tc.path, recorder.Code, tc.status)
			}
		}
	})
}

func TestUC_RTM_02_InvokeCompletionAndMalformedOversizedUnknownMethodRejected(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "rtm_02")
	hub, _, _, _, _ := setupRealtime(t, env, nil)

	cred := identity.Credential{Kind: identity.BearerKind, Value: "alice-t-alpha"}
	subj, err := hub.Authenticate(context.Background(), cred)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	sess, err := hub.Open(context.Background(), cred, subj)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()

	t.Run("happy-invoke-registered-method-returns-completion", func(t *testing.T) {
		res, err := sess.Invoke(sess.Context(), "echo", []json.RawMessage{json.RawMessage(`{"msg":"hi"}`)})
		if err != nil {
			t.Fatalf("Invoke echo: %v", err)
		}
		raw, ok := res.(json.RawMessage)
		if !ok || string(raw) != `{"msg":"hi"}` {
			t.Fatalf("Invoke result = %T(%v), want {\"msg\":\"hi\"}", res, res)
		}
	})

	t.Run("negative-unknown-method-and-malformed-subscribe-rejected", func(t *testing.T) {
		if _, err := sess.Invoke(sess.Context(), "no_such_method", nil); err == nil {
			t.Fatal("expected unknown method to fail")
		}
		if _, err := sess.Invoke(sess.Context(), "subscribe", []json.RawMessage{json.RawMessage(`{"unknownField":1}`)}); err == nil {
			t.Fatal("expected malformed subscribe payload to fail")
		}
	})

	t.Run("boundary-signalr-max-message-enforced-at-endpoint-construction", func(t *testing.T) {
		if _, err := signalr.New(hub, signalr.Options{
			Path: "/hub", NegotiationLimit: 1, HandshakeConcurrency: 1, NegotiationTTL: time.Second,
			HandshakeTimeout: time.Second, ReadTimeout: 2 * time.Second, WriteTimeout: time.Second, KeepAlive: time.Second,
			MaxMessage: 2, // below minimum 3
		}); !errors.Is(err, realtime.ErrInvalid) {
			t.Fatalf("oversized/undersized MaxMessage err = %v, want ErrInvalid", err)
		}
	})
}

func TestUC_RTM_03_ExactTenantScopePrincipalRoutingAndMultiDevice(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "rtm_03")
	hub, _, _, _, _ := setupRealtime(t, env, nil)

	aliceCred := identity.Credential{Kind: identity.BearerKind, Value: "alice-t-alpha"}
	bobCred := identity.Credential{Kind: identity.BearerKind, Value: "bob-t-beta"}
	aliceSubj, err := hub.Authenticate(context.Background(), aliceCred)
	if err != nil {
		t.Fatalf("alice Authenticate: %v", err)
	}
	bobSubj, err := hub.Authenticate(context.Background(), bobCred)
	if err != nil {
		t.Fatalf("bob Authenticate: %v", err)
	}

	sA1, err := hub.Open(context.Background(), aliceCred, aliceSubj)
	if err != nil {
		t.Fatalf("sA1 Open: %v", err)
	}
	sA2, err := hub.Open(context.Background(), aliceCred, aliceSubj) // 2nd device for alice
	if err != nil {
		t.Fatalf("sA2 Open: %v", err)
	}
	sB1, err := hub.Open(context.Background(), bobCred, bobSubj)
	if err != nil {
		t.Fatalf("sB1 Open: %v", err)
	}
	defer sA1.Close()
	defer sA2.Close()
	defer sB1.Close()

	subAlpha, _ := json.Marshal(map[string]string{"Tenant": "t-alpha", "Kind": "tenant", "ID": "t-alpha", "Channel": "orders"})
	subBeta, _ := json.Marshal(map[string]string{"Tenant": "t-beta", "Kind": "tenant", "ID": "t-beta", "Channel": "orders"})
	if _, err := sA1.Invoke(sA1.Context(), "subscribe", []json.RawMessage{subAlpha}); err != nil {
		t.Fatalf("sA1 subscribe: %v", err)
	}
	if _, err := sA2.Invoke(sA2.Context(), "subscribe", []json.RawMessage{subAlpha}); err != nil {
		t.Fatalf("sA2 subscribe: %v", err)
	}
	if _, err := sB1.Invoke(sB1.Context(), "subscribe", []json.RawMessage{subBeta}); err != nil {
		t.Fatalf("sB1 subscribe: %v", err)
	}

	t.Run("happy-routes-to-both-alice-devices-and-not-bob", func(t *testing.T) {
		ev := distributed.Envelope{
			ID: "rtm-ev-1", Type: realtime.EventType, SchemaVersion: 1,
			OccurredAt: time.Now().UTC(), TenantID: "t-alpha", ScopeKind: "tenant", ScopeID: "t-alpha",
			Producer: "api-node-1", Payload: json.RawMessage(`{"channel":"orders","user_id":"alice","data":{"id":"o1"}}`),
		}
		if err := hub.AcceptEvent(context.Background(), ev); err != nil {
			t.Fatalf("AcceptEvent: %v", err)
		}
		for idx, s := range []*realtime.Session{sA1, sA2} {
			select {
			case d := <-s.Pending():
				var got string
				if err := s.WriteDelivery(d, func(_ context.Context, target string, n realtime.Notification) error {
					got = target + ":" + string(n.Data)
					return nil
				}); err != nil || !strings.Contains(got, `"id":"o1"`) {
					t.Fatalf("device %d write err=%v got=%q", idx, err, got)
				}
			case <-time.After(time.Second):
				t.Fatalf("device %d did not receive notification", idx)
			}
		}
		select {
		case d := <-sB1.Pending():
			t.Fatalf("t-beta unexpectedly received t-alpha delivery: %+v", d)
		default:
		}
	})

	t.Run("negative-cross-tenant-subscribe-rejected", func(t *testing.T) {
		if _, err := sB1.Invoke(sB1.Context(), "subscribe", []json.RawMessage{subAlpha}); err == nil {
			t.Fatal("expected bob in t-beta subscribing to t-alpha to fail")
		}
	})

	t.Run("boundary-untrusted-producer-envelope-rejected", func(t *testing.T) {
		badEv := distributed.Envelope{
			ID: "rtm-ev-bad", Type: realtime.EventType, SchemaVersion: 1,
			OccurredAt: time.Now().UTC(), TenantID: "t-alpha", ScopeKind: "tenant", ScopeID: "t-alpha",
			Producer: "evil-producer", Payload: json.RawMessage(`{"channel":"orders","data":{"id":"o1"}}`),
		}
		if err := hub.AcceptEvent(context.Background(), badEv); !errors.Is(err, realtime.ErrInvalid) {
			t.Fatalf("untrusted producer err = %v, want ErrInvalid", err)
		}
	})
}

func TestUC_RTM_04_RevokeAfterEnqueueDropsBeforeWriteAndBlocksReconnect(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "rtm_04")
	hub, _, _, actors, _ := setupRealtime(t, env, nil)

	aliceCred := identity.Credential{Kind: identity.BearerKind, Value: "alice-t-alpha"}
	subj, _ := hub.Authenticate(context.Background(), aliceCred)
	sess, _ := hub.Open(context.Background(), aliceCred, subj)
	defer sess.Close()

	subAlpha, _ := json.Marshal(map[string]string{"Tenant": "t-alpha", "Kind": "tenant", "ID": "t-alpha", "Channel": "orders"})
	if _, err := sess.Invoke(sess.Context(), "subscribe", []json.RawMessage{subAlpha}); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	ev := distributed.Envelope{
		ID: "rtm-ev-rev", Type: realtime.EventType, SchemaVersion: 1,
		OccurredAt: time.Now().UTC(), TenantID: "t-alpha", ScopeKind: "tenant", ScopeID: "t-alpha",
		Producer: "api-node-1", Payload: json.RawMessage(`{"channel":"orders","data":{"secret":"revoked"}}`),
	}
	if err := hub.AcceptEvent(context.Background(), ev); err != nil {
		t.Fatalf("AcceptEvent: %v", err)
	}

	t.Run("negative-revoke-membership-before-WriteDelivery-blocks-socket-write", func(t *testing.T) {
		actors.RevokeTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"})
		var wrote bool
		select {
		case d := <-sess.Pending():
			err := sess.WriteDelivery(d, func(context.Context, string, realtime.Notification) error {
				wrote = true
				return nil
			})
			if err == nil || wrote {
				t.Fatalf("expected WriteDelivery after revoke to fail without writing, err=%v wrote=%v", err, wrote)
			}
		case <-time.After(time.Second):
			t.Fatal("expected queued delivery in Pending()")
		}
	})

	t.Run("negative-revoked-user-cannot-reconnect", func(t *testing.T) {
		if _, err := hub.Authenticate(context.Background(), aliceCred); err == nil {
			t.Fatal("expected revoked user reconnect Authenticate to fail")
		}
	})

	t.Run("boundary-regranted-user-opens-fresh-session-with-zero-old-subscriptions", func(t *testing.T) {
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 2)
		newSubj, err := hub.Authenticate(context.Background(), aliceCred)
		if err != nil {
			t.Fatalf("re-Authenticate: %v", err)
		}
		newSess, err := hub.Open(context.Background(), aliceCred, newSubj)
		if err != nil {
			t.Fatalf("re-Open: %v", err)
		}
		defer newSess.Close()
		_ = hub.AcceptEvent(context.Background(), distributed.Envelope{
			ID: "rtm-ev-fresh", Type: realtime.EventType, SchemaVersion: 1,
			OccurredAt: time.Now().UTC(), TenantID: "t-alpha", ScopeKind: "tenant", ScopeID: "t-alpha",
			Producer: "api-node-1", Payload: json.RawMessage(`{"channel":"orders","data":{"fresh":1}}`),
		})
		select {
		case d := <-newSess.Pending():
			t.Fatalf("fresh session inherited old subscription unexpectedly: %+v", d)
		default:
		}
	})
}

func TestUC_RTM_05_PublishViaOutboxCommitDeliversRollbackDrops(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "rtm_05")
	hub, _, mgr, actors, _ := setupRealtime(t, env, nil)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	obxTbl := env.Observer.Table("pangolin_events", "outbox")

	dest := realtime.Destination{
		Scope:   scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
		Channel: "orders",
		UserID:  "alice",
	}

	t.Run("happy-publish-in-rw-uow-stages-outbox-atomically", func(t *testing.T) {
		var id string
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			id, err = hub.Publish(work, dest, json.RawMessage(`{"order":"ok"}`))
			return err
		}); err != nil || id == "" {
			t.Fatalf("Publish commit = (%q, %v)", id, err)
		}
		if env.Observer.Count(t, obxTbl, "event_id='"+id+"'") != 1 {
			t.Fatal("expected committed outbox row for realtime notification")
		}
	})

	t.Run("negative-rollback-leaves-zero-outbox-row", func(t *testing.T) {
		var id string
		err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			id, err = hub.Publish(work, dest, json.RawMessage(`{"order":"rb"}`))
			if err != nil {
				return err
			}
			return errors.New("tx-abort")
		})
		if err == nil {
			t.Fatal("expected rollback")
		}
		if id != "" && env.Observer.Count(t, obxTbl, "event_id='"+id+"'") != 0 {
			t.Fatal("rolled-back Publish left outbox row")
		}
	})

	t.Run("boundary-publish-outside-uow-rejected", func(t *testing.T) {
		if _, err := hub.Publish(alphaCtx, dest, json.RawMessage(`{"order":"nouow"}`)); !errors.Is(err, uow.ErrRequired) {
			t.Fatalf("outside UOW Publish err = %v, want ErrRequired", err)
		}
	})
}
