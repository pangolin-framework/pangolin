---
title: Public-Key Challenge-Response Authentication with Out-of-Band Enrollment (modules/pubkeyauth)
sidebar_label: Public-Key Auth
description: Complete guide to panGOlin's modules/pubkeyauth — Public-Key Challenge-Response Authentication with Out-of-Band Enrollment, RFC 10027 Section 6.1.16 Request Initiation Verification, manual key import, 3-header NUL-delimited audience-bound Ed25519 verification, and dual-proof key rotation.
---

> **Where You Are in the Architecture**: `Local CLI / Daemon / Desktop (Ed25519 private key never leaves client) →` **`[ modules/pubkeyauth (Out-of-Band Enrollment + RFC 10027 Confirm Code + Single-Use 32-Byte Challenge Verification) ]`** `→ PrincipalUser Control Channel / Management APIs`
>
> **Recommended Prerequisites**: Read [Built-in Auth Modules Overview](overview.md) and [Accounts & Login](accounts.md) (browser approval and manual key import require an authenticated user).

:::tip[New in v0.6.0]
`modules/pubkeyauth` and `modules/pubkeyauth/database` are introduced in **v0.6.0** to implement **Public-Key Challenge-Response Authentication with Out-of-Band Enrollment** using 100% Go stdlib `crypto/ed25519` across **PostgreSQL 18.7, MySQL 8.4, and SQLite**. This module supersedes the legacy `modules/deviceauth` package deprecated in v0.6.0.
:::

## Protocol Positioning & Important Clarification

:::warning[Important: This module is NOT OAuth 2.0 Device Authorization Grant (RFC 8628)]
Do not confuse this protocol with OAuth 2.0 Device Flow (RFC 8628). They differ fundamentally in confirmation-code direction, state machine, and credential model:
1. **Confirmation code direction follows RFC 10027 Section 6.1.16 (Request Initiation Verification)**:
   - When the client calls `StartEnrollment` with its Ed25519 public key, **the server generates and returns NO confirmation code**.
   - The signed-in user opens `login_url`, verifies the OpenSSH `SHA256:...` fingerprint and origin metadata, and clicks Approve (`ApproveEnrollment`) **without entering any code in the browser**. When account policy sets `RequireConfirmCode: true`, the server generates a one-time confirmation code **at approval time** (storing only its SHA-256 hash), transitions the enrollment to `awaiting_confirmation`, and returns the plaintext code **ONCE** for browser display.
   - The user types that browser-displayed code into the CLI or desktop client, which calls `ConfirmEnrollment` to activate the key. This prevents unauthenticated phishing pages from tricking users into approving attacker-initiated sessions.
2. **No reusable bearer tokens**: Private keys stay strictly on the client. Control channels and management HTTP endpoints authenticate with **server-issued single-use 32-byte challenges** and **audience-bound Ed25519 signatures**.
:::

```text
[Local CLI / Desktop]                          [panGOlin Server]                        [Authenticated Browser]
 1. Generate Ed25519 keypair locally
 2. POST /auth/keys/enroll (pub, hostname) ──► 3. StartEnrollment:
    ◄── handle + login_url + fingerprint          status = pending (NO confirmation code returned!)
                                                                                       4. Open login_url
                                                 ◄────────────────────────────────────    verify fingerprint, click Approve
                                                 ApproveEnrollment:
                                                 ├─ RequireConfirmCode=false ──► approved (Key active immediately)
                                                 └─ RequireConfirmCode=true  ──► awaiting_confirmation
                                                    ─────────────────────────────►        displays one-time confirm_code ONCE
 5. PollEnrollment sees awaiting_confirmation
    (NEVER exposes confirm_code or hash)
 6. User enters browser code into client
    POST /auth/keys/enroll/{handle}/confirm ─► 7. ConfirmEnrollment:
    ◄── status = approved + key_id                constant-time check + brute-force lockout ──► Key active!
 8. Authenticate control channel / HTTP API:
    POST /auth/challenge (key_id) ───────────► 9. IssueChallenge: single-use 32-byte challenge (no challenge_id)
    SignChallengeRequest / SignHTTPRequest ──► 10. VerifyChallengeRequest / VerifyHTTPRequest:
    sets 3 configurable headers                   ✔ Verify Ed25519 signature FIRST (NUL-delimited + audience-bound)
                                                  ✔ Atomically consume single-use challenge AFTER valid signature
                                                  ➜ Yields trusted Key + identity.Result!
```

