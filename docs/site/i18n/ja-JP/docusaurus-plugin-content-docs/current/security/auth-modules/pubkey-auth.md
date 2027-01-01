---
title: 公開鍵アウトオブバンド登録とチャレンジ・レスポンス認証（modules/pubkeyauth）
sidebar_label: 公開鍵チャレンジ認証
description: panGOlin の modules/pubkeyauth 完全ガイド：Public-Key Challenge-Response Authentication with Out-of-Band Enrollment、RFC 10027 Section 6.1.16 確認コードフロー、手動公開鍵インポート、3 ヘッダー NUL 区切り Audience 結合 Ed25519 検証、および二重証明鍵輪換。
---

> **アーキテクチャ上の位置づけ**：`ローカル CLI / Daemon / デスクトップ（Ed25519 秘密鍵は端末外へ出さない）→` **`[ modules/pubkeyauth（アウトオブバンド公開鍵登録 + RFC 10027 確認コード + 使い捨て 32-byte Challenge 検証）]`** `→ PrincipalUser 制御チャネル／管理 API`
>
> **前提のおすすめ**：先に[組み込み認証モジュール概要](overview.md)と[アカウントとログイン](accounts.md)（ブラウザ承認や手動公開鍵インポートにはログイン済みユーザーが必要）をお読みください。

:::tip[New in v0.6.0]
`modules/pubkeyauth` と `modules/pubkeyauth/database` は **v0.6.0** で新設された標準認証モジュールです。**Public-Key Challenge-Response Authentication with Out-of-Band Enrollment（公開鍵アウトオブバンド登録とチャレンジ・レスポンス認証）** を 100% Go 標準ライブラリ `crypto/ed25519` で実装し、**PostgreSQL 18.7・MySQL 8.4・SQLite** すべてで統合検証済みです。v0.6.0 で非推奨化された旧 `modules/deviceauth` を正式に置き換えます。
:::

## プロトコルの位置づけと誤解防止の明示

:::warning[重要：本モジュールは OAuth 2.0 Device Authorization Grant（RFC 8628）ではありません]
本プロトコルを OAuth 2.0 Device Flow（RFC 8628）と混同しないでください。確認コードの向き、状態遷移、資格情報モデルが根本的に異なります：
1. **確認コードの向きは RFC 10027 Section 6.1.16（Request Initiation Verification）に準拠**：
   - クライアントが `StartEnrollment` で公開鍵を送信する際、**サーバーは確認コードを生成も返却もしません**。
   - ログイン済みユーザーがブラウザで `login_url` を開き、OpenSSH `SHA256:...` 指紋を確認して承認（`ApproveEnrollment`）するとき、**ブラウザ側でコードを入力する必要はありません**。アカウントポリシーが `RequireConfirmCode: true` の場合のみ、サーバーが**承認時点**で使い捨て確認コードを生成（DB には SHA-256 ハッシュのみ保存）し、状態を `awaiting_confirmation` へ遷移させて**ブラウザ画面に 1 度だけ表示**します。
   - ユーザーはそのコードを CLI／デスクトップ側へ入力し、クライアントが `ConfirmEnrollment` を送信して鍵を有効化します。この向きにより、未認証フィッシングページによる不正承認を防止します。
2. **再利用可能な Bearer Token を持たない**：秘密鍵はクライアント内に留め、制御チャネルおよび管理 HTTP リクエストはすべて**サーバー発行の使い捨て 32-byte Challenge** と **Audience 結合 Ed25519 署名**で認証します。
:::

```text
[ローカル CLI / デスクトップ]                   [panGOlin Server]                        [ログイン済みブラウザ]
 1. 端末内で Ed25519 鍵ペアを生成
 2. POST /auth/keys/enroll (pub, hostname) ──► 3. StartEnrollment：
    ◄── handle + login_url + fingerprint          状態 = pending（確認コードは絶対に返さない！）
                                                                                       4. login_url を開く
                                                 ◄────────────────────────────────────    指紋を確認して承認ボタンを押下
                                                 ApproveEnrollment：
                                                 ├─ RequireConfirmCode=false ──► approved（即座に Key 有効化）
                                                 └─ RequireConfirmCode=true  ──► awaiting_confirmation
                                                    ─────────────────────────────►        確認コードを 1 度だけブラウザ表示
 5. PollEnrollment が awaiting_confirmation を検知
    （confirm_code や hash は絶対に露出しない）
 6. ユーザーがブラウザの確認コードを CLI へ入力
    POST /auth/keys/enroll/{handle}/confirm ─► 7. ConfirmEnrollment：
    ◄── status = approved + key_id                定数時間照合＋総当たりロックアウト ──► Key 有効化！
 8. 制御チャネルまたは管理 API を呼び出し：
    POST /auth/challenge (key_id) ───────────► 9. IssueChallenge：使い捨て 32-byte challenge を発行（challenge_id 不要）
    SignChallengeRequest / SignHTTPRequest ──► 10. VerifyChallengeRequest / VerifyHTTPRequest：
    設定可能な 3 ヘッダーを付与                   ✔ 先に Ed25519 署名を検証（NUL 区切り＋Audience 結合）
                                                  ✔ 署名検証成功後にのみ challenge を原子的消費（リプレイ防止）
                                                  ➜ 信頼済み Key と identity.Result を返却！
```

