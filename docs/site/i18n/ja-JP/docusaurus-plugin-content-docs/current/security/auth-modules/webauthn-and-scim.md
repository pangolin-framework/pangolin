---
title: WebAuthn / Passkeys と SCIM 2.0 ディレクトリ同期
description: panGOlin v0.12.0 純標準ライブラリ WebAuthn / Passkeys（AAL3 パスワードレス認証）および SCIM 2.0（RFC 7643 / 7644 プロビジョニング・即時失効）ガイド。
---

# WebAuthn / Passkeys と SCIM 2.0 ディレクトリ同期

## 1. WebAuthn / Passkeys（`modules/identity/webauthn`）

100% 純 Go 標準ライブラリで実装されています（マイグレーション `4970004_identity_webauthn.sql`、PostgreSQL `FORCE RLS` / MySQL 8.4 / SQLite 対応）。

- **厳格な RFC 8949 CBOR / COSE**：`ES256`（P-256）、`EdDSA`（Ed25519）、`RS256`（RSA `>= 2048`-bit）に対応し、不定長・16 層超のネスト・重複マップキー・不正 UTF-8 を拒否します。
- **単一使用チャレンジと Origin 検証**：ワイルドカードや非 HTTPS の `AllowedOrigins` を起動時に拒否し（`AllowLocalhostHTTP` 明示指定時のみローカル HTTP 許可）、`platform/cache.EphemeralStore` で原子的に消費します。
- **同期 Passkey 互換クローン検知**：`(stored > 0 || incoming > 0) && incoming <= stored` のみクローン異常として凍結（`ErrCloneDetected`）し、`0 → 0` の同期型 Passkey は正常に許可します。
- **ロックアウト保護と統合**：`DeleteCredential` は最後の認証要素の削除を拒否します（`ErrLastFactorProtected`）。`NewMFAProvider`（AMR `"webauthn"`）と疎結合 `ACRProvider`（`urn:pangolin:acr:aal3`）を提供します。

## 2. SCIM 2.0 ディレクトリ同期（`modules/scim`）

100% 純 Go 標準ライブラリで実装されています（マイグレーション `4970005_scim.sql`・`modules/scim/http`）。

- **RFC 7643 / 7644 エンドポイント**：`/scim/v2/{ServiceProviderConfig,Schemas,ResourceTypes,Users,Groups}` を `application/scim+json` で提供し、`scim.provision` 権限・1 MiB 上限・任意レート制限を強制します。
- **Entra ID / Okta 互換 PATCH と許可リストフィルタ**：
  - 大文字混在の `op`、`"True"` / `"False"` 文字列ブール、パスなしエンタープライズ URN マップ、`emails[type eq "work"].value`・`members[value eq "..."]` に対応します。
  - `ParseFilter` は長さ 1024・深さ 8 に制限し、インデックス済み許可リスト属性のみ `persistence/database.WhereBuilder` へ変換します。
- **Origin 別ロール同期**：`Origin = "scim:<provider_id>"` で `policy.GrantStore.SyncOriginRoles` を呼び出し、`manual` や `oidc:*` のロールを誤削除しません。
- **即時一括失効**：`active=false` または `DELETE /Users/{id}` 時に **単一の書込 UOW** 内でアカウント停止・全 Session / Refresh Token 失効・`APIKeys.RevokeCreatorBoundByUser`・`OIDCRevoker.RevokeSubjectGrants`・SCIM ロール解除・`platform/audit` 記録を原子実行します。

更新前に identity のマイグレーション `4970006` を適用し、OP に `identityadapter.WebAuthnACR` を接続します。既存のセッションで AAL3 を取得するには WebAuthn で再認証してください。複製検出時はログインのロールバック後に別のトランザクションで資格情報を凍結し、監査記録を保存します。プロセス内のフックの失敗を監視してください。SCIM はコミット後に成功を返し、無効化要求の再送時も失効処理を行います。

SCIM のユーザーとグループの PUT、PATCH、DELETE では `If-Match` を指定できます。バージョンが古い場合は 412、名前が重複する場合は 409 を返します。メール形式でないユーザー名を無効化するとき、メールアドレスを省略すると既存の値を保持します。

ユーザーの If-Match が有効でも、削除中にグループのバージョンが競合すると 409 を返します。連携アカウントのユーザー名をメールアドレスから通常の名前に変更し、メールアドレスを省略した場合、元のアドレスを主アドレスとして保持します。

パスキーによるログインでも、パスワードと WebAuthn の併用でも、`SessionAuthenticationStore` が認証方法、セッション、初回のリフレッシュトークンを同じトランザクションで保存します。MFA のフラグや TOTP だけでは AAL3 を取得できません。一括失効では存在しないことを確認したセッションをスキップします。通常のログアウトではエラーを返します。
