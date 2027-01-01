package portability_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	aiwsdb "github.com/pangolin-framework/pangolin/modules/aiworkspace/database"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	"github.com/pangolin-framework/pangolin/modules/approval"
	appdb "github.com/pangolin-framework/pangolin/modules/approval/database"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/cel"
	celdb "github.com/pangolin-framework/pangolin/modules/decisions/cel/database"
	decdb "github.com/pangolin-framework/pangolin/modules/decisions/database"
	"github.com/pangolin-framework/pangolin/modules/decisions/stateful"
	stfdb "github.com/pangolin-framework/pangolin/modules/decisions/stateful/database"
	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	devdb "github.com/pangolin-framework/pangolin/modules/deviceauth/database"
	"github.com/pangolin-framework/pangolin/modules/externalcred"
	ecdb "github.com/pangolin-framework/pangolin/modules/externalcred/database"
	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
	fmdb "github.com/pangolin-framework/pangolin/modules/filemanagement/database"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/webauthn"
	wadb "github.com/pangolin-framework/pangolin/modules/identity/webauthn/database"
	"github.com/pangolin-framework/pangolin/modules/notification"
	notidb "github.com/pangolin-framework/pangolin/modules/notification/database"
	"github.com/pangolin-framework/pangolin/modules/objectlocking"
	oldb "github.com/pangolin-framework/pangolin/modules/objectlocking/database"
	"github.com/pangolin-framework/pangolin/modules/objectmetadata"
	omdb "github.com/pangolin-framework/pangolin/modules/objectmetadata/database"
	"github.com/pangolin-framework/pangolin/modules/objecttags"
	otdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/modules/organization"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/modules/processmanager"
	pmdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pkdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	"github.com/pangolin-framework/pangolin/modules/scim"
	scimdb "github.com/pangolin-framework/pangolin/modules/scim/database"
	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
	shdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	tm "github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	tmdb "github.com/pangolin-framework/pangolin/modules/tenantmanagement/database"
	"github.com/pangolin-framework/pangolin/modules/webhook"
	whdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tdbstore "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/definitions"
	defdb "github.com/pangolin-framework/pangolin/platform/definitions/database"
	"github.com/pangolin-framework/pangolin/platform/features"
	featdb "github.com/pangolin-framework/pangolin/platform/features/database"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	i18ndb "github.com/pangolin-framework/pangolin/platform/i18n/database"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/platform/statemachine"
	smdb "github.com/pangolin-framework/pangolin/platform/statemachine/database"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type configMap map[string]string

func (m configMap) Lookup(key string) (string, bool) {
	v, ok := m[key]
	return v, ok
}

type engineHarness struct {
	Name        string
	Config      config.Reader
	AdminDB     *sql.DB
	AuthorityDB *sql.DB
	Resource    dbport.Resource
	Cleanup     func()
}

