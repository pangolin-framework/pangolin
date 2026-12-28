package portability_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	"github.com/pangolin-framework/pangolin/security/scope"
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
	workflowFS := wfdb.MigrationsFor(d.Engine)
	workflowOld := fstest.MapFS{}
	for _, name := range []string{"4800005_workflow.sql", "4800011_workflow_v051.sql", "4960009_workflow_dynamic.sql"} {
		data, e := fs.ReadFile(workflowFS, name)
		check(e)
		workflowOld[name] = &fstest.MapFile{Data: data}
	}
	mods := []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}, {Module: "workflow", Directory: "workflow"}}
	old, err := migration.New(db, d, migration.JoinFS(map[string]fs.FS{"identity": historical, "workflow": workflowOld}), 0, 5000000)
	check(err)
	check(old.Apply(ctx, mods))
	const v011JSON = `{"name":"legacy","version":1,"first_step":"start","steps":[{"name":"start","kind":"task","activity":"run"}]}`
	exec("INSERT INTO "+d.Table("pangolin_workflow", "definitions")+" (tenant_id,scope_kind,scope_id,workflow_name,version,spec_json,published_by,published_at) VALUES ('t1','tenant','t1','legacy',1,"+d.Placeholder(1)+",'alice',CURRENT_TIMESTAMP)", v011JSON)
	accounts := d.Table("pangolin_identity", "accounts")
	sessions := d.Table("pangolin_identity", "sessions")
	exec("INSERT INTO " + accounts + " (tenant_id,id,unique_scope,username,username_norm,email,email_norm,state,password_hash,totp_secret_enc,pending_totp_secret_enc,revision,created_at,updated_at) VALUES ('t1','u1','t1','Alice','alice','a@b.test','a@b.test','active','','','',7,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)")
	for i, revoked := range []bool{false, true} {
		exec("INSERT INTO "+sessions+" (tenant_id,id,account_id,token_hash,user_agent,account_revision,mfa_verified,revoked,expires_at,created_at,last_seen_at) VALUES ('t1',"+d.Placeholder(1)+",'u1',"+d.Placeholder(2)+",'test',7,"+d.Placeholders(3, 2)+",CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", fmt.Sprint(i), "hash"+fmt.Sprint(i), true, revoked)
	}
	mods = append(mods, migration.ModuleMigrations{Module: "wa", Directory: "wa"}, migration.ModuleMigrations{Module: "scim", Directory: "scim"})
	current, err := migration.New(db, d, migration.JoinFS(map[string]fs.FS{"identity": identity, "workflow": workflowFS, "wa": wadb.MigrationsFor(d.Engine), "scim": scimdb.MigrationsFor(d.Engine)}), 4970006, 5000000)
	check(err)
	if err := current.CheckModulesCompatibility(ctx, mods); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("missing migrations: %v", err)
	}
	check(current.Apply(ctx, mods))
	check(current.Apply(ctx, mods))
	check(current.CheckModulesCompatibility(ctx, mods))
	for i, wantRevoked := range []bool{false, true} {
		var mfa, revoked bool
		auths := d.Table("pangolin_identity", "session_authentications")
		var revision, methods int
		check(db.QueryRowContext(ctx, "SELECT s.mfa_verified,(SELECT COUNT(*) FROM "+auths+" x WHERE x.tenant_id=s.tenant_id AND x.session_id=s.id),s.revoked,s.account_revision FROM "+sessions+" s JOIN "+accounts+" a ON s.account_id=a.id AND s.tenant_id=a.tenant_id WHERE a.username='Alice' AND s.id="+d.Placeholder(1), fmt.Sprint(i)).Scan(&mfa, &methods, &revoked, &revision))
		if !mfa || methods != 0 || revoked != wantRevoked || revision != 7 {
			t.Fatalf("session %d: mfa=%t methods=%d revoked=%t revision=%d", i, mfa, methods, revoked, revision)
		}
	}
	wf, e := wfdb.NewStore(db, d)
	check(e)
	bound, e := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}).Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	check(e)
	oldGraph, ok, e := wf.GetDefinition(bound, "legacy", 1)
	check(e)
	if !ok || len(oldGraph.Steps) != 1 || oldGraph.Steps[0].Activity != "run" {
		t.Fatal("lost v0.11.1 definition")
	}
	graph, ok, e := wf.GetLatestConditionalDefinition(bound, "legacy")
	check(e)
	if !ok || len(graph.Steps) != 1 || graph.Steps[0].StepSpec != oldGraph.Steps[0] || len(graph.Steps[0].Cases) != 0 {
		t.Fatal("changed v0.11.1 definition")
	}
	checksums := d.Table("pangolin", "migration_checksums")
	exec("UPDATE "+checksums+" SET sha256="+d.Placeholder(1)+" WHERE version_id=4930002", strings.Repeat("0", 64))
	if err := current.Apply(ctx, mods); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("changed historical checksum accepted: %v", err)
	}
}
