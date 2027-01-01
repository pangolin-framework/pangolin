---
title: SCIM 2.0 企業ディレクトリ同期（modules/scim）
sidebar_label: SCIM 2.0 プロビジョニング
description: panGOlin v0.12.0 純標準ライブラリ SCIM 2.0（RFC 7643 / 7644）プロビジョニングガイド。Entra ID / Okta PATCH 互換、許可リストフィルタ、If-Match 楽観ロック、単一 UOW 即時失効を解説します。
---

:::tip[New in v0.12.0]
`modules/scim`・`modules/scim/database`（マイグレーション `4970005_scim.sql`）・`modules/scim/http` は **v0.12.0** で追加された 100% 純 Go 標準ライブラリの RFC 7643 / 7644 ディレクトリプロビジョニングモジュールです。**PostgreSQL `FORCE RLS`・MySQL 8.4・SQLite** に対応しています。
:::

## 1. RFC 7643 / 7644 エンドポイント

`modules/scim/http` をマウントすると、以下の標準プロビジョニングエンドポイントが公開されます：

- **ルート**：`/scim/v2/{ServiceProviderConfig,Schemas,ResourceTypes,Users,Groups}`
- **メディアタイプ**：`application/scim+json`
- **セキュリティ制御**：`scim.provision` 権限検査・1 MiB リクエスト上限・任意レート制限を強制します。
- **初期アカウント状態**：`CreateUser` は `InitialState: identity.StateActive` を明示します（`StateSuspended` からのみ復帰を許す厳格な `identity.Service.ActivateAccountSystem` 遷移に適合）。

## 2. Entra ID / Okta PATCH 互換・許可リストフィルタ・楽観ロック

- **Entra ID / Okta PATCH 互換**：`ApplyUserPatch`／`ApplyGroupPatch` は大文字混在の `op`、`"True"`／`"False"` 文字列ブール、パスなしエンタープライズ URN オブジェクト、`emails[type eq "work"].value`・`members[value eq "..."]` フィルタパスに対応します。
- **許可リストフィルタ変換**：`ParseFilter` は長さ 1024・深さ 8 に制限し、大文字小文字を区別しない演算子を受け付け、インデックス済み許可リスト属性のみパラメータ化 `persistence/database.WhereBuilder` へ変換して SQL インジェクションと全表スキャンを防ぎます。
- **`If-Match` 楽観ロック**：
  - ユーザーとグループの `PUT`・`PATCH`・`DELETE` で単一リクエストごとに `Service.WithIfMatch` を指定できます。
  - バージョンが古い場合は **`412 Precondition Failed`**、名前が重複する場合は **`409 Conflict`** を返します。
  - ユーザーの `If-Match` が有効でも削除中にグループのバージョン競合が発生すると **`409 Conflict`** を返します（`Store.DeleteUser` は期待バージョンを確保した後にのみ失効コールバックを実行します）。
- **メールアドレス保持ルール**：
  - 明示的な主メールアドレスはメール形式のユーザー名より優先されます。
  - ユーザー無効化時や、ユーザー名がメール形式ではない連携アカウントへの `emails` 省略 `PUT` では既存のアドレスを保持します。
  - 連携アカウントのユーザー名をメールアドレスから通常名へ変更し `emails` を省略した場合（`PATCH` を含む）、元のメールアドレスを主アドレスとして保持します。

## 3. Origin 別ロール同期と単一 UOW 即時一括失効

- **Origin 分離ロール同期**：`Origin = "scim:<provider_id>"` で `policy.GrantStore.SyncOriginRoles` を呼び出し、`manual` や `oidc:*` のロールを誤削除しません。
- **単一書込 UOW での原子失効**：`active=false` または `DELETE /Users/{id}` を受信すると、プロビジョニング Store 間で共有する **単一の書込 UOW** 内で以下を原子実行します：
  1. `Identity.SuspendAccountSystem`（`Revision` を更新し全 Session / Refresh Token を失効）
  2. `APIKeys.RevokeCreatorBoundByUser`
  3. `OIDCRevoker.RevokeSubjectGrants`
  4. 当該 SCIM Origin のロール解除
  5. `platform/audit` への監査記録
- **ロールバックと再送耐性**：失効処理の失敗時はトランザクションをロールバックします。SCIM はコミット成功後にのみ成功応答を返し、無効化要求の再送時には再び失効処理を実行するため、各失効アダプタはリトライに耐えられる必要があります。

## 次のステップ

- アカウント状態遷移と `ActivateAccountSystem`：**[アカウントとログイン（`modules/identity`）](accounts.md)**。
- `Origin` 別ロール同期の仕組み：**[権限定義・ロール・多ソース同期](../permissions/definitions-and-grants.md)**。
- パスワードレス認証との組み合わせ：**[WebAuthn / Passkeys（`modules/identity/webauthn`）](webauthn.md)**。
