---
title: デバイス鍵ログイン（modules/deviceauth・非推奨）
sidebar_label: デバイス認証（非推奨）
description: panGOlin の modules/deviceauth を完全解説：3DB マイグレーション、ブラウザ承認 URL と公開鍵指紋照合、Challenge-Response、Ed25519 HTTP リクエスト署名ミドルウェア、CLI 署名コード、二重証明鍵輪換。
---

> **アーキテクチャ上の位置づけ**：`ローカル CLI / デスクトップ（Ed25519 秘密鍵は端末外へ出さない）→` **`[ modules/deviceauth（ブラウザ承認 + Challenge-Response + 再送防止 HTTP 署名）]`** `→ PrincipalUser として管理 API へ`
>
> **前提のおすすめ**：先に[組み込み認証モジュール概要](overview.md)と[アカウントとログイン](accounts.md)（ブラウザ承認にはログイン済みユーザーが必要）をお読みください。

:::caution[Deprecated in v0.6.0]
`modules/deviceauth` と `modules/deviceauth/database` は **v0.6.0** で非推奨（Deprecated）となり、v0.5.1 との後方互換維持のためにのみ残されています。**新規プロジェクトでは導入しないでください**。登録時に確認コードを発行する向きや固定 4 ヘッダー形式は **Public-Key Challenge-Response Authentication with Out-of-Band Enrollment** および **RFC 10027 Section 6.1.16** に適合しません。

後継モジュール **[公開鍵アウトオブバンド登録とチャレンジ・レスポンス認証（`modules/pubkeyauth`）](pubkey-auth.md)** をご利用ください。
:::

## デバイス鍵ログインの仕組み

CLI やローカル管理ツールでターミナルにパスワードを入力させたり、再利用可能なトークンを `~/.config` に平文保存したりするリスクをなくすため、`modules/deviceauth` は Ed25519 秘密鍵を端末内に留め、公開鍵のみをサーバーへ登録します：

```text
[ローカル CLI / 端末]                         [panGOlin Server]                        [ユーザーブラウザ（ログイン済）]
 1. 端末内で Ed25519 鍵ペアを生成
    （秘密鍵は絶対に外へ出さない！）
 2. POST /device/register (pubKey) ────────► 3. StartRegistration：
    ◄── approval_url + confirm_code             SHA-256 指紋・確認コード・承認 URL を発行
                                                                                       4. approval_url を開く
                                                ◄─────────────────────────────────────    指紋と確認コードを照合し
                                                ApproveRegistration（端末を有効化）        承認ボタンを押下
 5. PollRegistration で device_id を取得
 6. 管理 API 呼び出し：
    SignHTTPRequest(req, deviceID, priv) ──► 7. VerifyHTTPRequest ミドルウェア：
    X-Device-ID / Timestamp /                   ✔ 有効端末 ✔ 5 分時間窓
    Nonce / Signature を自動付与                ✔ Ed25519 検証 ✔ DB Nonce 再送防止
                                                ➜ 信頼された dev.Owner と dev.Scope を取得！
```

---

## ステップ 1：マイグレーション（`4600001_deviceauth.sql`）と `Service` の組み立て

```go title="deviceauth マイグレーション適用・権限登録・Service 構築 ✅"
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
	// 1. 4600001_deviceauth.sql を適用（registrations・devices・challenges・request_nonces の 4 テーブル）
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

	// 2. deviceauth.devices.manage 権限を登録（共通の policy.NewRegistry へ組み込む）
	_, _ = policy.NewRegistry(policy.DefinitionProviderFunc(deviceauth.RegisterPermissions))

	// 3. 3DB 対応 Store と Service を作成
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

## ステップ 2：サーバー側 HTTP 接続（登録・ブラウザ承認・署名検証ミドルウェア）

`modules/deviceauth` は 2 種類の検証方式を提供します：
1. **HTTP リクエスト署名（CLI 管理 API に推奨）**：リクエストごとに `Method + URI + SHA256(Body) + Timestamp + Nonce` を Ed25519 署名し、`VerifyHTTPRequest` で検証（検証後に `r.Body` も自動復元）。
2. **Challenge-Response（または `identity.Pipeline` 連携）**：`IssueChallenge` → クライアント `SignChallenge` → `VerifyChallenge`（または `<challenge_id>.<sig>` を `DeviceKind` として `identity.Pipeline` へ渡す）。

```go title="登録・ブラウザ承認・ポーリング・Ed25519 署名検証ミドルウェアのマウント ✅"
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
	// 1. CLI から公開鍵を送信して登録を開始
	mux.HandleFunc("POST /device/register", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID   string `json:"tenant_id"`
			DeviceName string `json:"device_name"`
			PublicKey  string `json:"public_key"` // Base64 RawURL エンコードされた 32-byte Ed25519 公開鍵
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

	// 2. ログイン済みブラウザから指紋と確認コードを照合して承認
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

	// 3. CLI 側が承認完了をポーリング（承認後に dev.ID を取得）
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

// 管理 API を Ed25519 リクエスト署名で保護するミドルウェア
func deviceSignedMiddleware(devSvc *deviceauth.Service, next func(http.ResponseWriter, *http.Request, deviceauth.Device)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 有効状態・ReplayWindow・Ed25519 署名・DB Nonce 再送防止を検証し、r.Body も復元！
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

## ステップ 3：CLI クライアント側実装（リクエスト署名と二重証明鍵輪換）

```go title="CLI 側：HTTP リクエスト署名と二重所有証明による安全な鍵輪換 ✅"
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

	// Body の SHA-256 を計算し X-Device-ID / X-Device-Timestamp / X-Device-Nonce / X-Device-Signature を自動付与
	if err := deviceauth.SignHTTPRequest(req, deviceID, priv, time.Now().UTC()); err != nil {
		return nil, err
	}
	return client.Do(req)
}

// 二重所有証明による安全な鍵輪換（旧秘密鍵と新秘密鍵の双方で互いの指紋へ署名）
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

## よくある落とし穴

- **❌ 落とし穴：署名済み HTTP リクエストをそのまま再送してリトライする**
  `VerifyHTTPRequest` は `(device_id, nonce)` を DB に記録するため、同じ署名済みリクエストを再送すると `ErrReplayDetected` で拒否されます。リトライ時は必ず `deviceauth.SignHTTPRequest` を呼び直してください。
- **❌ 落とし穴：`ApprovalURL` で指紋や確認コードを見せずに自動承認してしまう**
  ブラウザ画面には必ず `reg.Fingerprint`（`SHA256:...`）と端末名を表示し、ターミナルに表示された `XXXX-XXXX` コードの入力を求めることでフィッシング承認を防ぎます。
- **❌ 落とし穴：端末紛失時に `devSvc.Revoke` を呼ばない**
  Web 管理画面から `devSvc.Revoke(ctx, authz, deviceID)` を呼べば、すべての Challenge と署名リクエストが即座に `ErrRevoked` で拒否されます。

## 次のステップ

旧 `deviceauth` の移行背景を確認できました。新規・既存システムとも **[公開鍵アウトオブバンド認証（`modules/pubkeyauth`）](pubkey-auth.md)** へ移行し、全 7 種の現行認証モジュール（**[WebAuthn / Passkeys](webauthn.md)** および **[SCIM 2.0](scim.md)** を含む）は **[認証モジュール概要](overview.md)** を、鍵管理と HTTP 境界は **[永続キーリング（KeyRing）](../keyring.md)**・**[リバースプロキシ信頼解決とセキュリティヘッダー](../http-hardening.md)** を参照してください。
