package database

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func openTestStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "apikey_store.db"),
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"apikey": MigrationsFor(dbport.EngineSQLite),
	}), 4500001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	return store, res.Pool()
}

func TestMigrationsForAllEnginesAndNewStoreValidation(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(MigrationsFor(eng), ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
	if _, err := NewStore(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("NewStore(nil) = %v, want ErrInvalid", err)
	}
}

func TestStoreCRUDRotateRevokeTouchAndExpiryNotifications(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	t2 := scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}

	// Empty list initially.
	list, err := store.List(ctx, t1)
	if err != nil || len(list) != 0 {
		t.Fatalf("initial List = (%d, %v), want 0", len(list), err)
	}
	// Not found lookups.
	if _, err := store.Get(ctx, t1, "missing"); !errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("Get missing = %v, want ErrNotFound", err)
	}
	if _, err := store.FindBySecretHash(ctx, "no-such-hash"); !errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("FindBySecretHash missing = %v, want ErrNotFound", err)
	}

	// Create key with all optional fields populated (tests optStr/optTS non-empty branches).
	prevExp := now.Add(30 * time.Minute)
	exp1 := now.Add(24 * time.Hour)
	notifiedAt := now.Add(-1 * time.Hour)
	lastUsed := now.Add(-10 * time.Minute)
	k1 := apikey.APIKey{
		ID:               "ak_1",
		Scope:            t1,
		Name:             "key-one",
		Prefix:           "pgak_1111",
		SecretHash:       apikey.HashSecret("secret-1"),
		PrevSecretHash:   apikey.HashSecret("secret-0"),
		PrevExpiresAt:    &prevExp,
		Creator:          scope.PrincipalRef{Kind: "user", ID: "alice"},
		AuthorityMode:    apikey.AuthorityModeIndependentService,
		Permissions:      []string{"books.read", "books.write"},
		ExpiresAt:        &exp1,
		ExpiryNotifiedAt: &notifiedAt,
		LastUsedAt:       &lastUsed,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := store.Create(ctx, k1); err != nil {
		t.Fatalf("Create k1: %v", err)
	}

	// Duplicate secret_hash / primary key fails with conflict error.
	if current, err := store.KeySnapshotCurrent(ctx, t1, k1.ID, k1.SecretHash); err != nil || !current {
		t.Fatalf("live key: %v %v", current, err)
	}
	if current, err := store.KeySnapshotCurrent(ctx, t2, k1.ID, k1.SecretHash); err != nil || current {
		t.Fatalf("wrong tenant: %v %v", current, err)
	}
	if current, err := store.KeySnapshotCurrent(ctx, t1, k1.ID, k1.PrevSecretHash); err != nil || current {
		t.Fatalf("old generation: %v %v", current, err)
	}
	if err := store.Create(ctx, k1); err == nil {
		t.Fatalf("duplicate Create k1 succeeded, want error")
	}

	got1, err := store.Get(ctx, t1, k1.ID)
	if err != nil {
		t.Fatalf("Get k1: %v", err)
	}
	if got1.ID != k1.ID || got1.PrevSecretHash != k1.PrevSecretHash || got1.PrevExpiresAt == nil ||
		got1.ExpiresAt == nil || got1.ExpiryNotifiedAt == nil || got1.LastUsedAt == nil || len(got1.Permissions) != 2 {
		t.Fatalf("Get k1 round-trip mismatch: %+v", got1)
	}
	// Wrong scope returns ErrNotFound.
	if _, err := store.Get(ctx, t2, k1.ID); !errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("Get k1 in wrong scope = %v, want ErrNotFound", err)
	}

	// FindBySecretHash matches both current and previous secret hashes.
	if found, err := store.FindBySecretHash(ctx, k1.SecretHash); err != nil || found.ID != k1.ID {
		t.Fatalf("FindBySecretHash current = (%+v, %v)", found, err)
	}
	if found, err := store.FindBySecretHash(ctx, k1.PrevSecretHash); err != nil || found.ID != k1.ID {
		t.Fatalf("FindBySecretHash prev = (%+v, %v)", found, err)
	}

	// Create minimal keys for List, Rotate, Revoke, and ListExpiringUnnotified filtering.
	expSoon := now.Add(6 * time.Hour)
	expLater := now.Add(12 * time.Hour)
	expFar := now.Add(72 * time.Hour)
	expPast := now.Add(-1 * time.Hour)

	createMinimal := func(id, name, secret string, target scope.ScopeRef, exp *time.Time, created time.Time) {
		t.Helper()
		k := apikey.APIKey{
			ID:            id,
			Scope:         target,
			Name:          name,
			Prefix:        "pgak_" + id,
			SecretHash:    apikey.HashSecret(secret),
			Creator:       scope.PrincipalRef{Kind: "user", ID: "alice"},
			AuthorityMode: apikey.AuthorityModeIndependentService,
			Permissions:   []string{"books.read"},
			ExpiresAt:     exp,
			CreatedAt:     created,
			UpdatedAt:     created,
		}
		if err := store.Create(ctx, k); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}
	createMinimal("ak_soon", "soon", "sec-soon", t1, &expSoon, now.Add(time.Minute))
	createMinimal("ak_later", "later", "sec-later", t1, &expLater, now.Add(2*time.Minute))
	createMinimal("ak_far", "far", "sec-far", t1, &expFar, now.Add(3*time.Minute))
	createMinimal("ak_past", "past", "sec-past", t1, &expPast, now.Add(4*time.Minute))
	createMinimal("ak_noexp", "noexp", "sec-noexp", t1, nil, now.Add(5*time.Minute))
	createMinimal("ak_other", "other-tenant", "sec-other", t2, &expSoon, now.Add(6*time.Minute))

	// List returns only t1 keys ordered by created_at DESC.
	listed, err := store.List(ctx, t1)
	if err != nil || len(listed) != 6 {
		t.Fatalf("List t1 = (%d, %v), want 6", len(listed), err)
	}
	if listed[0].ID != "ak_noexp" || listed[len(listed)-1].ID != "ak_1" {
		t.Fatalf("List order unexpected: first=%s last=%s", listed[0].ID, listed[len(listed)-1].ID)
	}

	// ListExpiringUnnotified returns only active, unnotified keys in (now, cutoff] ordered by expires_at ASC.
	expiring, err := store.ListExpiringUnnotified(ctx, t1, now, now.Add(48*time.Hour))
	if err != nil || len(expiring) != 2 {
		t.Fatalf("ListExpiringUnnotified = (%d, %v), want 2", len(expiring), err)
	}
	if expiring[0].ID != "ak_soon" || expiring[1].ID != "ak_later" {
		t.Fatalf("ListExpiringUnnotified order = [%s, %s]", expiring[0].ID, expiring[1].ID)
	}

	// MarkExpiryNotified excludes ak_soon from subsequent queries.
	markAt := now.Add(5 * time.Minute)
	if err := store.MarkExpiryNotified(ctx, t1, "ak_soon", markAt); err != nil {
		t.Fatalf("MarkExpiryNotified: %v", err)
	}
	expiring2, err := store.ListExpiringUnnotified(ctx, t1, now, now.Add(48*time.Hour))
	if err != nil || len(expiring2) != 1 || expiring2[0].ID != "ak_later" {
		t.Fatalf("ListExpiringUnnotified after mark = (%+v, %v)", expiring2, err)
	}

	// TouchLastUsed persists last_used_at.
	touchAt := now.Add(15 * time.Minute)
	if err := store.TouchLastUsed(ctx, t1, "ak_noexp", touchAt); err != nil {
		t.Fatalf("TouchLastUsed: %v", err)
	}
	touched, err := store.Get(ctx, t1, "ak_noexp")
	if err != nil || touched.LastUsedAt == nil || !touched.LastUsedAt.Equal(touchAt) {
		t.Fatalf("TouchLastUsed did not persist: %+v, err=%v", touched, err)
	}

	// Rotate with grace period, then rotate without grace period.
	graceExp := now.Add(2 * time.Hour)
	rot1, err := store.Rotate(ctx, t1, "ak_noexp", apikey.HashSecret("sec-noexp"), "pgak_rot1", apikey.HashSecret("sec-rot1"), apikey.HashSecret("sec-noexp"), &graceExp, now.Add(20*time.Minute))
	if err != nil || rot1.Prefix != "pgak_rot1" || rot1.PrevSecretHash != apikey.HashSecret("sec-noexp") || rot1.PrevExpiresAt == nil {
		t.Fatalf("Rotate with grace = (%+v, %v)", rot1, err)
	}
	rot2, err := store.Rotate(ctx, t1, "ak_noexp", apikey.HashSecret("sec-rot1"), "pgak_rot2", apikey.HashSecret("sec-rot2"), "", nil, now.Add(25*time.Minute))
	if err != nil || rot2.Prefix != "pgak_rot2" || rot2.PrevSecretHash != "" || rot2.PrevExpiresAt != nil {
		t.Fatalf("Rotate without grace = (%+v, %v)", rot2, err)
	}
	// Rotate missing key returns ErrNotFound.
	if _, err := store.Rotate(ctx, t1, "missing", "exp", "p", "h", "", nil, now); !errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("Rotate missing = %v, want ErrNotFound", err)
	}
	// Rotate with colliding secret_hash triggers DB exec error.
	if _, err := store.Rotate(ctx, t1, "ak_noexp", apikey.HashSecret("sec-rot2"), "pgak_dup", k1.SecretHash, "", nil, now); err == nil {
		t.Fatalf("Rotate duplicate secret_hash succeeded, want error")
	}

	// Revoke missing key returns ErrNotFound.
	if err := store.Revoke(ctx, t1, "missing", now); !errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("Revoke missing = %v, want ErrNotFound", err)
	}
	// Revoke active key clears prev secret & sets revoked_at.
	revAt := now.Add(30 * time.Minute)
	if err := store.Revoke(ctx, t1, "ak_1", revAt); err != nil {
		t.Fatalf("Revoke ak_1: %v", err)
	}
	revKey, err := store.Get(ctx, t1, "ak_1")
	if err != nil || revKey.RevokedAt == nil || revKey.PrevSecretHash != "" || revKey.PrevExpiresAt != nil {
		t.Fatalf("Revoke state mismatch: %+v, err=%v", revKey, err)
	}
	// Rotating an already revoked key returns ErrRevoked.
	if current, err := store.KeySnapshotCurrent(ctx, t1, k1.ID, k1.SecretHash); err != nil || current {
		t.Fatalf("revoked: %v %v", current, err)
	}
	if _, err := store.Rotate(ctx, t1, "ak_1", k1.SecretHash, "pgak_x", apikey.HashSecret("x"), "", nil, now); !errors.Is(err, apikey.ErrRevoked) {
		t.Fatalf("Rotate revoked key = %v, want ErrRevoked", err)
	}
}

