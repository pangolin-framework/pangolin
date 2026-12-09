package deviceauth_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	devdb "github.com/pangolin-framework/pangolin/modules/deviceauth/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func FuzzVerifyHTTPRequestSignature(f *testing.F) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(f.TempDir(), "fuzz_dev.db"), MaxOpen: 2})
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = res.Pool().Close() })
	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"deviceauth": devdb.MigrationsFor(dialect.Engine),
	}), 4800030, 5000000)
	if err != nil {
		f.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "deviceauth", Directory: "deviceauth"}}); err != nil {
		f.Fatal(err)
	}
	store, err := devdb.NewStore(res.Pool(), dialect)
	if err != nil {
		f.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	svc, err := deviceauth.NewService(deviceauth.Config{
		Store:        store,
		ReplayWindow: 5 * time.Minute,
		MaxBodyBytes: 4096,
		Clock:        clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		f.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		f.Fatal(err)
	}
	reg, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{
		TenantID: "t1", DeviceName: "fuzz-dev", PublicKey: pub,
	})
	if err != nil {
		f.Fatal(err)
	}
	// Approve directly via bound user scope.
	aliceCtx := bindUser(&testing.T{}, "alice", "t1")
	dev, err := svc.ApproveRegistration(aliceCtx, nil, reg.ID, "")
	if err != nil {
		f.Fatal(err)
	}

	reqSeed := httptest.NewRequest(http.MethodPost, "/admin/fuzz?k=v", bytes.NewReader([]byte(`{"ok":true}`)))
	_ = deviceauth.SignHTTPRequest(reqSeed, dev.ID, priv, now)
	f.Add(
		http.MethodPost,
		"/admin/fuzz?k=v",
		[]byte(`{"ok":true}`),
		dev.ID,
		strconv.FormatInt(now.Unix(), 10),
		reqSeed.Header.Get(deviceauth.HeaderDeviceNonce),
		reqSeed.Header.Get(deviceauth.HeaderDeviceSignature),
		false,
	)
	f.Add(http.MethodGet, "/", []byte(nil), "unknown", "bad-ts", "n", "sig", true)
	f.Add(http.MethodDelete, "/x", []byte("body"), dev.ID, "0", "", "", false)

	f.Fuzz(func(t *testing.T, method, uri string, body []byte, devID, ts, nonce, sig string, dupHeader bool) {
		if method == "" {
			method = http.MethodGet
		}
		if uri == "" || uri[0] != '/' {
			uri = "/"
		}
		r := httptest.NewRequest(http.MethodPost, "https://api.test/", bytes.NewReader(body))
		r.Method = method
		r.URL.Path = uri
		r.Header.Set(deviceauth.HeaderDeviceID, devID)
		r.Header.Set(deviceauth.HeaderDeviceTimestamp, ts)
		r.Header.Set(deviceauth.HeaderDeviceNonce, nonce)
		r.Header.Set(deviceauth.HeaderDeviceSignature, sig)
		if dupHeader {
			r.Header.Add(deviceauth.HeaderDeviceID, devID)
		}
		verified, err := svc.VerifyHTTPRequest(ctx, r)
		if dupHeader && err == nil {
			t.Fatalf("duplicate X-Device-ID header must never verify: %+v", verified)
		}
		if err == nil && verified.ID != dev.ID {
			t.Fatalf("unexpected verified device ID %q", verified.ID)
		}
	})
}