---

## ステップ 1：マイグレーション（`4900001_pubkeyauth.sql`）と `Protocol` 設定

`pubkeyauth.Protocol` によりドメイン分離タグ・Audience・3 つの認証ヘッダー名・Base64 エンコーディングを起動設定から指定でき、既存クライアントプロトコルとバイト単位で互換接続できます：

- **制御チャネルチャレンジ署名ペイロード**：`<ChallengeDomain>\x00<Audience>\x00<keyID>\x00<raw32ByteNonce>`
- **HTTP 管理リクエスト署名ペイロード**：`<RequestDomain>\x00<Audience>\x00<keyID>\x00<METHOD>\x00<requestURI>\x00<sha256Hex(body)>\x00<raw32ByteNonce>`
- **二重証明鍵輪換ペイロード**：`<RotationDomain>\x00<Audience>\x00<keyID>\x00<targetFingerprint>`

```go title="pubkeyauth マイグレーション適用・権限登録・Service 構築 ✅"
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
	// 1. 4900001_pubkeyauth.sql を適用（enrollments・keys・challenges の 3 テーブル）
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

	// 2. pubkeyauth.keys.manage 権限を登録（共通の policy.NewRegistry へ組み込む）
	_, _ = policy.NewRegistry(policy.DefinitionProviderFunc(pubkeyauth.RegisterPermissions))

	// 3. 3DB 対応 Store と Service を構築（Accounts 必須・*identity.Service を直接指定、Membership は任意）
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
			// 失効時に該当鍵の既存 WebSocket／制御チャネル接続を切断するフック
			_, _, _ = ctx, tenantID, keyID
		},
	})
}
```

---

## ステップ 2：サーバー側 HTTP 接続（登録・承認・確認・手動インポート・検証ミドルウェア）