// runFullPlatformPortability exercises EVERY neutralized framework module using
// identical application/platform code driven solely by config.Reader:
//  1. persistence/migration (Apply + CheckCompatibility)
//  2. tenancy/database (Authority.Check active/revoked/unknown)
//  3. platform/audit (Recorder.Record commit + rollback)
//  4. persistence/idempotency (Execute reserve/replay/conflict + Query)
//  5. events/database (Outbox Append->Claim->Complete + Inbox Persist->Candidate->Lock->Processed + duplicate/conflict)
//  6. platform/jobs/database (Enqueue->Claim->Finish + Cancel + Replay + Stats + Purge)
//  7. modules/organization (CreateEnterprise, CreateOrganization, Membership, Resolve/Authorize Snapshot, Suspend/Resume/Archive, Transfer, Export/Import/Reconcile)
func runFullPlatformPortability(t *testing.T, h engineHarness) {
	t.Helper()
	ctx := context.Background()

	dialect, err := dbport.DialectFromConfig(h.Config, "database.driver")
	if err != nil {
		t.Fatalf("[%s] DialectFromConfig: %v", h.Name, err)
	}
	if dialect.Engine != h.Resource.Dialect().Engine {
		t.Fatalf("[%s] dialect mismatch: config=%s resource=%s", h.Name, dialect.Engine, h.Resource.Dialect().Engine)
	}

	// 1. Multi-engine deployment migrations + read-only compatibility check
	sourceMap := map[string]fs.FS{
		"tenant":             tenancydb.MigrationsFor(dialect.Engine),
		"audit":              audit.MigrationsFor(dialect.Engine),
		"scope":              migration.ScopeMigrationsFor(dialect.Engine),
		"organization":       organization.MigrationsFor(dialect.Engine),
		"events":             database.MigrationsFor(dialect.Engine),
		"idempotency":        idempotency.MigrationsFor(dialect.Engine),
		"jobs":               jobsdb.MigrationsFor(dialect.Engine),
		"keyring":            keyringdb.MigrationsFor(dialect.Engine),
		"externalcred":       ecdb.MigrationsFor(dialect.Engine),
		"permissions":        policydb.MigrationsFor(dialect.Engine),
		"settings":           settingsdb.MigrationsFor(dialect.Engine),
		"identity":           iddb.MigrationsFor(dialect.Engine),
		"oidc":               os.DirFS(filepath.Join("..", "..", "modules", "identity", "oidc", "migrations_"+string(dialect.Engine))),
		"apikey":             apikeydb.MigrationsFor(dialect.Engine),
		"deviceauth":         devdb.MigrationsFor(dialect.Engine),
		"i18n":               i18ndb.MigrationsFor(dialect.Engine),
		"features":           featdb.MigrationsFor(dialect.Engine),
		"blob":               blobdb.MigrationsFor(dialect.Engine),
		"audit-chain":        audit.ChainMigrationsFor(dialect.Engine),
		"jobs-cron":          jobsdb.CronMigrationsFor(dialect.Engine),
		"webhook":            whdb.MigrationsFor(dialect.Engine),
		"sharelink":          shdb.MigrationsFor(dialect.Engine),
		"statemachine":       smdb.MigrationsFor(dialect.Engine),
		"sequence":           sequence.MigrationsFor(dialect.Engine),
		"objecttags":         otdb.MigrationsFor(dialect.Engine),
		"objectversioning":   ovdb.MigrationsFor(dialect.Engine),
		"workflow":           wfdb.MigrationsFor(dialect.Engine),
		"processmanager":     pmdb.MigrationsFor(dialect.Engine),
		"definitions":        defdb.MigrationsFor(dialect.Engine),
		"tenantdb":           tdbstore.MigrationsFor(dialect.Engine),
		"pubkeyauth":         pkdb.MigrationsFor(dialect.Engine),
		"aiworkspace":        aiwsdb.MigrationsFor(dialect.Engine),
		"scope-declarative":  hierarchy.DeclarativeMigrationsFor(dialect.Engine),
		"objectmetadata":     omdb.MigrationsFor(dialect.Engine),
		"objectlocking":      oldb.MigrationsFor(dialect.Engine),
		"notification":       notidb.MigrationsFor(dialect.Engine),
		"filemanagement":     fmdb.MigrationsFor(dialect.Engine),
		"approval":           appdb.MigrationsFor(dialect.Engine),
		"tenantmanagement":   tmdb.MigrationsFor(dialect.Engine),
		"decisions":          decdb.MigrationsFor(dialect.Engine),
		"decisions-cel":      celdb.MigrationsFor(dialect.Engine),
		"decisions-stateful": stfdb.MigrationsFor(dialect.Engine),
		"identity-webauthn":  wadb.MigrationsFor(dialect.Engine),
		"scim":               scimdb.MigrationsFor(dialect.Engine),
	}
	if dialect.Engine == dbport.EnginePostgres {
		sourceMap["scopecatalog"] = scopecatalog.MigrationsFor(dialect.Engine)
	}
	sources := migration.JoinFS(sourceMap)
	mods := []migration.ModuleMigrations{
		{Module: "tenant", Directory: "tenant"},
		{Module: "audit", DependsOn: []string{"tenant"}, Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "organization", DependsOn: []string{"scope"}, Directory: "organization"},
		{Module: "events", DependsOn: []string{"organization"}, Directory: "events"},
		{Module: "idempotency", DependsOn: []string{"events"}, Directory: "idempotency"},
		{Module: "jobs", DependsOn: []string{"idempotency"}, Directory: "jobs"},
		{Module: "keyring", DependsOn: []string{"jobs"}, Directory: "keyring"},
		{Module: "externalcred", DependsOn: []string{"keyring"}, Directory: "externalcred"},
		{Module: "permissions", DependsOn: []string{"keyring"}, Directory: "permissions"},
		{Module: "settings", DependsOn: []string{"permissions"}, Directory: "settings"},
		{Module: "identity", DependsOn: []string{"settings"}, Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
		{Module: "apikey", DependsOn: []string{"oidc"}, Directory: "apikey"},
		{Module: "deviceauth", DependsOn: []string{"apikey"}, Directory: "deviceauth"},
		{Module: "i18n", DependsOn: []string{"deviceauth"}, Directory: "i18n"},
		{Module: "features", DependsOn: []string{"i18n"}, Directory: "features"},
		{Module: "blob", DependsOn: []string{"features"}, Directory: "blob"},
		{Module: "audit-chain", DependsOn: []string{"blob"}, Directory: "audit-chain"},
		{Module: "jobs-cron", DependsOn: []string{"audit-chain"}, Directory: "jobs-cron"},
		{Module: "webhook", DependsOn: []string{"jobs-cron"}, Directory: "webhook"},
		{Module: "sharelink", DependsOn: []string{"webhook"}, Directory: "sharelink"},
		{Module: "statemachine", DependsOn: []string{"sharelink"}, Directory: "statemachine"},
		{Module: "sequence", DependsOn: []string{"sharelink"}, Directory: "sequence"},
		{Module: "objecttags", DependsOn: []string{"sharelink"}, Directory: "objecttags"},
		{Module: "objectversioning", DependsOn: []string{"sharelink"}, Directory: "objectversioning"},
		{Module: "workflow", DependsOn: []string{"sharelink"}, Directory: "workflow"},
		{Module: "processmanager", DependsOn: []string{"sharelink"}, Directory: "processmanager"},
		{Module: "definitions", DependsOn: []string{"sharelink"}, Directory: "definitions"},
		{Module: "tenantdb", DependsOn: []string{"sharelink"}, Directory: "tenantdb"},
		{Module: "pubkeyauth", DependsOn: []string{"sharelink"}, Directory: "pubkeyauth"},
		{Module: "aiworkspace", DependsOn: []string{"scope"}, Directory: "aiworkspace"},
		{Module: "scope-declarative", DependsOn: []string{"scope"}, Directory: "scope-declarative"},
		{Module: "objectmetadata", DependsOn: []string{"scope"}, Directory: "objectmetadata"},
		{Module: "objectlocking", DependsOn: []string{"scope"}, Directory: "objectlocking"},
		{Module: "notification", DependsOn: []string{"scope"}, Directory: "notification"},
		{Module: "filemanagement", DependsOn: []string{"scope"}, Directory: "filemanagement"},
		{Module: "approval", DependsOn: []string{"scope"}, Directory: "approval"},
		{Module: "tenantmanagement", DependsOn: []string{"tenant"}, Directory: "tenantmanagement"},
		{Module: "decisions", DependsOn: []string{"scope"}, Directory: "decisions"},
		{Module: "decisions-cel", DependsOn: []string{"decisions"}, Directory: "decisions-cel"},
		{Module: "decisions-stateful", DependsOn: []string{"decisions"}, Directory: "decisions-stateful"},
		{Module: "identity-webauthn", DependsOn: []string{"identity"}, Directory: "identity-webauthn"},
		{Module: "scim", DependsOn: []string{"identity"}, Directory: "scim"},
	}
	if dialect.Engine == dbport.EnginePostgres {
		mods = append(mods, migration.ModuleMigrations{Module: "scopecatalog", DependsOn: []string{"scope"}, Directory: "scopecatalog"})
	}
	runner, err := migration.New(h.AdminDB, dialect, sources, 4980003, 5000000)
	if err != nil {
		t.Fatalf("[%s] migration.New: %v", h.Name, err)
	}
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatalf("[%s] migration.Apply: %v", h.Name, err)
	}
	if err := runner.CheckCompatibility(ctx); err != nil {
		t.Fatalf("[%s] migration.CheckCompatibility: %v", h.Name, err)
	}
	if err := runner.CheckModulesCompatibility(ctx, mods); err != nil {
		t.Fatalf("[%s] migration.CheckModulesCompatibility: %v", h.Name, err)
	}

	t.Run("UsernameCase", func(t *testing.T) { testUsernameCase(t, h, dialect) })

	// Seed tenant memberships and tenant scope catalog row using dialect-neutral SQL.
	tenantID := "t-port"
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	svc := scope.PrincipalRef{Kind: "service", ID: "worker-1"}
	tmTbl := dialect.Table("pangolin_security", "tenant_memberships")
	scTbl := dialect.Table("pangolin", "resource_scopes")
	insTM := fmt.Sprintf("INSERT INTO %s(tenant_id,principal_kind,principal_id,state,revision) VALUES(%s)", tmTbl, dialect.Placeholders(1, 5))
	for _, p := range []struct {
		ref   scope.PrincipalRef
		state string
		rev   int64
	}{
		{alice, "active", 1},
		{bob, "active", 2},
		{svc, "active", 1},
		{scope.PrincipalRef{Kind: "user", ID: "revoked"}, "revoked", 3},
	} {
		if _, err := h.AdminDB.ExecContext(ctx, insTM, tenantID, p.ref.Kind, p.ref.ID, p.state, p.rev); err != nil {
			t.Fatalf("[%s] seed tenant_membership %s: %v", h.Name, p.ref.ID, err)
		}
	}
	insScope := fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id,state,version) VALUES(%s)", scTbl, dialect.Placeholders(1, 5))
	if _, err := h.AdminDB.ExecContext(ctx, insScope, tenantID, "tenant", tenantID, "active", 1); err != nil {
		t.Fatalf("[%s] seed tenant scope: %v", h.Name, err)
	}

	// 2. Neutral tenancy/database Authority
	tenantAuth := tenancydb.Authority{DB: h.AuthorityDB, Dialect: dialect}
	rev, err := tenantAuth.Check(ctx, alice, tenantID)
	if err != nil || rev != "1" {
		t.Fatalf("[%s] tenantAuth.Check(alice) = (%q, %v), want (1, nil)", h.Name, rev, err)
	}
	if _, err := tenantAuth.Check(ctx, scope.PrincipalRef{Kind: "user", ID: "revoked"}, tenantID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("[%s] tenantAuth.Check(revoked) = %v, want ErrDenied", h.Name, err)
	}
	if _, err := tenantAuth.Check(ctx, scope.PrincipalRef{Kind: "user", ID: "ghost"}, tenantID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("[%s] tenantAuth.Check(ghost) = %v, want ErrDenied", h.Name, err)
	}

	// Build shared UOW Manager with events/database Resource (Local + Outbox).
	eventPolicy := outbox.Policy{
		Lease:          5 * time.Second,
		SendTimeout:    2 * time.Second,
		RetryInitial:   50 * time.Millisecond,
		RetryMax:       500 * time.Millisecond,
		MaxAttempts:    3,
		JitterFraction: 0,
	}
	eventStore, err := database.NewStore(h.AuthorityDB, dialect, eventPolicy)
	if err != nil {
		t.Fatalf("[%s] events/database.NewStore: %v", h.Name, err)
	}
	eventReg, err := distributed.NewRegistry(distributed.Schema{
		Type:     "portability.order.created",
		Version:  1,
		Validate: func(json.RawMessage) error { return nil },
	})
	if err != nil {
		t.Fatalf("[%s] distributed.NewRegistry: %v", h.Name, err)
	}
	publisher, err := outbox.NewPublisher(eventReg, eventStore)
	if err != nil {
		t.Fatalf("[%s] outbox.NewPublisher: %v", h.Name, err)
	}
	localBus, err := local.NewBus(local.Limits{MaxEventsPerUOW: 32, MaxDispatchDepth: 4})
	if err != nil {
		t.Fatalf("[%s] local.NewBus: %v", h.Name, err)
	}
	res := &database.Resource{
		Base:      h.Resource,
		Local:     localBus,
		Publisher: publisher,
	}

	// Build trusted tenant resolver & scope registry using neutral tenancy/database Authority.
	var currentPrincipal scope.PrincipalRef
	currentTenant := tenantID
	rawIdentity := func(context.Context) (scope.PrincipalRef, string, bool) {
		return currentPrincipal, currentTenant, currentPrincipal.ID != ""
	}
	tenantResolver, err := tenancy.NewResolver(rawIdentity, tenantAuth)
	if err != nil {
		t.Fatalf("[%s] tenancy.NewResolver: %v", h.Name, err)
	}
	tenantProvider := tenancy.Provider{
		Authority:  tenantAuth,
		Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
	}
	reg, err := scope.NewRegistry(tenancy.Identity, tenantProvider)
	if err != nil {
		t.Fatalf("[%s] scope.NewRegistry: %v", h.Name, err)
	}
	defaultIso := uow.ReadCommitted
	if !h.Resource.Capabilities().Supports(uow.ReadCommitted) {
		defaultIso = uow.Serializable
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    defaultIso,
	})
	if err != nil {
		t.Fatalf("[%s] uow.NewManager: %v", h.Name, err)
	}

	bindTenant := func(p scope.PrincipalRef) context.Context {
		currentPrincipal = p
		resolved, err := tenantResolver.Resolve(ctx, tenantID, "")
		if err != nil {
			t.Fatalf("[%s] tenantResolver.Resolve(%s): %v", h.Name, p.ID, err)
		}
		bound, err := reg.Bind(resolved, scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
		if err != nil {
			t.Fatalf("[%s] reg.Bind(%s): %v", h.Name, p.ID, err)
		}
		return bound
	}

	// 3. Neutral platform/audit Recorder (commit + rollback)
	auditClk := clock.NewSentinelFake()
	auditRec := audit.NewRecorder(dialect)
	auditRec.Clock = auditClk
	aliceCtx := bindTenant(alice)
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		return auditRec.Record(work, audit.Record{
			Action:   "portability.audit.test",
			Resource: "item-1",
			Result:   "succeeded",
			Trace:    "trace-1",
			Duration: 15 * time.Millisecond,
		})
	}); err != nil {
		t.Fatalf("[%s] audit commit failed: %v", h.Name, err)
	}
	var auditCount int
	if err := h.AdminDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+dialect.Table("pangolin_audit", "records")).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("[%s] audit count = (%d, %v), want (1, nil)", h.Name, auditCount, err)
	}

	// 4. Neutral persistence/idempotency Store (reserve, replay, conflict, Query)
	idem, err := idempotency.New(idempotency.Config{
		MaxKeyBytes:  128,
		MaxBodyBytes: 64 << 10,
		RetryWindow:  time.Second,
		Retention:    time.Hour,
		Protect:      func(b []byte) ([]byte, error) { return b, nil },
		Unprotect:    func(b []byte) ([]byte, error) { return b, nil },
		Dialect:      dialect,
	}, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatalf("[%s] idempotency.New: %v", h.Name, err)
	}
	var workCalls int
	var firstRes []byte
	var replayed bool
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		firstRes, replayed, err = idem.Execute(work, "order.create", "key-1", []byte(`{"sku":"A"}`), func(context.Context) ([]byte, error) {
			workCalls++
			return []byte(`{"id":"ord-1"}`), nil
		})
		return err
	}); err != nil || replayed || workCalls != 1 || string(firstRes) != `{"id":"ord-1"}` {
		t.Fatalf("[%s] idempotency first execute = (%s, %v, %v, calls=%d)", h.Name, firstRes, replayed, err, workCalls)
	}
	var secondRes []byte
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		secondRes, replayed, err = idem.Execute(work, "order.create", "key-1", []byte(`{"sku":"A"}`), func(context.Context) ([]byte, error) {
			workCalls++
			return []byte(`{"id":"ord-2"}`), nil
		})
		return err
	}); err != nil || !replayed || workCalls != 1 || string(secondRes) != `{"id":"ord-1"}` {
		t.Fatalf("[%s] idempotency replay = (%s, %v, %v, calls=%d)", h.Name, secondRes, replayed, err, workCalls)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		_, _, e := idem.Execute(work, "order.create", "key-1", []byte(`{"sku":"DIFF"}`), func(context.Context) ([]byte, error) {
			return []byte(`{}`), nil
		})
		return e
	}); !errors.Is(err, idempotency.ErrConflict) {
		t.Fatalf("[%s] idempotency conflict = %v, want ErrConflict", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(work context.Context) error {
		qRes, e := idem.Query(work, "order.create", "key-1")
		if e != nil || qRes.State != "succeeded" || string(qRes.Payload) != `{"id":"ord-1"}` {
			return fmt.Errorf("unexpected query result: %+v err=%v", qRes, e)
		}
		miss, e := idem.Query(work, "order.create", "missing-key")
		if e != nil || miss.State != "unknown" {
			return fmt.Errorf("unexpected miss result: %+v err=%v", miss, e)
		}
		return nil
	}); err != nil {
		t.Fatalf("[%s] idempotency.Query: %v", h.Name, err)
	}

	// 5. Neutral events/database (Outbox Append -> Claim -> Complete + Inbox Persist -> Candidate -> Lock -> Processed)
	env := distributed.Envelope{
		ID:            "evt-port-1",
		Type:          "portability.order.created",
		SchemaVersion: 1,
		OccurredAt:    time.Now().UTC().Truncate(time.Millisecond),
		TenantID:      tenantID,
		ScopeKind:     "tenant",
		ScopeID:       tenantID,
		Producer:      "orders",
		CorrelationID: "corr-1",
		Payload:       json.RawMessage(`{"order":"1"}`),
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		return publisher.Publish(work, env)
	}); err != nil {
		t.Fatalf("[%s] outbox publish: %v", h.Name, err)
	}
	claim, err := eventStore.Claim(ctx, "worker-a", eventPolicy)
	if err != nil || claim == nil || claim.Envelope.ID != env.ID || claim.Attempts != 1 {
		t.Fatalf("[%s] outbox Claim = (%+v, %v)", h.Name, claim, err)
	}
	// Stale token rejected
	stale := *claim
	stale.Token = "wrong-token"
	if err := eventStore.Complete(ctx, stale, true, 0, ""); !errors.Is(err, outbox.ErrLeaseLost) {
		t.Fatalf("[%s] stale Complete = %v, want ErrLeaseLost", h.Name, err)
	}
	if err := eventStore.Complete(ctx, *claim, true, 0, ""); err != nil {
		t.Fatalf("[%s] outbox Complete: %v", h.Name, err)
	}
	rawEnv, err := distributed.Encode(env)
	if err != nil {
		t.Fatalf("[%s] distributed.Encode: %v", h.Name, err)
	}
	if err := eventStore.Persist(ctx, "proj-1", env, rawEnv, "orders"); err != nil {
		t.Fatalf("[%s] inbox Persist: %v", h.Name, err)
	}
	// Idempotent duplicate persist succeeds
	if err := eventStore.Persist(ctx, "proj-1", env, rawEnv, "orders"); err != nil {
		t.Fatalf("[%s] inbox duplicate Persist: %v", h.Name, err)
	}
	// Conflicting content with same event_id rejected
	badEnv := env
	badEnv.Payload = json.RawMessage(`{"order":"TAMPERED"}`)
	badRaw, _ := distributed.Encode(badEnv)
	if err := eventStore.Persist(ctx, "proj-1", badEnv, badRaw, "orders"); !errors.Is(err, inbox.ErrContentConflict) {
		t.Fatalf("[%s] inbox conflict Persist = %v, want ErrContentConflict", h.Name, err)
	}
	cand, err := eventStore.Candidate(ctx, "proj-1")
	if err != nil || cand == nil || cand.ID != env.ID {
		t.Fatalf("[%s] inbox Candidate = (%+v, %v)", h.Name, cand, err)
	}
	svcCtx := bindTenant(svc)
	if err := mgr.Within(svcCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		locked, e := eventStore.Lock(work, *cand)
		if e != nil || !locked {
			return fmt.Errorf("lock=(%v, %v)", locked, e)
		}
		return eventStore.Processed(work, *cand)
	}); err != nil {
		t.Fatalf("[%s] inbox Lock/Processed: %v", h.Name, err)
	}

	// 5b. Concurrent bounded Outbox/Inbox atomic capacity + duplicate-when-full + Purge (PGL-001/PGL-002)
	const capLimit = 4 // 1 row already present in outbox & inbox -> 3 slots remain
	boundedEvents, err := database.NewBoundedStore(h.AuthorityDB, dialect, eventPolicy, database.Capacity{Outbox: capLimit, Inbox: capLimit})
	if err != nil {
		t.Fatalf("[%s] NewBoundedStore: %v", h.Name, err)
	}
	aliceCapCtx := bindTenant(alice)
	const raceWorkers = 10
	var outOK, outFull, inOK, inFull atomic.Int32
	var capWG sync.WaitGroup
	capWG.Add(raceWorkers)
	for i := 0; i < raceWorkers; i++ {
		go func(idx int) {
			defer capWG.Done()
			e := env
			e.ID = fmt.Sprintf("ev-cap-out-%02d", idx)
			raw, _ := distributed.Encode(e)
			err := mgr.Within(aliceCapCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
				return boundedEvents.Append(work, e, raw)
			})
			switch {
			case err == nil:
				outOK.Add(1)
			case errors.Is(err, database.ErrCapacity):
				outFull.Add(1)
			default:
				t.Errorf("[%s] concurrent outbox Append %d: %v", h.Name, idx, err)
			}
		}(i)
	}
	capWG.Wait()
	if outOK.Load() != 3 || outFull.Load() != raceWorkers-3 {
		t.Fatalf("[%s] concurrent outbox capacity: ok=%d full=%d want ok=3 full=%d", h.Name, outOK.Load(), outFull.Load(), raceWorkers-3)
	}
	capWG.Add(raceWorkers)
	for i := 0; i < raceWorkers; i++ {
		go func(idx int) {
			defer capWG.Done()
			e := env
			e.ID = fmt.Sprintf("ev-cap-in-%02d", idx)
			raw, _ := distributed.Encode(e)
			err := boundedEvents.Persist(ctx, "proj-1", e, raw, "orders")
			switch {
			case err == nil:
				inOK.Add(1)
			case errors.Is(err, database.ErrCapacity):
				inFull.Add(1)
			default:
				t.Errorf("[%s] concurrent inbox Persist %d: %v", h.Name, idx, err)
			}
		}(i)
	}
	capWG.Wait()
	if inOK.Load() != 3 || inFull.Load() != raceWorkers-3 {
		t.Fatalf("[%s] concurrent inbox capacity: ok=%d full=%d want ok=3 full=%d", h.Name, inOK.Load(), inFull.Load(), raceWorkers-3)
	}
	// Duplicate inbox redelivery when full must succeed without consuming capacity.
	if err := boundedEvents.Persist(ctx, "proj-1", env, rawEnv, "orders"); err != nil {
		t.Fatalf("[%s] duplicate inbox when full failed: %v", h.Name, err)
	}
	// Purge the 1 sent outbox + 1 processed inbox row -> restores 1 slot each.
	future := time.Now().UTC().Add(time.Hour)
	evPurged, err := boundedEvents.Purge(ctx, future, future)
	if err != nil || evPurged != 2 {
		t.Fatalf("[%s] Purge = (%d, %v), want (2, nil)", h.Name, evPurged, err)
	}
	ePost := env
	ePost.ID = "ev-cap-post-purge"
	rawPost, _ := distributed.Encode(ePost)
	if err := mgr.Within(bindTenant(alice), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		return boundedEvents.Append(work, ePost, rawPost)
	}); err != nil {
		t.Fatalf("[%s] post-purge outbox Append: %v", h.Name, err)
	}
	if err := boundedEvents.Persist(ctx, "proj-1", ePost, rawPost, "orders"); err != nil {
		t.Fatalf("[%s] post-purge inbox Persist: %v", h.Name, err)
	}

	// 6. Neutral platform/jobs/database (Enqueue -> Claim -> Finish + Cancel + Stats + Purge)
	jobReg, err := jobs.NewRegistry(64<<10, jobs.Definition{
		Type:     "email.send",
		Version:  1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatalf("[%s] jobs.NewRegistry: %v", h.Name, err)
	}
	jobPolicy := jobs.Policy{
		Lease:            10 * time.Second,
		ExecutionTimeout: 3 * time.Second,
		CleanupTimeout:   1 * time.Second,
		PollInterval:     50 * time.Millisecond,
		RetryInitial:     50 * time.Millisecond,
		RetryMax:         500 * time.Millisecond,
		Retention:        time.Millisecond,
		MaxAttempts:      3,
		Concurrency:      1,
		BatchSize:        1,
		MaxPending:       10,
		JitterFraction:   0,
	}
	jobClk := clock.NewSentinelFake()
	jobStore, err := jobsdb.NewStore(h.AuthorityDB, dialect, jobReg, jobPolicy, func(context.Context, string) error { return nil }, jobsdb.WithClock(jobClk))
	if err != nil {
		t.Fatalf("[%s] jobsdb.NewStore: %v", h.Name, err)
	}
	aliceCtx = bindTenant(alice)
	now := jobClk.Now()
	j1 := jobs.Job{
		ID:       "job-1",
		Type:     "email.send",
		Version:  1,
		Owner:    scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID},
		Actor:    alice,
		Payload:  json.RawMessage(`{"to":"a@b.c"}`),
		DueAt:    now.Add(-time.Second),
		Deadline: now.Add(time.Hour),
	}
	j2 := j1
	j2.ID = "job-2"
	j2.DueAt = now.Add(time.Minute)
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		if e := jobStore.Enqueue(work, j1); e != nil {
			return e
		}
		return jobStore.Enqueue(work, j2)
	}); err != nil {
		t.Fatalf("[%s] jobStore.Enqueue: %v", h.Name, err)
	}
	jClaim, err := jobStore.Claim(ctx, "job-worker-1")
	if err != nil || jClaim == nil || jClaim.Job.ID != "job-1" || jClaim.Attempts != 1 {
		t.Fatalf("[%s] jobStore.Claim = (%+v, %v)", h.Name, jClaim, err)
	}
	cancelled, err := jobStore.Cancelled(ctx, *jClaim)
	if err != nil || cancelled {
		t.Fatalf("[%s] jobStore.Cancelled = (%v, %v), want (false, nil)", h.Name, cancelled, err)
	}
	if err := jobStore.Finish(ctx, *jClaim, true, 0, ""); err != nil {
		t.Fatalf("[%s] jobStore.Finish: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		return jobStore.Cancel(work, "job-2", "trace-cancel")
	}); err != nil {
		t.Fatalf("[%s] jobStore.Cancel: %v", h.Name, err)
	}
	st, err := jobStore.Stats(ctx)
	if err != nil || st.Pending != 0 || st.Processing != 0 || st.Dead != 0 {
		t.Fatalf("[%s] jobStore.Stats = (%+v, %v)", h.Name, st, err)
	}
	jobClk.Advance(jobPolicy.Retention + time.Second)
	purged, err := jobStore.Purge(ctx)
	if err != nil || purged != 2 {
		t.Fatalf("[%s] jobStore.Purge = (%d, %v), want (2, nil)", h.Name, purged, err)
	}

	// 7. Neutral modules/organization (Enterprise, Org, Membership, Snapshot/Resolve/Authorize, Transfer, Suspend/Resume, Export/Reconcile)
	orgStore, err := organization.NewStore(organization.StoreOptions{
		AuthorityDB: h.AuthorityDB,
		Dialect:     dialect,
		Manager:     mgr,
		Identity:    tenancy.Identity,
		Tenants:     tenantAuth,
		Permissions: organization.PermissionFunc(func(context.Context, organization.Snapshot, string) error { return nil }),
		Effects: organization.EffectsFunc(func(work context.Context, ch organization.Change) error {
			return auditRec.Record(work, audit.Record{Action: ch.Action, Resource: ch.Target.ID, Result: "succeeded", Trace: "org-trace"})
		}),
		UseChecker:  organization.UseCheckerFunc(func(context.Context, scope.ScopeRef) (bool, error) { return false, nil }),
		Idempotency: idem,
	})
	if err != nil {
		t.Fatalf("[%s] organization.NewStore: %v", h.Name, err)
	}
	ent, err := orgStore.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{
		TenantID:       tenantID,
		Slug:           "acme-ent",
		IdempotencyKey: "ent-1",
	})
	if err != nil || ent.Version != 1 {
		t.Fatalf("[%s] CreateEnterprise = (%+v, %v)", h.Name, ent, err)
	}
	org, err := orgStore.CreateOrganization(aliceCtx, contracts.CreateOrganization{
		TenantID:       tenantID,
		Slug:           "acme-org",
		IdempotencyKey: "org-1",
	})
	if err != nil || org.Version != 1 {
		t.Fatalf("[%s] CreateOrganization = (%+v, %v)", h.Name, org, err)
	}
	mem, err := orgStore.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command:   contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "mem-bob-1"},
		Principal: bob,
		Role:      "member",
	})
	if err != nil || mem.Role != "member" {
		t.Fatalf("[%s] SetOrganizationMembership = (%+v, %v)", h.Name, mem, err)
	}
	// Resolve & Authorize org scope for bob: must reject mismatched tenant-bound context
	// and succeed once org.Ref is bound via an org-aware scope.Registry.
	bobCtx := bindTenant(bob)
	bobBinding, err := orgStore.Resolve(bobCtx, bob, org.Ref)
	if err != nil {
		t.Fatalf("[%s] orgStore.Resolve(bob): %v", h.Name, err)
	}
	if err := orgStore.Authorize(bobCtx, bobBinding, "books.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("[%s] orgStore.Authorize(bob with tenant ctx) = %v, want ErrDenied", h.Name, err)
	}
	orgProvider, err := organization.NewProvider(orgStore)
	if err != nil {
		t.Fatalf("[%s] organization.NewProvider: %v", h.Name, err)
	}
	orgScopeReg, err := scope.NewRegistry(tenancy.Identity, tenantProvider, orgProvider)
	if err != nil {
		t.Fatalf("[%s] scope.NewRegistry(org): %v", h.Name, err)
	}
	currentPrincipal = bob
	bobResolved, err := tenantResolver.Resolve(ctx, tenantID, "")
	if err != nil {
		t.Fatalf("[%s] tenantResolver.Resolve(bob for org): %v", h.Name, err)
	}
	bobOrgCtx, err := orgScopeReg.Bind(bobResolved, org.Ref)
	if err != nil {
		t.Fatalf("[%s] orgScopeReg.Bind(bob, org): %v", h.Name, err)
	}
	if err := orgStore.Authorize(bobOrgCtx, bobBinding, "books.read"); err != nil {
		t.Fatalf("[%s] orgStore.Authorize(bobOrgCtx): %v", h.Name, err)
	}
	// Switch back to alice: transfer org into enterprise, list enterprise orgs, suspend/resume, export!
	aliceCtx = bindTenant(alice)
	transferred, err := orgStore.AssignEnterprise(aliceCtx, contracts.AssignEnterprise{
		Command:      contracts.Command{Target: org.Ref, ExpectedVersion: 2, IdempotencyKey: "assign-1"},
		EnterpriseID: &ent.Ref.ID,
	})
	if err != nil || transferred.EnterpriseID == nil || *transferred.EnterpriseID != ent.Ref.ID {
		t.Fatalf("[%s] AssignEnterprise = (%+v, %v)", h.Name, transferred, err)
	}
	page, err := orgStore.ListEnterpriseOrganizations(aliceCtx, ent.Ref, contracts.PageRequest{Limit: 10})
	if err != nil || len(page.Items) != 1 || page.Items[0].Ref != org.Ref {
		t.Fatalf("[%s] ListEnterpriseOrganizations = (%+v, %v)", h.Name, page, err)
	}
	if err := orgStore.Suspend(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 3, IdempotencyKey: "susp-1"}); err != nil {
		t.Fatalf("[%s] Suspend: %v", h.Name, err)
	}
	if err := orgStore.Resume(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 4, IdempotencyKey: "res-1"}); err != nil {
		t.Fatalf("[%s] Resume: %v", h.Name, err)
	}
	bundle, err := orgStore.Export(aliceCtx)
	if err != nil || len(bundle.Enterprises) != 1 || len(bundle.Organizations) != 1 {
		t.Fatalf("[%s] Export = (%+v, %v)", h.Name, bundle, err)
	}
	if err := organization.Reconcile(bundle, bundle); err != nil {
		t.Fatalf("[%s] Reconcile: %v", h.Name, err)
	}

	// 8. Neutral security/keyring/database (AutoInit, EnvelopeEncryptor, Rotate, Revoke)
	krStore, err := keyringdb.NewStore(h.AuthorityDB, dialect, nil)
	if err != nil {
		t.Fatalf("[%s] keyringdb.NewStore: %v", h.Name, err)
	}
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		keyring.PurposeExternalCred:       keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatalf("[%s] keyring.NewManager: %v", h.Name, err)
	}
	enc, err := keyring.NewAESGCMEncryptor(krMgr, true)
	if err != nil {
		t.Fatalf("[%s] NewAESGCMEncryptor: %v", h.Name, err)
	}
	secretPayload := []byte(`{"api_token":"portable-secret"}`)
	aad := []byte(tenantID + ":settings")
	ct, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, secretPayload, aad)
	if err != nil {
		t.Fatalf("[%s] keyring Encrypt: %v", h.Name, err)
	}
	k1, err := krMgr.Active(ctx, keyring.PurposeSettingsEncryption)
	if err != nil {
		t.Fatalf("[%s] keyring Active: %v", h.Name, err)
	}
	k2, err := krMgr.Rotate(ctx, keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM)
	if err != nil || k2.ID == k1.ID {
		t.Fatalf("[%s] keyring Rotate: k2=%q err=%v", h.Name, k2.ID, err)
	}
	plain, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ct, aad)
	if err != nil || string(plain) != string(secretPayload) {
		t.Fatalf("[%s] keyring Decrypt after rotate: plain=%q err=%v", h.Name, plain, err)
	}
	if err := krMgr.Revoke(ctx, keyring.PurposeSettingsEncryption, k1.ID); err != nil {
		t.Fatalf("[%s] keyring Revoke: %v", h.Name, err)
	}
	if _, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ct, aad); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("[%s] keyring Decrypt after revoke expected ErrDecryptFailed, got %v", h.Name, err)
	}

	// 9. Neutral security/policy/database (Roles, Assignments, Multi-provider Grants, Deny precedence)
	polStore, err := policydb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] policydb.NewStore: %v", h.Name, err)
	}
	polReg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(settings.RegisterPermissions),
		policy.DefinitionProviderFunc(apikey.RegisterPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "books.read", Group: "books"})
			b.Add(policy.PermissionDefinition{Code: "books.write", Group: "books", Parent: "books.read"})
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("[%s] policy.NewRegistry: %v", h.Name, err)
	}
	tenantRef := scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID}
	for _, perm := range []string{policy.PermissionPermissionsRead, policy.PermissionPermissionsManage, settings.PermissionRead, settings.PermissionWrite, settings.PermissionWriteGlobal} {
		if err := polStore.SetGrant(ctx, policy.Grant{
			Scope:       tenantRef,
			Provider:    policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(alice),
			Permission:  perm,
			Decision:    policy.Allow,
		}); err != nil {
			t.Fatalf("[%s] bootstrap policy grant %s: %v", h.Name, perm, err)
		}
	}
	polMgr, err := policy.NewManager(polStore, polReg, nil)
	if err != nil {
		t.Fatalf("[%s] policy.NewManager: %v", h.Name, err)
	}
	aliceCtx = bindTenant(alice)
	bobCtx = bindTenant(bob)
	createdRole, err := polMgr.CreateRole(aliceCtx, "r-port-editor", "Port Editor", "portable role")
	if err != nil || createdRole.Version != 1 {
		t.Fatalf("[%s] CreateRole = (%+v, %v)", h.Name, createdRole, err)
	}
	updatedRole, err := polMgr.UpdateRole(aliceCtx, "r-port-editor", "Port Lead Editor", "updated", 1)
	if err != nil || updatedRole.Version != 2 {
		t.Fatalf("[%s] UpdateRole = (%+v, %v)", h.Name, updatedRole, err)
	}
	if err := polMgr.SetGrant(aliceCtx, policy.ProviderRole, "r-port-editor", "books.write", policy.Allow); err != nil {
		t.Fatalf("[%s] SetGrant role: %v", h.Name, err)
	}
	if err := polMgr.AssignRole(aliceCtx, bob, "r-port-editor"); err != nil {
		t.Fatalf("[%s] AssignRole bob: %v", h.Name, err)
	}
	// v0.7.0 policy queries: GetRoleByName, RoleHolderCounts, RoleHolders, ListRoleAssignments
	if byName, err := polMgr.GetRoleByName(aliceCtx, "Port Lead Editor"); err != nil || byName.ID != "r-port-editor" {
		t.Fatalf("[%s] GetRoleByName = (%+v, %v)", h.Name, byName, err)
	}
	if counts, err := polMgr.RoleHolderCounts(aliceCtx); err != nil || counts["r-port-editor"] != 1 {
		t.Fatalf("[%s] RoleHolderCounts = (%+v, %v)", h.Name, counts, err)
	}
	if holders, err := polMgr.RoleHolders(aliceCtx, "r-port-editor"); err != nil || len(holders) != 1 || holders[0] != bob {
		t.Fatalf("[%s] RoleHolders = (%+v, %v)", h.Name, holders, err)
	}
	if assigns, err := polMgr.ListRoleAssignments(aliceCtx); err != nil || len(assigns) != 1 {
		t.Fatalf("[%s] ListRoleAssignments = (%+v, %v)", h.Name, assigns, err)
	}
	if err := polMgr.Authorizer().Authorize(bobCtx, "books.write"); err != nil {
		t.Fatalf("[%s] Authorize(bob, books.write): %v", h.Name, err)
	}
	// Even with a stored role grant, the caller's configured authority can deny.
	restricted, err := policy.NewManager(polStore, polReg, restrictedBooks{polMgr.Authorizer()})
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		manager *policy.Manager
		want    bool
	}{{polMgr, true}, {restricted, false}} {
		if got, err := check.manager.EffectivePermissions(bobCtx); err != nil || slices.Contains(got, "books.write") != check.want {
			t.Fatalf("[%s] effective books.write = %v, %v, want %t", h.Name, got, err, check.want)
		}
	}
	if err := polMgr.SetGrant(aliceCtx, policy.ProviderUser, policy.PrincipalKey(bob), "books.read", policy.Deny); err != nil {
		t.Fatalf("[%s] SetGrant bob deny ancestor: %v", h.Name, err)
	}
	if err := polMgr.Authorizer().Authorize(bobCtx, "books.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("[%s] Authorize(bob, books.write) after ancestor deny = %v, want ErrDenied", h.Name, err)
	}
	// v0.7.0 DeleteRoleCascade atomically clears assignments + role grants + role row.
	if err := polMgr.DeleteRoleCascade(aliceCtx, "r-port-editor"); err != nil {
		t.Fatalf("[%s] DeleteRoleCascade: %v", h.Name, err)
	}
	if assignsAfter, err := polMgr.ListRoleAssignments(aliceCtx); err != nil || len(assignsAfter) != 0 {
		t.Fatalf("[%s] ListRoleAssignments after cascade = (%+v, %v)", h.Name, assignsAfter, err)
	}

	// 10. Neutral platform/settings/database (DB Store, AES-256-GCM Encrypted Settings, Chain, Delete)
	setStore, err := settingsdb.NewStore(h.AuthorityDB, dialect, nil)
	if err != nil {
		t.Fatalf("[%s] settingsdb.NewStore: %v", h.Name, err)
	}
	setCache, err := cache.NewMemory("port", "v1", 32)
	if err != nil {
		t.Fatalf("[%s] cache.NewMemory: %v", h.Name, err)
	}
	akSettingDefs, err := apikey.SettingDefinitions()
	if err != nil {
		t.Fatalf("[%s] apikey.SettingDefinitions: %v", h.Name, err)
	}
	setSvc, err := settings.NewWithOptions(setStore, setCache, nil, time.Minute,
		settings.WithEncryptor(enc, keyring.PurposeSettingsEncryption),
		settings.WithDefinitions(
			settings.Definition{Key: "app.theme", Default: json.RawMessage(`"light"`), Inherit: true},
			settings.Definition{Key: "mail.secret", Default: json.RawMessage(`""`), Inherit: true, Encrypted: true},
		),
		settings.WithDefinitions(akSettingDefs...),
	)
	if err != nil {
		t.Fatalf("[%s] settings.NewWithOptions: %v", h.Name, err)
	}
	if _, err := setSvc.UpdateLayer(aliceCtx, polMgr.Authorizer(), settings.LayerGlobal, "app.theme", json.RawMessage(`"solar"`)); err != nil {
		t.Fatalf("[%s] settings UpdateLayer global: %v", h.Name, err)
	}
	if _, err := setSvc.Update(aliceCtx, polMgr.Authorizer(), "app.theme", json.RawMessage(`"dark"`)); err != nil {
		t.Fatalf("[%s] settings Update tenant: %v", h.Name, err)
	}
	if _, err := setSvc.Update(aliceCtx, polMgr.Authorizer(), "mail.secret", json.RawMessage(`"db-enc-secret"`)); err != nil {
		t.Fatalf("[%s] settings Update encrypted: %v", h.Name, err)
	}
	resolvedSec, err := setSvc.Resolve(aliceCtx, "mail.secret")
	if err != nil || string(resolvedSec.Value) != `"db-enc-secret"` {
		t.Fatalf("[%s] settings Resolve encrypted = (%+v, %v)", h.Name, resolvedSec, err)
	}
	insSec, err := setSvc.Inspect(aliceCtx, "mail.secret")
	if err != nil || string(insSec.Effective) != `"[REDACTED]"` || insSec.EffectiveLayer != settings.LayerTenant {
		t.Fatalf("[%s] settings Inspect encrypted = (%+v, %v)", h.Name, insSec, err)
	}
	if _, err := setSvc.Delete(aliceCtx, polMgr.Authorizer(), "app.theme"); err != nil {
		t.Fatalf("[%s] settings Delete tenant: %v", h.Name, err)
	}
	resolvedTheme, err := setSvc.Resolve(aliceCtx, "app.theme")
	if err != nil || string(resolvedTheme.Value) != `"solar"` {
		t.Fatalf("[%s] settings Resolve after delete = (%+v, %v)", h.Name, resolvedTheme, err)
	}

	// 11. Neutral modules/identity/database (Register, Login, Refresh Rotation + Replay, TOTP, Instant Suspension)
	idStore, err := iddb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] iddb.NewStore: %v", h.Name, err)
	}
	if _, err := krMgr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519); err != nil {
		t.Fatalf("[%s] keyring EnsureActive JWT: %v", h.Name, err)
	}
	idConfig := modid.Config{
		Store:          idStore,
		KeyRing:        krMgr,
		Encryptor:      enc,
		Issuer:         "https://port.pangolin.local",
		Audience:       "pangolin-api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	}
	t.Run("LoginAtomicity", func(t *testing.T) { checkLoginRollback(t, h, idConfig, mgr, bobCtx, tenantID) })
	idSvc, err := modid.NewService(idConfig)
	if err != nil {
		t.Fatalf("[%s] modid.NewService: %v", h.Name, err)
	}
	idAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: tenantID,
		Email:    "port@example.com",
		Username: "portuser",
		Password: "Password123!",
	})
	if err != nil {
		t.Fatalf("[%s] identity Register: %v", h.Name, err)
	}
	idTok1, err := idSvc.Login(ctx, modid.LoginRequest{
		TenantID:   tenantID,
		Identifier: "portuser",
		Password:   "Password123!",
	})
	if err != nil {
		t.Fatalf("[%s] identity Login: %v", h.Name, err)
	}
	if _, err := idSvc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: idTok1.AccessToken}); err != nil {
		t.Fatalf("[%s] identity AccessTokenVerifier: %v", h.Name, err)
	}
	if _, err := idSvc.SessionVerifier().Verify(ctx, secid.Credential{Kind: secid.SessionKind, Value: idTok1.SessionToken}); err != nil {
		t.Fatalf("[%s] identity SessionVerifier: %v", h.Name, err)
	}
	if err := idStore.ValidateAuthSnapshot(ctx, tenantID, idAcc.ID, idTok1.SessionID, idAcc.Revision); err != nil {
		t.Fatalf("[%s] validate active session: %v", h.Name, err)
	}
	if verified, err := idSvc.WebAuthnSessionVerified(ctx, tenantID, idAcc.ID, idTok1.SessionID); err != nil || verified {
		t.Fatalf("password login has WebAuthn assurance: %v %v", verified, err)
	}
	abortPasskey := errors.New("abort passkey issuance")
	var rolledBack string
	if e := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite}, func(tx context.Context) error {
		tok, e := idSvc.IssueTokensForPasskeyLogin(tx, tenantID, idAcc.ID, nil, true, "", "")
		if e != nil {
			return e
		}
		rolledBack = tok.SessionID
		if ok, e := idStore.HasSessionAuthentication(tx, tenantID, rolledBack, secid.MethodWebAuthn); e != nil || !ok {
			return fmt.Errorf("missing transactional evidence: %v", e)
		}
		return abortPasskey
	}); !errors.Is(e, abortPasskey) {
		t.Fatal(e)
	}
	if ok, e := idStore.HasSessionAuthentication(ctx, tenantID, rolledBack, secid.MethodWebAuthn); ok || e != nil {
		t.Fatal("evidence after rollback", e)
	}
	if _, e := idStore.GetSession(ctx, tenantID, rolledBack); !errors.Is(e, modid.ErrNotFound) {
		t.Fatal("session after rollback", e)
	}
	passkey, err := idSvc.IssueTokensForPasskeyLogin(ctx, tenantID, idAcc.ID, []string{secid.MethodWebAuthn, "uv"}, true, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if verified, err := idSvc.WebAuthnSessionVerified(ctx, tenantID, idAcc.ID, passkey.SessionID); err != nil || !verified {
		t.Fatalf("WebAuthn evidence missing: %v %v", verified, err)
	}
	if err := idSvc.RevokeSession(ctx, tenantID, idAcc.ID, passkey.SessionID); err != nil {
		t.Fatal(err)
	}
	if verified, err := idSvc.WebAuthnSessionVerified(ctx, tenantID, idAcc.ID, passkey.SessionID); err != nil || verified {
		t.Fatalf("revoked session has WebAuthn assurance: %v %v", verified, err)
	}
	if err := idStore.ValidateAuthSnapshot(ctx, tenantID, idAcc.ID, passkey.SessionID, idAcc.Revision); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("[%s] validate revoked session: %v", h.Name, err)
	}
	idTok2, err := idSvc.Refresh(ctx, idTok1.RefreshToken, "127.0.0.1")
	if err != nil || idTok2.RefreshToken == idTok1.RefreshToken {
		t.Fatalf("[%s] identity Refresh = (%+v, %v)", h.Name, idTok2, err)
	}
	if _, err := idSvc.Refresh(ctx, idTok1.RefreshToken, "127.0.0.1"); !errors.Is(err, modid.ErrRefreshReplay) {
		t.Fatalf("[%s] identity Refresh replay = %v, want ErrRefreshReplay", h.Name, err)
	}
	if _, err := idSvc.GetAccount(ctx, tenantID, idAcc.ID); err != nil {
		t.Fatalf("[%s] identity GetAccount: %v", h.Name, err)
	}
	// 11b. v0.7.0 identity optional email (4910001) + UpdateAccountProfile + TouchSession + DeleteAccount + OIDC enterprise schema (4910002)
	idOptSvc, err := modid.NewService(modid.Config{
		Store:              idStore,
		KeyRing:            krMgr,
		Encryptor:          enc,
		Issuer:             "https://port.pangolin.local",
		Audience:           "pangolin-api",
		AllowOptionalEmail: true,
		PasswordParams:     modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	if err != nil {
		t.Fatalf("[%s] modid.NewService(optional email): %v", h.Name, err)
	}
	noMail1, err := idOptSvc.Register(ctx, modid.RegisterRequest{TenantID: tenantID, Username: "noemail1", Password: "Password123!"})
	if err != nil {
		t.Fatalf("[%s] identity Register empty email 1: %v", h.Name, err)
	}
	noMail2, err := idOptSvc.Register(ctx, modid.RegisterRequest{TenantID: tenantID, Username: "noemail2", Password: "Password123!"})
	if err != nil {
		t.Fatalf("[%s] identity Register empty email 2 (must coexist): %v", h.Name, err)
	}
	if upd, err := idStore.UpdateAccountProfile(ctx, tenantID, noMail1.ID, "No Mail One", nil, tenantID, noMail1.Revision, time.Now().UTC()); err != nil || upd.DisplayName != "No Mail One" || upd.Revision != noMail1.Revision {
		t.Fatalf("[%s] UpdateAccountProfile = (%+v, %v)", h.Name, upd, err)
	}
	if err := idStore.TouchSession(ctx, tenantID, idTok1.SessionID, time.Now().UTC()); err != nil {
		t.Fatalf("[%s] TouchSession: %v", h.Name, err)
	}
	if err := idStore.DeleteAccount(ctx, tenantID, noMail2.ID); err != nil {
		t.Fatalf("[%s] DeleteAccount: %v", h.Name, err)
	}
	if _, err := idStore.GetAccount(ctx, tenantID, noMail2.ID); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("[%s] GetAccount after DeleteAccount = %v, want ErrNotFound", h.Name, err)
	}
	// Verify OIDC enterprise & fence migrations (4910002 / 4920004 / 4920008 / 4920009) across PostgreSQL, MySQL 8.4, and SQLite.
	oidcProvTbl := dialect.Table("pangolin_identity", "oidc_providers")
	oidcLinksTbl := dialect.Table("pangolin_identity", "oidc_links")
	var skipParam any = false
	if dialect.Engine != dbport.EnginePostgres {
		skipParam = 0
	}
	var enabledParam any = true
	if dialect.Engine != dbport.EnginePostgres {
		enabledParam = 1
	}
	tsOIDC := dbport.TimestampParam(dialect, time.Now().UTC())
	insOIDC := fmt.Sprintf(
		"INSERT INTO %s (tenant_id, provider_id, generation, revision, incarnation, name, issuer_url, client_id, client_secret_enc, redirect_url, scopes_json, group_claim, group_role_map_json, ca_pem, insecure_skip_verify, allowed_groups_json, registration_mode, enabled, created_at, updated_at) VALUES (%s)",
		oidcProvTbl, dialect.Placeholders(1, 20),
	)
	if dialect.Engine != dbport.EngineSQLite {
		if _, err := h.AuthorityDB.ExecContext(ctx, insOIDC,
			tenantID, "port-idp-bad", int64(1), int64(1), "", "Bad IDP", "https://idp.port.local", "cid", "enc", "https://app.port.local/cb",
			`["openid"]`, "groups", `{}`, "", skipParam, `[]`, "", enabledParam, tsOIDC, tsOIDC,
		); err == nil {
			t.Fatalf("[%s] expected chk_oidc_provider_incarnation to reject empty incarnation", h.Name)
		}
	}
	if _, err := h.AuthorityDB.ExecContext(ctx, insOIDC,
		tenantID, "port-idp", int64(1), int64(1), "inc-port-idp-01", "Port IDP", "https://idp.port.local", "cid", "enc", "https://app.port.local/cb",
		`["openid"]`, "groups", `{}`, "-----BEGIN CERTIFICATE-----\ntest\n-----END CERTIFICATE-----",
		skipParam, `["eng"]`, "approval", enabledParam, tsOIDC, tsOIDC,
	); err != nil {
		t.Fatalf("[%s] insert oidc_providers columns: %v", h.Name, err)
	}
	var gotCAPEM, gotAllowed, gotRegMode, gotIncarnation string
	var gotGen, gotRev int64
	selOIDC := fmt.Sprintf("SELECT generation, revision, incarnation, ca_pem, allowed_groups_json, registration_mode FROM %s WHERE tenant_id = %s AND provider_id = %s", oidcProvTbl, dialect.Placeholder(1), dialect.Placeholder(2))
	if err := h.AuthorityDB.QueryRowContext(ctx, selOIDC, tenantID, "port-idp").Scan(&gotGen, &gotRev, &gotIncarnation, &gotCAPEM, &gotAllowed, &gotRegMode); err != nil || gotGen != 1 || gotRev != 1 || gotIncarnation != "inc-port-idp-01" || gotAllowed != `["eng"]` || gotRegMode != "approval" || !strings.Contains(gotCAPEM, "BEGIN CERTIFICATE") {
		t.Fatalf("[%s] select oidc_providers columns = (gen=%d, rev=%d, inc=%q, ca=%q, allowed=%q, reg=%q, err=%v)", h.Name, gotGen, gotRev, gotIncarnation, gotCAPEM, gotAllowed, gotRegMode, err)
	}
	insOIDCLink := fmt.Sprintf(
		"INSERT INTO %s (link_id, tenant_id, provider_id, provider_generation, issuer_url, external_subject, account_id, email, synced_roles_json, linked_at) VALUES (%s)",
		oidcLinksTbl, dialect.Placeholders(1, 10),
	)
	if dialect.Engine != dbport.EngineSQLite {
		if _, err := h.AuthorityDB.ExecContext(ctx, insOIDCLink,
			"", tenantID, "port-idp", int64(1), "https://idp.port.local", "sub-bad", noMail1.ID, "", `[]`, tsOIDC,
		); err == nil {
			t.Fatalf("[%s] expected chk_oidc_link_id to reject empty link_id", h.Name)
		}
	}
	if _, err := h.AuthorityDB.ExecContext(ctx, insOIDCLink,
		"lnk-port-01", tenantID, "port-idp", int64(1), "https://idp.port.local", "sub-port-1", noMail1.ID, "", `["editor"]`, tsOIDC,
	); err != nil {
		t.Fatalf("[%s] insert oidc_links columns: %v", h.Name, err)
	}
	var gotLinkID string
	selOIDCLink := fmt.Sprintf("SELECT link_id FROM %s WHERE tenant_id = %s AND provider_id = %s AND provider_generation = %s AND external_subject = %s", oidcLinksTbl, dialect.Placeholder(1), dialect.Placeholder(2), dialect.Placeholder(3), dialect.Placeholder(4))
	if err := h.AuthorityDB.QueryRowContext(ctx, selOIDCLink, tenantID, "port-idp", int64(1), "sub-port-1").Scan(&gotLinkID); err != nil || gotLinkID != "lnk-port-01" {
		t.Fatalf("[%s] select oidc_links link_id = (%q, %v)", h.Name, gotLinkID, err)
	}

	// 12. Neutral modules/apikey/database (Settings-driven Prefix/Length, Ceiling enforcement, Zero-Downtime Rotation, Revocation)
	akStore, err := apikeydb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] apikeydb.NewStore: %v", h.Name, err)
	}
	akSvc, err := apikey.NewService(apikey.Config{Store: akStore, DefaultMode: apikey.AuthorityModeIndependentService, Settings: setSvc})
	if err != nil {
		t.Fatalf("[%s] apikey.NewService: %v", h.Name, err)
	}
	// Grant alice apikeys.manage + books.read + settings.write.user so creator ceiling allows books.read
	// and we prove DisallowUserLayer rejects LayerUser even when the caller holds settings.write.user.
	for _, perm := range []string{apikey.PermissionRead, apikey.PermissionManage, settings.PermissionWriteUser, "books.read"} {
		_ = polStore.SetGrant(ctx, policy.Grant{
			Scope:       tenantRef,
			Provider:    policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(alice),
			Permission:  perm,
			Decision:    policy.Allow,
		})
	}
	// Verify DisallowUserLayer blocks user-layer policy override on real DB settings store.
	if _, err := setSvc.UpdateLayer(aliceCtx, polMgr.Authorizer(), settings.LayerUser, apikey.SettingKeySecretLength, json.RawMessage(`30`)); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("[%s] apikey LayerUser override = %v, want settings.ErrInvalid", h.Name, err)
	}
	// Configure max 32-char prefix (40-char stored APIKey.Prefix within MySQL VARCHAR(64)) and 48-char secret length.
	maxPrefix := "acme_port_" + strings.Repeat("a", apikey.MaxPrefixLength-11) + "_"
	maxPrefixJSON, _ := json.Marshal(maxPrefix)
	if _, err := setSvc.Update(aliceCtx, polMgr.Authorizer(), apikey.SettingKeyPrefix, maxPrefixJSON); err != nil {
		t.Fatalf("[%s] settings Update apikeys.prefix: %v", h.Name, err)
	}
	if _, err := setSvc.Update(aliceCtx, polMgr.Authorizer(), apikey.SettingKeySecretLength, json.RawMessage(`48`)); err != nil {
		t.Fatalf("[%s] settings Update apikeys.secret_length: %v", h.Name, err)
	}
	issuedKey, err := akSvc.Create(aliceCtx, polMgr.Authorizer(), apikey.CreateRequest{
		Name:        "port-sync",
		Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatalf("[%s] apikey Create: %v", h.Name, err)
	}
	if !strings.HasPrefix(issuedKey.Secret, maxPrefix) || len(issuedKey.Secret) != len(maxPrefix)+48 || len(issuedKey.Key.Prefix) != len(maxPrefix)+apikey.DisplayHintLength {
		t.Fatalf("[%s] apikey Create format mismatch: prefix=%q secret_len=%d", h.Name, issuedKey.Key.Prefix, len(issuedKey.Secret))
	}
	if _, err := akSvc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: issuedKey.Secret}); err != nil {
		t.Fatalf("[%s] apikey Verify: %v", h.Name, err)
	}
	// Update tenant settings and rotate with grace period: new key adopts new prefix/length while old key remains valid.
	if _, err := setSvc.Update(aliceCtx, polMgr.Authorizer(), apikey.SettingKeyPrefix, json.RawMessage(`"acme-v2-"`)); err != nil {
		t.Fatalf("[%s] settings Update apikeys.prefix v2: %v", h.Name, err)
	}
	if _, err := setSvc.Update(aliceCtx, polMgr.Authorizer(), apikey.SettingKeySecretLength, json.RawMessage(`64`)); err != nil {
		t.Fatalf("[%s] settings Update apikeys.secret_length v2: %v", h.Name, err)
	}
	rotKey, err := akSvc.Rotate(aliceCtx, polMgr.Authorizer(), issuedKey.Key.ID, 5*time.Minute)
	if err != nil {
		t.Fatalf("[%s] apikey Rotate: %v", h.Name, err)
	}
	if !strings.HasPrefix(rotKey.Secret, "acme-v2-") || len(rotKey.Secret) != len("acme-v2-")+64 || !strings.HasPrefix(rotKey.Secret, rotKey.Key.Prefix) {
		t.Fatalf("[%s] apikey Rotate format mismatch: prefix=%q secret_len=%d", h.Name, rotKey.Key.Prefix, len(rotKey.Secret))
	}
	if _, err := akSvc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: issuedKey.Secret}); err != nil {
		t.Fatalf("[%s] apikey Verify old secret during grace: %v", h.Name, err)
	}
	if _, err := akSvc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: rotKey.Secret}); err != nil {
		t.Fatalf("[%s] apikey Verify rotated: %v", h.Name, err)
	}
	if err := akSvc.RevokeWithReason(aliceCtx, polMgr.Authorizer(), issuedKey.Key.ID, "portability revoke"); err != nil {
		t.Fatalf("[%s] apikey RevokeWithReason: %v", h.Name, err)
	}
	if byCreator, err := akSvc.ListByCreator(aliceCtx, polMgr.Authorizer(), alice); err != nil || len(byCreator) != 1 || byCreator[0].RevokeReason != "portability revoke" {
		t.Fatalf("[%s] apikey ListByCreator = (%+v, %v)", h.Name, byCreator, err)
	}
	if _, err := akSvc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: rotKey.Secret}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("[%s] apikey Verify after revoke = %v, want ErrUnauthenticated", h.Name, err)
	}

	// 12b. v0.8.0 Creator-bound API Key, org/tenant CheckMembership, live Allow removal, and FOR SHARE Revalidate across PG/MySQL/SQLite.
	if orgRev, err := orgScopeReg.CheckMembership(ctx, bob, org.Ref); err != nil || orgRev == "" {
		t.Fatalf("[%s] orgScopeReg.CheckMembership(bob, org) = (%q, %v)", h.Name, orgRev, err)
	}
	cbLiveness := apikey.PrincipalLivenessFunc(func(lCtx context.Context, tid string, p scope.PrincipalRef) error {
		if p.Kind != secid.PrincipalUser {
			return errors.Join(scope.ErrDenied, apikey.ErrCreatorInactive)
		}
		return idOptSvc.CheckAccountActive(lCtx, tid, p.ID)
	})
	cbPolAuthz, ok := polMgr.Authorizer().(policy.PrincipalAuthorizer)
	if !ok {
		t.Fatalf("[%s] polMgr.Authorizer() does not implement policy.PrincipalAuthorizer", h.Name)
	}
	cbRestrictions, ok := polMgr.Authorizer().(policy.RestrictionChecker)
	if !ok {
		t.Fatalf("[%s] polMgr.Authorizer() does not implement policy.RestrictionChecker", h.Name)
	}
	cbAuthority, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness:    cbLiveness,
		Membership:  orgScopeReg,
		Permissions: cbPolAuthz,
	})
	if err != nil {
		t.Fatalf("[%s] NewCreatorAuthority: %v", h.Name, err)
	}
	cbSvc, err := apikey.NewService(apikey.Config{
		Store:            akStore,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound, apikey.AuthorityModeIndependentService},
		CreatorAuthority: cbAuthority,
	})
	if err != nil {
		t.Fatalf("[%s] apikey.NewService(creator_bound): %v", h.Name, err)
	}
	cbAuthz, err := cbSvc.NewAuthorizer(apikey.AuthorizerConfig{Base: polMgr.Authorizer(), Restrictions: cbRestrictions})
	if err != nil {
		t.Fatalf("[%s] cbSvc.NewAuthorizer: %v", h.Name, err)
	}
	noMail1P := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: noMail1.ID}
	if _, err := h.AdminDB.ExecContext(ctx, insTM, tenantID, noMail1P.Kind, noMail1P.ID, "active", 1); err != nil {
		t.Fatalf("[%s] seed tenant_membership noMail1: %v", h.Name, err)
	}
	for _, perm := range []string{apikey.PermissionManage, "books.read"} {
		_ = polStore.SetGrant(ctx, policy.Grant{
			Scope: tenantRef, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(noMail1P),
			Permission: perm, Decision: policy.Allow,
		})
	}
	noMail1Ctx := bindTenant(noMail1P)
	cbIssued, err := cbSvc.Create(noMail1Ctx, polMgr.Authorizer(), apikey.CreateRequest{
		Name:        "port-cb-key",
		Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatalf("[%s] cbSvc.Create: %v", h.Name, err)
	}
	if cbIssued.Key.AuthorityMode != apikey.AuthorityModeCreatorBound {
		t.Fatalf("[%s] cbIssued mode = %q, want creator_bound", h.Name, cbIssued.Key.AuthorityMode)
	}
	if _, err := cbSvc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: cbIssued.Secret}); err != nil {
		t.Fatalf("[%s] cbSvc.Verify active creator: %v", h.Name, err)
	}
	cbKeyP := cbIssued.Key.PrincipalRef()
	if _, err := h.AdminDB.ExecContext(ctx, insTM, tenantID, cbKeyP.Kind, cbKeyP.ID, "active", 1); err != nil {
		t.Fatalf("[%s] seed tenant_membership cbKeyP: %v", h.Name, err)
	}
	cbKeyCtx := bindTenant(cbKeyP)
	if err := cbAuthz.Authorize(cbKeyCtx, "books.read"); err != nil {
		t.Fatalf("[%s] cbAuthz baseline: %v", h.Name, err)
	}
	// Revalidate with LockRow: true inside ReadWrite UOW exercises SELECT ... FOR SHARE on PG/MySQL and writer lock on SQLite.
	workerServiceCtx := bindTenant(svc)
	if err := mgr.Within(workerServiceCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		reval, err := cbSvc.Revalidate(txCtx, apikey.RevalidateRequest{
			Target:       tenantRef,
			KeyID:        cbIssued.Key.ID,
			Permission:   "books.read",
			LockRow:      true,
			Restrictions: cbRestrictions,
		})
		if err != nil {
			return err
		}
		if reval.Key.ID != cbIssued.Key.ID || reval.Key.SecretHash != "" || reval.AuthorityRevision == "" {
			t.Fatalf("[%s] Revalidate unexpected result: %+v", h.Name, reval)
		}
		return nil
	}); err != nil {
		t.Fatalf("[%s] Revalidate(LockRow:true) in ReadWrite UOW: %v", h.Name, err)
	}
	// P2 #13 (AK-011): Real two-transaction FOR SHARE TOCTOU lock-blocking barrier tests on PostgreSQL and MySQL 8.4.
	if dialect.Engine == dbport.EnginePostgres || dialect.Engine == dbport.EngineMySQL {
		// Direction A: Tx1 holds FOR SHARE via Revalidate(LockRow:true) -> Tx2 RevokeWithReason blocks until Tx1 commits -> Tx3 sees ErrDenied.
		lockKeyA, err := cbSvc.Create(noMail1Ctx, polMgr.Authorizer(), apikey.CreateRequest{
			Name:        "port-lock-fwd",
			Permissions: []string{"books.read"},
		})
		if err != nil {
			t.Fatalf("[%s] cbSvc.Create(lockKeyA): %v", h.Name, err)
		}
		tx1Locked := make(chan error, 1)
		releaseTx1 := make(chan struct{})
		tx1Done := make(chan error, 1)
		go func() {
			err := mgr.Within(workerServiceCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
				if _, err := cbSvc.Revalidate(txCtx, apikey.RevalidateRequest{
					Target:       tenantRef,
					KeyID:        lockKeyA.Key.ID,
					Permission:   "books.read",
					LockRow:      true,
					Restrictions: cbRestrictions,
				}); err != nil {
					tx1Locked <- err
					return err
				}
				tx1Locked <- nil
				<-releaseTx1
				return nil
			})
			select {
			case tx1Locked <- err:
			default:
			}
			tx1Done <- err
		}()
		if err := <-tx1Locked; err != nil {
			close(releaseTx1)
			<-tx1Done
			t.Fatalf("[%s] AK-011 forward Tx1 Revalidate(LockRow:true) failed: %v", h.Name, err)
		}
		tx2Done := make(chan error, 1)
		go func() {
			tx2Done <- mgr.Within(workerServiceCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
				return akStore.RevokeWithReason(txCtx, tenantRef, lockKeyA.Key.ID, "barrier-fwd", time.Now().UTC())
			})
		}()
		//archguard:allow-test-wait reason=verify concurrent SQL FOR SHARE row lock blocks second transaction before releasing first transaction
		select {
		case err := <-tx2Done:
			close(releaseTx1)
			<-tx1Done
			t.Fatalf("[%s] AK-011 forward violation: RevokeWithReason did not block while Tx1 held FOR SHARE (err=%v)", h.Name, err)
		case <-time.After(60 * time.Millisecond):
		}
		close(releaseTx1)
		tx1Err := <-tx1Done
		tx2Err := <-tx2Done
		if tx1Err != nil {
			t.Fatalf("[%s] AK-011 forward Tx1 failed: %v", h.Name, tx1Err)
		}
		if tx2Err != nil {
			t.Fatalf("[%s] AK-011 forward Tx2 failed: %v", h.Name, tx2Err)
		}
		if err := mgr.Within(workerServiceCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
			_, err := cbSvc.Revalidate(txCtx, apikey.RevalidateRequest{
				Target:       tenantRef,
				KeyID:        lockKeyA.Key.ID,
				Permission:   "books.read",
				LockRow:      true,
				Restrictions: cbRestrictions,
			})
			return err
		}); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("[%s] AK-011 forward Tx3 post-revoke Revalidate = %v, want ErrDenied", h.Name, err)
		}

		// Direction B (reverse): Tx1 holds uncommitted RevokeWithReason (X-lock) -> Tx2 Revalidate(LockRow:true) blocks until Tx1 commits -> immediately gets ErrDenied.
		lockKeyB, err := cbSvc.Create(noMail1Ctx, polMgr.Authorizer(), apikey.CreateRequest{
			Name:        "port-lock-rev",
			Permissions: []string{"books.read"},
		})
		if err != nil {
			t.Fatalf("[%s] cbSvc.Create(lockKeyB): %v", h.Name, err)
		}
		revLocked := make(chan error, 1)
		releaseRev := make(chan struct{})
		revTxDone := make(chan error, 1)
		go func() {
			err := mgr.Within(workerServiceCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
				if err := akStore.RevokeWithReason(txCtx, tenantRef, lockKeyB.Key.ID, "barrier-rev", time.Now().UTC()); err != nil {
					revLocked <- err
					return err
				}
				revLocked <- nil
				<-releaseRev
				return nil
			})
			select {
			case revLocked <- err:
			default:
			}
			revTxDone <- err
		}()
		if err := <-revLocked; err != nil {
			close(releaseRev)
			<-revTxDone
			t.Fatalf("[%s] AK-011 reverse Tx1 RevokeWithReason failed: %v", h.Name, err)
		}
		revalTxDone := make(chan error, 1)
		go func() {
			revalTxDone <- mgr.Within(workerServiceCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
				_, err := cbSvc.Revalidate(txCtx, apikey.RevalidateRequest{
					Target:       tenantRef,
					KeyID:        lockKeyB.Key.ID,
					Permission:   "books.read",
					LockRow:      true,
					Restrictions: cbRestrictions,
				})
				return err
			})
		}()
		//archguard:allow-test-wait reason=verify concurrent SQL FOR SHARE Revalidate blocks while RevokeWithReason holds uncommitted row X-lock
		select {
		case err := <-revalTxDone:
			close(releaseRev)
			<-revTxDone
			t.Fatalf("[%s] AK-011 reverse violation: Revalidate(LockRow:true) did not block on uncommitted Revoke (err=%v)", h.Name, err)
		case <-time.After(60 * time.Millisecond):
		}
		close(releaseRev)
		revErr := <-revTxDone
		revalErr := <-revalTxDone
		if revErr != nil {
			t.Fatalf("[%s] AK-011 reverse Revoke Tx1 failed: %v", h.Name, revErr)
		}
		if !errors.Is(revalErr, scope.ErrDenied) {
			t.Fatalf("[%s] AK-011 reverse Revalidate Tx2 after commit = %v, want ErrDenied", h.Name, revalErr)
		}
	}

	// Remove creator's Allow grant (set to Abstain) -> immediately denied without writing any Deny!
	_ = polStore.SetGrant(ctx, policy.Grant{
		Scope: tenantRef, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(noMail1P),
		Permission: "books.read", Decision: policy.Abstain,
	})
	if err := cbAuthz.Authorize(cbKeyCtx, "books.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("[%s] cbAuthz after Allow removal = %v, want ErrDenied", h.Name, err)
	}
	// Restore aliceCtx for downstream sections.
	aliceCtx = bindTenant(alice)

	// 12c. v0.8.2 API Key ListPage / ListByCreatorPage (4930001 composite indexes), Runner in-UOW AuthzTiming, and dialect-neutral RowLock across PG/MySQL/SQLite.
	page1, err := cbSvc.ListPage(aliceCtx, polMgr.Authorizer(), apikey.ListRequest{Limit: 1})
	if err != nil || page1.Total < 2 || len(page1.Items) != 1 || !page1.HasMore || page1.NextCursor == "" || page1.Items[0].SecretHash != "" {
		t.Fatalf("[%s] cbSvc.ListPage page1 = (%+v, %v)", h.Name, page1, err)
	}
	page2, err := cbSvc.ListPage(aliceCtx, polMgr.Authorizer(), apikey.ListRequest{Limit: 1, Cursor: page1.NextCursor})
	if err != nil || len(page2.Items) != 1 || page2.Items[0].ID == page1.Items[0].ID {
		t.Fatalf("[%s] cbSvc.ListPage page2 = (%+v, %v)", h.Name, page2, err)
	}
	revPage, err := cbSvc.ListPage(aliceCtx, polMgr.Authorizer(), apikey.ListRequest{Status: apikey.StatusRevoked})
	if err != nil || revPage.Total < 1 {
		t.Fatalf("[%s] cbSvc.ListPage(StatusRevoked) = (%+v, %v)", h.Name, revPage, err)
	}
	selfPage, err := cbSvc.ListByCreatorPage(noMail1Ctx, nil, noMail1P, apikey.ListRequest{Limit: 10})
	if err != nil || selfPage.Total < 1 {
		t.Fatalf("[%s] cbSvc.ListByCreatorPage(self) = (%+v, %v)", h.Name, selfPage, err)
	}
	inUOWAuth := portUOWAuthorizer{base: polMgr.Authorizer()}
	appRunner, err := application.NewRunner(mgr, inUOWAuth, nil)
	if err != nil {
		t.Fatalf("[%s] application.NewRunner: %v", h.Name, err)
	}
	lockedKeyID, err := application.RunCommand(aliceCtx, appRunner, application.CommandSpec{Permission: apikey.PermissionRead}, func(txCtx context.Context) (string, error) {
		ex, err := dbport.Current(txCtx)
		if err != nil {
			return "", err
		}
		lockSQL, err := dialect.RowLockClause(dbport.RowLockUpdate)
		if err != nil {
			return "", err
		}
		q := fmt.Sprintf(
			"SELECT id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s ORDER BY created_at DESC, id ASC LIMIT 1%s",
			dialect.Table("pangolin_security", "api_keys"),
			dialect.Placeholder(1), dialect.Placeholder(2), dialect.Placeholder(3), lockSQL,
		)
		var id string
		if err := ex.QueryRowWrite(txCtx, q, tenantRef.TenantID, tenantRef.Kind, tenantRef.ID).Scan(&id); err != nil {
			return "", err
		}
		return id, nil
	})
	if err != nil || lockedKeyID == "" {
		t.Fatalf("[%s] application.RunCommand in-UOW authz + RowLockUpdate = (%q, %v)", h.Name, lockedKeyID, err)
	}

	// 13. Neutral modules/deviceauth/database (Registration, Challenge-Response, Signed HTTP Request, Rotation, Revocation)
	devStore, err := devdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] devdb.NewStore: %v", h.Name, err)
	}
	devSvc, err := deviceauth.NewService(deviceauth.Config{Store: devStore})
	if err != nil {
		t.Fatalf("[%s] deviceauth.NewService: %v", h.Name, err)
	}
	devPub, devPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("[%s] ed25519.GenerateKey: %v", h.Name, err)
	}
	devReg, err := devSvc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{
		TenantID:           tenantID,
		DeviceName:         "port-cli",
		PublicKey:          devPub,
		RequireConfirmCode: true,
	})
	if err != nil {
		t.Fatalf("[%s] deviceauth StartRegistration: %v", h.Name, err)
	}
	dev, err := devSvc.ApproveRegistration(aliceCtx, nil, devReg.ID, devReg.ConfirmCode)
	if err != nil {
		t.Fatalf("[%s] deviceauth ApproveRegistration: %v", h.Name, err)
	}
	devCh, err := devSvc.IssueChallenge(ctx, dev.ID)
	if err != nil {
		t.Fatalf("[%s] deviceauth IssueChallenge: %v", h.Name, err)
	}
	devSig := deviceauth.SignChallenge(devCh, devPriv)
	if _, err := devSvc.Verify(ctx, secid.Credential{Kind: secid.DeviceKind, Value: devCh.ID + "." + devSig}); err != nil {
		t.Fatalf("[%s] deviceauth Verify challenge: %v", h.Name, err)
	}
	signedReq := httptest.NewRequest(http.MethodPost, "/admin/ping", nil)
	if err := deviceauth.SignHTTPRequest(signedReq, dev.ID, devPriv, time.Now().UTC()); err != nil {
		t.Fatalf("[%s] deviceauth SignHTTPRequest: %v", h.Name, err)
	}
	if _, err := devSvc.VerifyHTTPRequest(ctx, signedReq); err != nil {
		t.Fatalf("[%s] deviceauth VerifyHTTPRequest: %v", h.Name, err)
	}
	if err := devSvc.Revoke(aliceCtx, nil, dev.ID); err != nil {
		t.Fatalf("[%s] deviceauth Revoke: %v", h.Name, err)
	}

	// 14. Neutral platform/i18n/database (4700001: overrides + tenant timezone)
	i18nStore, err := i18ndb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] i18ndb.NewStore: %v", h.Name, err)
	}
	if err := i18nStore.SetOverride(ctx, i18n.Override{
		TenantID: tenantID, Resource: "app", Locale: "zh-Hant", Key: "welcome", Value: "歡迎",
	}); err != nil {
		t.Fatalf("[%s] i18n SetOverride: %v", h.Name, err)
	}
	if err := i18nStore.SetTenantTimezone(ctx, tenantID, "Asia/Taipei"); err != nil {
		t.Fatalf("[%s] i18n SetTenantTimezone: %v", h.Name, err)
	}
	if tz, ok, err := i18nStore.GetTenantTimezone(ctx, tenantID); err != nil || !ok || tz != "Asia/Taipei" {
		t.Fatalf("[%s] i18n GetTenantTimezone: %q %v %v", h.Name, tz, ok, err)
	}

	// 15. Neutral platform/features/database (4700002: Editions + Default < Edition < Tenant)
	featStore, err := featdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] featdb.NewStore: %v", h.Name, err)
	}
	featReg, err := features.NewDefinitionBuilder().
		AddGroup(features.Group{Name: "storage"}).
		Add(features.FeatureDefinition{Name: "storage.max_bytes", Group: "storage", Kind: features.Numeric, DefaultValue: "100"}).
		Build()
	if err != nil {
		t.Fatalf("[%s] features Build: %v", h.Name, err)
	}
	if err := featStore.UpsertEdition(ctx, features.Edition{
		ID: "ed-pro", Code: "pro", DisplayName: "Pro",
		Features: map[string]string{"storage.max_bytes": "1024"},
	}); err != nil {
		t.Fatalf("[%s] UpsertEdition: %v", h.Name, err)
	}
	if err := featStore.AssignTenantEdition(ctx, tenantID, "ed-pro"); err != nil {
		t.Fatalf("[%s] AssignTenantEdition: %v", h.Name, err)
	}
	planEval, err := features.NewPlanEvaluator(featReg, featStore, nil)
	if err != nil {
		t.Fatalf("[%s] NewPlanEvaluator: %v", h.Name, err)
	}
	if lim, err := planEval.GetNumeric(aliceCtx, "storage.max_bytes"); err != nil || lim != 1024 {
		t.Fatalf("[%s] PlanEvaluator GetNumeric = %d, err=%v", h.Name, lim, err)
	}

	// 16. Neutral platform/blob/database (4700003: Stage -> Commit -> Open -> Usage -> MarkDeleting -> Orphan GC)
	blobMeta, err := blobdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] blobdb.NewStore: %v", h.Name, err)
	}
	blobReg, err := blob.NewRegistry(blob.NewMemoryProvider(), blobMeta,
		blob.WithQuotaChecker(planEval.GetNumericForTenant),
	)
	if err != nil {
		t.Fatalf("[%s] blob.NewRegistry: %v", h.Name, err)
	}
	if err := blobReg.Register(blob.ContainerConfig{Name: "docs", QuotaFeature: "storage.max_bytes"}); err != nil {
		t.Fatalf("[%s] blob Register: %v", h.Name, err)
	}
	docsCont, _ := blobReg.Container("docs")
	stagedBlob, err := docsCont.Stage(aliceCtx, "hello.txt", "text/plain", bytes.NewBufferString("portability-blob"))
	if err != nil {
		t.Fatalf("[%s] blob Stage: %v", h.Name, err)
	}
	if _, err := docsCont.Commit(aliceCtx, stagedBlob.ID); err != nil {
		t.Fatalf("[%s] blob Commit: %v", h.Name, err)
	}
	_, brc, err := docsCont.Open(aliceCtx, stagedBlob.ID)
	if err != nil {
		t.Fatalf("[%s] blob Open: %v", h.Name, err)
	}
	blobData, _ := io.ReadAll(brc)
	_ = brc.Close()
	if string(blobData) != "portability-blob" {
		t.Fatalf("[%s] blob payload mismatch: %q", h.Name, blobData)
	}
	if _, err := docsCont.MarkDeleting(aliceCtx, stagedBlob.ID); err != nil {
		t.Fatalf("[%s] blob MarkDeleting: %v", h.Name, err)
	}
	if gcRep, err := blobReg.CollectOrphans(ctx, 20); err != nil || gcRep.Deleted != 1 {
		t.Fatalf("[%s] blob CollectOrphans: %+v err=%v", h.Name, gcRep, err)
	}

	// 17. Neutral platform/audit Hash-Chain (4700004: Record + VerifyChain)
	// Advance past legacy unlinked auditRec timestamps before starting the hash chain.
	auditClk.Advance(time.Second)
	auditMgr, err := audit.NewManager(h.AuthorityDB, dialect, audit.WithHashChain(true), audit.WithManagerClock(auditClk))
	if err != nil {
		t.Fatalf("[%s] audit.NewManager: %v", h.Name, err)
	}
	for i := range 2 {
		if _, err := auditMgr.Record(aliceCtx, audit.Record{
			Action: "port.check", Resource: fmt.Sprintf("res:%d", i), Result: "ok", Trace: "tr-port",
		}); err != nil {
			t.Fatalf("[%s] auditMgr.Record %d: %v", h.Name, i, err)
		}
	}
	if chainRep, err := auditMgr.VerifyChain(ctx, tenantID); err != nil || !chainRep.Valid || chainRep.VerifiedCount != 2 {
		t.Fatalf("[%s] auditMgr.VerifyChain: %+v err=%v", h.Name, chainRep, err)
	}

	// 17b. v0.6.0 audit ExtraProperties + indexed record_attributes + multi-action + keyset cursor across all 3 DBs
	auditExtMgr, err := audit.NewManager(h.AuthorityDB, dialect,
		audit.WithHashChain(true),
		audit.WithIndexedProperties("credential_id", "source"),
		audit.WithManagerClock(auditClk),
	)
	if err != nil {
		t.Fatalf("[%s] auditExtMgr: %v", h.Name, err)
	}
	for _, ev := range []struct{ act, cid, src string }{
		{"port.role.grant", "pk_port_1", "claim"},
		{"port.role.revoke", "pk_port_1", "manual"},
	} {
		if _, err := auditExtMgr.Record(aliceCtx, audit.Record{
			Action: ev.act, Resource: "user:bob", Result: "ok", Trace: "tr-v060",
			Extra: domain.NewExtraProperties(map[string]any{"credential_id": ev.cid, "source": ev.src}),
		}); err != nil {
			t.Fatalf("[%s] auditExtMgr.Record %s: %v", h.Name, ev.act, err)
		}
	}
	extPage, err := auditExtMgr.Query(aliceCtx, audit.QueryFilter{
		Actions:    []string{"port.role.grant", "port.role.revoke"},
		Attributes: map[string]string{"credential_id": "pk_port_1"},
		Limit:      1,
		Order:      audit.OrderDesc,
	})
	if err != nil || extPage.Total != 2 || len(extPage.Records) != 1 || extPage.NextCursor == "" {
		t.Fatalf("[%s] auditExtMgr Query page 1: %+v err=%v", h.Name, extPage, err)
	}
	extPage2, err := auditExtMgr.Query(aliceCtx, audit.QueryFilter{
		Actions:    []string{"port.role.grant", "port.role.revoke"},
		Attributes: map[string]string{"credential_id": "pk_port_1"},
		Limit:      1,
		Order:      audit.OrderDesc,
		Cursor:     extPage.NextCursor,
	})
	if err != nil || len(extPage2.Records) != 1 || extPage2.NextCursor != "" {
		t.Fatalf("[%s] auditExtMgr Query page 2: %+v err=%v", h.Name, extPage2, err)
	}
	if chainRep2, err := auditExtMgr.VerifyChain(ctx, tenantID); err != nil || !chainRep2.Valid {
		t.Fatalf("[%s] auditExtMgr VerifyChain: %+v err=%v", h.Name, chainRep2, err)
	}

	// 17c. v0.6.0 modules/pubkeyauth/database (4900001: Out-of-Band Enrollment + RFC 10027 Confirm + Challenge/HTTP Signing + ImportKey + Rotate + Revoke + live owner liveness)
	pkNow := time.Now().UTC().Truncate(time.Second)
	pkClk := clock.Func(func() time.Time { return pkNow })
	if err := idStore.CreateAccount(ctx, modid.Account{
		ID:        alice.ID,
		TenantID:  tenantID,
		Email:     "alice-port@example.com",
		Username:  "alice-port",
		State:     modid.StateActive,
		Revision:  1,
		CreatedAt: pkNow,
		UpdatedAt: pkNow,
	}, tenantID); err != nil {
		t.Fatalf("[%s] seed alice account for pubkeyauth: %v", h.Name, err)
	}
	pkStore, err := pkdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] pkdb.NewStore: %v", h.Name, err)
	}
	pkProto := pubkeyauth.Protocol{
		Audience:        "https://port.example.com",
		ChallengeDomain: "port-device-key-challenge-v2",
		RequestDomain:   "port-device-key-request-v1",
		Headers: pubkeyauth.HeaderNames{
			KeyID:     "X-Port-Key-Id",
			Challenge: "X-Port-Challenge",
			Signature: "X-Port-Signature",
		},
	}
	pkSvc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:              pkStore,
		Accounts:           idSvc,
		Protocol:           pkProto,
		EnrollmentTTL:      10 * time.Minute,
		ConfirmTTL:         10 * time.Minute,
		ChallengeTTL:       10 * time.Minute,
		MaxConfirmAttempts: 3,
		Clock:              pkClk,
	})
	if err != nil {
		t.Fatalf("[%s] pubkeyauth.NewService: %v", h.Name, err)
	}
	pkPub1, pkPriv1, _ := ed25519.GenerateKey(rand.Reader)
	pkEnr, err := pkSvc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{
		TenantID: tenantID, PublicKey: pkPub1, Hostname: "port-cli", Label: "Laptop", RegisteredFrom: "198.51.100.2", RegisteredFromTrusted: true,
	})
	if err != nil || pkEnr.Status != pubkeyauth.StatusPending {
		t.Fatalf("[%s] pubkeyauth StartEnrollment: %+v err=%v", h.Name, pkEnr, err)
	}
	pkAppr, err := pkSvc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{
		Handle: pkEnr.Handle, RequireConfirmCode: true,
	})
	if err != nil || pkAppr.Status != pubkeyauth.StatusAwaitingConfirmation || pkAppr.ConfirmCode == "" {
		t.Fatalf("[%s] pubkeyauth ApproveEnrollment: %+v err=%v", h.Name, pkAppr, err)
	}
	if _, err := pkSvc.ConfirmEnrollment(ctx, pkEnr.Handle, "WRONG-CODE"); !errors.Is(err, pubkeyauth.ErrInvalidCode) {
		t.Fatalf("[%s] pubkeyauth wrong confirm: %v", h.Name, err)
	}
	pkConf, err := pkSvc.ConfirmEnrollment(ctx, pkEnr.Handle, pkAppr.ConfirmCode)
	if err != nil || pkConf.Status != pubkeyauth.StatusApproved {
		t.Fatalf("[%s] pubkeyauth ConfirmEnrollment: %+v err=%v", h.Name, pkConf, err)
	}
	pkCh1, err := pkSvc.IssueChallenge(ctx, pkConf.KeyID)
	if err != nil {
		t.Fatalf("[%s] pubkeyauth IssueChallenge: %v", h.Name, err)
	}
	pkWSReq := httptest.NewRequest(http.MethodGet, "/v1/connect", nil)
	if err := pkSvc.Protocol().SignChallengeRequest(pkWSReq, pkConf.KeyID, pkCh1.Challenge, pkPriv1); err != nil {
		t.Fatalf("[%s] pubkeyauth SignChallengeRequest: %v", h.Name, err)
	}
	if _, _, err := pkSvc.VerifyChallengeRequest(ctx, pkWSReq); err != nil {
		t.Fatalf("[%s] pubkeyauth VerifyChallengeRequest: %v", h.Name, err)
	}
	pkCh2, err := pkSvc.IssueChallenge(ctx, pkConf.KeyID)
	if err != nil {
		t.Fatalf("[%s] pubkeyauth IssueChallenge 2: %v", h.Name, err)
	}
	pkAPIReq := httptest.NewRequest(http.MethodPost, "/v1/admin/ping", bytes.NewReader([]byte(`{"ok":true}`)))
	if err := pkSvc.Protocol().SignHTTPRequest(pkAPIReq, pkConf.KeyID, pkCh2.Challenge, pkPriv1); err != nil {
		t.Fatalf("[%s] pubkeyauth SignHTTPRequest: %v", h.Name, err)
	}
	if _, _, err := pkSvc.VerifyHTTPRequest(ctx, pkAPIReq); err != nil {
		t.Fatalf("[%s] pubkeyauth VerifyHTTPRequest: %v", h.Name, err)
	}
	pkBaseKey, err := pkSvc.GetKey(aliceCtx, nil, pkConf.KeyID)
	if err != nil || pkBaseKey.LastUsedAt == nil {
		t.Fatalf("[%s] pubkeyauth baseline GetKey: (%+v, %v)", h.Name, pkBaseKey, err)
	}

	// Pre-issue challenge & awaiting enrollment before suspending alice, then verify all 6 paths reject with unchanged LastUsedAt.
	pkPreCh, err := pkSvc.IssueChallenge(ctx, pkConf.KeyID)
	if err != nil {
		t.Fatalf("[%s] pubkeyauth pre-suspend IssueChallenge: %v", h.Name, err)
	}
	pkPreWS := httptest.NewRequest(http.MethodGet, "/v1/connect", nil)
	_ = pkSvc.Protocol().SignChallengeRequest(pkPreWS, pkConf.KeyID, pkPreCh.Challenge, pkPriv1)
	pkPreHTTP := httptest.NewRequest(http.MethodPost, "/v1/admin/ping", bytes.NewReader([]byte(`{"ok":true}`)))
	_ = pkSvc.Protocol().SignHTTPRequest(pkPreHTTP, pkConf.KeyID, pkPreCh.Challenge, pkPriv1)
	pkAwaitPub, _, _ := ed25519.GenerateKey(rand.Reader)
	pkAwaitEnr, err := pkSvc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{
		TenantID: tenantID, PublicKey: pkAwaitPub, Hostname: "await-cli",
	})
	if err != nil {
		t.Fatalf("[%s] pubkeyauth await StartEnrollment: %v", h.Name, err)
	}
	pkAwaitAppr, err := pkSvc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{
		Handle: pkAwaitEnr.Handle, RequireConfirmCode: true,
	})
	if err != nil {
		t.Fatalf("[%s] pubkeyauth await ApproveEnrollment: %v", h.Name, err)
	}
	pkRotPub, pkRotPriv, _ := ed25519.GenerateKey(rand.Reader)
	pkOldProof := ed25519.Sign(pkPriv1, pkSvc.Protocol().RotationPayload(pkConf.KeyID, pubkeyauth.PublicKeyFingerprint(pkRotPub)))
	pkNewProof := ed25519.Sign(pkRotPriv, pkSvc.Protocol().RotationPayload(pkConf.KeyID, pkBaseKey.Fingerprint))

	pkNow = pkNow.Add(time.Minute)
	if _, err := idSvc.SuspendAccount(aliceCtx, portAllowAll{}, alice.ID, "portability suspend"); err != nil {
		t.Fatalf("[%s] suspend alice for pubkeyauth: %v", h.Name, err)
	}
	if _, _, err := pkSvc.VerifyChallengeRequest(ctx, pkPreWS); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("[%s] suspended VerifyChallengeRequest = %v", h.Name, err)
	}
	if _, _, err := pkSvc.VerifyHTTPRequest(ctx, pkPreHTTP); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("[%s] suspended VerifyHTTPRequest = %v", h.Name, err)
	}
	if _, err := pkSvc.IssueChallenge(ctx, pkConf.KeyID); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("[%s] suspended IssueChallenge = %v", h.Name, err)
	}
	if _, err := pkSvc.ConfirmEnrollment(ctx, pkAwaitEnr.Handle, pkAwaitAppr.ConfirmCode); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("[%s] suspended ConfirmEnrollment = %v", h.Name, err)
	}
	if _, err := pkSvc.RotateKey(ctx, pkConf.KeyID, pkRotPub, pkOldProof, pkNewProof); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("[%s] suspended RotateKey = %v", h.Name, err)
	}
	if pkAfterSusp, err := pkSvc.GetKey(aliceCtx, nil, pkConf.KeyID); err != nil || pkAfterSusp.LastUsedAt == nil || !pkAfterSusp.LastUsedAt.Equal(*pkBaseKey.LastUsedAt) {
		t.Fatalf("[%s] suspended verify mutated LastUsedAt: before=%v after=%v err=%v", h.Name, pkBaseKey.LastUsedAt, pkAfterSusp.LastUsedAt, err)
	}
	if _, err := idSvc.ActivateAccount(aliceCtx, portAllowAll{}, alice.ID); err != nil {
		t.Fatalf("[%s] reactivate alice for pubkeyauth: %v", h.Name, err)
	}
	if _, _, err := pkSvc.VerifyChallengeRequest(ctx, pkPreWS); err != nil {
		t.Fatalf("[%s] reactivated VerifyChallengeRequest: %v", h.Name, err)
	}
	if _, err := pkSvc.ConfirmEnrollment(ctx, pkAwaitEnr.Handle, pkAwaitAppr.ConfirmCode); err != nil {
		t.Fatalf("[%s] reactivated ConfirmEnrollment: %v", h.Name, err)
	}

	pkPub2, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := pkSvc.ImportKey(aliceCtx, nil, pubkeyauth.ImportKeyRequest{
		PublicKey: pkPub2, Hostname: "manual-box", Label: "Imported",
	}); err != nil {
		t.Fatalf("[%s] pubkeyauth ImportKey: %v", h.Name, err)
	}
	if viewEnr, err := pkSvc.GetEnrollmentForViewer(aliceCtx, pkEnr.Handle); err != nil || viewEnr.ConfirmCodeHash != "" || viewEnr.ApprovedOwner == nil {
		t.Fatalf("[%s] pubkeyauth GetEnrollmentForViewer: %+v err=%v", h.Name, viewEnr, err)
	}
	if err := pkSvc.RevokeKeyWithReason(aliceCtx, nil, pkConf.KeyID, "portability revoke"); err != nil {
		t.Fatalf("[%s] pubkeyauth RevokeKeyWithReason: %v", h.Name, err)
	}
	if ownedKeys, err := pkSvc.ListKeysForOwner(aliceCtx, nil, alice); err != nil || len(ownedKeys) != 3 {
		t.Fatalf("[%s] pubkeyauth ListKeysForOwner: %+v err=%v", h.Name, ownedKeys, err)
	} else {
		var sawReason bool
		for _, okKey := range ownedKeys {
			if okKey.ID == pkConf.KeyID && okKey.Revoked && okKey.RevokedAt != nil && okKey.RevokeReason == "portability revoke" {
				sawReason = true
			}
		}
		if !sawReason {
			t.Fatalf("[%s] pubkeyauth RevokeKeyWithReason did not persist metadata: %+v", h.Name, ownedKeys)
		}
	}
	// Verify optional Membership enforcement on a dedicated Service instance and bulk RevokeOwnerKeys across all 3 engines.
	pkSvcMem, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:      pkStore,
		Accounts:   idSvc,
		Membership: orgScopeReg,
		Protocol:   pkProto,
		Clock:      pkClk,
	})
	if err != nil {
		t.Fatalf("[%s] pubkeyauth.NewService(membership): %v", h.Name, err)
	}
	memUserAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: tenantID, Email: "pkmem@example.com", Username: "pkmem", Password: "StrongPassword123!",
	})
	if err != nil {
		t.Fatalf("[%s] Register pkmem: %v", h.Name, err)
	}
	memUserP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: memUserAcc.ID}
	if _, err := h.AdminDB.ExecContext(ctx, insTM, tenantID, memUserP.Kind, memUserP.ID, "active", 1); err != nil {
		t.Fatalf("[%s] seed tenant_membership pkmem: %v", h.Name, err)
	}
	memUserCtx := bindTenant(memUserP)
	memPub, _, _ := ed25519.GenerateKey(rand.Reader)
	memKey, err := pkSvcMem.ImportKey(memUserCtx, nil, pubkeyauth.ImportKeyRequest{PublicKey: memPub, Hostname: "mem-box"})
	if err != nil {
		t.Fatalf("[%s] pkSvcMem ImportKey: %v", h.Name, err)
	}
	revokeMemSQL := fmt.Sprintf("UPDATE %s SET state='revoked' WHERE tenant_id=%s AND principal_kind=%s AND principal_id=%s",
		tmTbl, dialect.Placeholder(1), dialect.Placeholder(2), dialect.Placeholder(3))
	if _, err := h.AdminDB.ExecContext(ctx, revokeMemSQL, tenantID, memUserP.Kind, memUserP.ID); err != nil {
		t.Fatalf("[%s] revoke tenant_membership pkmem: %v", h.Name, err)
	}
	if _, err := pkSvcMem.IssueChallenge(ctx, memKey.ID); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("[%s] revoked membership IssueChallenge = %v, want ErrOwnerInactive+ErrDenied", h.Name, err)
	}
	if revCnt, err := pkSvc.RevokeOwnerKeys(aliceCtx, nil, alice, "portability bulk revoke"); err != nil || revCnt != 2 {
		t.Fatalf("[%s] RevokeOwnerKeys(alice) = (%d, %v), want (2, nil)", h.Name, revCnt, err)
	}

	// 18. Neutral platform/jobs/database CronStore (4700005: idempotent dispatch & watermark)
	cronStore, err := jobsdb.NewCronStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] jobsdb.NewCronStore: %v", h.Name, err)
	}
	fireAt := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	fresh, err := cronStore.MarkDispatched(ctx, "daily-report", tenantID, fireAt, "cron:daily-report:"+tenantID+":1")
	if err != nil || !fresh {
		t.Fatalf("[%s] cronStore.MarkDispatched 1: fresh=%v err=%v", h.Name, fresh, err)
	}
	dup, err := cronStore.MarkDispatched(ctx, "daily-report", tenantID, fireAt, "cron:daily-report:"+tenantID+":1")
	if err != nil || dup {
		t.Fatalf("[%s] cronStore.MarkDispatched dup expected false: dup=%v err=%v", h.Name, dup, err)
	}
	if last, ok, err := cronStore.GetLastFired(ctx, "daily-report", tenantID); err != nil || !ok || !last.Equal(fireAt) {
		t.Fatalf("[%s] cronStore.GetLastFired: %v %v %v", h.Name, last, ok, err)
	}

	// 19. Neutral modules/webhook/database (4700006: create, rotate, publish, prune)
	whStore, err := whdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] whdb.NewStore: %v", h.Name, err)
	}
	whReg, _ := webhook.NewEventRegistry(webhook.EventDefinition{Name: "port.ping", Version: "v1"})
	whSvc, err := webhook.NewService(whReg, whStore, webhook.DefaultDeliveryPolicy())
	if err != nil {
		t.Fatalf("[%s] webhook.NewService: %v", h.Name, err)
	}
	whSub, _, err := whSvc.CreateSubscription(aliceCtx, "https://hooks.example.com/port", []string{"port.ping"})
	if err != nil {
		t.Fatalf("[%s] webhook CreateSubscription: %v", h.Name, err)
	}
	if _, _, err := whSvc.RotateSecret(aliceCtx, whSub.ID, time.Hour); err != nil {
		t.Fatalf("[%s] webhook RotateSecret: %v", h.Name, err)
	}
	if cnt, err := whSvc.Publish(aliceCtx, "port.ping", json.RawMessage(`{"ok":true}`)); err != nil || cnt != 1 {
		t.Fatalf("[%s] webhook Publish: cnt=%d err=%v", h.Name, cnt, err)
	}

	// 20. Neutral modules/sharelink/database (4700007: create, atomic redeem, revoke)
	shStore, err := shdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] shdb.NewStore: %v", h.Name, err)
	}
	shSvc, err := sharelink.NewService(shStore)
	if err != nil {
		t.Fatalf("[%s] sharelink.NewService: %v", h.Name, err)
	}
	shLink, shTok, err := shSvc.Create(aliceCtx, sharelink.CreateRequest{
		ResourceType: "doc", ResourceID: "d-1", AllowedActions: []string{"read"},
		AllowAnonymous: true, MaxUses: 1, TTL: time.Hour,
	})
	if err != nil {
		t.Fatalf("[%s] sharelink Create: %v", h.Name, err)
	}
	if g, err := shSvc.Redeem(ctx, shTok, "read"); err != nil || g.RemainingUses != 0 {
		t.Fatalf("[%s] sharelink Redeem 1: %+v err=%v", h.Name, g, err)
	}
	if _, err := shSvc.Redeem(ctx, shTok, "read"); !errors.Is(err, sharelink.ErrUsageExhausted) {
		t.Fatalf("[%s] sharelink Redeem 2 expected ErrUsageExhausted, got %v", h.Name, err)
	}
	if err := shSvc.Revoke(aliceCtx, shLink.ID); err != nil {
		t.Fatalf("[%s] sharelink Revoke: %v", h.Name, err)
	}

	// 21. Neutral platform/statemachine/database (4800001: transactional transition + history)
	type portDoc struct {
		ID     string
		Tenant string
		State  string
	}
	smStore := smdb.NewHistoryStore(dialect)
	smRec := smdb.NewHistoryRecorder[*portDoc, string, string](smStore)
	smDef, err := statemachine.NewBuilder[*portDoc, string, string](
		"port_doc",
		func(d *portDoc) string { return d.State },
		func(d *portDoc, s string) { d.State = s },
	).
		WithEntityID(func(d *portDoc) string { return d.ID }).
		WithTenantID(func(d *portDoc) string { return d.Tenant }).
		Initial("draft").
		State("draft").Permit("publish", "published").
		State("published").
		Build()
	if err != nil {
		t.Fatalf("[%s] statemachine Build: %v", h.Name, err)
	}
	smRunner, _ := statemachine.NewRunner(smDef,
		statemachine.WithEntityType[*portDoc, string, string]("port_doc"),
		statemachine.WithOnTransition[*portDoc, string, string](smRec.OnTransition),
	)
	pDoc := &portDoc{ID: "pd-1", Tenant: tenantID, State: "draft"}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		_, err := smRunner.Fire(uctx, pDoc, "publish", statemachine.WithReason("portability"))
		return err
	}); err != nil {
		t.Fatalf("[%s] statemachine Fire: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		page, err := smStore.List(uctx, smdb.HistoryFilter{EntityType: "port_doc", EntityID: "pd-1"})
		if err != nil || page.Total != 1 || page.Items[0].ToState != "published" {
			return fmt.Errorf("unexpected history: %+v err=%v", page, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("[%s] statemachine history List: %v", h.Name, err)
	}

	// 22. Neutral platform/sequence (4800002) + CodeGenerator + modules/serialnumber (OverflowTiers over settings/database)
	seqStore := sequence.NewStore(dialect)
	codeGen, _ := sequence.NewCodeGenerator(seqStore, sequence.WithClock(clock.Func(func() time.Time { return fireAt })))
	_ = codeGen.Define("port_mem", "M-{yyyy}-{seq:4}")
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		code, err := codeGen.Next(uctx, "port_mem")
		if err != nil || code != "M-2026-0001" {
			return fmt.Errorf("code=%q err=%v", code, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("[%s] sequence CodeGenerator: %v", h.Name, err)
	}
	// Rollback must reclaim sequence number!
	_ = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		_, _ = codeGen.Next(uctx, "port_mem")
		return errors.New("reclaim")
	})
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		code, err := codeGen.Next(uctx, "port_mem")
		if err != nil || code != "M-2026-0002" {
			return fmt.Errorf("expected reclaimed M-2026-0002, got %q err=%v", code, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("[%s] sequence rollback reclaim: %v", h.Name, err)
	}
	snSetStore, _ := settingsdb.NewStore(h.AuthorityDB, dialect, nil)
	snSvc, _ := serialnumber.NewService(snSetStore, seqStore, serialnumber.NewValueSourceRegistry())
	if _, err := snSvc.SaveDispenser(aliceCtx, serialnumber.Definition{
		Name: "port_sn",
		Segments: []serialnumber.Segment{
			serialnumber.LiteralSegment("P-"),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskAlpha}}},
		},
	}, false); err != nil {
		t.Fatalf("[%s] serialnumber SaveDispenser: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		batch, err := snSvc.NextBatch(uctx, "port_sn", nil, 11)
		if err != nil || len(batch) != 11 || batch[9] != "P-9" || batch[10] != "P-A" {
			return fmt.Errorf("batch=%v err=%v", batch, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("[%s] serialnumber NextBatch across tier: %v", h.Name, err)
	}
	// Verify cross-database int64 overflow protection on PostgreSQL, MySQL 8.4, and SQLite.
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		br1, err := seqStore.NextBatch(uctx, "port_max", "", math.MaxInt64-1)
		if err != nil || br1.End != math.MaxInt64-1 {
			return fmt.Errorf("br1=%+v err=%v", br1, err)
		}
		br2, err := seqStore.NextBatch(uctx, "port_max", "", 1)
		if err != nil || br2.End != math.MaxInt64 {
			return fmt.Errorf("br2=%+v err=%v", br2, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("[%s] sequence reach MaxInt64: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		_, err := seqStore.Next(uctx, "port_max", "")
		return err
	}); !errors.Is(err, sequence.ErrOverflow) {
		t.Fatalf("[%s] expected sequence.ErrOverflow past MaxInt64, got %v", h.Name, err)
	}

	// 23. Neutral modules/objecttags/database (4800003: tag CRUD, assign, batch, search, cascade delete)
	otStore, _ := otdb.NewStore(h.AuthorityDB, dialect)
	otSvc, _ := objecttags.NewService(otStore)
	_ = otSvc.RegisterTaggable(objecttags.TaggableSpec{
		Type: "book",
		VisibleFilter: func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
			return req.CandidateIDs, nil
		},
	})
	tg, err := otSvc.CreateTag(aliceCtx, "Featured", nil)
	if err != nil {
		t.Fatalf("[%s] objecttags CreateTag: %v", h.Name, err)
	}
	if err := otSvc.AssignTags(aliceCtx, "book", "bk-1", []string{tg.ID}); err != nil {
		t.Fatalf("[%s] objecttags AssignTags: %v", h.Name, err)
	}
	if bm, err := otSvc.BatchTagsForObjects(aliceCtx, "book", []string{"bk-1"}); err != nil || len(bm["bk-1"]) != 1 {
		t.Fatalf("[%s] objecttags BatchTags: %+v err=%v", h.Name, bm, err)
	}
	if sp, err := otSvc.Search(aliceCtx, objecttags.SearchRequest{TagIDs: []string{tg.ID}}); err != nil || sp.Total != 1 {
		t.Fatalf("[%s] objecttags Search: %+v err=%v", h.Name, sp, err)
	}
	if err := otSvc.DeleteTag(aliceCtx, tg.ID); err != nil {
		t.Fatalf("[%s] objecttags DeleteTag: %v", h.Name, err)
	}

	// 24. Neutral modules/objectversioning/database (4800004: commit, publish, label, pin, as-of, restore, prune)
	ovStore, _ := ovdb.NewStore(h.AuthorityDB, dialect)
	ovSvc, _ := objectversioning.NewService(ovStore)
	ov1, _, err := ovSvc.Commit(aliceCtx, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "doc-1", State: map[string]any{"v": 1}})
	if err != nil {
		t.Fatalf("[%s] objectversioning Commit: %v", h.Name, err)
	}
	effAt := fireAt.Add(time.Minute)
	ov2, err := ovSvc.Publish(aliceCtx, objectversioning.PublishRequest{ObjectType: "doc", ObjectID: "doc-1", State: map[string]any{"v": 2}, EffectiveFrom: &effAt})
	if err != nil {
		t.Fatalf("[%s] objectversioning Publish: %v", h.Name, err)
	}
	if err := ovSvc.Pin(aliceCtx, ov2.ID, "audit-1"); err != nil {
		t.Fatalf("[%s] objectversioning Pin: %v", h.Name, err)
	}
	// Verify repeated SetLabel inside one UOW succeeds cleanly on PG/MySQL/SQLite (v0.5.1 atomic UPSERT).
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := ovSvc.SetLabel(uctx, "doc", "doc-1", "stable", ov2.ID); err != nil {
			return err
		}
		return ovSvc.SetLabel(uctx, "doc", "doc-1", "stable", ov2.ID)
	}); err != nil {
		t.Fatalf("[%s] objectversioning idempotent SetLabel in UOW: %v", h.Name, err)
	}
	if gotAsOf, err := ovSvc.GetAsOf(aliceCtx, "doc", "doc-1", effAt.Add(time.Second)); err != nil || gotAsOf.ID != ov2.ID {
		t.Fatalf("[%s] objectversioning GetAsOf: %+v err=%v", h.Name, gotAsOf, err)
	}
	if _, err := ovSvc.Restore(aliceCtx, objectversioning.RestoreRequest{ObjectType: "doc", ObjectID: "doc-1", TargetVersionID: ov1.ID}); err != nil {
		t.Fatalf("[%s] objectversioning Restore: %v", h.Name, err)
	}
	if pr, err := ovSvc.Prune(aliceCtx, "doc", "doc-1", objectversioning.KeepLast(1), nil); err != nil || pr.Pruned != 1 {
		t.Fatalf("[%s] objectversioning Prune: %+v err=%v", h.Name, pr, err)
	}

	// 25. Neutral modules/workflow/database (4800005: start, wait-event, publish-event, complete)
	wfStore, _ := wfdb.NewStore(h.AuthorityDB, dialect)
	if e := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite}, func(tx context.Context) error {
		plain := workflow.DefinitionSpec{Name: "port_dynamic", Version: 1, Steps: []workflow.StepSpec{{Name: "start", Kind: "task", Activity: "start"}}}
		if e := wfStore.PublishDefinition(tx, plain, "alice", time.Now()); e != nil {
			return e
		}
		conditional := workflow.ConditionalDefinitionSpec{Name: plain.Name, Version: 2, Steps: []workflow.ConditionalStepSpec{{StepSpec: workflow.StepSpec{Name: "route", Kind: "branch"}, Cases: []workflow.BranchCase{{Condition: "true"}}}}}
		return wfStore.PublishConditionalDefinition(tx, conditional, "alice", time.Now())
	}); e != nil {
		t.Fatal(e)
	}
	if e := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly}, func(tx context.Context) error {
		old, ok, e := wfStore.GetConditionalDefinition(tx, "port_dynamic", 1)
		if e != nil || !ok || old.Steps[0].Activity != "start" {
			return fmt.Errorf("workflow v1: %v", e)
		}
		latest, ok, e := wfStore.GetLatestConditionalDefinition(tx, "port_dynamic")
		if e != nil || !ok || latest.Steps[0].Cases[0].Condition != "true" {
			return fmt.Errorf("workflow v2: %v", e)
		}
		if _, ok, e := wfStore.GetLatestDefinition(tx, "port_dynamic"); ok || !errors.Is(e, workflow.ErrInvalid) {
			return fmt.Errorf("lost workflow cases: %v", e)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	wfEng, _ := workflow.NewEngine(wfStore, workflow.WithUOWManager(mgr))
	_ = wfEng.Register(workflow.NewDefinition("port_wf").
		Step("s1", func(context.Context, *workflow.StepContext) error { return nil }).
		WaitForEvent("w1", "port.go", func(sc *workflow.StepContext) string { return sc.InstanceID }))
	wfInst, err := wfEng.Start(aliceCtx, "port_wf", map[string]int{"x": 1})
	if err != nil {
		t.Fatalf("[%s] workflow Start: %v", h.Name, err)
	}
	if _, err := wfEng.StepOnce(aliceCtx, tenantID, wfInst.ID); err != nil {
		t.Fatalf("[%s] workflow StepOnce 1: %v", h.Name, err)
	}
	if _, err := wfEng.StepOnce(aliceCtx, tenantID, wfInst.ID); err != nil {
		t.Fatalf("[%s] workflow StepOnce 2: %v", h.Name, err)
	}
	if woken, err := wfEng.PublishEvent(aliceCtx, "port.go", wfInst.ID, map[string]bool{"ok": true}); err != nil || woken != 1 {
		t.Fatalf("[%s] workflow PublishEvent: woken=%d err=%v", h.Name, woken, err)
	}
	if doneWF, err := wfEng.StepOnce(aliceCtx, tenantID, wfInst.ID); err != nil || doneWF.Status != workflow.StatusCompleted {
		t.Fatalf("[%s] workflow Complete: %+v err=%v", h.Name, doneWF, err)
	}

	// 26. Neutral modules/processmanager/database (4800006: atomic Saga advancement in UOW)
	pmStore, _ := pmdb.NewStore(h.AuthorityDB, dialect)
	pmRunner, _ := processmanager.NewRunner(pmStore)
	_ = pmRunner.Register(processmanager.NewDefinition("port_saga", "init").
		OnStartEvent("saga.start", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.SetState("done")
			sc.Complete()
			return nil
		}))
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return pmRunner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: tenantID, Type: "saga.start", CorrelationID: "corr-port-1",
		})
	}); err != nil {
		t.Fatalf("[%s] processmanager HandleInboxEvent: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		pmInst, err := pmRunner.Get(uctx, "port_saga", "corr-port-1")
		if err != nil || !pmInst.Completed {
			return fmt.Errorf("inst=%+v err=%v", pmInst, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("[%s] processmanager Get: %v", h.Name, err)
	}

	// 27. Neutral platform/definitions/database (4800007 + 4800013: multi-namespace publish, atomic upsert & case-sensitive isolation)
	defStore, _ := defdb.NewStore(h.AuthorityDB, dialect)
	defPub, _ := definitions.NewPublisher(defStore, nil)
	defReader, _ := definitions.NewCompositeReader(defStore)
	if pr, err := defPub.PublishNamespace(ctx, "port-svc", definitions.Bundle{
		Permissions: []policy.PermissionDefinition{{Code: "port.read", Group: "port", DisplayName: "Port Read"}},
	}); err != nil || pr.Skipped || pr.Upserted != 1 {
		t.Fatalf("[%s] definitions PublishNamespace: %+v err=%v", h.Name, pr, err)
	}
	// Verify repeated ApplyNamespaceChanges with identical entry & case-distinct namespace (v0.5.1).
	defEntry := definitions.Entry{
		ServiceNamespace: "Port-Svc", Kind: definitions.KindPermission, Name: "port.case",
		ContentHash: "h1", PayloadJSON: `{"code":"port.case","group":"port","display_name":"Case"}`, UpdatedAt: fireAt,
	}
	if err := defStore.ApplyNamespaceChanges(ctx, "Port-Svc", []definitions.Entry{defEntry}, nil); err != nil {
		t.Fatalf("[%s] definitions ApplyNamespaceChanges 1: %v", h.Name, err)
	}
	if err := defStore.ApplyNamespaceChanges(ctx, "Port-Svc", []definitions.Entry{defEntry}, nil); err != nil {
		t.Fatalf("[%s] definitions ApplyNamespaceChanges idempotent 2: %v", h.Name, err)
	}
	if cat, err := defReader.Read(ctx); err != nil || len(cat.Permissions) != 2 {
		t.Fatalf("[%s] definitions CompositeRead: %+v err=%v", h.Name, cat, err)
	}

	// 28. Neutral persistence/tenantdb/database (4800008 + 4800014: encrypted DSN routing catalog & case-sensitive isolation)
	tdbStore, _ := tdbstore.NewStore(h.AuthorityDB, dialect)
	if err := tdbStore.Upsert(ctx, tenantdb.Record{
		TenantID: "t-dedicated", Driver: dialect.Engine, EncryptedDSN: "pgk1:sealed-dsn",
		State: tenantdb.StateActive, UpdatedAt: fireAt,
	}); err != nil {
		t.Fatalf("[%s] tenantdb Upsert: %v", h.Name, err)
	}
	if gotRec, ok, err := tdbStore.Get(ctx, "t-dedicated"); err != nil || !ok || gotRec.Driver != dialect.Engine {
		t.Fatalf("[%s] tenantdb Get: %+v ok=%v err=%v", h.Name, gotRec, ok, err)
	}
	if _, ok, err := tdbStore.Get(ctx, "T-Dedicated"); err != nil || ok {
		t.Fatalf("[%s] tenantdb case-sensitive Get(T-Dedicated): ok=%v err=%v", h.Name, ok, err)
	}
	if err := tdbStore.Delete(ctx, "t-dedicated"); err != nil {
		t.Fatalf("[%s] tenantdb Delete: %v", h.Name, err)
	}

	// 29. Hostile 3-DB Boundary & Concurrency Assertions (v0.5.1):
	//     (a) Case-sensitive ID/key isolation across PG / MySQL utf8mb4_bin / SQLite
	//     (b) Organization persistent ownerless trigger on sole-owner revocation + reinstatement
	//     (c) Concurrent hash-chained audit writes + ArchiveBefore + VerifyChain (zero MySQL 1213 deadlock)
	//     (d) Concurrent sequence.NextBatch disjoint contiguous ranges (zero MySQL 1213 deadlock)
	//     (e) Webhook cross-scope isolation within the same tenant (tenant scope vs org scope)

	// (a) Case-sensitive ID/key isolation across tenancy, idempotency, policy, and sequence.
	caseUpperTenant := "T-CaseIso"
	caseLowerTenant := "t-caseiso"
	caseUser := scope.PrincipalRef{Kind: "user", ID: "Carol"}
	for _, tid := range []string{caseUpperTenant, caseLowerTenant} {
		if _, err := h.AdminDB.ExecContext(ctx, insTM, tid, caseUser.Kind, caseUser.ID, "active", 1); err != nil {
			t.Fatalf("[%s] seed case tenant %s: %v", h.Name, tid, err)
		}
		if _, err := h.AdminDB.ExecContext(ctx, insScope, tid, "tenant", tid, "active", 1); err != nil {
			t.Fatalf("[%s] seed case scope %s: %v", h.Name, tid, err)
		}
	}
	if revU, err := tenantAuth.Check(ctx, caseUser, caseUpperTenant); err != nil || revU != "1" {
		t.Fatalf("[%s] case-sensitive tenantAuth upper = (%q, %v)", h.Name, revU, err)
	}
	if _, err := tenantAuth.Check(ctx, scope.PrincipalRef{Kind: "user", ID: "carol"}, caseUpperTenant); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("[%s] case-sensitive tenantAuth lowercase principal must be denied, got %v", h.Name, err)
	}
	var caseIdemCalls int
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		if _, rep, err := idem.Execute(work, "case.op", "Key-Case", []byte(`{"k":1}`), func(context.Context) ([]byte, error) {
			caseIdemCalls++
			return []byte(`"upper"`), nil
		}); err != nil || rep {
			return fmt.Errorf("upper idem: rep=%v err=%v", rep, err)
		}
		if _, rep, err := idem.Execute(work, "case.op", "key-case", []byte(`{"k":2}`), func(context.Context) ([]byte, error) {
			caseIdemCalls++
			return []byte(`"lower"`), nil
		}); err != nil || rep {
			return fmt.Errorf("lower idem: rep=%v err=%v", rep, err)
		}
		return nil
	}); err != nil || caseIdemCalls != 2 {
		t.Fatalf("[%s] case-sensitive idempotency calls=%d err=%v", h.Name, caseIdemCalls, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		v1, err := seqStore.Next(uctx, "CaseSeq", "ScopeA")
		if err != nil {
			return err
		}
		v2, err := seqStore.Next(uctx, "caseseq", "ScopeA")
		if err != nil {
			return err
		}
		if v1 != 1 || v2 != 1 {
			return fmt.Errorf("case-sensitive sequences collided: v1=%d v2=%d", v1, v2)
		}
		return nil
	}); err != nil {
		t.Fatalf("[%s] case-sensitive sequence: %v", h.Name, err)
	}

	// (b) Organization persistent ownerless trigger on PG / MySQL / SQLite.
	currentPrincipal = caseUser
	currentTenant = caseLowerTenant
	carolRes, err := tenantResolver.Resolve(ctx, caseLowerTenant, "")
	if err != nil {
		t.Fatalf("[%s] resolve carol: %v", h.Name, err)
	}
	carolCtx, err := reg.Bind(carolRes, scope.ScopeRef{TenantID: caseLowerTenant, Kind: "tenant", ID: caseLowerTenant})
	if err != nil {
		t.Fatalf("[%s] bind carol: %v", h.Name, err)
	}
	soleOrg, err := orgStore.CreateOrganization(carolCtx, contracts.CreateOrganization{
		TenantID:       caseLowerTenant,
		Slug:           "sole-owner-org",
		IdempotencyKey: "sole-org-1",
	})
	if err != nil {
		t.Fatalf("[%s] CreateOrganization(soleOrg): %v", h.Name, err)
	}
	updTM := fmt.Sprintf("UPDATE %s SET state = %s, revision = revision + 1 WHERE tenant_id = %s AND principal_kind = %s AND principal_id = %s",
		tmTbl, dialect.Placeholder(1), dialect.Placeholder(2), dialect.Placeholder(3), dialect.Placeholder(4))
	if _, err := h.AdminDB.ExecContext(ctx, updTM, "revoked", caseLowerTenant, caseUser.Kind, caseUser.ID); err != nil {
		t.Fatalf("[%s] revoke carol tenant membership: %v", h.Name, err)
	}
	selScopeState := fmt.Sprintf("SELECT state, version FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		scTbl, dialect.Placeholder(1), dialect.Placeholder(2), dialect.Placeholder(3))
	var gotScopeState string
	var gotScopeVer int64
	if err := h.AdminDB.QueryRowContext(ctx, selScopeState, caseLowerTenant, "org.organization", soleOrg.Ref.ID).Scan(&gotScopeState, &gotScopeVer); err != nil || gotScopeState != "ownerless" {
		t.Fatalf("[%s] ownerless trigger after revocation = (%q, %d, %v), want ownerless", h.Name, gotScopeState, gotScopeVer, err)
	}
	// Reinstate Carol: ownerless state MUST persist and Resume MUST be rejected with ErrConflict!
	if _, err := h.AdminDB.ExecContext(ctx, updTM, "active", caseLowerTenant, caseUser.Kind, caseUser.ID); err != nil {
		t.Fatalf("[%s] reinstate carol tenant membership: %v", h.Name, err)
	}
	if err := h.AdminDB.QueryRowContext(ctx, selScopeState, caseLowerTenant, "org.organization", soleOrg.Ref.ID).Scan(&gotScopeState, &gotScopeVer); err != nil || gotScopeState != "ownerless" {
		t.Fatalf("[%s] ownerless state must persist after reinstatement, got (%q, %d, %v)", h.Name, gotScopeState, gotScopeVer, err)
	}
	carolRes2, err := tenantResolver.Resolve(ctx, caseLowerTenant, "")
	if err != nil {
		t.Fatalf("[%s] re-resolve carol: %v", h.Name, err)
	}
	carolCtx2, err := reg.Bind(carolRes2, scope.ScopeRef{TenantID: caseLowerTenant, Kind: "tenant", ID: caseLowerTenant})
	if err != nil {
		t.Fatalf("[%s] re-bind carol: %v", h.Name, err)
	}
	if err := orgStore.Resume(carolCtx2, contracts.Command{Target: soleOrg.Ref, ExpectedVersion: gotScopeVer, IdempotencyKey: "sole-res-1"}); !errors.Is(err, organization.ErrConflict) {
		t.Fatalf("[%s] Resume on ownerless org = %v, want organization.ErrConflict", h.Name, err)
	}
	currentTenant = tenantID

	// (c) Concurrent hash-chained audit writes + ArchiveBefore + VerifyChain.
	{
		var wg sync.WaitGroup
		auditErrs := make(chan error, 12)
		startAudit := make(chan struct{})
		for g := range 4 {
			wg.Add(1)
			go func(gid int) {
				defer wg.Done()
				<-startAudit
				for j := range 3 {
					if _, err := auditMgr.Record(aliceCtx, audit.Record{
						Action:   "port.concurrent",
						Resource: fmt.Sprintf("g%d-r%d", gid, j),
						Result:   "ok",
						Trace:    "tr-conc",
					}); err != nil {
						auditErrs <- err
						return
					}
				}
			}(g)
		}
		close(startAudit)
		wg.Wait()
		close(auditErrs)
		for err := range auditErrs {
			t.Fatalf("[%s] concurrent auditMgr.Record failed: %v", h.Name, err)
		}
		if rep, err := auditMgr.VerifyChain(ctx, tenantID); err != nil || !rep.Valid || rep.VerifiedCount != 18 {
			t.Fatalf("[%s] VerifyChain after concurrent writes: %+v err=%v", h.Name, rep, err)
		}
		auditClk.Advance(time.Second)
		archiveCutoff := auditClk.Now()
		auditClk.Advance(time.Second)
		if _, err := auditMgr.Record(aliceCtx, audit.Record{
			Action: "port.post_archive", Resource: "res:post", Result: "ok", Trace: "tr-post",
		}); err != nil {
			t.Fatalf("[%s] auditMgr.Record post-cutoff: %v", h.Name, err)
		}
		sink := &portArchiveSink{blobs: map[string][]byte{}}
		if prevCnt, err := auditMgr.PreviewArchiveBefore(ctx, tenantID, archiveCutoff); err != nil || prevCnt != 18 {
			t.Fatalf("[%s] auditMgr.PreviewArchiveBefore = (%d, %v), want 18", h.Name, prevCnt, err)
		}
		archRes, err := auditMgr.ArchiveBefore(ctx, tenantID, archiveCutoff, sink)
		if err != nil || archRes.ArchivedCount != 18 {
			t.Fatalf("[%s] auditMgr.ArchiveBefore: %+v err=%v", h.Name, archRes, err)
		}
		var orphanAttrs int
		if err := h.AdminDB.QueryRowContext(ctx, fmt.Sprintf(
			"SELECT COUNT(*) FROM %s a LEFT JOIN %s r ON r.id = a.record_id WHERE r.id IS NULL",
			dialect.Table("pangolin_audit", "record_attributes"),
			dialect.Table("pangolin_audit", "records"),
		)).Scan(&orphanAttrs); err != nil || orphanAttrs != 0 {
			t.Fatalf("[%s] orphan audit record_attributes after archive = %d err=%v", h.Name, orphanAttrs, err)
		}
		if rep, err := auditMgr.VerifyChain(ctx, tenantID); err != nil || !rep.Valid || rep.ArchivedThroughSeq != archRes.LastSeq || rep.ArchivedArchiveID != archRes.ArchiveID {
			t.Fatalf("[%s] VerifyChain after ArchiveBefore: %+v err=%v", h.Name, rep, err)
		}
		if offRep, err := auditMgr.VerifyArchiveChain(ctx, tenantID, sink, nil); err != nil || !offRep.Valid || offRep.ArchiveCount != 1 || offRep.VerifiedCount != 18 || !offRep.LinkedToLive {
			t.Fatalf("[%s] VerifyArchiveChain after ArchiveBefore: %+v err=%v", h.Name, offRep, err)
		}
	}

	// (d) Concurrent sequence.NextBatch disjoint contiguous allocation.
	{
		var wg sync.WaitGroup
		var mu sync.Mutex
		seen := map[int64]bool{}
		seqErrs := make(chan error, 4)
		startSeq := make(chan struct{})
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-startSeq
				err := mgr.Within(uow.Detach(aliceCtx), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
					br, err := seqStore.NextBatch(uctx, "port_conc", "", 5)
					if err != nil {
						return err
					}
					if br.End-br.Start+1 != 5 {
						return fmt.Errorf("unexpected batch range %+v", br)
					}
					mu.Lock()
					for v := br.Start; v <= br.End; v++ {
						if seen[v] {
							mu.Unlock()
							return fmt.Errorf("duplicate sequence value %d", v)
						}
						seen[v] = true
					}
					mu.Unlock()
					return nil
				})
				if err != nil {
					seqErrs <- err
				}
			}()
		}
		close(startSeq)
		wg.Wait()
		close(seqErrs)
		for err := range seqErrs {
			t.Fatalf("[%s] concurrent seqStore.NextBatch failed: %v", h.Name, err)
		}
		if len(seen) != 20 {
			t.Fatalf("[%s] concurrent sequence count = %d, want 20", h.Name, len(seen))
		}
		for v := int64(1); v <= 20; v++ {
			if !seen[v] {
				t.Fatalf("[%s] concurrent sequence missing value %d", h.Name, v)
			}
		}
	}

	// (e) Webhook cross-scope isolation within the same tenant (tenant scope vs org scope).
	if _, _, err := whSvc.RotateSecret(bobOrgCtx, whSub.ID, time.Hour); !errors.Is(err, webhook.ErrNotFound) {
		t.Fatalf("[%s] webhook cross-scope RotateSecret = %v, want ErrNotFound", h.Name, err)
	}
	if cnt, err := whSvc.Publish(bobOrgCtx, "port.ping", json.RawMessage(`{"scope":"org"}`)); err != nil || cnt != 0 {
		t.Fatalf("[%s] webhook cross-scope Publish = (%d, %v), want (0, nil)", h.Name, cnt, err)
	}
	t.Run("AccountImport", func(t *testing.T) {
		testAccountImport(t, aliceCtx, mgr, polReg, polStore, idStore, idSvc, akStore, akSvc, pkStore, pkSvc)
	})
	t.Run("V011ModulesPortability", func(t *testing.T) {
		testV011ModulesPortability(t, h, dialect, mgr, aliceCtx, eventStore, cronStore, alice)
	})
	t.Run("V012ModulesPortability", func(t *testing.T) {
		testV012ModulesPortability(t, h, dialect, mgr, aliceCtx, idSvc)
	})
	t.Run("ExternalAuthzPortability", func(t *testing.T) {
		testExternalAuthzPortability(t, h, dialect, mgr, aliceCtx, alice, polStore, enc)
	})
	t.Run("CachePortability", func(t *testing.T) {
		runCachePortabilityChecks(t, h, dialect, mgr, aliceCtx)
	})
	t.Run("PagingPortability", func(t *testing.T) {
		testPagingPortability(t, h, dialect, mgr, aliceCtx, idStore, polStore, featStore, ovStore)
	})
}

