package database_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pkdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestPubKeyAuthStoreUOWCommitRollbackAndRevokeMeta(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)

	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "pk_uow.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"pubkeyauth": pkdb.MigrationsFor(d.Engine),
	}), 4910003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "pubkeyauth", Directory: "pubkeyauth"}}); err != nil {
		t.Fatal(err)
	}
	st, err := pkdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}

	sc := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	owner := scope.PrincipalRef{Kind: "user", ID: "alice"}
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return owner, "t1", true
	}, uowTenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	uowCtx, err := reg.Bind(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	pub1, _, _ := ed25519.GenerateKey(rand.Reader)
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	pub3, _, _ := ed25519.GenerateKey(rand.Reader)
	pub4, _, _ := ed25519.GenerateKey(rand.Reader)

	// 1. ReadOnly UOW rejects multi-statement & direct writes without deadlocking MaxOpen:1.
	err = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		if _, err := st.ListKeys(txCtx, sc, owner); err != nil {
			t.Fatalf("ListKeys in ReadOnly UOW: %v", err)
		}
		if err := st.ApproveEnrollmentImmediate(txCtx, "missing", pubkeyauth.Key{}); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("ApproveEnrollmentImmediate in ReadOnly UOW = %v, want ErrReadOnly", err)
		}
		if err := st.CompleteEnrollmentConfirmation(txCtx, "missing", pubkeyauth.Key{}); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("CompleteEnrollmentConfirmation in ReadOnly UOW = %v, want ErrReadOnly", err)
		}
		if _, err := st.RecordFailedConfirmAttempt(txCtx, "missing", 3); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("RecordFailedConfirmAttempt in ReadOnly UOW = %v, want ErrReadOnly", err)
		}
		if _, err := st.ConsumeChallenge(txCtx, "k", "fp", "n", now); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("ConsumeChallenge in ReadOnly UOW = %v, want ErrReadOnly", err)
		}
		return nil
	})
	if err != nil && !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatalf("ReadOnly UOW err = %v", err)
	}

	// 2. ReadWrite UOW exercises ALL store operations on MaxOpen:1 and commits atomically.
	err = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		// Immediate enrollment path inside UOW.
		e1 := pubkeyauth.Enrollment{
			Handle:      "h-imm",
			TenantID:    "t1",
			PublicKey:   pub1,
			Fingerprint: pubkeyauth.PublicKeyFingerprint(pub1),
			Hostname:    "host-imm",
			Label:       "imm",
			LoginURL:    "https://app/approve?handle=h-imm",
			Status:      pubkeyauth.StatusPending,
			ExpiresAt:   now.Add(time.Hour),
			CreatedAt:   now,
		}
		if err := st.CreateEnrollment(txCtx, e1); err != nil {
			return err
		}
		if _, err := st.GetEnrollment(txCtx, e1.Handle); err != nil {
			return err
		}
		k1 := pubkeyauth.Key{
			ID:          "k-imm",
			Scope:       sc,
			Owner:       owner,
			Hostname:    "host-imm",
			Label:       "imm",
			PublicKey:   pub1,
			Fingerprint: e1.Fingerprint,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := st.ApproveEnrollmentImmediate(txCtx, e1.Handle, k1); err != nil {
			return err
		}

		// Two-step confirmation path + failed attempt inside UOW.
		e2 := pubkeyauth.Enrollment{
			Handle:      "h-conf",
			TenantID:    "t1",
			PublicKey:   pub2,
			Fingerprint: pubkeyauth.PublicKeyFingerprint(pub2),
			Hostname:    "host-conf",
			Label:       "conf",
			LoginURL:    "https://app/approve?handle=h-conf",
			Status:      pubkeyauth.StatusPending,
			ExpiresAt:   now.Add(time.Hour),
			CreatedAt:   now,
		}
		if err := st.CreateEnrollment(txCtx, e2); err != nil {
			return err
		}
		if err := st.MarkEnrollmentAwaitingConfirmation(txCtx, e2.Handle, sc, owner, "conf", "codehash", now.Add(time.Hour)); err != nil {
			return err
		}
		left, err := st.RecordFailedConfirmAttempt(txCtx, e2.Handle, 3)
		if err != nil || left != 2 {
			t.Fatalf("RecordFailedConfirmAttempt in UOW = (%d, %v)", left, err)
		}
		k2 := pubkeyauth.Key{
			ID:          "k-conf",
			Scope:       sc,
			Owner:       owner,
			Hostname:    "host-conf",
			Label:       "conf",
			PublicKey:   pub2,
			Fingerprint: e2.Fingerprint,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := st.CompleteEnrollmentConfirmation(txCtx, e2.Handle, k2); err != nil {
			return err
		}

		// Rejection path inside UOW.
		e3 := pubkeyauth.Enrollment{
			Handle:      "h-rej",
			TenantID:    "t1",
			PublicKey:   pub3,
			Fingerprint: pubkeyauth.PublicKeyFingerprint(pub3),
			Hostname:    "host-rej",
			LoginURL:    "https://app/approve?handle=h-rej",
			Status:      pubkeyauth.StatusPending,
			ExpiresAt:   now.Add(time.Hour),
			CreatedAt:   now,
		}
		if err := st.CreateEnrollment(txCtx, e3); err != nil {
			return err
		}
		if err := st.RejectEnrollment(txCtx, e3.Handle); err != nil {
			return err
		}

		// Key ops + challenge + rotation proof + revoke with reason inside UOW.
		if err := st.CreateChallenge(txCtx, pubkeyauth.Challenge{
			KeyID: k1.ID, Challenge: "nonce-uow", ExpiresAt: now.Add(time.Minute),
		}); err != nil {
			return err
		}
		if _, err := st.ConsumeChallenge(txCtx, k1.ID, k1.Fingerprint, "nonce-uow", now); err != nil {
			return err
		}
		if _, err := st.RecordRotationProof(txCtx, k1.ID, "proof-uow", now); err != nil {
			return err
		}
		if _, err := st.RotateKey(txCtx, k1.ID, k1.Fingerprint, pub4, pubkeyauth.PublicKeyFingerprint(pub4), now); err != nil {
			return err
		}
		if err := st.RevokeKeyWithReason(txCtx, sc, k2.ID, "compromised", now); err != nil {
			return err
		}
		if _, err := st.PruneExpiredChallenges(txCtx, now.Add(2*time.Hour)); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ReadWrite UOW commit failed: %v", err)
	}

	gotK2, err := st.GetKey(ctx, "k-conf")
	if err != nil || !gotK2.Revoked || gotK2.RevokedAt == nil || gotK2.RevokeReason != "compromised" {
		t.Fatalf("GetKey after UOW commit = (%+v, %v)", gotK2, err)
	}

	// 3. Rollback inside UOW discards CreateKey.
	rollbackSentinel := errors.New("rollback key")
	err = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		if err := st.CreateKey(txCtx, pubkeyauth.Key{
			ID: "k-rolledback", Scope: sc, Owner: owner, PublicKey: pub3,
			Fingerprint: pubkeyauth.PublicKeyFingerprint(pub3), CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		return rollbackSentinel
	})
	if !errors.Is(err, rollbackSentinel) {
		t.Fatalf("rollback UOW err = %v", err)
	}
	if _, err := st.GetKey(ctx, "k-rolledback"); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("rolled-back key should not exist, got %v", err)
	}

	// 4. Pre-revoked CreateKey covers insertKeyArgs RevokedAt branch; canceled context covers resolveExec error paths across methods.
	revAt := now.Add(time.Minute)
	if err := st.CreateKey(ctx, pubkeyauth.Key{
		ID: "k-prerev", Scope: sc, Owner: owner, PublicKey: pub3,
		Fingerprint: pubkeyauth.PublicKeyFingerprint(pub3),
		Revoked:     true, RevokedAt: &revAt, RevokeReason: "pre-revoked",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateKey pre-revoked: %v", err)
	}
	gotPre, err := st.GetKey(ctx, "k-prerev")
	if err != nil || !gotPre.Revoked || gotPre.RevokedAt == nil || gotPre.RevokeReason != "pre-revoked" {
		t.Fatalf("GetKey(k-prerev) = (%+v, %v)", gotPre, err)
	}

	cCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := st.CreateEnrollment(cCtx, pubkeyauth.Enrollment{Handle: "c"}); err == nil {
		t.Fatal("CreateEnrollment canceled must fail")
	}
	if _, err := st.GetEnrollment(cCtx, "c"); err == nil {
		t.Fatal("GetEnrollment canceled must fail")
	}
	if err := st.ApproveEnrollmentImmediate(cCtx, "c", pubkeyauth.Key{}); err == nil {
		t.Fatal("ApproveEnrollmentImmediate canceled must fail")
	}
	if err := st.MarkEnrollmentAwaitingConfirmation(cCtx, "c", sc, owner, "", "h", now); err == nil {
		t.Fatal("MarkEnrollmentAwaitingConfirmation canceled must fail")
	}
	if err := st.CompleteEnrollmentConfirmation(cCtx, "c", pubkeyauth.Key{}); err == nil {
		t.Fatal("CompleteEnrollmentConfirmation canceled must fail")
	}
	if _, err := st.RecordFailedConfirmAttempt(cCtx, "c", 3); err == nil {
		t.Fatal("RecordFailedConfirmAttempt canceled must fail")
	}
	if err := st.RejectEnrollment(cCtx, "c"); err == nil {
		t.Fatal("RejectEnrollment canceled must fail")
	}
	if err := st.CreateKey(cCtx, pubkeyauth.Key{ID: "c"}); err == nil {
		t.Fatal("CreateKey canceled must fail")
	}
	if _, err := st.GetKey(cCtx, "c"); err == nil {
		t.Fatal("GetKey canceled must fail")
	}
	if _, err := st.ListKeys(cCtx, sc, owner); err == nil {
		t.Fatal("ListKeys canceled must fail")
	}
	if _, err := st.RotateKey(cCtx, "c", "fp", pub4, "fp2", now); err == nil {
		t.Fatal("RotateKey canceled must fail")
	}
	if err := st.RevokeKeyWithReason(cCtx, sc, "c", "r", now); err == nil {
		t.Fatal("RevokeKeyWithReason canceled must fail")
	}
	if err := st.CreateChallenge(cCtx, pubkeyauth.Challenge{KeyID: "c", Challenge: "n", ExpiresAt: now}); err == nil {
		t.Fatal("CreateChallenge canceled must fail")
	}
	if _, err := st.ConsumeChallenge(cCtx, "c", "fp", "n", now); err == nil {
		t.Fatal("ConsumeChallenge canceled must fail")
	}
	if _, err := st.RecordRotationProof(cCtx, "c", "p", now); err == nil {
		t.Fatal("RecordRotationProof canceled must fail")
	}
	if _, err := st.PruneExpiredChallenges(cCtx, now); err == nil {
		t.Fatal("PruneExpiredChallenges canceled must fail")
	}
	// Canceled context INSIDE active UOW covers resolveExec inUOW ctx.Err() branch.
	_ = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		subC, subCancel := context.WithCancel(txCtx)
		subCancel()
		if _, err := st.GetKey(subC, "k-prerev"); err == nil {
			t.Fatal("GetKey canceled inside UOW must fail")
		}
		// Trigger uowExec.exec error return (duplicate PK insert).
		_ = st.CreateKey(txCtx, pubkeyauth.Key{
			ID: "k-prerev", Scope: sc, Owner: owner, PublicKey: pub3,
			Fingerprint: pubkeyauth.PublicKeyFingerprint(pub3), CreatedAt: now, UpdatedAt: now,
		})
		return errors.New("abort")
	})
}

type uowTenantProv struct{}

func (uowTenantProv) Kinds() []string { return []string{"tenant"} }
func (uowTenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (uowTenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