```go title="アウトオブバンド登録・承認・確認・手動インポート・署名検証ミドルウェアのマウント ✅"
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
	// 1. クライアントからアウトオブバンド登録を開始（確認コードは返さない）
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

	// 2. ログイン済みブラウザから承認（RequireConfirmCode=true の場合のみ confirm_code を 1 度だけ返却）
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

	// 3. クライアント側ポーリング（confirm_code やハッシュは絶対に露出しない）
	mux.HandleFunc("GET /auth/keys/enroll/{handle}", func(w http.ResponseWriter, r *http.Request) {
		enrollment, err := svc.PollEnrollment(r.Context(), r.PathValue("handle"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(enrollment)
	})

	// 4. クライアントがブラウザ表示の確認コードを送信して鍵を有効化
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

	// 5. 手動公開鍵インポート（ログイン済みユーザーが Ed25519 公開鍵を直接登録）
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

	// 6. 使い捨て 32-byte サーバーチャレンジを発行（challenge_id 不要）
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

// 管理 HTTP API を使い捨てチャレンジ Ed25519 署名で保護するミドルウェア（r.Body を自動復元）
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

> **制御チャネルおよび `identity.Pipeline` との統合**：
> - Body を持たない制御チャネル／WebSocket Upgrade では `svc.VerifyChallengeRequest(r.Context(), r)` を使用します。
> - `*pubkeyauth.Service` は `security/identity.Verifier` も直接実装しており（`Kind() == identity.PublicKeyKind`、`Method == identity.MethodPublicKey`）、`<key_id>.<challenge>.<signature>` 形式で共通の `security/identity.Pipeline` へ組み込めます。

---

## ステップ 3：クライアント側署名と Audience 結合二重証明鍵輪換

```go title="CLI / デスクトップ側：使い捨てチャレンジで HTTP 署名し、二重証明で鍵を輪換 ✅"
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

	// 設定された Audience・RequestDomain・3 ヘッダー名で Body SHA-256 を計算して署名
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

	// RotationDomain と Audience に結合された二重所有証明
	oldProof := ed25519.Sign(oldPriv, proto.RotationPayload(keyID, newFP))
	newProof := ed25519.Sign(newPriv, proto.RotationPayload(keyID, oldFP))

	if _, err := svc.RotateKey(ctx, keyID, newPub, oldProof, newProof); err != nil {
		return nil, nil, err
	}
	return newPub, newPriv, nil
}
```

---

## v0.7.0 強化：失効メタデータ、所有者別一覧、承認ビューと Base64 互換性

:::tip[New in v0.7.0]
`v0.7.0` では 3DB 追加マイグレーション **`4910003_pubkeyauth_revoke_meta.sql`** と `pubkeyauth/database` の `persistence/uow` 対応を追加しました：
:::

- **失効メタデータ**：`Key.RevokedAt`、`Key.RevokeReason`、`Service.RevokeKeyWithReason(ctx, authz, keyID, reason)`（既存の `RevokeKey` も互換維持）。
- **管理照会と承認ビュー**：`ListKeysForOwner(ctx, authz, owner)`（本人の照会は管理権限不要、他者の照会は管理権限必須）および `GetEnrollmentForViewer(ctx, handle)`（認証済み同一テナント限定、`ConfirmCodeHash` をマスクしつつ `ApprovedOwner`／`ApprovedScope` を保持）。
- **プロトコル・設定の柔軟性**：`Protocol.AllowPaddedBase64`（`=` パディング付きチャレンジ／署名を厳格に受け入れ、使い捨て消費前に正規化してリプレイ防御を維持）、`Config.AllowEmptyDeviceLabel`、`Config.PermissionManage`。

---

## よくある落とし穴とセキュリティ指針

- **❌ 落とし穴：`StartEnrollment` の時点で確認コードを発行して CLI に返し、ブラウザで入力させる**
  それは RFC 10027 Section 6.1.16 と逆方向です。`modules/pubkeyauth` ではログイン済みブラウザの `ApproveEnrollment(..., RequireConfirmCode: true)` 時点でのみ確認コードを生成し、ブラウザに 1 度だけ表示してクライアント側 `ConfirmEnrollment` で照合します。
- **❌ 落とし穴：同じ `challenge` をリトライや複数リクエストで再利用する**
  すべてのサーバーチャレンジは使い捨て 32-byte ナンスであり、有効な署名検証直後に原子的に消費されます（`ErrReplayDetected`）。リトライ時は必ず `IssueChallenge` で新しいチャレンジを取得してください。
- **❌ 落とし穴：ステージング環境と本番環境で同じ `Protocol.Audience` を使い回す**
  環境・サービスごとに一意の `Protocol.Audience` を設定し、別環境への署名リプレイを防止してください。
- **❌ 落とし穴：`pubkeyauth.Config` に `Accounts: idSvc` を渡し忘れる**
  `NewService` は fail-closed です。`Config.Accounts` が未指定（typed-nil の `*identity.Service` を含む）の場合は `ErrAccountCheckerRequired` を返して起動を拒否します。`*identity.Service` をそのまま渡せ、任意の `Config.Membership`（例：`*scope.Registry`）で `Key.Scope` 所属も再検証できます。検証順序は「Ed25519 署名検証 → 所有者アカウント活性チェック → チャレンジ消費／`last_used_at` 更新」で固定されており、未認証の状態プローブを防止します。ローカルアカウント権威がない構成や単体テストに限り `pubkeyauth.WithoutAccountCheck()` を明示指定してください。退職・アカウント削除時の一括失効には `svc.RevokeOwnerKeys(ctx, authz, owner, reason)` を利用できます。
- **❌ 落とし穴：`PruneExpiredChallenges` の定期実行を忘れる**
  バックグラウンドジョブで定期的に `svc.PruneExpiredChallenges(ctx)` を呼び、期限切れのチャレンジ行を整理してください。

## 次のステップ

続いて **[認証モジュール概要](overview.md)** から **[WebAuthn / Passkeys](webauthn.md)** や **[SCIM 2.0 プロビジョニング](scim.md)** を確認するか、**[永続キーリング（KeyRing）](../keyring.md)**、および v0.6.0 の監査拡張属性とカーソルページネーションを扱う **[監査ログとハッシュチェーン](../../platform/audit-logging.md)** へ進みましょう。
