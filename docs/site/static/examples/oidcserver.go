//go:build ignore

// Run from modules/oidcserver with a loopback TLS certificate and key.
// This process owns a fresh local database, keys and accounts. Never expose it.
package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	opdb "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/identityadapter"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func migrate(ctx context.Context, db *sql.DB, d database.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"identity":    iddb.MigrationsFor(d.Engine),
		"audit":       audit.MigrationsFor(d.Engine),
		"audit_chain": audit.ChainMigrationsFor(d.Engine),
		"oidcserver":  opdb.MigrationsFor(d.Engine),
	})
	runner, err := migration.New(db, d, sources, 4400001, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "audit", Directory: "audit"},
		{Module: "audit_chain", Directory: "audit_chain", DependsOn: []string{"audit"}},
		{Module: "oidcserver", Directory: "oidcserver"},
	})
}

func providerConfig(origin, tenant string, users *identity.Service,
	id identity.Config, d database.Dialect, manager uow.UnitOfWorkManager,
	authorize func(context.Context, op.Access) error,
) (op.Config, error) {
	records, err := opdb.New(d, id.Encryptor)
	if err != nil {
		return op.Config{}, err
	}
	adapter := identityadapter.NewWithChallenges(users, id,
		identityadapter.ChallengeStore{Store: records})
	return op.Config{
		Tenant: tenant, Issuer: origin + "/t/" + tenant, Product: "Acme",
		UserAudience: "reports-api", ServiceAudience: "reports-jobs",
		Scopes: []string{"reports.read"},
		Clock:  clock.Effective(id.Clock), Keys: id.KeyRing, Identity: adapter,
		Store: records, UOW: manager, Audit: audit.NewRecorder(d),
		Authorize: authorize,
	}, nil
}

func mount(mux *http.ServeMux, server *op.Server, origin, tenant string,
	adminSession op.AdminSession,
) error {
	prefix := "/t/" + tenant + "/"
	if adminSession != nil {
		admin, err := server.Admin(origin, adminSession)
		if err != nil {
			return err
		}
		mux.Handle(prefix+"api/v1/oidc-admin/", admin)
	}
	mux.Handle(prefix, server)
	return nil
}

const origin = "https://127.0.0.1:18443"
const tenant = "acme"

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func main() {
	if len(os.Args) != 3 {
		log.Fatal("expected certificate and key files")
	}
	ctx := context.Background()
	dir := must(os.MkdirTemp("", "pangolin-provider-"))
	defer os.RemoveAll(dir)
	db := must(sqlite.Open(sqlite.Config{Path: filepath.Join(dir, "acme.db") + "?_pragma=journal_mode(WAL)", MaxOpen: 6}))
	defer db.Pool().Close()
	d := db.Dialect()
	if err := migrate(ctx, db.Pool(), d); err != nil {
		panic(err)
	}
	manager := must(uow.NewManager(db, uow.DefaultOptions{
		DefaultTimeout: 10 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	}))
	keys := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgHS256, keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	})))
	must(keys.Rotate(ctx, "oidc."+tenant, keyring.AlgRS256))
	must(keys.Rotate(ctx, "oidc.records."+tenant, keyring.AlgAES256GCM))
	id := identity.Config{Store: must(iddb.NewStore(db.Pool(), d)), KeyRing: keys,
		Encryptor: must(keyring.NewAESGCMEncryptor(keys, true)), Issuer: origin + "/identity", Audience: "local-api"}
	users := must(identity.NewService(id))
	register := func(name string) (identity.Account, string) {
		password := rand.Text() + "-Aa1!"
		account := must(users.Register(ctx, identity.RegisterRequest{TenantID: tenant, Username: name, Email: name + "@example.org", Password: password}))
		return account, password
	}
	user, password := register("alice")
	admin, adminPassword := register("operator")
	session := must(users.Login(ctx, identity.LoginRequest{TenantID: tenant, Identifier: "operator", Password: adminPassword}))
	denied := errors.New("access denied")
	// Only the local operator's verified session may create the reports client.
	adminSession := func(r *http.Request) (context.Context, error) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			return nil, denied
		}
		_, account, err := users.VerifySession(r.Context(), token)
		if err != nil || account.TenantID != tenant || account.ID != admin.ID {
			return nil, denied
		}
		resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: account.ID}, tenant, true
		})
		return resolver.Bind(r.Context(), scope.ScopeRef{Kind: "tenant", ID: tenant, TenantID: tenant})
	}
	policy := func(ctx context.Context, a op.Access) error {
		switch a.Action {
		case "admin.access", "client.create", "client.policy":
			b, ok := scope.Current(ctx)
			if ok && b.Principal.ID == admin.ID && (a.Action == "admin.access" || a.Resource == "reports") {
				return nil
			}
		case "grant.consent", "grant.issue", "grant.use":
			if a.ClientID == "reports" && a.Subject == user.ID {
				return nil
			}
		}
		return denied
	}
	cfg := must(providerConfig(origin, tenant, users, id, d, manager, policy))
	server := must(op.New(ctx, cfg))
	mux := http.NewServeMux()
	if err := mount(mux, server, origin, tenant, adminSession); err != nil {
		panic(err)
	}
	// These short-lived local credentials are for the operator's private terminal only.
	fmt.Println("Issuer", cfg.Issuer)
	fmt.Println("Admin session", session.SessionToken)
	fmt.Println("alice password", password)
	srv := http.Server{Addr: "127.0.0.1:18443", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	stop, cancel := signal.NotifyContext(ctx, os.Interrupt)
	defer cancel()
	go func() { <-stop.Done(); srv.Close() }()
	if err := srv.ListenAndServeTLS(os.Args[1], os.Args[2]); err != nil && !errors.Is(err, http.ErrServerClosed) {
		panic(err)
	}
}
