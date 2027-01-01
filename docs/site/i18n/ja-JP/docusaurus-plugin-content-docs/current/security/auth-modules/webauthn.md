---
title: WebAuthn / Passkeys パスワードレス認証（modules/identity/webauthn）
sidebar_label: WebAuthn / Passkeys
description: panGOlin v0.12.0 純標準ライブラリ WebAuthn / Passkeys（AAL3 フィッシング耐性認証）統合ガイド。厳格な CBOR/COSE、単一使用チャレンジ、クローン検知、SessionAuthenticationStore 原子コミットを解説します。
---

:::tip[New in v0.12.0]
`modules/identity/webauthn` と `modules/identity/webauthn/database` は **v0.12.0** で追加された 100% 純 Go 標準ライブラリのパスワードレス認証モジュールです（マイグレーション `4970004_identity_webauthn.sql`、および `modules/identity/database` マイグレーション `4970006_identity_session_webauthn.sql`）。**PostgreSQL `FORCE RLS`・MySQL 8.4・SQLite** に対応しています。
:::

## 1. コア機能と純標準ライブラリ CBOR / COSE

`modules/identity/webauthn` はサードパーティの CBOR／COSE 依存なしで WebAuthn 検証コアを実装しています：

- **厳格な RFC 8949 CBOR / COSE 検証**：`ES256`（`-7`・P-256）、`EdDSA`（`-8`・Ed25519）、`RS256`（`-257`・RSA `>= 2048`-bit）にネイティブ対応し、不定長・16 層超のネスト・256 要素超・重複マップキー・不正 UTF-8 を拒否します。
- **`AuthenticatorData`・`AttestationObject` 解析**：登録および認証時のデータを厳格に検証します。
- **単一使用チャレンジと Origin 保護**：起動時にワイルドカードや非 HTTPS の `AllowedOrigins` を拒否します（ローカル検証時のみ `AllowLocalhostHTTP` を明示指定）。チャレンジは `platform/cache.EphemeralStore` の `GetAndDelete` で原子的に消費しリプレイを防止します。

## 2. クローン検知と最終要素ロックアウト保護

- **同期 Passkey 互換のクローン検知**：WebAuthn Level 2/3 に従い、`(stored > 0 || incoming > 0) && incoming <= stored` の場合のみクローン異常として `ErrCloneDetected` を返します。`0 → 0` の同期型 Passkey は正常に認証できます。
- **ロールバック後の独立凍結・監査**：ログイントランザクションがロールバックされた場合、クローン検知はルート UOW がリソースを解放した後に別トランザクションで資格情報を凍結し監査ログを記録します。プロセス内フックのため失敗監視を行ってください。
- **最終要素の保護**：`DeleteCredential` は最後の有効認証要素の削除を拒否します（`ErrLastFactorProtected`）。

## 3. Identity Session・OIDC サーバー AAL3 連携

- **マイグレーション `4970006` と `SessionAuthenticationStore`**：更新前に `modules/identity/database` の `4970006_identity_session_webauthn.sql` を適用し、Identity Store に `identity.SessionAuthenticationStore` を実装させます。
- **認証方式証跡の原子コミット**：パスキー単独ログインおよびパスワード＋WebAuthn の併用では、`SessionAuthenticationStore` が認証方法・セッション・初回リフレッシュトークンを同一トランザクションで原子保存します。
- **MFA と AAL3 の意味論**：
  - `NewMFAProvider`（AMR `"webauthn"`）と疎結合の `ACRProvider`（`urn:pangolin:acr:aal3`）を提供し、`identityadapter.WebAuthnACR` で `modules/oidcserver` に接続できます。
  - ユーザー検証（UV）を伴わないパスキーは認証方法のみ記録し、MFA 保証は付与しません。
  - MFA フラグや TOTP だけでは AAL3 を取得できません。`ACRProvider` は同一テナント・アカウントの有効な WebAuthn 検証済みセッションと有効な資格情報を必須とします。
  - `4970006` 適用前の既存セッションは AAL3 取得のために WebAuthn で再認証が必要です。
- **失効とログアウト**：一括失効では存在しないことを確認したセッションをスキップできますが、通常のログアウトはエラーを呼び出し元へ返します。

## 次のステップ

- アカウント・セッション・`SessionAuthenticationStore` を確認する：**[アカウントとログイン（`modules/identity`）](accounts.md)**。
- OpenID Provider（OP）への AAL3 連携：**[OIDC サーバー](oidcserver.md)**。
- 企業ディレクトリ同期と即時一括失効：**[SCIM 2.0 プロビジョニング（`modules/scim`）](scim.md)**。