func TestStoreScanAndClosedDBErrorBranches(t *testing.T) {
	ctx := context.Background()
	store, db := openTestStore(t)
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	// Insert corrupt timestamp columns one by one to exercise every ParseTimestamp error branch in scanAPIKey.
	badCols := []string{
		"prev_expires_at",
		"expires_at",
		"expiry_notified_at",
		"revoked_at",
		"last_used_at",
		"created_at",
		"updated_at",
	}
	for i, col := range badCols {
		id := "ak_bad_" + col
		k := apikey.APIKey{
			ID:            id,
			Scope:         t1,
			Name:          id,
			Prefix:        "pgak_bad",
			SecretHash:    apikey.HashSecret(id),
			Creator:       scope.PrincipalRef{Kind: "user", ID: "alice"},
			AuthorityMode: apikey.AuthorityModeIndependentService,
			Permissions:   []string{"books.read"},
			CreatedAt:     now.Add(time.Duration(i) * time.Second),
			UpdatedAt:     now.Add(time.Duration(i) * time.Second),
		}
		if err := store.Create(ctx, k); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE "+store.table()+" SET "+col+" = 'not-a-timestamp' WHERE id = ?", id); err != nil {
			t.Fatalf("corrupt %s: %v", col, err)
		}
		if _, err := store.Get(ctx, t1, id); err == nil || errors.Is(err, apikey.ErrNotFound) {
			t.Fatalf("Get with corrupt %s = %v, want parse error", col, err)
		}
		// Clean up row before testing List / ListExpiringUnnotified scan error on next iteration.
		if i == 0 {
			if _, err := store.List(ctx, t1); err == nil {
				t.Fatalf("List with corrupt row succeeded, want parse error")
			}
		}
		if _, err := db.ExecContext(ctx, "DELETE FROM "+store.table()+" WHERE id = ?", id); err != nil {
			t.Fatal(err)
		}
	}

	// Corrupt row returned by ListExpiringUnnotified hits rows.Next() scan error branch.
	exp := now.Add(time.Hour)
	kBadExp := apikey.APIKey{
		ID:            "ak_bad_exp_list",
		Scope:         t1,
		Name:          "bad-exp",
		Prefix:        "pgak_b",
		SecretHash:    apikey.HashSecret("bad-exp"),
		Creator:       scope.PrincipalRef{Kind: "user", ID: "alice"},
		AuthorityMode: apikey.AuthorityModeIndependentService,
		Permissions:   []string{"books.read"},
		ExpiresAt:     &exp,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := store.Create(ctx, kBadExp); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE "+store.table()+" SET created_at = 'bad-ts' WHERE id = ?", kBadExp.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ListExpiringUnnotified(ctx, t1, now, now.Add(2*time.Hour)); err == nil {
		t.Fatalf("ListExpiringUnnotified with corrupt row succeeded, want error")
	}

	// Closed DB exercises query/exec error paths across every Store method.
	_ = db.Close()
	if _, err := store.Get(ctx, t1, "any"); err == nil || errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("Get on closed DB = %v, want DB error", err)
	}
	if _, err := store.List(ctx, t1); err == nil {
		t.Fatalf("List on closed DB succeeded")
	}
	if _, err := store.Rotate(ctx, t1, "any", "exp", "p", "h", "", nil, now); err == nil {
		t.Fatalf("Rotate on closed DB succeeded")
	}
	if err := store.Revoke(ctx, t1, "any", now); err == nil {
		t.Fatalf("Revoke on closed DB succeeded")
	}
	if err := store.TouchLastUsed(ctx, t1, "any", now); err == nil {
		t.Fatalf("TouchLastUsed on closed DB succeeded")
	}
	if _, err := store.ListExpiringUnnotified(ctx, t1, now, now.Add(time.Hour)); err == nil {
		t.Fatalf("ListExpiringUnnotified on closed DB succeeded")
	}
	if err := store.MarkExpiryNotified(ctx, t1, "any", now); err == nil {
		t.Fatalf("MarkExpiryNotified on closed DB succeeded")
	}
}
