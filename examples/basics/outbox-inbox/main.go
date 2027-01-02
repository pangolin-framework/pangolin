// Package main demonstrates a modern, zero-Docker Outbox/Inbox pipeline using
// events/database, events/outbox, events/inbox, application.Runner, and SQLite.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type bookRow struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Version int64  `json:"version"`
}

var booksMeta = database.MustEntityMeta[bookRow](database.EntityConfig{
	Table:     "books",
	OwnerMode: database.OwnerModeScopeAware,
})

var viewsMeta = database.MustEntityMeta[bookRow](database.EntityConfig{
	Table:     "book_views",
	OwnerMode: database.OwnerModeScopeAware,
})

var booksSchema = fstest.MapFS{
	"5000001_books.sql": &fstest.MapFile{
		Data: []byte(`-- +goose Up
CREATE TABLE books (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  title TEXT NOT NULL,
  version INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
);
CREATE TABLE book_views (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  title TEXT NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
);
-- +goose Down
SELECT 1;
`),
	},
}

type brokerStub struct {
	delivered []distributed.Envelope
}

func (b *brokerStub) Send(_ context.Context, env distributed.Envelope) error {
	b.delivered = append(b.delivered, env)
	return nil
}

type staticVerifier struct {
	kind      string
	principal scope.PrincipalRef
	tenant    string
}

func (v staticVerifier) Kind() string { return v.kind }

func (v staticVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: v.principal,
		Tenant:    v.tenant,
		Method:    identity.MethodJWT,
	}, nil
}

type grantTenantProvider struct {
	authz *policy.GrantAuthorizer
}

func (p grantTenantProvider) Kinds() []string { return []string{"tenant"} }

func (p grantTenantProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	if err := scope.Validate(ref); err != nil {
		return scope.ScopeBinding{}, err
	}
	return scope.ScopeBinding{
		Ref:               ref,
		Principal:         principal,
		AuthorityRevision: "rev-1",
	}, nil
}

