package database

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// zeroAffectedKeyUpdateExec simulates MySQL clientFoundRows=false where an
// UPDATE on pangolin_pubkeyauth_keys with an identical last_used_at timestamp
// reports 0 affected rows while still matching/locking the active row.
type zeroAffectedKeyUpdateExec struct {
	queryExec
}

func (z zeroAffectedKeyUpdateExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	n, err := z.queryExec.exec(ctx, query, args...)
	if err != nil {
		return n, err
	}
	if strings.Contains(query, "SET last_used_at =") {
		return 0, nil
	}
	return n, nil
}

func TestConsumeChallengeClientFoundRowsFalse(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "pk-cfr.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"pk": MigrationsFor(d.Engine),
	}), 4800001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "pk", Directory: "pk"}}); err != nil {
		t.Fatal(err)
	}
	st, err := NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	fp := pubkeyauth.PublicKeyFingerprint(pub)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sc := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	owner := scope.PrincipalRef{Kind: "user", ID: "u1"}
	enr := pubkeyauth.Enrollment{
		Handle: "h-cfr", TenantID: "t1", PublicKey: pub, Fingerprint: fp, Status: pubkeyauth.StatusPending,
		CreatedAt: now, ExpiresAt: now.Add(time.Hour),
	}
	if err := st.CreateEnrollment(ctx, enr); err != nil {
		t.Fatal(err)
	}
	key := pubkeyauth.Key{
		ID: "k-cfr", Scope: sc, Owner: owner, PublicKey: pub, Fingerprint: fp,
		CreatedAt: now, UpdatedAt: now, LastUsedAt: &now,
	}
	if err := st.ApproveEnrollmentImmediate(ctx, enr.Handle, key); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateChallenge(ctx, pubkeyauth.Challenge{
		KeyID: key.ID, Challenge: "n-ok", ExpiresAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateChallenge(ctx, pubkeyauth.Challenge{
		KeyID: key.ID, Challenge: "n-badfp", ExpiresAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	wrapped := zeroAffectedKeyUpdateExec{queryExec: stdExec{db: res.Pool()}}
	// Active key with matching fingerprint MUST succeed even when keyUpdated == 0!
	if ch, err := st.consumeChallengeWith(ctx, wrapped, key.ID, fp, "n-ok", now); err != nil || ch.Challenge != "n-ok" {
		t.Fatalf("active key with clientFoundRows=false failed: ch=%+v err=%v", ch, err)
	}
	// Mismatched fingerprint MUST still fail closed with ErrInvalidSig!
	if _, err := st.consumeChallengeWith(ctx, wrapped, key.ID, "wrong-fp", "n-badfp", now); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatalf("mismatched fingerprint = %v, want ErrInvalidSig", err)
	}
	// Missing key returns ErrNotFound.
	if _, err := st.consumeChallengeWith(ctx, wrapped, "missing", fp, "n-badfp", now); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("missing key = %v, want ErrNotFound", err)
	}
	// Revoked key returns ErrRevoked.
	if err := st.RevokeKey(ctx, sc, key.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.consumeChallengeWith(ctx, wrapped, key.ID, fp, "n-badfp", now); !errors.Is(err, pubkeyauth.ErrRevoked) {
		t.Fatalf("revoked key = %v, want ErrRevoked", err)
	}
}
