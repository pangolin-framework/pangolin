---
title: Device Key Login (modules/deviceauth, Deprecated)
sidebar_label: Device Login (Deprecated)
description: Complete guide to wiring panGOlin's modules/deviceauth—cross-3-DB migrations, browser approval URL + fingerprint verification, Challenge-Response, Ed25519 HTTP request signing middleware, CLI signing code, and dual-proof key rotation.
---

> **Where You Are in the Architecture**: `Local CLI / Desktop (Ed25519 private key stays on device) →` **`[ modules/deviceauth (Browser Approval + Challenge-Response + Anti-Replay HTTP Signing) ]`** `→ PrincipalUser Admin APIs`
>
> **Recommended Prerequisites**: Read [Built-in Auth Modules Overview](overview.md) and [Accounts & Login](accounts.md) (browser approval requires a signed-in user).

:::caution[Deprecated in v0.6.0]
`modules/deviceauth` and `modules/deviceauth/database` are **deprecated as of v0.6.0** and retained only for backward compilation compatibility with v0.5.1. Do **not** adopt them in new deployments: their registration-time confirmation code direction and fixed 4-header timestamp/nonce format do not match **Public-Key Challenge-Response Authentication with Out-of-Band Enrollment** or **RFC 10027 Section 6.1.16**.

Migrate to **[Public-Key Challenge-Response Authentication with Out-of-Band Enrollment (`modules/pubkeyauth`)](pubkey-auth.md)**.
:::

## How Device Key Login Works

When developers operate a CLI or local management tool, typing passwords in a terminal or storing reusable tokens in `~/.config` creates unnecessary risk. `modules/deviceauth` keeps the Ed25519 private key strictly on the device and registers only the public key with the server:

```text
[Local CLI / Device]                          [panGOlin Server]                        [User's Browser (Signed In)]
 1. Generate Ed25519 keypair locally
    (private key never leaves device!)
 2. POST /device/register (pubKey) ────────► 3. StartRegistration:
    ◄── approval_url + confirm_code             generates SHA-256 fingerprint, confirm code & approval URL
                                                                                       4. Open approval_url
                                                ◄─────────────────────────────────────    verify fingerprint & code,
                                                ApproveRegistration (activates device)    click Approve
 5. PollRegistration -> receives device_id
 6. Call admin API:
    SignHTTPRequest(req, deviceID, priv) ──► 7. VerifyHTTPRequest middleware:
    sets X-Device-ID / Timestamp /              ✔ Active device ✔ 5-min time window
    Nonce / Signature                           ✔ Ed25519 verify ✔ DB nonce anti-replay
                                                ➜ Yields trusted dev.Owner & dev.Scope!
```

---

## Step 1: Apply Migration (`4600001_deviceauth.sql`) & Wire `Service`

```go title="Apply deviceauth migrations, register permissions, and create Service ✅"
package main

import (
	"context"
	"database/sql"
	"io/fs"
	"time"

	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	devicedb "github.com/pangolin-framework/pangolin/modules/deviceauth/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupDeviceAuth(ctx context.Context, adminDB, appDB *sql.DB, dialect dbport.Dialect) (*deviceauth.Service, error) {
	// 1. Apply 4600001_deviceauth.sql (creates registrations, devices, challenges, request_nonces)
	sources := migration.JoinFS(map[string]fs.FS{
		"deviceauth": devicedb.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4600001, 5000000)
	if err != nil {
		return nil, err
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "deviceauth", Directory: "deviceauth"},
	}); err != nil {
		return nil, err
	}

	// 2. Register deviceauth.devices.manage permission (place inside your shared policy.NewRegistry)
	_, _ = policy.NewRegistry(policy.DefinitionProviderFunc(deviceauth.RegisterPermissions))

	// 3. Create cross-3-DB Store and Service
	store, err := devicedb.NewStore(appDB, dialect)
	if err != nil {
		return nil, err
	}
	return deviceauth.NewService(deviceauth.Config{
		Store:           store,
		ApprovalBaseURL: "https://app.example.com/device/approve",
		RegistrationTTL: 10 * time.Minute,
		ChallengeTTL:    2 * time.Minute,
		ReplayWindow:    5 * time.Minute,
	})
}
```

---

## Step 2: Server HTTP Wiring (Registration, Browser Approval & Signed Request Middleware)

`modules/deviceauth` supports two verification styles:
1. **Signed HTTP Requests (recommended for CLI admin APIs)**: Each request is signed over `Method + URI + SHA256(Body) + Timestamp + Nonce` and verified by `VerifyHTTPRequest` (which automatically restores `r.Body` for downstream handlers).
2. **Challenge-Response (or `identity.Pipeline` verifier)**: `IssueChallenge` → client `SignChallenge` → `VerifyChallenge` (or pass `<challenge_id>.<sig>` as a `DeviceKind` credential to `identity.Pipeline`).