func (p grantTenantProvider) Authorize(ctx context.Context, _ scope.ScopeBinding, permission string) error {
	return p.authz.Authorize(ctx, permission)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	clk := clock.NewSentinelFake()

	tmpDir, err := os.MkdirTemp("", "pangolin-outbox-inbox-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	sqlRes, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(tmpDir, "demo.db"),
		MaxOpen: 4,
	})
	if err != nil {
		return err
	}
	defer sqlRes.Pool().Close()

	// Apply real Goose framework event migrations and the books/book_views schema.
	migFS := migration.JoinFS(map[string]fs.FS{
		"events": eventsdb.MigrationsFor(database.EngineSQLite),
		"books":  booksSchema,
	})
	migRunner, err := migration.New(sqlRes.Pool(), database.SQLiteDialect, migFS, 0, 9999999)
	if err != nil {
		return err
	}
	if err := migRunner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "events", Directory: "events"},
		{Module: "books", DependsOn: []string{"events"}, Directory: "books"},
	}); err != nil {
		return err
	}

	// Build bounded Outbox/Inbox store, event schema registry, publisher, and UOW manager.
	deliveryPolicy := outbox.Policy{
		Lease:        30 * time.Second,
		SendTimeout:  5 * time.Second,
		RetryInitial: time.Second,
		RetryMax:     30 * time.Second,
		MaxAttempts:  4,
	}
	store, err := eventsdb.NewBoundedStore(
		sqlRes.Pool(),
		database.SQLiteDialect,
		deliveryPolicy,
		eventsdb.Capacity{Outbox: 16, Inbox: 16},
		eventsdb.WithClock(clk),
	)
	if err != nil {
		return err
	}
	evReg, err := distributed.NewRegistry(distributed.Schema{
		Type:     "bookstore.book_created",
		Version:  1,
		Required: []string{"id", "title"},
	})
	if err != nil {
		return err
	}
	pub, err := outbox.NewPublisher(evReg, store)
	if err != nil {
		return err
	}
	mgr, err := uow.NewManager(&eventsdb.Resource{
		Base:      sqlRes,
		Publisher: pub,
	}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		return err
	}

	// Wire authorization (policy.Registry + MemoryGrantStore + GrantAuthorizer) and scope.Registry.
	permReg, err := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
		b.Add(policy.PermissionDefinition{Code: "books.write", Group: "books"})
		return nil
	}))
	if err != nil {
		return err
	}
	grantStore := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	tenantA := scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"}
	if err := grantStore.SetGrant(ctx, policy.Grant{
		Scope:       tenantA,
		Provider:    policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(alice),
		Permission:  "books.write",
		Decision:    policy.Allow,
	}); err != nil {
		return err
	}
	authz := &policy.GrantAuthorizer{Store: grantStore, Registry: permReg}
	sreg, err := scope.NewRegistry(identity.Identity, grantTenantProvider{authz: authz})
	if err != nil {
		return err
	}
	userPipe, err := identity.NewPipeline(staticVerifier{kind: identity.BearerKind, principal: alice, tenant: "tenant-a"})
	if err != nil {
		return err
	}
	aliceAuthCtx, err := userPipe.AuthenticateCredential(ctx, identity.Credential{Kind: identity.BearerKind, Value: "demo-alice"})
	if err != nil {
		return err
	}
	aliceCtx, err := sreg.Bind(aliceAuthCtx, tenantA)
	if err != nil {
		return err
	}

	runner, err := application.NewRunner(mgr, authz, nil)
	if err != nil {
		return err
	}

	// Step A: Write business row and stage Outbox envelope atomically in one UOW.
	book := bookRow{ID: "B-1", Title: "Modern panGOlin", Version: 1}
	_, err = application.RunCommand(aliceCtx, runner, application.CommandSpec{
		Permission: "books.write",
	}, func(work context.Context) (bookRow, error) {
		q, args, buildErr := booksMeta.BuildInsert(work, database.SQLiteDialect, []database.ColumnValue{
			{Column: "id", Value: book.ID},
			{Column: "title", Value: book.Title},
			{Column: "version", Value: book.Version},
		})
		if buildErr != nil {
			return bookRow{}, buildErr
		}
		ex, curErr := database.Current(work)
		if curErr != nil {
			return bookRow{}, curErr
		}
		if _, execErr := ex.Exec(work, q, args...); execErr != nil {
			return bookRow{}, execErr
		}
		if pubErr := pub.ForProducer("bookstore").PublishJSON(
			work,
			"bookstore.book_created",
			1,
			book,
			distributed.WithEventID("evt-book-1"),
			distributed.WithClock(clk),
		); pubErr != nil {
			return bookRow{}, pubErr
		}
		return book, nil
	})
	if err != nil {
		return err
	}

	// Step B: Fenced Outbox dispatch outside the business transaction.
	broker := &brokerStub{}
	outWorker, err := outbox.NewWorker(store, broker, deliveryPolicy, "worker-1", func(_ context.Context, env distributed.Envelope) error {
		if env.TenantID != "tenant-a" || env.ScopeKind != "tenant" || env.ScopeID != "tenant-a" {
			return scope.ErrDenied
		}
		return nil
	})
	if err != nil {
		return err
	}
	dispatched, err := outWorker.Dispatch(ctx)
	if err != nil || !dispatched || len(broker.delivered) != 1 {
		return fmt.Errorf("outbox dispatch failed: dispatched=%v len=%d err=%v", dispatched, len(broker.delivered), err)
	}
	delivered := broker.delivered[0]

	// Step C: Inbox persist, duplicate deduplication, and content-conflict alerting.
	// In production, derive the verified producer from trusted Broker ACLs/routes, not env.Producer.
	var alertFired bool
	receiver, err := inbox.NewReceiver(
		store,
		evReg,
		"bookstore-projector",
		func(_ context.Context, _ distributed.Envelope) (string, error) { return "bookstore", nil },
		func(_ context.Context, err error) {
			if errors.Is(err, inbox.ErrContentConflict) {
				alertFired = true
			}
		},
	)
	if err != nil {
		return err
	}
	acks := 0
	ack := func(context.Context) error { acks++; return nil }
	if err := receiver.Receive(ctx, delivered, ack); err != nil {
		return err
	}
	if err := receiver.Receive(ctx, delivered, ack); err != nil {
		return err
	}
	dupDeduped := acks == 2

	tampered := delivered
	tampered.Payload = json.RawMessage(`{"id":"B-1","title":"Tampered"}`)
	conflictErr := receiver.Receive(ctx, tampered, ack)
	conflictDetected := errors.Is(conflictErr, inbox.ErrContentConflict) && alertFired

	// Step D: Inbox Worker holds row lock and projects inside a single Write UOW.
	// inbox.Worker requires a "service" principal kind when binding scope.
	svcPipe, err := identity.NewPipeline(staticVerifier{
		kind:      identity.BearerKind,
		principal: scope.PrincipalRef{Kind: "service", ID: "bookstore-worker"},
		tenant:    "tenant-a",
	})
	if err != nil {
		return err
	}
	bindServiceScope := func(bindCtx context.Context, c inbox.Candidate) (context.Context, error) {
		svcCtx, authErr := svcPipe.AuthenticateCredential(bindCtx, identity.Credential{Kind: identity.BearerKind, Value: "svc-token"})
		if authErr != nil {
			return nil, authErr
		}
		return sreg.Bind(svcCtx, scope.ScopeRef{
			TenantID: c.Envelope.TenantID,
			Kind:     c.Envelope.ScopeKind,
			ID:       c.Envelope.ScopeID,
		})
	}
	projectBookView := func(work context.Context, env distributed.Envelope) error {
		var payload bookRow
		if uErr := json.Unmarshal(env.Payload, &payload); uErr != nil {
			return uErr
		}
		q, args, buildErr := viewsMeta.BuildInsert(work, database.SQLiteDialect, []database.ColumnValue{
			{Column: "id", Value: payload.ID},
			{Column: "title", Value: payload.Title},
		})
		if buildErr != nil {
			return buildErr
		}
		ex, curErr := database.Current(work)
		if curErr != nil {
			return curErr
		}
		_, execErr := ex.Exec(work, q, args...)
		return execErr
	}
	inWorker, err := inbox.NewWorker(store, mgr, "bookstore-projector", bindServiceScope, projectBookView, 4, time.Second)
	if err != nil {
		return err
	}
	projected, err := inWorker.Process(ctx)
	if err != nil || !projected {
		return fmt.Errorf("inbox process failed: projected=%v err=%v", projected, err)
	}
	secondProcessed, err := inWorker.Process(ctx)
	if err != nil || secondProcessed {
		return fmt.Errorf("expected no remaining inbox work: processed=%v err=%v", secondProcessed, err)
	}

	viewCount, err := application.QueryResult(aliceCtx, mgr, func(work context.Context) (int, error) {
		rows, qErr := viewsMeta.Select("id").Query(work, database.SQLiteDialect)
		if qErr != nil {
			return 0, qErr
		}
		defer rows.Close()
		count := 0
		for rows.Next() {
			var id string
			if sErr := rows.Scan(&id); sErr != nil {
				return 0, sErr
			}
			count++
		}
		return count, rows.Err()
	})
	if err != nil {
		return err
	}

	fmt.Printf("outbox_dispatched=%v\n", dispatched)
	fmt.Printf("inbox_duplicate_deduped=%v\n", dupDeduped)
	fmt.Printf("inbox_content_conflict=%v\n", conflictDetected)
	fmt.Printf("inbox_projected=%v views=%d\n", projected, viewCount)
	return nil
}