func testPagingPortability(
	t *testing.T,
	h engineHarness,
	dialect dbport.Dialect,
	mgr uow.UnitOfWorkManager,
	aliceCtx context.Context,
	idStore *iddb.Store,
	polStore *policydb.Store,
	featStore *featdb.Store,
	ovStore *ovdb.Store,
) {
	t.Helper()
	b, ok := scope.Current(aliceCtx)
	if !ok {
		t.Fatalf("[%s] PagingPortability missing scope binding", h.Name)
	}
	now := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)

	// 1. identity.ListAccountsPage (offset + keyset cursor + same-timestamp tie-break + state filter)
	for _, spec := range []struct {
		id    string
		state modid.AccountState
		at    time.Time
	}{
		{"pgport-acc-a", modid.StatePending, now},
		{"pgport-acc-b", modid.StatePending, now},
		{"pgport-acc-c", modid.StatePending, now.Add(time.Minute)},
	} {
		if err := idStore.CreateAccount(aliceCtx, modid.Account{
			ID: spec.id, TenantID: b.Ref.TenantID, Username: spec.id, Email: spec.id + "@example.com",
			State: spec.state, Revision: 1, CreatedAt: spec.at, UpdatedAt: spec.at,
		}, b.Ref.TenantID); err != nil {
			t.Fatalf("[%s] CreateAccount %s: %v", h.Name, spec.id, err)
		}
	}
	var accIDs []string
	var accAfter *modid.AccountCursor
	var accTotal int64
	for range 10 {
		batch, total, err := idStore.ListAccountsPage(aliceCtx, modid.AccountPageQuery{
			TenantID: b.Ref.TenantID, State: modid.StatePending, Limit: 2, After: accAfter,
		})
		if err != nil {
			t.Fatalf("[%s] ListAccountsPage cursor: %v", h.Name, err)
		}
		accTotal = total
		for _, a := range batch {
			if slices.Contains(accIDs, a.ID) {
				t.Fatalf("[%s] duplicate account %s across cursor pages", h.Name, a.ID)
			}
			accIDs = append(accIDs, a.ID)
		}
		if len(batch) < 2 {
			break
		}
		last := batch[len(batch)-1]
		accAfter = &modid.AccountCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	if int64(len(accIDs)) != accTotal || accTotal < 3 {
		t.Fatalf("[%s] ListAccountsPage traversed=%d total=%d ids=%v", h.Name, len(accIDs), accTotal, accIDs)
	}
	for _, want := range []string{"pgport-acc-a", "pgport-acc-b", "pgport-acc-c"} {
		if !slices.Contains(accIDs, want) {
			t.Fatalf("[%s] ListAccountsPage missing %s in %v", h.Name, want, accIDs)
		}
	}
	accOff, _, err := idStore.ListAccountsPage(aliceCtx, modid.AccountPageQuery{
		TenantID: b.Ref.TenantID, State: modid.StatePending, Limit: 2, Offset: 1,
	})
	if err != nil || len(accOff) != 2 || accOff[0].ID != accIDs[1] || accOff[1].ID != accIDs[2] {
		t.Fatalf("[%s] ListAccountsPage offset mismatch: got=%+v want=%v err=%v", h.Name, accOff, accIDs[1:3], err)
	}

	// 2. filemanagement.ListChildrenPage + ListTrashPage (rootsOnly=true/false)
	fmStore, err := fmdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] fmdb.NewStore: %v", h.Name, err)
	}
	mkDir := func(id, parent, name string) fm.Entry {
		return fm.Entry{
			ID: id, TenantID: b.Ref.TenantID, ScopeKind: b.Ref.Kind, ScopeID: b.Ref.ID,
			Kind: fm.KindDirectory, ParentID: parent, Name: name, NormalizedName: fm.NormalizeName(name),
			State: fm.StateReady, CreatedBy: "alice", Version: 1, CreatedAt: now, UpdatedAt: now,
		}
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		for _, d := range []fm.Entry{
			mkDir("pgport-dir-root", "", "pgport-root"),
			mkDir("pgport-dir-a", "pgport-dir-root", "alpha"),
			mkDir("pgport-dir-b", "pgport-dir-root", "beta"),
			mkDir("pgport-dir-c", "pgport-dir-root", "gamma"),
			mkDir("pgport-del-root", "", "pgport-trash-root"),
			mkDir("pgport-del-child", "pgport-del-root", "pgport-trash-child"),
		} {
			if err := fmStore.CreateDirectory(uctx, d); err != nil {
				return err
			}
		}
		_, err := fmStore.SoftDeleteSubtree(uctx, "pgport-del-root", now.Add(2*time.Minute))
		return err
	}); err != nil {
		t.Fatalf("[%s] seed filemanagement paging rows: %v", h.Name, err)
	}
	k1, kTot, err := fmStore.ListChildrenPage(aliceCtx, fm.ChildrenPageQuery{ParentID: "pgport-dir-root", Limit: 2})
	if err != nil || kTot != 3 || len(k1) != 2 || k1[0].ID != "pgport-dir-a" || k1[1].ID != "pgport-dir-b" {
		t.Fatalf("[%s] ListChildrenPage p1 = (%+v, tot=%d, %v)", h.Name, k1, kTot, err)
	}
	k2, _, err := fmStore.ListChildrenPage(aliceCtx, fm.ChildrenPageQuery{
		ParentID: "pgport-dir-root", Limit: 2,
		After: &fm.EntryCursor{Kind: k1[1].Kind, NormalizedName: k1[1].NormalizedName, ID: k1[1].ID},
	})
	if err != nil || len(k2) != 1 || k2[0].ID != "pgport-dir-c" {
		t.Fatalf("[%s] ListChildrenPage p2 = (%+v, %v)", h.Name, k2, err)
	}
	kOff, _, err := fmStore.ListChildrenPage(aliceCtx, fm.ChildrenPageQuery{ParentID: "pgport-dir-root", Limit: 2, Offset: 1})
	if err != nil || len(kOff) != 2 || kOff[0].ID != "pgport-dir-b" || kOff[1].ID != "pgport-dir-c" {
		t.Fatalf("[%s] ListChildrenPage offset = (%+v, %v)", h.Name, kOff, err)
	}
	trAll, trAllTot, err := fmStore.ListTrashPage(aliceCtx, fm.TrashPageQuery{RootsOnly: false, Limit: 10})
	if err != nil || trAllTot < 2 {
		t.Fatalf("[%s] ListTrashPage(all) = (%+v, tot=%d, %v)", h.Name, trAll, trAllTot, err)
	}
	trAll1, _, err := fmStore.ListTrashPage(aliceCtx, fm.TrashPageQuery{RootsOnly: false, Limit: 1})
	if err != nil || len(trAll1) != 1 || trAll1[0].DeletedBatchAt == nil {
		t.Fatalf("[%s] ListTrashPage(cursor p1) = (%+v, %v)", h.Name, trAll1, err)
	}
	trAll2, _, err := fmStore.ListTrashPage(aliceCtx, fm.TrashPageQuery{
		RootsOnly: false, Limit: 10,
		After: &fm.TrashCursor{DeletedBatchAt: *trAll1[0].DeletedBatchAt, ID: trAll1[0].ID},
	})
	if err != nil || int64(len(trAll2)+1) != trAllTot {
		t.Fatalf("[%s] ListTrashPage(cursor p2) = (%d+1 != %d, %v)", h.Name, len(trAll2), trAllTot, err)
	}
	trRoots, _, err := fmStore.ListTrashPage(aliceCtx, fm.TrashPageQuery{RootsOnly: true, Limit: 10})
	if err != nil {
		t.Fatalf("[%s] ListTrashPage(rootsOnly): %v", h.Name, err)
	}
	var sawRoot, sawChild bool
	for _, e := range trRoots {
		if e.ID == "pgport-del-root" {
			sawRoot = true
		}
		if e.ID == "pgport-del-child" {
			sawChild = true
		}
	}
	if !sawRoot || sawChild {
		t.Fatalf("[%s] ListTrashPage(rootsOnly) sawRoot=%v sawChild=%v", h.Name, sawRoot, sawChild)
	}

	// 3. objectversioning.ListVersionsPage (number DESC)
	for i := 1; i <= 3; i++ {
		if err := ovStore.InsertVersion(aliceCtx, objectversioning.Version{
			ID: fmt.Sprintf("pgport-ov-%d", i), TenantID: b.Ref.TenantID, ScopeKind: b.Ref.Kind, ScopeID: b.Ref.ID,
			ObjectType: "pgport_doc", ObjectID: "pgport_d1", Number: int64(i),
			Content: fmt.Sprintf(`{"n":%d}`, i), ContentHash: fmt.Sprintf("pgport-h-%d", i),
			ActorID: "alice", CreatedAt: now.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			t.Fatalf("[%s] InsertVersion %d: %v", h.Name, i, err)
		}
	}
	ov1, ovTot, err := ovStore.ListVersionsPage(aliceCtx, objectversioning.VersionPageQuery{
		Owner: b.Ref, ObjectType: "pgport_doc", ObjectID: "pgport_d1", Limit: 2,
	})
	if err != nil || ovTot != 3 || len(ov1) != 2 || ov1[0].Number != 3 || ov1[1].Number != 2 {
		t.Fatalf("[%s] ListVersionsPage p1 = (%+v, tot=%d, %v)", h.Name, ov1, ovTot, err)
	}
	afterNum := ov1[1].Number
	ov2, _, err := ovStore.ListVersionsPage(aliceCtx, objectversioning.VersionPageQuery{
		Owner: b.Ref, ObjectType: "pgport_doc", ObjectID: "pgport_d1", Limit: 2, AfterNumber: &afterNum,
	})
	if err != nil || len(ov2) != 1 || ov2[0].Number != 1 {
		t.Fatalf("[%s] ListVersionsPage p2 = (%+v, %v)", h.Name, ov2, err)
	}
	ovOff, _, err := ovStore.ListVersionsPage(aliceCtx, objectversioning.VersionPageQuery{
		Owner: b.Ref, ObjectType: "pgport_doc", ObjectID: "pgport_d1", Limit: 2, Offset: 1,
	})
	if err != nil || len(ovOff) != 2 || ovOff[0].Number != 2 || ovOff[1].Number != 1 {
		t.Fatalf("[%s] ListVersionsPage offset = (%+v, %v)", h.Name, ovOff, err)
	}

	// 4. policy.ListRolesPage + ListRoleAssignmentsPage
	for _, rid := range []string{"pgport-r1", "pgport-r2", "pgport-r3"} {
		if _, err := polStore.CreateRole(aliceCtx, policy.Role{Scope: b.Ref, ID: rid, Name: "PGPort " + rid}); err != nil {
			t.Fatalf("[%s] CreateRole %s: %v", h.Name, rid, err)
		}
		if err := polStore.AssignRole(aliceCtx, policy.RoleAssignment{
			Scope: b.Ref, Principal: scope.PrincipalRef{Kind: "user", ID: "u-" + rid}, RoleID: rid,
		}); err != nil {
			t.Fatalf("[%s] AssignRole %s: %v", h.Name, rid, err)
		}
	}
	var roleIDs []string
	var roleAfter *policy.RoleCursor
	var roleTot int64
	for range 10 {
		batch, tot, err := polStore.ListRolesPage(aliceCtx, policy.RolePageQuery{Target: b.Ref, Limit: 2, After: roleAfter})
		if err != nil {
			t.Fatalf("[%s] ListRolesPage: %v", h.Name, err)
		}
		roleTot = tot
		for _, r := range batch {
			if slices.Contains(roleIDs, r.ID) {
				t.Fatalf("[%s] duplicate role %s", h.Name, r.ID)
			}
			roleIDs = append(roleIDs, r.ID)
		}
		if len(batch) < 2 {
			break
		}
		last := batch[len(batch)-1]
		roleAfter = &policy.RoleCursor{Name: last.Name, ID: last.ID}
	}
	if int64(len(roleIDs)) != roleTot || roleTot < 3 {
		t.Fatalf("[%s] ListRolesPage traversed=%d total=%d", h.Name, len(roleIDs), roleTot)
	}
	roleOff, _, err := polStore.ListRolesPage(aliceCtx, policy.RolePageQuery{Target: b.Ref, Limit: 2, Offset: 1})
	if err != nil || len(roleOff) != 2 || roleOff[0].ID != roleIDs[1] || roleOff[1].ID != roleIDs[2] {
		t.Fatalf("[%s] ListRolesPage offset mismatch: got=%+v want=%v err=%v", h.Name, roleOff, roleIDs[1:3], err)
	}
	var assignKeys []string
	var assignAfter *policy.RoleAssignmentCursor
	var assignTot int64
	for range 10 {
		batch, tot, err := polStore.ListRoleAssignmentsPage(aliceCtx, policy.RoleAssignmentPageQuery{Target: b.Ref, Limit: 2, After: assignAfter})
		if err != nil {
			t.Fatalf("[%s] ListRoleAssignmentsPage: %v", h.Name, err)
		}
		assignTot = tot
		for _, a := range batch {
			k := a.RoleID + "|" + a.Principal.Kind + "|" + a.Principal.ID + "|" + a.Origin
			if slices.Contains(assignKeys, k) {
				t.Fatalf("[%s] duplicate role assignment %s", h.Name, k)
			}
			assignKeys = append(assignKeys, k)
		}
		if len(batch) < 2 {
			break
		}
		last := batch[len(batch)-1]
		assignAfter = &policy.RoleAssignmentCursor{
			RoleID: last.RoleID, PrincipalKind: last.Principal.Kind, PrincipalID: last.Principal.ID, Origin: last.Origin,
		}
	}
	if int64(len(assignKeys)) != assignTot || assignTot < 3 {
		t.Fatalf("[%s] ListRoleAssignmentsPage traversed=%d total=%d", h.Name, len(assignKeys), assignTot)
	}

	// 5. features.ListEditionsPage (with batch-loaded edition_features)
	for _, spec := range []struct {
		id, code, tier string
	}{
		{"pgport-e1", "pgport-alpha", "1"},
		{"pgport-e2", "pgport-beta", "2"},
		{"pgport-e3", "pgport-gamma", "3"},
	} {
		if err := featStore.UpsertEdition(aliceCtx, features.Edition{
			ID: spec.id, Code: spec.code, DisplayName: spec.code,
			Features: map[string]string{"tier": spec.tier},
		}); err != nil {
			t.Fatalf("[%s] UpsertEdition %s: %v", h.Name, spec.id, err)
		}
	}
	var edIDs []string
	var edAfter *features.EditionCursor
	var edTot int64
	seenTiers := map[string]string{}
	for range 10 {
		batch, tot, err := featStore.ListEditionsPage(aliceCtx, features.EditionPageQuery{Limit: 2, After: edAfter})
		if err != nil {
			t.Fatalf("[%s] ListEditionsPage: %v", h.Name, err)
		}
		edTot = tot
		for _, ed := range batch {
			if slices.Contains(edIDs, ed.ID) {
				t.Fatalf("[%s] duplicate edition %s", h.Name, ed.ID)
			}
			edIDs = append(edIDs, ed.ID)
			if strings.HasPrefix(ed.ID, "pgport-e") {
				seenTiers[ed.ID] = ed.Features["tier"]
			}
		}
		if len(batch) < 2 {
			break
		}
		last := batch[len(batch)-1]
		edAfter = &features.EditionCursor{Code: last.Code, ID: last.ID}
	}
	if int64(len(edIDs)) != edTot || edTot < 3 ||
		seenTiers["pgport-e1"] != "1" || seenTiers["pgport-e2"] != "2" || seenTiers["pgport-e3"] != "3" {
		t.Fatalf("[%s] ListEditionsPage traversed=%d total=%d tiers=%+v", h.Name, len(edIDs), edTot, seenTiers)
	}
	edOff, _, err := featStore.ListEditionsPage(aliceCtx, features.EditionPageQuery{Limit: 2, Offset: 1})
	if err != nil || len(edOff) != 2 || edOff[0].ID != edIDs[1] || edOff[1].ID != edIDs[2] {
		t.Fatalf("[%s] ListEditionsPage offset mismatch: got=%+v want=%v err=%v", h.Name, edOff, edIDs[1:3], err)
	}
}