---

## Step 1: Apply Migration (`4900001_pubkeyauth.sql`) & Configure `Protocol`

`pubkeyauth.Protocol` lets you configure domain-separation tags, audience binding, the 3 authentication header names, and base64 encodings so you can match existing client wire protocols cleanly from startup configuration:

- **Control-channel challenge payload**: `<ChallengeDomain>\x00<Audience>\x00<keyID>\x00<raw32ByteNonce>`
- **HTTP management request payload**: `<RequestDomain>\x00<Audience>\x00<keyID>\x00<METHOD>\x00<requestURI>\x00<sha256Hex(body)>\x00<raw32ByteNonce>`
- **Dual-proof key rotation payload**: `<RotationDomain>\x00<Audience>\x00<keyID>\x00<targetFingerprint>`

```go title="Apply pubkeyauth migrations, register permissions, and configure Service ✅"
package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"io/fs"
	"net/url"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pubkeydb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func setupPubKeyAuth(ctx context.Context, adminDB, appDB *sql.DB, dialect dbport.Dialect, idSvc *modid.Service, membership scope.MembershipChecker) (*pubkeyauth.Service, error) {
	// 1. Apply 4900001_pubkeyauth.sql (creates enrollments, keys, challenges across PG / MySQL / SQLite)
	sources := migration.JoinFS(map[string]fs.FS{
		"pubkeyauth": pubkeydb.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4900001, 5000000)
	if err != nil {
		return nil, err
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "pubkeyauth", Directory: "pubkeyauth"},
	}); err != nil {
		return nil, err
	}

	// 2. Register pubkeyauth.keys.manage permission (place inside your shared policy.NewRegistry)
	_, _ = policy.NewRegistry(policy.DefinitionProviderFunc(pubkeyauth.RegisterPermissions))

	// 3. Create cross-3-DB Store and Service (Accounts is required and accepts *identity.Service directly; Membership is optional)
	store, err := pubkeydb.NewStore(appDB, dialect)
	if err != nil {
		return nil, err
	}
	return pubkeyauth.NewService(pubkeyauth.Config{
		Store:      store,
		Accounts:   idSvc,
		Membership: membership,
		Protocol: pubkeyauth.Protocol{
			Audience:        "api.example.com",
			ChallengeDomain: "example-pubkey-challenge-v1",
			RequestDomain:   "example-pubkey-request-v1",
			RotationDomain:  "example-pubkey-rotate-v1",
			Headers: pubkeyauth.HeaderNames{
				KeyID:     "X-Example-Key-Id",
				Challenge: "X-Example-Challenge",
				Signature: "X-Example-Signature",
			},
			ChallengeEncoding: base64.RawURLEncoding,
			SignatureEncoding: base64.RawURLEncoding,
		},
		ApprovalURLBuilder: func(handle, _ string) (string, error) {
			return "https://console.example.com/keys/approve?handle=" + url.QueryEscape(handle), nil
		},
		EnrollmentTTL:      10 * time.Minute,
		ConfirmTTL:         5 * time.Minute,
		PollInterval:       2 * time.Second,
		ChallengeTTL:       2 * time.Minute,
		MaxConfirmAttempts: 5,
		OnRevoked: func(ctx context.Context, tenantID, keyID string) {
			// Hook to tear down active WebSocket / control-channel sessions for keyID
			_, _, _ = ctx, tenantID, keyID
		},
	})
}
```

---

## Step 2: Server HTTP Wiring (Enrollment, Browser Approval, Confirmation, Manual Import & Middleware)

