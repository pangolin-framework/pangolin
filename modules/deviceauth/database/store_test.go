package database

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func openTestStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "deviceauth_store.db"),
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"deviceauth": MigrationsFor(dbport.EngineSQLite),
	}), 4600001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "deviceauth", Directory: "deviceauth"}}); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	return store, res.Pool()
}

func genPub(t *testing.T) (ed25519.PublicKey, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, deviceauth.PublicKeyFingerprint(pub)
}

func TestMigrationsForAllEnginesNewStoreAndBoolParam(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(MigrationsFor(eng), ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
	if _, err := NewStore(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("NewStore(nil) = %v, want ErrInvalid", err)
	}

	pg := dbport.Dialect{Engine: dbport.EnginePostgres}
	if boolParam(pg, true) != true || boolParam(pg, false) != false {
		t.Fatalf("boolParam postgres unexpected")
	}
	sq := dbport.Dialect{Engine: dbport.EngineSQLite}
	if boolParam(sq, true) != 1 || boolParam(sq, false) != 0 {
		t.Fatalf("boolParam sqlite unexpected")
	}
	my := dbport.Dialect{Engine: dbport.EngineMySQL}
	if boolParam(my, true) != 1 || boolParam(my, false) != 0 {
		t.Fatalf("boolParam mysql unexpected")
	}
}

func TestStoreRegistrationDeviceChallengeAndNonceFlows(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	t2 := scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}

	pub1, fp1 := genPub(t)
	pub2, fp2 := genPub(t)

	// Missing lookups return ErrNotFound.
	if _, err := store.GetRegistration(ctx, "missing"); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("GetRegistration missing = %v, want ErrNotFound", err)
	}
	if _, err := store.GetDevice(ctx, "missing"); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("GetDevice missing = %v, want ErrNotFound", err)
	}
	if _, err := store.ConsumeChallenge(ctx, "missing", now); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("ConsumeChallenge missing = %v, want ErrNotFound", err)
	}

	// Create and get registration; duplicate ID fails.
	reg1 := deviceauth.Registration{
		ID:          "dreg_1",
		TenantID:    "t1",
		DeviceName:  "laptop-1",
		PublicKey:   pub1,
		Fingerprint: fp1,
		ConfirmCode: "ABCD-2345",
		ApprovalURL: "https://auth.local/approve?registration_id=dreg_1",
		Status:      "pending",
		ExpiresAt:   now.Add(10 * time.Minute),
		CreatedAt:   now,
	}
	if err := store.CreateRegistration(ctx, reg1); err != nil {
		t.Fatalf("CreateRegistration: %v", err)
	}
	if err := store.CreateRegistration(ctx, reg1); err == nil {
		t.Fatalf("duplicate CreateRegistration succeeded, want error")
	}
	gotReg, err := store.GetRegistration(ctx, reg1.ID)
	if err != nil || gotReg.ID != reg1.ID || gotReg.Fingerprint != fp1 || gotReg.Status != "pending" {
		t.Fatalf("GetRegistration = (%+v, %v)", gotReg, err)
	}

	// Reject a second registration.
	regRej := reg1
	regRej.ID = "dreg_rej"
	if err := store.CreateRegistration(ctx, regRej); err != nil {
		t.Fatal(err)
	}
	if err := store.RejectRegistration(ctx, regRej.ID); err != nil {
		t.Fatalf("RejectRegistration: %v", err)
	}
	gotRej, err := store.GetRegistration(ctx, regRej.ID)
	if err != nil || gotRej.Status != "rejected" {
		t.Fatalf("rejected registration = (%+v, %v)", gotRej, err)
	}
	// Approving a rejected registration returns ErrInvalid.
	dev1 := deviceauth.Device{
		ID:          "dev_1",
		Scope:       t1,
		Owner:       alice,
		Name:        "laptop-1",
		PublicKey:   pub1,
		Fingerprint: fp1,
		Revoked:     false,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := store.ApproveRegistration(ctx, regRej.ID, dev1); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("ApproveRegistration rejected = %v, want ErrInvalid", err)
	}

	// Approve reg1 atomically creates dev1 and marks reg1 approved.
	if err := store.ApproveRegistration(ctx, reg1.ID, dev1); err != nil {
		t.Fatalf("ApproveRegistration reg1: %v", err)
	}
	gotReg1, err := store.GetRegistration(ctx, reg1.ID)
	if err != nil || gotReg1.Status != "approved" || gotReg1.DeviceID != dev1.ID {
		t.Fatalf("approved reg1 = (%+v, %v)", gotReg1, err)
	}
	// Approving an already approved registration fails with ErrInvalid.
	if err := store.ApproveRegistration(ctx, reg1.ID, dev1); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("double ApproveRegistration = %v, want ErrInvalid", err)
	}

	// Approving a pending registration with a conflicting device ID rolls back the tx.
	regConflict := reg1
	regConflict.ID = "dreg_conflict"
	if err := store.CreateRegistration(ctx, regConflict); err != nil {
		t.Fatal(err)
	}
	if err := store.ApproveRegistration(ctx, regConflict.ID, dev1); err == nil {
		t.Fatalf("ApproveRegistration with duplicate device ID succeeded, want error")
	}
	stillPending, err := store.GetRegistration(ctx, regConflict.ID)
	if err != nil || stillPending.Status != "pending" {
		t.Fatalf("rolled-back registration status = %q, want pending", stillPending.Status)
	}

	// Create a second device for alice in t1, and one for bob in t1, to verify ListDevices filtering & ordering.
	reg2 := reg1
	reg2.ID = "dreg_2"
	if err := store.CreateRegistration(ctx, reg2); err != nil {
		t.Fatal(err)
	}
	dev2 := deviceauth.Device{
		ID:          "dev_2",
		Scope:       t1,
		Owner:       alice,
		Name:        "desktop-2",
		PublicKey:   pub2,
		Fingerprint: fp2,
		CreatedAt:   now.Add(time.Minute),
		UpdatedAt:   now.Add(time.Minute),
	}
	if err := store.ApproveRegistration(ctx, reg2.ID, dev2); err != nil {
		t.Fatal(err)
	}
	regBob := reg1
	regBob.ID = "dreg_bob"
	if err := store.CreateRegistration(ctx, regBob); err != nil {
		t.Fatal(err)
	}
	devBob := deviceauth.Device{
		ID:          "dev_bob",
		Scope:       t1,
		Owner:       bob,
		Name:        "bob-dev",
		PublicKey:   pub1,
		Fingerprint: fp1,
		CreatedAt:   now.Add(2 * time.Minute),
		UpdatedAt:   now.Add(2 * time.Minute),
	}
	if err := store.ApproveRegistration(ctx, regBob.ID, devBob); err != nil {
		t.Fatal(err)
	}

	aliceDevs, err := store.ListDevices(ctx, t1, alice)
	if err != nil || len(aliceDevs) != 2 || aliceDevs[0].ID != "dev_2" || aliceDevs[1].ID != "dev_1" {
		t.Fatalf("ListDevices alice = (%+v, %v)", aliceDevs, err)
	}
	emptyDevs, err := store.ListDevices(ctx, t2, alice)
	if err != nil || len(emptyDevs) != 0 {
		t.Fatalf("ListDevices t2 = (%+v, %v)", emptyDevs, err)
	}

	// RotateDeviceKey updates public key and fingerprint with CAS.
	rotated, err := store.RotateDeviceKey(ctx, dev1.ID, fp1, pub2, fp2, now.Add(5*time.Minute))
	if err != nil || rotated.Fingerprint != fp2 {
		t.Fatalf("RotateDeviceKey = (%+v, %v)", rotated, err)
	}
	if _, err := store.RotateDeviceKey(ctx, dev1.ID, fp1, pub1, fp1, now.Add(6*time.Minute)); !errors.Is(err, deviceauth.ErrConflict) {
		t.Fatalf("RotateDeviceKey stale fp = %v, want ErrConflict", err)
	}
	if _, err := store.RotateDeviceKey(ctx, "missing", fp1, pub2, fp2, now); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("RotateDeviceKey missing = %v, want ErrNotFound", err)
	}

	// Challenge creation & single-use consumption (happy path, replay, expiry).
	chValid := deviceauth.Challenge{
		ID:        "dch_1",
		DeviceID:  dev1.ID,
		Nonce:     "nonce-1",
		ExpiresAt: now.Add(2 * time.Minute),
	}
	if err := store.CreateChallenge(ctx, chValid); err != nil {
		t.Fatalf("CreateChallenge: %v", err)
	}
	// FK violation for unknown device.
	if err := store.CreateChallenge(ctx, deviceauth.Challenge{
		ID: "dch_bad_fk", DeviceID: "unknown-dev", Nonce: "n", ExpiresAt: now.Add(time.Minute),
	}); err == nil {
		t.Fatalf("CreateChallenge unknown device succeeded, want FK error")
	}
	consumed, err := store.ConsumeChallenge(ctx, chValid.ID, now)
	if err != nil || !consumed.Used || consumed.DeviceID != dev1.ID {
		t.Fatalf("ConsumeChallenge = (%+v, %v)", consumed, err)
	}
	// Replaying consumed challenge returns ErrReplayDetected.
	if _, err := store.ConsumeChallenge(ctx, chValid.ID, now); !errors.Is(err, deviceauth.ErrReplayDetected) {
		t.Fatalf("replay ConsumeChallenge = %v, want ErrReplayDetected", err)
	}
	// Expired challenge returns ErrExpired.
	chExpired := deviceauth.Challenge{
		ID:        "dch_exp",
		DeviceID:  dev1.ID,
		Nonce:     "nonce-exp",
		ExpiresAt: now.Add(-time.Second),
	}
	if err := store.CreateChallenge(ctx, chExpired); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ConsumeChallenge(ctx, chExpired.ID, now); !errors.Is(err, deviceauth.ErrExpired) {
		t.Fatalf("expired ConsumeChallenge = %v, want ErrExpired", err)
	}

	// Request nonce replay guard.
	fresh, err := store.RecordRequestNonce(ctx, dev1.ID, "req-nonce-1", now.Add(5*time.Minute))
	if err != nil || !fresh {
		t.Fatalf("first RecordRequestNonce = (%v, %v), want (true, nil)", fresh, err)
	}
	fresh2, err := store.RecordRequestNonce(ctx, dev1.ID, "req-nonce-1", now.Add(5*time.Minute))
	if err != nil || fresh2 {
		t.Fatalf("replay RecordRequestNonce = (%v, %v), want (false, nil)", fresh2, err)
	}
	fresh3, err := store.RecordRequestNonce(ctx, dev1.ID, "req-nonce-2", now.Add(5*time.Minute))
	if err != nil || !fresh3 {
		t.Fatalf("distinct RecordRequestNonce = (%v, %v), want (true, nil)", fresh3, err)
	}
	// FK error on unknown device.
	if _, err := store.RecordRequestNonce(ctx, "unknown-dev", "n", now.Add(time.Minute)); err == nil {
		t.Fatalf("RecordRequestNonce unknown device succeeded, want error")
	}

	// RevokeDevice: missing -> ErrNotFound, wrong scope -> ErrNotFound, right scope -> revokes.
	if err := store.RevokeDevice(ctx, t1, "missing", now); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("RevokeDevice missing = %v, want ErrNotFound", err)
	}
	if err := store.RevokeDevice(ctx, t2, dev1.ID, now); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("RevokeDevice wrong scope = %v, want ErrNotFound", err)
	}
	if err := store.RevokeDevice(ctx, t1, dev1.ID, now.Add(10*time.Minute)); err != nil {
		t.Fatalf("RevokeDevice t1: %v", err)
	}
	revDev, err := store.GetDevice(ctx, dev1.ID)
	if err != nil || !revDev.Revoked {
		t.Fatalf("revoked device = (%+v, %v)", revDev, err)
	}
	// Rotating revoked device returns ErrRevoked.
	if _, err := store.RotateDeviceKey(ctx, dev1.ID, fp2, pub1, fp1, now); !errors.Is(err, deviceauth.ErrRevoked) {
		t.Fatalf("RotateDeviceKey revoked = %v, want ErrRevoked", err)
	}
}