func testV011ModulesPortability(
	t *testing.T,
	h engineHarness,
	dialect dbport.Dialect,
	mgr uow.UnitOfWorkManager,
	aliceCtx context.Context,
	eventStore *database.Store,
	cronStore *jobsdb.CronStore,
	alice scope.PrincipalRef,
) {
	t.Helper()
	now := time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
	b, ok := scope.Current(aliceCtx)
	if !ok {
		t.Fatalf("[%s] V011ModulesPortability missing scope binding", h.Name)
	}

	// 1. objectmetadata
	omReg := objectmetadata.NewRegistry()
	if err := omReg.Register(objectmetadata.NamespaceDefinition{
		Namespace: "erp.doc",
		AppliesTo: []string{"invoice"},
		Keys: map[string]objectmetadata.KeyDefinition{
			"cost_center": {Kind: objectmetadata.KindString, MaxLength: 64},
		},
	}); err != nil {
		t.Fatalf("[%s] objectmetadata register: %v", h.Name, err)
	}
	// Exercise the full composite key, including the last byte of a namespace.
	// A prefix-only unique key would silently upsert the second row over the first.
	longType, longKey := strings.Repeat("t", 128), strings.Repeat("k", 128)
	namespaces := []string{strings.Repeat("n", 127) + "a", strings.Repeat("n", 127) + "b"}
	for _, ns := range namespaces {
		if err := omReg.Register(objectmetadata.NamespaceDefinition{
			Namespace: ns, AppliesTo: []string{longType},
			Keys: map[string]objectmetadata.KeyDefinition{longKey: {Kind: objectmetadata.KindString}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	_ = omReg.Seal()
	omStore, err := omdb.NewStore(h.AuthorityDB, dialect, omReg, clk)
	if err != nil {
		t.Fatalf("[%s] objectmetadata.NewStore: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return omStore.Set(uctx, "invoice", "inv-v11", "erp.doc", "cost_center", "cc-100")
	}); err != nil {
		t.Fatalf("[%s] objectmetadata.Set: %v", h.Name, err)
	}
	omEntry, found, err := omStore.Get(aliceCtx, "invoice", "inv-v11", "erp.doc", "cost_center")
	if err != nil || !found || omEntry.Value != "cc-100" {
		t.Fatalf("[%s] objectmetadata.Get = (%+v, %v, %v)", h.Name, omEntry, found, err)
	}

	t.Run("FullMetadataKey", func(t *testing.T) {
		objectID := strings.Repeat("📄", 32) // 128 UTF-8 bytes
		if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(ctx context.Context) error {
			for _, ns := range namespaces {
				if err := omStore.Set(ctx, longType, objectID, ns, longKey, ns); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for _, ns := range namespaces {
			got, found, err := omStore.Get(aliceCtx, longType, objectID, ns, longKey)
			if err != nil || !found || got.Value != ns {
				t.Fatalf("namespace %q: got %q, found=%v, err=%v", ns, got.Value, found, err)
			}
		}
	})

	// 2. objectlocking
	olStore, err := oldb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] objectlocking.NewStore: %v", h.Name, err)
	}
	target := objectlocking.Target{ObjectType: "invoice", ObjectID: "inv-v11"}
	lock := objectlocking.Lock{
		TenantID: b.Ref.TenantID, ScopeKind: b.Ref.Kind, ScopeID: b.Ref.ID,
		ObjectType: target.ObjectType, ObjectID: target.ObjectID,
		TokenHash: objectlocking.HashToken("lkt_port_1"),
		Holder:    alice, AcquiredAt: now, ExpiresAt: now.Add(time.Hour), Reason: "portability",
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		acq, aErr := olStore.Acquire(uctx, lock, now)
		if aErr != nil || !acq {
			return fmt.Errorf("acquire=(%v,%v)", acq, aErr)
		}
		return nil
	}); err != nil {
		t.Fatalf("[%s] objectlocking.Acquire: %v", h.Name, err)
	}
	if got, ok, err := olStore.Get(aliceCtx, target); err != nil || !ok || got.Reason != "portability" {
		t.Fatalf("[%s] objectlocking.Get = (%+v, %v, %v)", h.Name, got, ok, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return olStore.Release(uctx, target, lock.TokenHash)
	}); err != nil {
		t.Fatalf("[%s] objectlocking.Release: %v", h.Name, err)
	}

	// 3. notification
	notiStore, err := notidb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] notification.NewStore: %v", h.Name, err)
	}
	msg := notification.Message{
		ID: "msg-v11", TenantID: b.Ref.TenantID, ScopeKind: b.Ref.Kind, ScopeID: b.Ref.ID,
		Recipient: alice, Category: "approval", Severity: notification.SeverityInfo,
		Title: "Review", Summary: "Please review", CreatedAt: now,
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := notiStore.InsertMessage(uctx, msg); err != nil {
			return err
		}
		return notiStore.SetPreference(uctx, alice, "approval", notification.ChannelEmail, false, now)
	}); err != nil {
		t.Fatalf("[%s] notification write: %v", h.Name, err)
	}
	if cnt, err := notiStore.UnreadCount(aliceCtx, alice); err != nil || cnt != 1 {
		t.Fatalf("[%s] notification.UnreadCount = (%d, %v), want 1", h.Name, cnt, err)
	}
	if enabled, found, err := notiStore.GetPreference(aliceCtx, alice, "approval", notification.ChannelEmail); err != nil || !found || enabled {
		t.Fatalf("[%s] notification.GetPreference = (%v, %v, %v)", h.Name, enabled, found, err)
	}

	// 4. filemanagement
	fmStore, err := fmdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] filemanagement.NewStore: %v", h.Name, err)
	}
	dir := fm.Entry{
		ID: "dir-v11", TenantID: b.Ref.TenantID, ScopeKind: b.Ref.Kind, ScopeID: b.Ref.ID,
		Kind: fm.KindDirectory, Name: "Docs", NormalizedName: fm.NormalizeName("Docs"),
		State: fm.StateReady, CreatedBy: alice.ID, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return fmStore.CreateDirectory(uctx, dir)
	}); err != nil {
		t.Fatalf("[%s] filemanagement.CreateDirectory: %v", h.Name, err)
	}
	if kids, err := fmStore.ListChildren(aliceCtx, ""); err != nil || len(kids) != 1 || kids[0].ID != "dir-v11" {
		t.Fatalf("[%s] filemanagement.ListChildren = (%+v, %v)", h.Name, kids, err)
	}

	// 5. approval
	appStore, err := appdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] approval.NewStore: %v", h.Name, err)
	}
	req := approval.Request{
		ID: "apr-v11", TenantID: b.Ref.TenantID, ScopeKind: b.Ref.Kind, ScopeID: b.Ref.ID,
		ResourceType: "invoice", ResourceID: "inv-v11", SnapshotHash: "deadbeef",
		Maker: alice, CurrentStage: "finance", QuorumMode: approval.QuorumAny, QuorumRequired: 1,
		Status: "pending", Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return appStore.InsertRequest(uctx, req)
	}); err != nil {
		t.Fatalf("[%s] approval.InsertRequest: %v", h.Name, err)
	}
	if got, ok, err := appStore.GetRequest(aliceCtx, "apr-v11"); err != nil || !ok || got.Status != "pending" {
		t.Fatalf("[%s] approval.GetRequest = (%+v, %v, %v)", h.Name, got, ok, err)
	}

	// 6. tenantmanagement
	tmStore, err := tmdb.NewStore(h.AdminDB, dialect)
	if err != nil {
		t.Fatalf("[%s] tenantmanagement.NewStore: %v", h.Name, err)
	}
	tmRec := tm.Tenant{
		ID: "t-v11-port", Name: "PortV11", NormalizedName: "portv11",
		State: tm.StateActive, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return tmStore.Insert(uctx, tmRec)
	}); err != nil {
		t.Fatalf("[%s] tenantmanagement.Insert: %v", h.Name, err)
	}
	if got, ok, err := tmStore.GetByNormalizedName(aliceCtx, "portv11"); err != nil || !ok || got.ID != "t-v11-port" {
		t.Fatalf("[%s] tenantmanagement.GetByNormalizedName = (%+v, %v, %v)", h.Name, got, ok, err)
	}

	// 7. events/database AdminStats
	if st, err := eventStore.AdminStats(aliceCtx, "outbox"); err != nil || st.Queue != "outbox" {
		t.Fatalf("[%s] events AdminStats = (%+v, %v)", h.Name, st, err)
	}

	// 8. jobs/database CronControl
	if err := cronStore.SetPaused(aliceCtx, "port-cron", true, alice.ID, now); err != nil {
		t.Fatalf("[%s] jobs CronStore.SetPaused: %v", h.Name, err)
	}
	if cc, ok, err := cronStore.GetControl(aliceCtx, "port-cron"); err != nil || !ok || !cc.Paused {
		t.Fatalf("[%s] jobs CronStore.GetControl = (%+v, %v, %v)", h.Name, cc, ok, err)
	}
}

