package database_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pkdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestStoreDirectPathsAndErrors(t *testing.T) {
	if _, err := pkdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("NewStore(nil) = %v, want ErrInvalid", err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "pkstore.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"pubkeyauth": pkdb.MigrationsFor(d.Engine),
	}), 4900001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "pubkeyauth", Directory: "pubkeyauth"}}); err != nil {
		t.Fatal(err)
	}
	st, err := pkdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}

	// MigrationsFor across all 3 engines + Postgres boolParam coverage.
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(pkdb.MigrationsFor(eng), ".")
		if err != nil || len(entries) != 2 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
	pgSt, _ := pkdb.NewStore(res.Pool(), dbport.PostgresDialect)
	_ = pgSt.RevokeKey(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}, "missing", time.Now())

	now := time.Date(2026, 12, 7, 15, 30, 0, 0, time.UTC)
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	fp := pubkeyauth.PublicKeyFingerprint(pub)
	fp2 := pubkeyauth.PublicKeyFingerprint(pub2)

	// Full enrollment store lifecycle (CreateEnrollment -> GetEnrollment -> ApproveEnrollmentImmediate -> MarkAwaiting -> RecordFailed -> CompleteConfirmation -> Reject).
	sc := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	otherSc := scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}
	owner := scope.PrincipalRef{Kind: "user", ID: "alice"}

	enr1 := pubkeyauth.Enrollment{
		Handle: "h_imm", TenantID: "t1", PublicKey: pub, Fingerprint: fp,
		Hostname: "host1", Label: "lbl1", RegisteredFrom: "127.0.0.1", RegisteredFromTrusted: true,
		LoginURL: "https://app/approve?handle=h_imm", Status: pubkeyauth.StatusPending,
		ExpiresAt: now.Add(10 * time.Minute), CreatedAt: now,
	}
	if err := st.CreateEnrollment(ctx, enr1); err != nil {
		t.Fatal(err)
	}
	gotE1, err := st.GetEnrollment(ctx, enr1.Handle)
	if err != nil || gotE1.Hostname != "host1" || !gotE1.RegisteredFromTrusted {
		t.Fatalf("GetEnrollment: (%+v, %v)", gotE1, err)
	}
	immKey := pubkeyauth.Key{
		ID: "pk_imm", Scope: sc, Owner: owner, Hostname: "host1", Label: "lbl1",
		PublicKey: pub, Fingerprint: fp, RegisteredFrom: "127.0.0.1", RegisteredFromTrusted: true,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.ApproveEnrollmentImmediate(ctx, enr1.Handle, immKey); err != nil {
		t.Fatal(err)
	}
	if err := st.ApproveEnrollmentImmediate(ctx, enr1.Handle, immKey); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("ApproveEnrollmentImmediate twice = %v", err)
	}

	enr2 := pubkeyauth.Enrollment{
		Handle: "h_conf", TenantID: "t1", PublicKey: pub, Fingerprint: fp,
		Hostname: "host2", Label: "lbl2", LoginURL: "https://app/approve?handle=h_conf",
		Status: pubkeyauth.StatusPending, ApprovedScope: &sc, ApprovedOwner: &owner,
		ExpiresAt: now.Add(10 * time.Minute), CreatedAt: now,
	}
	if err := st.CreateEnrollment(ctx, enr2); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkEnrollmentAwaitingConfirmation(ctx, enr2.Handle, sc, owner, "lbl2-ov", pubkeyauth.HashConfirmCode("ABCD-EFGH"), now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkEnrollmentAwaitingConfirmation(ctx, enr2.Handle, sc, owner, "lbl2-ov", "hash", now.Add(5*time.Minute)); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("MarkAwaiting twice = %v", err)
	}
	gotE2, err := st.GetEnrollment(ctx, enr2.Handle)
	if err != nil || gotE2.ApprovedScope == nil || gotE2.ApprovedOwner == nil || gotE2.Status != pubkeyauth.StatusAwaitingConfirmation {
		t.Fatalf("GetEnrollment awaiting: (%+v, %v)", gotE2, err)
	}
	left, err := st.RecordFailedConfirmAttempt(ctx, enr2.Handle, 3)
	if err != nil || left != 2 {
		t.Fatalf("RecordFailedConfirmAttempt = (%d, %v)", left, err)
	}
	confKey := pubkeyauth.Key{
		ID: "pk_conf", Scope: sc, Owner: owner, Hostname: "host2", Label: "lbl2-ov",
		PublicKey: pub, Fingerprint: fp, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CompleteEnrollmentConfirmation(ctx, enr2.Handle, confKey); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteEnrollmentConfirmation(ctx, enr2.Handle, confKey); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("CompleteEnrollmentConfirmation twice = %v", err)
	}

	enr3 := pubkeyauth.Enrollment{
		Handle: "h_rej", TenantID: "t1", PublicKey: pub, Fingerprint: fp,
		Hostname: "host3", LoginURL: "https://app/approve?handle=h_rej",
		Status: pubkeyauth.StatusPending, ExpiresAt: now.Add(10 * time.Minute), CreatedAt: now,
	}
	_ = st.CreateEnrollment(ctx, enr3)
	if err := st.RejectEnrollment(ctx, enr3.Handle); err != nil {
		t.Fatal(err)
	}

	// Challenge create + consume + replay + expired + prune + ListKeys with LastUsedAt.
	chOK := pubkeyauth.Challenge{KeyID: immKey.ID, Challenge: "nonce-ok", ExpiresAt: now.Add(time.Minute)}
	if err := st.CreateChallenge(ctx, chOK); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ConsumeChallenge(ctx, immKey.ID, immKey.Fingerprint, "nonce-ok", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ConsumeChallenge(ctx, immKey.ID, immKey.Fingerprint, "nonce-ok", now); !errors.Is(err, pubkeyauth.ErrReplayDetected) {
		t.Fatalf("replay ConsumeChallenge = %v", err)
	}
	chExp := pubkeyauth.Challenge{KeyID: immKey.ID, Challenge: "nonce-exp", ExpiresAt: now.Add(-time.Second)}
	_ = st.CreateChallenge(ctx, chExp)
	if _, err := st.ConsumeChallenge(ctx, immKey.ID, immKey.Fingerprint, "nonce-exp", now); !errors.Is(err, pubkeyauth.ErrExpired) {
		t.Fatalf("expired ConsumeChallenge = %v", err)
	}
	pruned, err := st.PruneExpiredChallenges(ctx, now)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneExpiredChallenges = (%d, %v)", pruned, err)
	}
	listed, err := st.ListKeys(ctx, sc, owner)
	if err != nil || len(listed) != 2 {
		t.Fatalf("ListKeys = (%d, %v)", len(listed), err)
	}

	// Missing enrollment / key / challenge return ErrNotFound.
	if _, err := st.GetEnrollment(ctx, "missing"); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("GetEnrollment missing = %v", err)
	}
	if _, err := st.GetKey(ctx, "missing"); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("GetKey missing = %v", err)
	}
	if _, err := st.ConsumeChallenge(ctx, "missing", "fp", "nonce", now); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("ConsumeChallenge missing = %v", err)
	}
	if _, err := st.ConsumeChallenge(ctx, immKey.ID, "", "nonce", now); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("ConsumeChallenge empty fp = %v, want ErrInvalid", err)
	}
	if _, err := st.RecordFailedConfirmAttempt(ctx, "missing", 0); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("RecordFailedConfirmAttempt missing = %v", err)
	}
	if err := st.RejectEnrollment(ctx, "missing"); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("RejectEnrollment missing = %v", err)
	}

	// Create key + RotateKey success/conflict/revoked/missing + RevokeKey branches.
	lu := now
	key := pubkeyauth.Key{
		ID:                    "pk_1",
		Scope:                 sc,
		Owner:                 owner,
		Hostname:              "h1",
		Label:                 "l1",
		PublicKey:             pub,
		Fingerprint:           fp,
		RegisteredFrom:        "127.0.0.1",
		RegisteredFromTrusted: true,
		LastUsedAt:            &lu,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	if err := st.CreateKey(ctx, key); err != nil {
		t.Fatal(err)
	}
	if rot, err := st.RotateKey(ctx, key.ID, fp, pub2, fp2, now.Add(time.Second)); err != nil || rot.Fingerprint != fp2 {
		t.Fatalf("RotateKey ok = (%+v, %v)", rot, err)
	}
	if _, err := st.RotateKey(ctx, key.ID, "wrong-fp", pub, fp, now); !errors.Is(err, pubkeyauth.ErrConflict) {
		t.Fatalf("RotateKey wrong fp = %v, want ErrConflict", err)
	}
	if _, err := st.RotateKey(ctx, "missing-key", fp, pub2, fp2, now); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("RotateKey missing = %v, want ErrNotFound", err)
	}
	if err := st.RevokeKey(ctx, otherSc, key.ID, now); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("RevokeKey foreign scope = %v, want ErrNotFound", err)
	}
	if err := st.RevokeKey(ctx, sc, "missing-key", now); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("RevokeKey missing = %v, want ErrNotFound", err)
	}
	if err := st.RevokeKey(ctx, sc, key.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeKey(ctx, sc, key.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RotateKey(ctx, key.ID, fp2, pub, fp, now); !errors.Is(err, pubkeyauth.ErrRevoked) {
		t.Fatalf("RotateKey revoked = %v, want ErrRevoked", err)
	}

	// RecordRotationProof duplicate returns false, nil.
	fresh, err := st.RecordRotationProof(ctx, key.ID, "rot_sig:abc", now.Add(time.Hour))
	if err != nil || !fresh {
		t.Fatalf("RecordRotationProof first = (%v, %v)", fresh, err)
	}
	fresh2, err := st.RecordRotationProof(ctx, key.ID, "rot_sig:abc", now.Add(time.Hour))
	if err != nil || fresh2 {
		t.Fatalf("RecordRotationProof dup = (%v, %v)", fresh2, err)
	}

	// Corrupt enrollment & key scan error branches.
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_pubkeyauth_enrollments SET created_at = 'bad-ts' WHERE handle = ?", enr1.Handle)
	if _, err := st.GetEnrollment(ctx, enr1.Handle); err == nil {
		t.Fatal("expected created_at parse error")
	}
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_pubkeyauth_enrollments SET expires_at = 'bad-ts' WHERE handle = ?", enr1.Handle)
	if _, err := st.GetEnrollment(ctx, enr1.Handle); err == nil {
		t.Fatal("expected expires_at parse error")
	}
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_pubkeyauth_enrollments SET public_key_b64 = '!!!' WHERE handle = ?", enr1.Handle)
	if _, err := st.GetEnrollment(ctx, enr1.Handle); err == nil {
		t.Fatal("expected base64 decode error on corrupted enrollment")
	}
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_pubkeyauth_keys SET updated_at = 'bad-ts' WHERE id = ?", key.ID)
	if _, err := st.GetKey(ctx, key.ID); err == nil {
		t.Fatal("expected updated_at parse error")
	}
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_pubkeyauth_keys SET created_at = 'bad-ts' WHERE id = ?", key.ID)
	if _, err := st.GetKey(ctx, key.ID); err == nil {
		t.Fatal("expected created_at parse error")
	}
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_pubkeyauth_keys SET last_used_at = 'bad-ts' WHERE id = ?", key.ID)
	if _, err := st.GetKey(ctx, key.ID); err == nil {
		t.Fatal("expected last_used_at parse error")
	}
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_pubkeyauth_keys SET public_key_b64 = '!!!' WHERE id = ?", key.ID)
	if _, err := st.GetKey(ctx, key.ID); err == nil {
		t.Fatal("expected base64 decode error on corrupted key")
	}
	if _, err := st.ListKeys(ctx, sc, owner); err == nil {
		t.Fatal("expected ListKeys scan error on corrupted key")
	}
	_, _ = res.Pool().ExecContext(ctx, "INSERT INTO pangolin_pubkeyauth_challenges(key_id, nonce, expires_at, used) VALUES (?, 'bad-ts-ch', 'not-a-ts', 0)", immKey.ID)
	if _, err := st.ConsumeChallenge(ctx, immKey.ID, immKey.Fingerprint, "bad-ts-ch", now); err == nil {
		t.Fatal("expected challenge expires_at parse error")
	}

	// Closed DB propagates errors cleanly across all mutating/querying store methods.
	_ = res.Pool().Close()
	if _, err := st.GetEnrollment(ctx, enr1.Handle); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := st.GetKey(ctx, key.ID); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if err := st.MarkEnrollmentAwaitingConfirmation(ctx, enr1.Handle, sc, owner, "", "h", now); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if err := st.RejectEnrollment(ctx, enr1.Handle); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := st.RotateKey(ctx, key.ID, fp, pub, fp, now); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if err := st.RevokeKey(ctx, sc, key.ID, now); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := st.ListKeys(ctx, sc, owner); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := st.PruneExpiredChallenges(ctx, now); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if err := st.ApproveEnrollmentImmediate(ctx, enr1.Handle, key); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if err := st.CompleteEnrollmentConfirmation(ctx, enr2.Handle, key); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := st.RecordFailedConfirmAttempt(ctx, enr2.Handle, 3); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := st.ConsumeChallenge(ctx, immKey.ID, immKey.Fingerprint, "nonce-ok", now); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := st.RecordRotationProof(ctx, key.ID, "rot_sig:closed", now); err == nil {
		t.Fatal("expected error on closed DB")
	}
}

type pkCaptureConnector struct {
	mu      sync.Mutex
	queries []string
}

func (c *pkCaptureConnector) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c *pkCaptureConnector) Driver() driver.Driver                        { return nil }
func (c *pkCaptureConnector) Prepare(string) (driver.Stmt, error)          { return nil, errors.New("unused") }
func (c *pkCaptureConnector) Close() error                                 { return nil }
func (c *pkCaptureConnector) Begin() (driver.Tx, error)                    { return pkCaptureTx{}, nil }
func (c *pkCaptureConnector) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return pkCaptureTx{}, nil
}
func (c *pkCaptureConnector) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.mu.Lock()
	c.queries = append(c.queries, query)
	c.mu.Unlock()
	return driver.RowsAffected(0), nil
}
func (c *pkCaptureConnector) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.mu.Lock()
	c.queries = append(c.queries, query)
	c.mu.Unlock()
	return pkEmptyRows{}, nil
}