func TestStoreCorruptRowsAndClosedDBErrorBranches(t *testing.T) {
	ctx := context.Background()
	store, db := openTestStore(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	pub, fp := genPub(t)

	// Corrupt registration fields to exercise GetRegistration decode/parse error paths.
	reg := deviceauth.Registration{
		ID:          "dreg_corrupt",
		TenantID:    "t1",
		DeviceName:  "dev",
		PublicKey:   pub,
		Fingerprint: fp,
		ApprovalURL: "https://auth.local/a",
		Status:      "pending",
		ExpiresAt:   now.Add(time.Hour),
		CreatedAt:   now,
	}
	if err := store.CreateRegistration(ctx, reg); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		col string
		val string
	}{
		{"public_key_b64", "!!!bad-base64!!!"},
		{"expires_at", "not-a-timestamp"},
		{"created_at", "not-a-timestamp"},
	} {
		// Restore valid row, corrupt single column, assert error.
		_, _ = db.ExecContext(ctx, "DELETE FROM "+store.regTable()+" WHERE id = ?", reg.ID)
		if err := store.CreateRegistration(ctx, reg); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE "+store.regTable()+" SET "+tc.col+" = ? WHERE id = ?", tc.val, reg.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetRegistration(ctx, reg.ID); err == nil || errors.Is(err, deviceauth.ErrNotFound) {
			t.Fatalf("GetRegistration corrupt %s = %v, want decode/parse error", tc.col, err)
		}
	}

	// Corrupt device fields to exercise scanDevice and ListDevices error paths.
	_, _ = db.ExecContext(ctx, "DELETE FROM "+store.regTable()+" WHERE id = ?", reg.ID)
	if err := store.CreateRegistration(ctx, reg); err != nil {
		t.Fatal(err)
	}
	dev := deviceauth.Device{
		ID:          "dev_corrupt",
		Scope:       t1,
		Owner:       alice,
		Name:        "dev",
		PublicKey:   pub,
		Fingerprint: fp,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := store.ApproveRegistration(ctx, reg.ID, dev); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		col string
		val string
	}{
		{"public_key_b64", "!!!bad-base64!!!"},
		{"created_at", "not-a-timestamp"},
		{"updated_at", "not-a-timestamp"},
	} {
		// Reset device row via SQL and corrupt one field.
		_, _ = db.ExecContext(ctx, "UPDATE "+store.devTable()+" SET public_key_b64 = 'AAAA', created_at = ?, updated_at = ? WHERE id = ?",
			dbport.TimestampParam(store.Dialect, now), dbport.TimestampParam(store.Dialect, now), dev.ID)
		if _, err := db.ExecContext(ctx, "UPDATE "+store.devTable()+" SET "+tc.col+" = ? WHERE id = ?", tc.val, dev.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetDevice(ctx, dev.ID); err == nil || errors.Is(err, deviceauth.ErrNotFound) {
			t.Fatalf("GetDevice corrupt %s = %v, want error", tc.col, err)
		}
		if i == 0 {
			if _, err := store.ListDevices(ctx, t1, alice); err == nil {
				t.Fatalf("ListDevices corrupt row succeeded, want error")
			}
		}
	}

	// Corrupt challenge expires_at to hit ParseTimestamp error in ConsumeChallenge.
	ch := deviceauth.Challenge{
		ID:        "dch_corrupt",
		DeviceID:  dev.ID,
		Nonce:     "nonce",
		ExpiresAt: now.Add(time.Minute),
	}
	if err := store.CreateChallenge(ctx, ch); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE "+store.chTable()+" SET expires_at = 'not-a-timestamp' WHERE id = ?", ch.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ConsumeChallenge(ctx, ch.ID, now); err == nil {
		t.Fatalf("ConsumeChallenge corrupt expires_at succeeded, want error")
	}

	// Closed DB exercises error branches across every Store method.
	_ = db.Close()
	if _, err := store.GetRegistration(ctx, "any"); err == nil || errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("GetRegistration closed DB = %v", err)
	}
	if err := store.ApproveRegistration(ctx, "any", dev); err == nil {
		t.Fatalf("ApproveRegistration closed DB succeeded")
	}
	if err := store.RejectRegistration(ctx, "any"); err == nil {
		t.Fatalf("RejectRegistration closed DB succeeded")
	}
	if _, err := store.GetDevice(ctx, "any"); err == nil || errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("GetDevice closed DB = %v", err)
	}
	if _, err := store.ListDevices(ctx, t1, alice); err == nil {
		t.Fatalf("ListDevices closed DB succeeded")
	}
	if _, err := store.RotateDeviceKey(ctx, "any", fp, pub, fp, now); err == nil {
		t.Fatalf("RotateDeviceKey closed DB succeeded")
	}
	if err := store.RevokeDevice(ctx, t1, "any", now); err == nil {
		t.Fatalf("RevokeDevice closed DB succeeded")
	}
	if _, err := store.ConsumeChallenge(ctx, "any", now); err == nil {
		t.Fatalf("ConsumeChallenge closed DB succeeded")
	}
	if _, err := store.RecordRequestNonce(ctx, "any", "n", now); err == nil {
		t.Fatalf("RecordRequestNonce closed DB succeeded")
	}
}
