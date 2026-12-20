package database_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

type jwtFixture struct {
	Path     string
	Meta     keyring.KeyMetadata
	Material []byte
}

func localJWTService(t *testing.T, f jwtFixture) *identity.Service {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	res, err := sqlite.Open(sqlite.Config{Path: f.Path, MaxOpen: 2})
	check(err)
	t.Cleanup(func() { res.Pool().Close() })
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"identity": iddb.MigrationsFor(d.Engine)}), 4910001, 5000000)
	check(err)
	check(runner.Apply(t.Context(), []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}))
	store, err := iddb.NewStore(res.Pool(), d)
	check(err)
	k := f.Meta
	ks, err := keyring.NewMemoryStore(keyring.Key{ID: k.ID, Algorithm: k.Algorithm, State: k.State, Purpose: k.Purpose, CreatedAt: k.CreatedAt, Material: keyring.NewSecretBytes(f.Material)})
	check(err)
	kr, err := keyring.NewManager(ks)
	check(err)
	svc, err := identity.NewService(identity.Config{Store: store, KeyRing: kr, Issuer: "local-api", Audience: "business-api", PasswordParams: identity.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1, MinLength: 8}})
	check(err)
	return svc
}

// Run this test with a trusted previous test binary to check upgrades.
// Only the Identity schema and original signing purpose are available.
// The ephemeral test key and bearer credentials stay in anonymous pipes.
func TestStandaloneJWTContinuity(t *testing.T) {
	ctx := t.Context()
	if os.Getenv("PANGOLIN_TEST_JWT_CHILD") == "1" {
		var f jwtFixture
		if json.NewDecoder(os.Stdin).Decode(&f) != nil {
			t.Fatal("fixture")
		}
		svc := localJWTService(t, f)
		if _, err := svc.Register(ctx, identity.RegisterRequest{TenantID: "test", Username: "alex", Email: "alex@example.org", Password: "Testing-123!"}); err != nil {
			t.Fatal(err)
		}
		tokens, err := svc.Login(ctx, identity.LoginRequest{TenantID: "test", Identifier: "alex", Password: "Testing-123!"})
		if err != nil {
			t.Fatal(err)
		}
		if err = json.NewEncoder(os.Stdout).Encode([]string{tokens.AccessToken, tokens.RefreshToken}); err != nil {
			t.Fatal("write fixture")
		}
		return
	}
	path := os.Getenv("PANGOLIN_TEST_JWT_BINARY")
	if path == "" {
		var e error
		path, e = os.Executable()
		if e != nil {
			t.Fatal(e)
		}
	}
	k, e := keyring.GenerateKey(keyring.PurposeJWTSigning, keyring.AlgEd25519, clock.System().Now())
	if e != nil {
		t.Fatal(e)
	}
	f := jwtFixture{filepath.Join(t.TempDir(), "identity.db"), k.Metadata(), k.Material.Bytes()}
	raw, e := json.Marshal(f)
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.CommandContext(ctx, path, "-test.run=^TestStandaloneJWTContinuity$", "-test.timeout=30s")
	cmd.Env = append(os.Environ(), "PANGOLIN_TEST_JWT_CHILD=1")
	cmd.Stdin = bytes.NewReader(raw)
	out, e := cmd.Output()
	if e != nil {
		t.Fatal("standalone issuer failed", e)
	}
	var tokens [2]string
	if json.NewDecoder(bytes.NewReader(out)).Decode(&tokens) != nil {
		t.Fatal("missing credentials")
	}
	svc := localJWTService(t, f)
	p, e := secid.NewPipeline(svc.AccessTokenVerifier())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = p.Authenticate(ctx, tokens[0]); e != nil {
		t.Fatal("existing JWT rejected", e)
	}
	next, e := svc.Refresh(ctx, tokens[1], "")
	if e != nil {
		t.Fatal("existing refresh rejected", e)
	}
	if _, e = p.Authenticate(ctx, next.AccessToken); e != nil {
		t.Fatal("refreshed JWT rejected", e)
	}
	if e = svc.RevokeSession(ctx, "test", next.Account.ID, next.SessionID); e != nil {
		t.Fatal(e)
	}
	for _, jwt := range []string{tokens[0], next.AccessToken} {
		if _, e = p.Authenticate(ctx, jwt); !errors.Is(e, secid.ErrUnauthenticated) {
			t.Fatal("revoked JWT accepted")
		}
	}
}