type portAllowAll struct{}

func (portAllowAll) Authorize(context.Context, string) error { return nil }

type portUOWAuthorizer struct {
	base policy.Authorizer
}

func (a portUOWAuthorizer) Authorize(ctx context.Context, perm string) error {
	if _, err := dbport.Current(ctx); err != nil {
		return err
	}
	return a.base.Authorize(ctx, perm)
}

type portArchiveSink struct {
	mu    sync.Mutex
	blobs map[string][]byte
}

func (s *portArchiveSink) Write(_ context.Context, archiveID string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[archiveID] = append([]byte(nil), data...)
	return nil
}

func (s *portArchiveSink) Read(_ context.Context, archiveID string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.blobs[archiveID]
	if !ok {
		return nil, errors.New("archive not found")
	}
	return append([]byte(nil), b...), nil
}

// TestFullPlatformPortabilitySQLite runs the complete platform portability suite
// on real embedded SQLite during standard `go test ./...` without external services.
func TestFullPlatformPortabilitySQLite(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "platform.db")
	res, err := sqlite.Open(sqlite.Config{Path: dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 4})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer res.Pool().Close()

	runFullPlatformPortability(t, engineHarness{
		Name:        "sqlite",
		Config:      configMap{"database.driver": "sqlite"},
		AdminDB:     res.Pool(),
		AuthorityDB: res.Pool(),
		Resource:    res,
	})
}

