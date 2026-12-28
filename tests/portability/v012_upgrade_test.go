package portability_test

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	idb "github.com/pangolin-framework/pangolin/modules/identity/database"
	wadb "github.com/pangolin-framework/pangolin/modules/identity/webauthn/database"
	scimdb "github.com/pangolin-framework/pangolin/modules/scim/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func TestV012UpgradeSQLite(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	runV012Upgrade(t, res.Pool(), dbport.SQLiteDialect)
}

// v0.11.1 shipped these four Identity migrations and no SCIM or WebAuthn tables.
func runV012Upgrade(t *testing.T, db *sql.DB, d dbport.Dialect) {
	t.Helper()
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := db.ExecContext(ctx, q, args...); check(err) }
	identity := idb.MigrationsFor(d.Engine)
	historical := fstest.MapFS{}
	for _, name := range []string{"4400001_identity.sql", "4800027_identity_v051.sql", "4910001_identity_optional_email.sql", "4930002_identity_username_policy.sql"} {
		data, err := fs.ReadFile(identity, name)
		check(err)
		historical[name] = &fstest.MapFile{Data: data}
	}
	mods := []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}
	old, err := migration.New(db, d, migration.JoinFS(map[string]fs.FS{"identity": historical}), 0, 5000000)
	check(err)
	check(old.Apply(ctx, mods))
	accounts := d.Table("pangolin_identity", "accounts")
	sessions := d.Table("pangolin_identity", "sessions")
	exec("INSERT INTO " + accounts + " (tenant_id,id,unique_scope,username,username_norm,email,email_norm,state,password_hash,totp_secret_enc,pending_totp_secret_enc,revision,created_at,updated_at) VALUES ('t1','u1','t1','Alice','alice','a@b.test','a@b.test','active','','','',7,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)")
	for i, revoked := range []bool{false, true} {
		exec("INSERT INTO "+sessions+" (tenant_id,id,account_id,token_hash,user_agent,account_revision,mfa_verified,revoked,expires_at,created_at,last_seen_at) VALUES ('t1',"+d.Placeholder(1)+",'u1',"+d.Placeholder(2)+",'test',7,"+d.Placeholders(3, 2)+",CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", fmt.Sprint(i), "hash"+fmt.Sprint(i), true, revoked)
	}
	mods = append(mods, migration.ModuleMigrations{Module: "wa", Directory: "wa"}, migration.ModuleMigrations{Module: "scim", Directory: "scim"})
	current, err := migration.New(db, d, migration.JoinFS(map[string]fs.FS{"identity": identity, "wa": wadb.MigrationsFor(d.Engine), "scim": scimdb.MigrationsFor(d.Engine)}), 4970006, 5000000)
	check(err)
	if err := current.CheckModulesCompatibility(ctx, mods); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("missing migrations: %v", err)
	}
	check(current.Apply(ctx, mods))
	check(current.Apply(ctx, mods))
	check(current.CheckModulesCompatibility(ctx, mods))
	for i, wantRevoked := range []bool{false, true} {
		var mfa, webAuthn, revoked bool
		var revision int
		check(db.QueryRowContext(ctx, "SELECT s.mfa_verified,s.webauthn_verified,s.revoked,s.account_revision FROM "+sessions+" s JOIN "+accounts+" a ON s.account_id=a.id AND s.tenant_id=a.tenant_id WHERE a.username='Alice' AND s.id="+d.Placeholder(1), fmt.Sprint(i)).Scan(&mfa, &webAuthn, &revoked, &revision))
		if !mfa || webAuthn || revoked != wantRevoked || revision != 7 {
			t.Fatalf("session %d: mfa=%t webauthn=%t revoked=%t revision=%d", i, mfa, webAuthn, revoked, revision)
		}
	}
	checksums := d.Table("pangolin", "migration_checksums")
	exec("UPDATE "+checksums+" SET sha256="+d.Placeholder(1)+" WHERE version_id=4930002", strings.Repeat("0", 64))
	if err := current.Apply(ctx, mods); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("changed historical checksum accepted: %v", err)
	}
}