```go title="Mount out-of-band enrollment, approval, confirm, manual key import, and verification middleware ✅"
package main

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func mountPubKeyAuthRoutes(mux *http.ServeMux, svc *pubkeyauth.Service, authz policy.Authorizer) {
	// 1. Client initiates out-of-band enrollment (NO confirmation code returned)
	mux.HandleFunc("POST /auth/keys/enroll", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID  string `json:"tenant_id"`
			Hostname  string `json:"hostname"`
			Label     string `json:"label"`
			PublicKey string `json:"public_key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		pub, err := pubkeyauth.DecodePublicKey(req.PublicKey)
		if err != nil {
			http.Error(w, "invalid ed25519 public key", http.StatusBadRequest)
			return
		}
		enrollment, err := svc.StartEnrollment(r.Context(), pubkeyauth.StartEnrollmentRequest{
			TenantID:              req.TenantID,
			PublicKey:             pub,
			Hostname:              req.Hostname,
			Label:                 req.Label,
			RegisteredFrom:        r.RemoteAddr,
			RegisteredFromTrusted: false,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(enrollment)
	})

	// 2. Authenticated browser approves (no code entered in browser; returns one-time confirm_code only if RequireConfirmCode=true)
	mux.HandleFunc("POST /auth/keys/approve", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Handle             string `json:"handle"`
			RequireConfirmCode bool   `json:"require_confirm_code"`
			LabelOverride      string `json:"label_override"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		res, err := svc.ApproveEnrollment(r.Context(), authz, pubkeyauth.ApproveEnrollmentRequest{
			Handle:             req.Handle,
			RequireConfirmCode: req.RequireConfirmCode,
			LabelOverride:      req.LabelOverride,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	})

	// 3. Client polls enrollment status (never exposes confirm_code or hash)
	mux.HandleFunc("GET /auth/keys/enroll/{handle}", func(w http.ResponseWriter, r *http.Request) {
		enrollment, err := svc.PollEnrollment(r.Context(), r.PathValue("handle"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(enrollment)
	})

	// 4. Client submits the browser-displayed confirmation code to activate the key
	mux.HandleFunc("POST /auth/keys/enroll/{handle}/confirm", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		confirmed, err := svc.ConfirmEnrollment(r.Context(), r.PathValue("handle"), req.Code)
		if err != nil {
			var codeErr *pubkeyauth.InvalidCodeError
			if errors.As(err, &codeErr) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":         "invalid_confirm_code",
					"attempts_left": codeErr.AttemptsLeft,
				})
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(confirmed)
	})

	// 5. Manual public-key import (authenticated user pastes Ed25519 public key directly)
	mux.HandleFunc("POST /auth/keys/import", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Hostname  string `json:"hostname"`
			Label     string `json:"label"`
			PublicKey string `json:"public_key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		pub, err := pubkeyauth.DecodePublicKey(req.PublicKey)
		if err != nil {
			http.Error(w, "invalid ed25519 public key", http.StatusBadRequest)
			return
		}
		key, err := svc.ImportKey(r.Context(), authz, pubkeyauth.ImportKeyRequest{
			PublicKey: pub,
			Hostname:  req.Hostname,
			Label:     req.Label,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(key)
	})

	// 6. Issue single-use 32-byte server challenge (no challenge_id required)
	mux.HandleFunc("POST /auth/challenge", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			KeyID string `json:"key_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		ch, err := svc.IssueChallenge(r.Context(), req.KeyID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ch)
	})
}

// Middleware protecting HTTP management endpoints with single-use challenge Ed25519 signatures (restores r.Body)
func pubKeySignedHTTPMiddleware(
	svc *pubkeyauth.Service,
	next func(http.ResponseWriter, *http.Request, pubkeyauth.Key, secid.Result),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, res, err := svc.VerifyHTTPRequest(r.Context(), r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		next(w, r, key, res)
	}
}
```

> **Control Channels & `identity.Pipeline`**:
> - For bodyless control-channel / WebSocket upgrade requests, call `svc.VerifyChallengeRequest(r.Context(), r)`.
> - `*pubkeyauth.Service` also implements `security/identity.Verifier` directly (`Kind() == identity.PublicKeyKind`, `Method == identity.MethodPublicKey`) for `<key_id>.<challenge>.<signature>` credentials inside `security/identity.Pipeline`.

---

## Step 3: Client Signing & Audience-Bound Dual-Proof Key Rotation

```go title="CLI / desktop side: sign outbound requests against single-use challenges and rotate keys ✅"
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
)

func clientCallSignedAPI(
	client *http.Client,
	proto pubkeyauth.Protocol,
	keyID, challenge string,
	priv ed25519.PrivateKey,
) (*http.Response, error) {
	body := bytes.NewReader([]byte(`{"action":"reload"}`))
	req, err := http.NewRequest(http.MethodPost, "https://api.example.com/v1/nodes/reload", body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	// Computes SHA-256(body) and signs using configured Audience, RequestDomain, and 3 header names
	if err := proto.SignHTTPRequest(req, keyID, challenge, priv); err != nil {
		return nil, err
	}
	return client.Do(req)
}

func clientRotateKey(
	ctx context.Context,
	svc *pubkeyauth.Service,
	keyID string,
	oldPub ed25519.PublicKey,
	oldPriv ed25519.PrivateKey,
) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	newPub, newPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	proto := svc.Protocol()
	oldFP := pubkeyauth.PublicKeyFingerprint(oldPub)
	newFP := pubkeyauth.PublicKeyFingerprint(newPub)

	// Dual proof-of-possession bound to RotationDomain and Audience
	oldProof := ed25519.Sign(oldPriv, proto.RotationPayload(keyID, newFP))
	newProof := ed25519.Sign(newPriv, proto.RotationPayload(keyID, oldFP))

	if _, err := svc.RotateKey(ctx, keyID, newPub, oldProof, newProof); err != nil {
		return nil, nil, err
	}
	return newPub, newPriv, nil
}
```

---

## v0.7.0 Additions: Revocation Metadata, Owner Queries, Approval Viewer & Base64 Compatibility

:::tip[New in v0.7.0]
`v0.7.0` adds tri-dialect migration **`4910003_pubkeyauth_revoke_meta.sql`** and full `persistence/uow` awareness in `pubkeyauth/database`:
:::

- **Revocation metadata**: `Key.RevokedAt`, `Key.RevokeReason`, and `Service.RevokeKeyWithReason(ctx, authz, keyID, reason)` (`RevokeKey` stays call-compatible).
- **Management queries & approval viewer**: `ListKeysForOwner(ctx, authz, owner)` (self-lookup permitted without admin permission; viewing another owner requires manage permission) and `GetEnrollmentForViewer(ctx, handle)` (authenticated same-tenant viewer that scrubs `ConfirmCodeHash` while preserving `ApprovedOwner` and `ApprovedScope`).
- **Protocol & config flexibility**: `Protocol.AllowPaddedBase64` (strictly accepts `=`-padded challenges and signatures while normalizing before single-use consumption to preserve replay protection), `Config.AllowEmptyDeviceLabel`, and `Config.PermissionManage`.

---

## Common Pitfalls & Security Guardrails

- **❌ Pitfall: Generating a confirmation code during `StartEnrollment` and asking the user to type it into the browser**
  That reverses the RFC 10027 Section 6.1.16 flow. With `modules/pubkeyauth`, confirmation codes are generated ONLY when the authenticated browser user approves (`RequireConfirmCode: true`), displayed once in the browser, and entered into the client via `ConfirmEnrollment`.
- **❌ Pitfall: Reusing the same `challenge` across retries or multiple requests**
  Every server challenge is a single-use 32-byte nonce consumed atomically upon valid signature verification (`ErrReplayDetected`). Request a fresh challenge via `IssueChallenge` before retrying.
- **❌ Pitfall: Leaving `Protocol.Audience` identical across staging and production**
  Set a distinct `Protocol.Audience` per environment/service so signatures cannot be replayed across deployments.
- **❌ Pitfall: Forgetting to wire `Accounts: idSvc` in `pubkeyauth.Config`**
  `NewService` fails closed: omitting `Config.Accounts` (or passing a typed-nil `*identity.Service`) returns `ErrAccountCheckerRequired`. Pass `*identity.Service` directly with no wrapper; optionally set `Config.Membership` (such as `*scope.Registry`) to also revalidate `Key.Scope` admission. Verification always runs Ed25519 signature checks first, owner liveness second, and `ConsumeChallenge` / `last_used_at` last, preventing unauthenticated status probing. Use `pubkeyauth.WithoutAccountCheck()` only when no local account authority exists or in isolated protocol unit tests; call `svc.RevokeOwnerKeys(ctx, authz, owner, reason)` to revoke all active keys for an offboarded or deleted user.
- **❌ Pitfall: Skipping periodic `PruneExpiredChallenges`**
  Schedule `svc.PruneExpiredChallenges(ctx)` in a background job so expired rows are cleaned from `pangolin_pubkeyauth_challenges`.

## Next Steps

Continue to the **[Auth Modules Overview](overview.md)** to explore **[WebAuthn / Passkeys](webauthn.md)** and **[SCIM 2.0 Provisioning](scim.md)**, visit **[Persistent KeyRing](../keyring.md)** for key lifecycle management, or read **[Audit Logging & Hash Chain](../../platform/audit-logging.md)** for v0.6.0 audit extensions, indexed attributes, and cursor pagination.