type pkCaptureTx struct{}

func (pkCaptureTx) Commit() error   { return nil }
func (pkCaptureTx) Rollback() error { return nil }

type pkEmptyRows struct{}

func (pkEmptyRows) Columns() []string         { return []string{"id"} }
func (pkEmptyRows) Close() error              { return nil }
func (pkEmptyRows) Next([]driver.Value) error { return io.EOF }

// P0-2: Verify PostgreSQL and MySQL fallback SELECT in ConsumeChallenge uses
// FOR UPDATE locking current read when UPDATE affects 0 rows.
func TestAuditRound1ConsumeChallengeFallbackUsesForUpdate(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for _, d := range []dbport.Dialect{dbport.PostgresDialect, dbport.MySQLDialect} {
		capConn := &pkCaptureConnector{}
		db := sql.OpenDB(capConn)
		st, err := pkdb.NewStore(db, d)
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
		_, err = st.ConsumeChallenge(context.Background(), "k1", "fp1", "nonce1", now)
		db.Close()
		if !errors.Is(err, pubkeyauth.ErrNotFound) {
			t.Fatalf("[%s] ConsumeChallenge = %v, want ErrNotFound", d.Engine, err)
		}
		if len(capConn.queries) < 2 || !strings.Contains(capConn.queries[1], "FOR UPDATE") {
			t.Fatalf("[%s] fallback SELECT MUST use FOR UPDATE, got queries=%q", d.Engine, capConn.queries)
		}
	}
}