```go title="Mount registration, browser approval, polling, and Ed25519 request-signing middleware ✅"
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func mountDeviceAuthRoutes(mux *http.ServeMux, devSvc *deviceauth.Service, authz policy.Authorizer) {
	// 1. Called by CLI: submit local Ed25519 public key to start registration
	mux.HandleFunc("POST /device/register", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID   string `json:"tenant_id"`
			DeviceName string `json:"device_name"`
			PublicKey  string `json:"public_key"` // Base64 RawURL-encoded 32-byte Ed25519 public key
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		pub, err := base64.RawURLEncoding.DecodeString(req.PublicKey)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			http.Error(w, "invalid ed25519 public key", http.StatusBadRequest)
			return
		}
		reg, err := devSvc.StartRegistration(r.Context(), deviceauth.StartRegistrationRequest{
			TenantID:           req.TenantID,
			DeviceName:         req.DeviceName,
			PublicKey:          ed25519.PublicKey(pub),
			RequireConfirmCode: true,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reg)
	})

	// 2. Called by user's authenticated browser: approve after checking fingerprint & confirm code
	mux.HandleFunc("POST /device/approve", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RegistrationID string `json:"registration_id"`
			ConfirmCode    string `json:"confirm_code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		dev, err := devSvc.ApproveRegistration(r.Context(), authz, req.RegistrationID, req.ConfirmCode)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(dev)
	})

	// 3. Polled by CLI until status becomes "approved" (returns dev.ID)
	mux.HandleFunc("GET /device/register/{id}", func(w http.ResponseWriter, r *http.Request) {
		reg, err := devSvc.PollRegistration(r.Context(), r.PathValue("id"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reg)
	})
}

// Middleware protecting admin endpoints with Ed25519 HTTP request signatures
func deviceSignedMiddleware(devSvc *deviceauth.Service, next func(http.ResponseWriter, *http.Request, deviceauth.Device)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Verifies active device, ReplayWindow, Ed25519 signature, DB nonce anti-replay, and restores r.Body!
		dev, err := devSvc.VerifyHTTPRequest(r.Context(), r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		next(w, r, dev)
	}
}
```

---

## Step 3: CLI Client Code (Signing Requests & Dual-Proof Key Rotation)

```go title="CLI side: sign outbound HTTP requests and perform dual-proof key rotation ✅"
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"time"

	"github.com/pangolin-framework/pangolin/modules/deviceauth"
)

func cliCallSignedEndpoint(client *http.Client, deviceID string, priv ed25519.PrivateKey) (*http.Response, error) {
	body := bytes.NewReader([]byte(`{"action":"restart"}`))
	req, err := http.NewRequest(http.MethodPost, "https://api.example.com/admin/workers/restart", body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	// Hashes Body with SHA-256 and sets X-Device-ID / X-Device-Timestamp / X-Device-Nonce / X-Device-Signature
	if err := deviceauth.SignHTTPRequest(req, deviceID, priv, time.Now().UTC()); err != nil {
		return nil, err
	}
	return client.Do(req)
}

// Rotate device key with dual proof-of-possession (both old and new private keys sign each other's fingerprint)
func cliRotateDeviceKey(ctx context.Context, devSvc *deviceauth.Service, deviceID string, oldPub ed25519.PublicKey, oldPriv ed25519.PrivateKey) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	newPub, newPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	oldFP := deviceauth.PublicKeyFingerprint(oldPub)
	newFP := deviceauth.PublicKeyFingerprint(newPub)

	oldProof := ed25519.Sign(oldPriv, deviceauth.RotationProofPayload(deviceID, newFP))
	newProof := ed25519.Sign(newPriv, deviceauth.RotationProofPayload(deviceID, oldFP))

	if _, err := devSvc.RotateKey(ctx, deviceID, newPub, oldProof, newProof); err != nil {
		return nil, nil, err
	}
	return newPub, newPriv, nil
}
```

---

## Common Pitfalls

- **❌ Pitfall: Retrying an already-signed HTTP request without re-signing**
  `VerifyHTTPRequest` records `(device_id, nonce)` in the database; re-sending the exact same signed request is rejected as `ErrReplayDetected`. Always call `deviceauth.SignHTTPRequest` again before retrying.
- **❌ Pitfall: Auto-approving `ApprovalURL` without showing the fingerprint and confirmation code**
  Always display `reg.Fingerprint` (`SHA256:...`) and device name in the browser UI and require the user to enter the `XXXX-XXXX` code shown in their terminal to prevent phishing approvals.
- **❌ Pitfall: Forgetting to call `devSvc.Revoke` when a laptop is lost**
  Call `devSvc.Revoke(ctx, authz, deviceID)` from the web console so all future challenges and signed requests fail closed immediately with `ErrRevoked`.

## Next Steps

You now understand the legacy `deviceauth` migration path; migrate to **[Public-Key Out-of-Band Auth (`modules/pubkeyauth`)](pubkey-auth.md)** and check the **[Auth Modules Overview](overview.md)** for all 7 active modules (including **[WebAuthn / Passkeys](webauthn.md)** and **[SCIM 2.0](scim.md)**), or continue to **[Persistent KeyRing](../keyring.md)** and **[Reverse-Proxy Trust & Security Headers](../http-hardening.md)**.