type restrictedBooks struct{ policy.Authorizer }

func (a restrictedBooks) Authorize(ctx context.Context, code string) error {
	if code == "books.write" {
		return scope.ErrDenied
	}
	return a.Authorizer.Authorize(ctx, code)
}

func testV012ModulesPortability(
	t *testing.T,
	h engineHarness,
	dialect dbport.Dialect,
	mgr uow.UnitOfWorkManager,
	aliceCtx context.Context,
	idSvc *modid.Service,
) {
	t.Helper()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
	b, ok := scope.Current(aliceCtx)
	if !ok {
		t.Fatalf("[%s] V012ModulesPortability missing scope binding", h.Name)
	}

	// 1. decisions/database (4970001)
	decStore, err := decdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] decisions.NewStore: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return decStore.InsertLog(uctx, decisions.DecisionLogRecord{
			TenantID: b.Ref.TenantID, ScopeKind: b.Ref.Kind, ScopeID: b.Ref.ID,
			DecisionID: "dec-v12-port", DecisionName: "port.credit", Provider: "cel",
			Determined: true, InputRedacted: json.RawMessage(`{"secret":"***"}`), OutputRedacted: json.RawMessage(`true`), CreatedAt: now,
		})
	}); err != nil {
		t.Fatalf("[%s] decisions.InsertLog: %v", h.Name, err)
	}
	if logs, err := decStore.ListLogs(aliceCtx, decisions.LogFilter{DecisionName: "port.credit", Limit: 10}); err != nil || len(logs) != 1 || logs[0].DecisionID != "dec-v12-port" {
		t.Fatalf("[%s] decisions.ListLogs = (%+v, %v)", h.Name, logs, err)
	}

	// Literal matches must ignore the database default collation.
	for _, expr := range []string{`name.startsWith("A")`, `name.startsWith("a")`, `name.contains("LIC")`, `name.contains("li")`, `name.endsWith("CE")`, `name.endsWith("ce")`, `name.endsWith("")`, `name.contains("%")`, `name.endsWith("界")`} {
		prog, err := cel.Compile(expr, cel.CompileOptions{Env: cel.NewTypeEnv().Declare("name", cel.TypeString)})
		if err != nil {
			t.Fatal(err)
		}
		pred, err := cel.CompilePredicateSQL(prog, cel.ColumnMap{"name": {Column: "name", Type: cel.TypeString}})
		if err != nil {
			t.Fatal(err)
		}
		clause, args, err := pred.ToSQL(dialect)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{"alice", "a%界"} {
			want, err := prog.Eval(aliceCtx, map[string]any{"name": v})
			if err != nil {
				t.Fatal(err)
			}
			q := "SELECT " + clause + " FROM (SELECT " + dialect.Placeholder(len(args)+1) + " AS name) AS input_row"
			var got bool
			if err := h.AdminDB.QueryRowContext(aliceCtx, q, append(args, v)...).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("%s %q: SQL %v, CEL %v", expr, v, got, want)
			}
		}
	}
	// 2. decisions/cel/database (4970002)
	celStore, err := celdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] cel.NewStore: %v", h.Name, err)
	}
	celMgr, err := cel.NewManager(celStore, clk, cel.DefaultCostLimits(), nil)
	if err != nil {
		t.Fatalf("[%s] cel.NewManager: %v", h.Name, err)
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{"score": map[string]any{"type": "integer"}}}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := celMgr.SaveDraft(uctx, b.Ref.TenantID, "port.score", schema, cel.RulesetSpec{Kind: cel.KindExpression, Expression: "score >= 70"}, "alice"); err != nil {
			return err
		}
		if err := celMgr.UpsertTestCase(uctx, cel.TestCase{
			TenantID: b.Ref.TenantID, DecisionName: "port.score", CaseID: "tc1", Name: "pass",
			InputJSON: json.RawMessage(`{"score":80}`), ExpectedOutputJSON: json.RawMessage(`true`),
		}); err != nil {
			return err
		}
		_, err := celMgr.Publish(uctx, b.Ref.TenantID, "port.score", 1, schema)
		return err
	}); err != nil {
		t.Fatalf("[%s] cel publish: %v", h.Name, err)
	}
	if rv, found, err := celStore.GetPublishedVersion(aliceCtx, b.Ref.TenantID, "port.score"); err != nil || !found || rv.Version != 1 {
		t.Fatalf("[%s] cel.GetPublishedVersion = (%+v, %v, %v)", h.Name, rv, found, err)
	}

	// 3. decisions/stateful/database (4970003)
	stfStore, err := stfdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] stateful.NewStore: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return stfStore.UpsertSubjectState(uctx, stateful.SubjectState{
			TenantID: b.Ref.TenantID, ScopeKind: b.Ref.Kind, ScopeID: b.Ref.ID,
			RuleID: "port.hot", SubjectKey: "dev-1", GroupKey: "zone-a", State: stateful.StateActive,
		}, 0)
	}); err != nil {
		t.Fatalf("[%s] stateful.UpsertSubjectState: %v", h.Name, err)
	}
	if cnt, err := stfStore.CountActiveSubjects(aliceCtx, "port.hot", "zone-a"); err != nil || cnt != 1 {
		t.Fatalf("[%s] stateful.CountActiveSubjects = (%d, %v)", h.Name, cnt, err)
	}

	// 4. identity/webauthn/database (4970004)
	waStore, err := wadb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] webauthn.NewStore: %v", h.Name, err)
	}
	cred := webauthn.Credential{
		ID: "wac-port-1", TenantID: b.Ref.TenantID, AccountID: "alice", CredentialID: strings.Repeat("x", 1364),
		PublicKeyCOSE: []byte{0xa1, 0x01, 0x02}, Algorithm: webauthn.AlgES256,
		Name: "PortKey", CreatedAt: now, UpdatedAt: now,
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return waStore.InsertCredential(uctx, cred)
	}); err != nil {
		t.Fatalf("[%s] webauthn.InsertCredential: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := waStore.UpdateCredentialUsage(uctx, b.Ref.TenantID, cred.ID, 0, 1, true, now.Add(time.Minute)); err != nil {
			return err
		}
		return waStore.FreezeCredential(uctx, b.Ref.TenantID, cred.ID, "clone_detected", now.Add(2*time.Minute))
	}); err != nil {
		t.Fatalf("[%s] webauthn update/freeze: %v", h.Name, err)
	}

	// 5. scim/database (4970005)
	scimStore, err := scimdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] scim.NewStore: %v", h.Name, err)
	}
	scimSvc, err := scim.NewService(scim.Config{ProviderID: "entra", Store: scimStore, UOW: mgr, Clock: clk, Identity: idSvc})
	if err != nil {
		t.Fatalf("[%s] scim.NewService: %v", h.Name, err)
	}
	su, err := scimSvc.CreateUser(aliceCtx, scim.UserResource{
		UserName: "port-scim@corp.test", DisplayName: "Port User",
		Emails: []scim.EmailValue{{Value: "port-scim@corp.test", Primary: true}},
	})
	if err != nil {
		t.Fatalf("[%s] scim.CreateUser: %v", h.Name, err)
	}
	if list, err := scimSvc.ListUsers(aliceCtx, `userName eq "port-scim@corp.test"`, 1, 10); err != nil || list.TotalResults != 1 {
		t.Fatalf("[%s] scim.ListUsers = (%+v, %v)", h.Name, list, err)
	}
	const address = "rename@corp.test"
	renamed, err := scimSvc.CreateUser(aliceCtx, scim.UserResource{UserName: address})
	if err != nil {
		t.Fatal(err)
	}
	for _, active := range []bool{false, true, true} {
		renamed, err = scimSvc.WithIfMatch(renamed.Meta.Version).ReplaceUser(aliceCtx, renamed.ID, scim.UserResource{UserName: "renamed", Active: &active})
		if err != nil {
			t.Fatal(err)
		}
		persisted, err := scimSvc.GetUser(aliceCtx, renamed.ID)
		if err != nil || persisted.PrimaryEmail() != address || persisted.IsActive() != active {
			t.Fatalf("SCIM after rename: %+v %v", persisted, err)
		}
		account, err := idSvc.GetAccount(aliceCtx, b.Ref.TenantID, renamed.AccountID)
		if err != nil || account.Email != address || active && account.State != modid.StateActive || !active && account.State != modid.StateSuspended {
			t.Fatalf("Identity state=%s email=%q err=%v", account.State, account.Email, err)
		}
	}
	gSCIM, err := scimSvc.CreateGroup(aliceCtx, scim.GroupResource{DisplayName: "Port team", Members: []scim.GroupMember{{Value: su.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	write := func(fn func(context.Context) error) error {
		return mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, fn)
	}
	if err := write(func(tx context.Context) error {
		return scimStore.DeleteGroup(tx, b.Ref.TenantID, gSCIM.ID, gSCIM.Version+1)
	}); !errors.Is(err, scim.ErrVersionConflict) {
		t.Fatalf("stale group delete: %v", err)
	}
	failed := errors.New("revocation failed")
	for _, stale := range []bool{true, false} {
		version, want := su.Version, failed
		if stale {
			version++
			want = scim.ErrVersionConflict
		}
		called := false
		err := write(func(tx context.Context) error {
			return scimStore.DeleteUser(tx, b.Ref.TenantID, su.ID, version, func() error { called = true; return failed })
		})
		if !errors.Is(err, want) || called == stale {
			t.Fatalf("stale=%t cleanup=%t error=%v", stale, called, err)
		}
		if got, err := scimSvc.GetUser(aliceCtx, su.ID); err != nil || got.Version != su.Version {
			t.Fatalf("user after failed delete: %v %v", got, err)
		}
		if groups, err := scimStore.ListUserGroups(aliceCtx, b.Ref.TenantID, su.ID); err != nil || len(groups) != 1 || groups[0].ID != gSCIM.ID {
			t.Fatalf("memberships after failed delete: %v %v", groups, err)
		}
	}
	// Force a zero-row group update after the matching user DELETE and suspension.
	staleGroupSvc, err := scim.NewService(scim.Config{ProviderID: "entra", Store: staleGroupCleanup{Store: scimStore, group: gSCIM}, UOW: mgr, Identity: idSvc, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	err = staleGroupSvc.WithIfMatch(su.Meta.Version).DeleteUser(aliceCtx, su.ID)
	if !errors.Is(err, scim.ErrVersionConflict) || errors.Is(err, scim.ErrPreconditionFailed) {
		t.Fatalf("group conflict: %v", err)
	}
	if got, e := scimSvc.GetUser(aliceCtx, su.ID); e != nil || got.Version != su.Version {
		t.Fatalf("user after conflict: %+v %v", got, e)
	}
	if acc, e := idSvc.GetAccount(aliceCtx, b.Ref.TenantID, su.AccountID); e != nil || acc.State != modid.StateActive {
		t.Fatalf("suspension not rolled back: %s %v", acc.State, e)
	}
	if err := scimSvc.WithIfMatch(su.Meta.Version).DeleteUser(aliceCtx, su.ID); err != nil {
		t.Fatal(err)
	}
	if err := scimSvc.WithIfMatch(gSCIM.Meta.Version).DeleteGroup(aliceCtx, gSCIM.ID); !errors.Is(err, scim.ErrPreconditionFailed) {
		t.Fatalf("stale group tag: %v", err)
	}
	gSCIM, err = scimSvc.GetGroup(aliceCtx, gSCIM.ID)
	if err != nil || len(gSCIM.Members) != 0 {
		t.Fatalf("retry after conflict: %+v %v", gSCIM, err)
	}
	if err := scimSvc.WithIfMatch(gSCIM.Meta.Version).DeleteGroup(aliceCtx, gSCIM.ID); err != nil {
		t.Fatal(err)
	}
}

type staleGroupCleanup struct {
	scim.Store
	group scim.GroupResource
}

func (s staleGroupCleanup) RemoveUserFromAllGroups(ctx context.Context, tenantID, userID string) error {
	return s.UpdateGroup(ctx, s.group, s.group.Version+1)
}

func testExternalAuthzPortability(
	t *testing.T,
	h engineHarness,
	dialect dbport.Dialect,
	mgr uow.UnitOfWorkManager,
	aliceCtx context.Context,
	alice scope.PrincipalRef,
	polStore *policydb.Store,
	enc keyring.EnvelopeEncryptor,
) {
	t.Helper()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
	b, ok := scope.Current(aliceCtx)
	if !ok {
		t.Fatalf("[%s] ExternalAuthzPortability missing scope binding", h.Name)
	}
	tenantID := b.Ref.TenantID

	// Part A: 4980001 policy.RoleTemplateStore across SQLite / PostgreSQL / MySQL.
	ciReg, err := policy.NewRegistry(policy.DefinitionProviderFunc(func(db *policy.DefinitionBuilder) error {
		db.Add(policy.PermissionDefinition{Code: "ci.repo.read", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
		db.Add(policy.PermissionDefinition{Code: "ci.build.trigger", Group: "ci", Parent: "ci.repo.read", AllowedScopeKinds: []string{"git.repo"}})
		return nil
	}))
	if err != nil {
		t.Fatalf("[%s] ci registry: %v", h.Name, err)
	}
	sysCtx := context.Background()
	if _, err := polStore.CreateRoleTemplate(sysCtx, policy.RoleTemplate{
		TenantID: "", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Git Writer", IsStatic: true,
	}); err != nil {
		t.Fatalf("[%s] CreateRoleTemplate(system): %v", h.Name, err)
	}
	for _, perm := range []string{"ci.repo.read", "ci.build.trigger"} {
		if err := polStore.SetTemplateGrant(sysCtx, policy.RoleTemplateGrant{
			TenantID: "", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: perm, Decision: policy.Allow,
		}); err != nil {
			t.Fatalf("[%s] SetTemplateGrant(system %s): %v", h.Name, perm, err)
		}
	}
	if _, err := polStore.GetRoleTemplate(aliceCtx, tenantID+"-other", "git.repo", "git.writer"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("foreign template read: %v", err)
	}
	if err := polStore.SetTemplateGrant(aliceCtx, policy.RoleTemplateGrant{TenantID: tenantID + "-other", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.repo.read", Decision: policy.Allow}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("foreign grant: %v", err)
	}
	tenantTpl, err := polStore.CreateRoleTemplate(aliceCtx, policy.RoleTemplate{
		TenantID: tenantID, TargetScopeKind: "git.repo", ID: "git.writer", Name: "Tenant Git Writer",
	})
	if err != nil || tenantTpl.Version != 1 {
		t.Fatalf("[%s] CreateRoleTemplate(tenant) = (%+v, %v)", h.Name, tenantTpl, err)
	}
	if _, err := polStore.UpdateRoleTemplate(aliceCtx, tenantTpl, 99); !errors.Is(err, policy.ErrConflict) {
		t.Fatalf("[%s] UpdateRoleTemplate stale version = %v, want ErrConflict", h.Name, err)
	}
	tenantTpl.Description = "tenant override"
	updatedTpl, err := polStore.UpdateRoleTemplate(aliceCtx, tenantTpl, 1)
	if err != nil || updatedTpl.Version != 2 {
		t.Fatalf("[%s] UpdateRoleTemplate = (%+v, %v)", h.Name, updatedTpl, err)
	}
	if err := polStore.SetTemplateGrant(aliceCtx, policy.RoleTemplateGrant{
		TenantID: tenantID, TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.build.trigger", Decision: policy.Deny,
	}); err != nil {
		t.Fatalf("[%s] SetTemplateGrant(tenant deny): %v", h.Name, err)
	}
	ga := &policy.GrantAuthorizer{Store: polStore, Registry: ciReg}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) { return alice, tenantID, true }
	extProv, err := external.NewProvider(external.ProviderConfig{
		Kind:        "git.repo",
		Identity:    idFn,
		Permissions: ga,
		Clock:       clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"git.writer"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("[%s] external.NewProvider: %v", h.Name, err)
	}
	ga.RoleResolvers = []policy.RoleResolver{extProv}
	extReg, err := scope.NewRegistry(idFn, extProv)
	if err != nil {
		t.Fatalf("[%s] scope.NewRegistry(external): %v", h.Name, err)
	}
	repoRef := scope.ScopeRef{TenantID: tenantID, Kind: "git.repo", ID: "repo-port-1"}
	bound, err := extReg.Bind(sysCtx, repoRef)
	if err != nil {
		t.Fatalf("[%s] extReg.Bind: %v", h.Name, err)
	}
	if err := extReg.Authorize(bound, "ci.repo.read"); err != nil {
		t.Fatalf("[%s] Authorize(ci.repo.read) from system template: %v", h.Name, err)
	}
	if err := extReg.Authorize(bound, "ci.build.trigger"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("[%s] Authorize(ci.build.trigger) tenant deny = %v, want ErrDenied", h.Name, err)
	}
	if err := polStore.SetGrant(aliceCtx, policy.Grant{
		Scope: repoRef, Provider: policy.ProviderRole, ProviderKey: "git.writer",
		Permission: "ci.build.trigger", Decision: policy.Allow,
	}); err != nil {
		t.Fatalf("[%s] SetGrant(instance role override): %v", h.Name, err)
	}
	if err := extReg.Authorize(bound, "ci.build.trigger"); err != nil {
		t.Fatalf("[%s] Authorize(ci.build.trigger) instance override: %v", h.Name, err)
	}
	if err := polStore.DeleteRoleTemplate(sysCtx, "", "git.repo", "git.writer"); !errors.Is(err, policy.ErrStaticRole) {
		t.Fatalf("[%s] DeleteRoleTemplate(static) = %v, want ErrStaticRole", h.Name, err)
	}
	if err := polStore.DeleteRoleTemplate(aliceCtx, tenantID, "git.repo", "git.writer"); err != nil {
		t.Fatalf("[%s] DeleteRoleTemplate(tenant): %v", h.Name, err)
	}
	if gs, err := polStore.ListTemplateGrants(aliceCtx, tenantID, "git.repo", "git.writer"); err != nil || len(gs) != 0 {
		t.Fatalf("[%s] ListTemplateGrants after delete = (%+v, %v)", h.Name, gs, err)
	}

	// Part B: 4980002–4980003 modules/externalcred/database + externalcred.Service.
	ecStore, err := ecdb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] ecdb.NewStore: %v", h.Name, err)
	}
	ecSvc, err := externalcred.NewService(externalcred.Config{
		Store:     ecStore,
		Encryptor: enc,
		Locker:    lock.NewMemory(lock.WithClock(clk)),
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("[%s] externalcred.NewService: %v", h.Name, err)
	}
	connIn := externalcred.ConnectionInput{
		TenantID:     tenantID,
		ConnectionID: "gitea-port",
		Name:         "Gitea Port",
		AuthType:     externalcred.AuthTypeOAuth2PKCE,
		AuthorizeURL: "https://git.example/oauth/authorize",
		TokenURL:     "https://git.example/oauth/token",
		APIBaseURL:   "https://git.example/api/v1",
		ClientID:     "cid-port",
		ClientSecret: keyring.NewSecretBytes([]byte("port-client-secret")),
		RedirectURL:  "https://ci.example/cb",
		Enabled:      true,
	}
	createdConn, err := ecSvc.CreateConnection(aliceCtx, connIn)
	if err != nil || createdConn.Version != 1 {
		t.Fatalf("[%s] CreateConnection = (%+v, %v)", h.Name, createdConn, err)
	}
	var ended context.Context
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		ended = context.WithoutCancel(tx)
		if _, err := ecStore.GetConnection(tx, tenantID+"-other", "gitea-port"); !errors.Is(err, scope.ErrDenied) {
			t.Errorf("foreign tenant read: %v", err)
		}
		_, err := ecStore.GetConnection(tx, tenantID, "gitea-port")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := ecStore.DeleteConnection(ended, tenantID, "gitea-port"); !errors.Is(err, uow.ErrClosed) {
		t.Errorf("expired context: %v", err)
	}
	// A pending first grant has no token row. Revocation must still survive
	// commit, and rollback must not invalidate the next grant.
	revision := func() externalcred.OAuthRevision {
		rev, err := ecStore.OAuthRevision(aliceCtx, tenantID, "gitea-port", alice)
		if err != nil {
			t.Fatal(err)
		}
		return rev
	}
	pending := revision()
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		return ecStore.RevokeAllPrincipalTokens(tx, tenantID, alice)
	}); err != nil {
		t.Fatal(err)
	}
	grant := externalcred.PrincipalToken{TenantID: tenantID, ConnectionID: "gitea-port", Principal: alice, AccessTokenEnc: "pgk1:fixture"}
	if _, err := ecStore.BindOAuthToken(aliceCtx, grant, pending); !errors.Is(err, externalcred.ErrOAuthState) {
		t.Fatalf("post-revoke bind: %v", err)
	}
	current := revision()
	rollback := errors.New("abort revocation")
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		if err := ecStore.RevokeAllPrincipalTokens(tx, tenantID, alice); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) || current != revision() {
		t.Fatalf("rollback: %v", err)
	}
	if err := ecStore.DeleteConnection(aliceCtx, tenantID, "gitea-port"); err != nil {
		t.Fatal(err)
	}
	if _, err := ecStore.CreateConnection(aliceCtx, createdConn); err != nil {
		t.Fatal(err)
	}
	if _, err := ecStore.BindOAuthToken(aliceCtx, grant, current); !errors.Is(err, externalcred.ErrOAuthState) {
		t.Fatalf("recreated connection bind: %v", err)
	}
	beforeUpdate := revision()
	fetchedConn, err := ecStore.GetConnection(aliceCtx, tenantID, "gitea-port")
	if err != nil || fetchedConn.ClientSecretEnc == "" || strings.Contains(fetchedConn.ClientSecretEnc, "port-client-secret") {
		t.Fatalf("[%s] GetConnection encryption check failed: %+v err=%v", h.Name, fetchedConn, err)
	}
	updIn := connIn
	updIn.ClientSecret = keyring.SecretBytes{}
	updIn.Name = "Gitea Port Updated"
	if _, err := ecSvc.UpdateConnection(aliceCtx, updIn, 99); !errors.Is(err, externalcred.ErrConflict) {
		t.Fatalf("[%s] UpdateConnection stale version = %v, want ErrConflict", h.Name, err)
	}
	updatedConn, err := ecSvc.UpdateConnection(aliceCtx, updIn, 1)
	if err != nil || updatedConn.Version != 2 {
		t.Fatalf("[%s] UpdateConnection = (%+v, %v)", h.Name, updatedConn, err)
	}
	if _, err := ecStore.BindOAuthToken(aliceCtx, grant, beforeUpdate); !errors.Is(err, externalcred.ErrOAuthState) {
		t.Fatalf("changed connection bind: %v", err)
	}
	grant.Principal = scope.PrincipalRef{Kind: "user", ID: "fresh-grant"}
	rev, err := ecStore.OAuthRevision(aliceCtx, tenantID, grant.ConnectionID, grant.Principal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ecStore.BindOAuthToken(aliceCtx, grant, rev); err != nil {
		t.Fatalf("fresh bind: %v", err)
	}
	exp := now.Add(time.Hour)
	if _, err := ecSvc.BindToken(aliceCtx, externalcred.BindTokenInput{
		TenantID: tenantID, ConnectionID: "gitea-port", Principal: alice,
		AccessToken:  keyring.NewSecretBytes([]byte("gho_port_v1")),
		RefreshToken: keyring.NewSecretBytes([]byte("ghr_port_v1")),
		ExpiresAt:    &exp,
	}); err != nil {
		t.Fatalf("[%s] BindToken v1: %v", h.Name, err)
	}
	tok2, err := ecSvc.BindToken(aliceCtx, externalcred.BindTokenInput{
		TenantID: tenantID, ConnectionID: "gitea-port", Principal: alice,
		AccessToken:  keyring.NewSecretBytes([]byte("gho_port_v2")),
		RefreshToken: keyring.NewSecretBytes([]byte("ghr_port_v2")),
		ExpiresAt:    &exp,
	})
	if err != nil || tok2.Version != 2 {
		t.Fatalf("[%s] BindToken v2 = (%+v, %v), want version=2", h.Name, tok2, err)
	}
	gotTok, err := ecSvc.AcquireAccessToken(aliceCtx, tenantID, "gitea-port", alice)
	if err != nil {
		t.Fatalf("[%s] AcquireAccessToken(gitea-port): %v", h.Name, err)
	}
	tokStr := string(gotTok.Token.Bytes())
	gotTok.Token.Zero()
	if tokStr != "gho_port_v2" {
		t.Fatalf("[%s] AcquireAccessToken = %q, want gho_port_v2", h.Name, tokStr)
	}
	if err := ecSvc.DeleteConnection(aliceCtx, tenantID, "gitea-port"); !errors.Is(err, externalcred.ErrConflict) {
		t.Fatalf("[%s] DeleteConnection with active token = %v, want ErrConflict", h.Name, err)
	}
	if err := ecSvc.RevokeAccountTokensHook()(aliceCtx, tenantID, alice.ID); err != nil {
		t.Fatalf("[%s] RevokeAccountTokensHook: %v", h.Name, err)
	}
	if _, err := ecSvc.AcquireAccessToken(aliceCtx, tenantID, "gitea-port", alice); !errors.Is(err, externalcred.ErrTokenRevoked) {
		t.Fatalf("[%s] AcquireAccessToken after revoke = %v, want ErrTokenRevoked", h.Name, err)
	}
	if _, err := ecSvc.CreateConnection(aliceCtx, externalcred.ConnectionInput{
		TenantID:     tenantID,
		ConnectionID: "bot-port",
		Name:         "Bot Port",
		AuthType:     externalcred.AuthTypeMachineToken,
		APIBaseURL:   "https://git.example/api/v1",
		ClientSecret: keyring.NewSecretBytes([]byte("bot-pat-port")),
		Enabled:      true,
	}); err != nil {
		t.Fatalf("[%s] CreateConnection(bot-port): %v", h.Name, err)
	}
	botTok, err := ecSvc.AcquireAccessToken(aliceCtx, tenantID, "bot-port", alice)
	if err != nil {
		t.Fatalf("[%s] AcquireAccessToken(bot-port): %v", h.Name, err)
	}
	botStr := string(botTok.Token.Bytes())
	botTok.Token.Zero()
	if botStr != "bot-pat-port" {
		t.Fatalf("[%s] AcquireAccessToken(bot-port) = %q, want bot-pat-port", h.Name, botStr)
	}
	if err := ecSvc.DeleteConnection(aliceCtx, tenantID, "bot-port"); err != nil {
		t.Fatalf("[%s] DeleteConnection(bot-port): %v", h.Name, err)
	}
}

func TestV012PostgresRLSExtraction(t *testing.T) {
	specs := []struct {
		name string
		fsys fs.FS
		file string
	}{
		{"decisions", decdb.MigrationsFor(dbport.EnginePostgres), "4970001_decisions.sql"},
		{"decisions-cel", celdb.MigrationsFor(dbport.EnginePostgres), "4970002_decisions_cel.sql"},
		{"decisions-stateful", stfdb.MigrationsFor(dbport.EnginePostgres), "4970003_decisions_stateful.sql"},
		{"identity-webauthn", wadb.MigrationsFor(dbport.EnginePostgres), "4970004_identity_webauthn.sql"},
		{"scim", scimdb.MigrationsFor(dbport.EnginePostgres), "4970005_scim.sql"},
		{"session-authentications", iddb.MigrationsFor(dbport.EnginePostgres), "4970006_identity_session_webauthn.sql"},
	}
	for _, sp := range specs {
		t.Run(sp.name, func(t *testing.T) {
			raw, err := fs.ReadFile(sp.fsys, sp.file)
			if err != nil {
				t.Fatalf("ReadFile %s: %v", sp.file, err)
			}
			filtered, rlsStmts, rlsTables, err := migration.ExtractPostgresRLS(raw)
			if err != nil {
				t.Fatalf("ExtractPostgresRLS(%s): %v", sp.file, err)
			}
			if len(filtered) == 0 || len(rlsStmts) == 0 || len(rlsTables) == 0 {
				t.Fatalf("%s missing RLS extraction output: filtered=%d stmts=%d tables=%v", sp.file, len(filtered), len(rlsStmts), rlsTables)
			}
			if strings.Contains(strings.ToUpper(string(filtered)), "ROW LEVEL SECURITY") {
				t.Fatalf("%s app_only filtered SQL still contains ROW LEVEL SECURITY", sp.file)
			}
		})
	}
}
