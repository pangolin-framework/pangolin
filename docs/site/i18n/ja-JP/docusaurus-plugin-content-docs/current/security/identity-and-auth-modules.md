---
title: 組み込み認証モジュール（アカウント、TOTP、OIDC、API Key、Device Login）
description: ユーザー・デバイス・システムの3主体を網羅し、PostgreSQL / MySQL / SQLite と security/identity.Pipeline に完全対応するオプション認証モジュール群。
---

:::tip[New in v0.3.0]
本ページでは **v0.3.0** で追加された認証モジュール群（`security/authn.KeyRingJWT`、`security/identity.Impersonator`、`modules/identity`、独立サブモジュール `modules/identity/oidc`、`modules/apikey`、`modules/deviceauth`）を紹介します。
:::

## 1. アカウントとログインモジュール（`modules/identity`）

PostgreSQL / MySQL / SQLite 対応のユーザーライフサイクル管理（`4400001_identity.sql`、`modules/identity/database.MigrationsFor(engine)`）：

- **Argon2id パスワードハッシュ**：`golang.org/x/crypto/argon2` による標準 PHC 形式と定数時間比較。
- **二重認証トークンとセッション**：
  - **自前署名 Access JWT**（`security/authn.KeyRingJWT`）：純 stdlib で `HS256` / `EdDSA` / `ES256` / `RS256` に対応し、リクエストごとの `AccountChecker` で**アカウント停止を即時反映**します。
  - **ステートフルセッション & Opaque Refresh Token ローテーション**：使用済みリフレッシュトークンのリプレイを検知すると、**トークンファミリー全体とセッションを即時失効**します（`ErrRefreshReplay`）。
- **アカウント統制とセルフサービス**：テナント内一意／グローバル一意の切替、承認待ちキュー（`pending` → `approve` / `reject`）、パスワード変更時の他セッション失効、セキュリティイベント履歴、および `modules/identity/http` 管理・`/me` エンドポイント。
- **RFC 6238 TOTP と管理者なりすまし（Impersonation）**：純 stdlib TOTP 登録、使い捨てリカバリコード、テナント単位の MFA 強制、必須監査付きの `Actor`+`Subject` なりすまし（連鎖・自己なりすまし禁止）。

---

## 2. 外部ログイン OIDC（独立サブモジュール `modules/identity/oidc`）

ルート `go.mod` を肥大化させないため、Google / 汎用 OIDC 連携は独立サブモジュール `modules/identity/oidc`（`golang.org/x/oauth2` + `github.com/coreos/go-oidc/v3`、`4400002_identity_oidc.sql`）に分離しています：

- **Auth-Code + PKCE (S256)** と単回使用 `state` / `nonce` 検証。
- **動的プロバイダー管理**：`client_secret` を `security/keyring.EnvelopeEncryptor`（`PurposeOIDCSecret`）で暗号化保存。
- **未紐付けアカウント導線**：短命な `LinkTicket`（`CallbackUnbound`）を発行し、新規作成（`CompleteUnboundCreate`）または既存アカウント紐付け（`CompleteUnboundBind`）を安全に完了。
- **グループからロールへの同期**：ログイン毎に `GroupRoleMap` に基づいて `security/policy.GrantStore` のロール割当を同期します。

---

## 3. システム間連携 API Key（`modules/apikey`）

純 stdlib 実装の S2S 認証（`4500001_apikey.sql`）：

- **作成者権限の上限制約**：作成者が保持していない権限の付与を `ErrPermissionEscalation` で拒否し、`Service.Authorizer` でキー権限を厳格に制限します。
- **無停止ローテーションと即時失効**：猶予期間付き `Rotate` と、`OnRevoked` フック（`modules/realtime` セッション切断など）付き即時 `Revoke`。
- **期限切れ通知**：`NotifyExpiring` で期限接近キーを検出し `OnExpiring` を発火します。

---

## 4. デバイス鍵ログイン（`modules/deviceauth`）

`porthole` に着想を得たサーバー側 100% 標準ライブラリ `crypto/ed25519` 実装（`4600001_deviceauth.sql`）：

- **ブラウザ承認フロー**：端末生成 Ed25519 公開鍵の SHA-256 フィンガープリント、承認 URL、任意確認コードによる承認（`ApproveRegistration`）。
- **Challenge-Response 認証**：`security/identity.Verifier`（`DeviceKind`）を実装。
- **管理 API HTTP リクエスト署名**：`SignHTTPRequest` / `VerifyHTTPRequest` により `Method + URI + Body + Timestamp + Nonce` を署名検証し、リプレイ窓と Nonce 重複を防止します。
- **安全な鍵ローテーションと即時失効**：猶予期間付きの公開鍵更新と即時失効に対応します。
