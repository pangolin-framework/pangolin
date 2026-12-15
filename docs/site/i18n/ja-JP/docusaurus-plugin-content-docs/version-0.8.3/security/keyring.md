---
title: 永続キーリングとエンベロープ暗号化（KeyRing）
sidebar_label: キーリング（KeyRing）
description: 本番アプリになぜ統一 KeyRing が必要なのかを基礎から理解し、Go 標準ライブラリのみの security/keyring と 3 データベース永続化で JWT 署名・設定暗号化・OIDC シークレットを管理し、ゼロダウンタイム輪換と即時失効を安全に行う手順を学びます。
---

> **アーキテクチャ上の位置づけ**：`アプリ起動時の組み立て` **`[ security/keyring（統一鍵ライフサイクル + AES-256-GCM エンベロープ暗号化）]`** `→ JWT 発行 / 暗号化設定 / OIDC Provider で共用`
>
> **前提のおすすめ**：先に[アプリケーション設定](../fundamentals/configuration.mdx)と[中立データベースアクセス](../data/database.md)をお読みください。

:::tip[New in v0.3.0]
本ページでは **v0.3.0** で追加された `security/keyring` と `security/keyring/database` を解説します。すべて Go 標準ライブラリのみで実装されており（外部暗号ライブラリ依存ゼロ）、**PostgreSQL・MySQL 8.4・SQLite** の 3 データベースに対応しています。
:::

## なぜ環境変数に 1 本の秘密鍵を書くだけではダメなのか？

初めてバックエンドサービスを作るとき、まず思いつくのは `JWT_SECRET=my-secret` のような環境変数を 1 つ用意して、トークン署名にも DB の外部 API キー暗号化にも使い回す方法です。しかし本番稼働すると次の 4 つの問題に直面します：

1. **鍵を変えた瞬間に全ユーザーが強制ログアウトされる**：環境変数を書き換えて再起動すると、既存 JWT がすべて検証エラーになり、旧鍵で暗号化された設定レコードも復号できなくなります。
2. **多用途で同じ鍵を使い回すリスクが大きい**：JWT 署名（`EdDSA`／`HS256`）とデータ暗号化（`AES-256-GCM`）で同じ秘密を共用すると、1 か所の漏えいで全体が崩壊します。
3. **ログやデバッグ出力でのうっかり漏えい**：秘密鍵を含む struct を `slog.Info` や JSON に出してしまい、平文の鍵がログ基盤へ流出します。
4. **単一バイナリ／セルフホスト導入のハードルが高い**：起動前に 3〜4 組の Base64 鍵を手動生成するのは煩雑でミスが起きやすいです。

panGOlin の `security/keyring` は **用途（`purpose`）による分離**・**3 状態ライフサイクルによるゼロダウンタイム輪換**・**Go 型レベルでの漏えい防止** でこれらを解決します。

---

## 1. 鍵の 3 状態ライフサイクルと用途定数

```text
  [active]    ── 各 purpose ごとに同時に「最大 1 本だけ」存在
     │           ✔ 新規 JWT の署名 / 新規データの暗号化に使用
     │           ✔ 既存 JWT の検証 / 既存データの復号に使用
     │
     ▼  mgr.Rotate(ctx, purpose, alg)（単一 DB トランザクションで原子的に切替）
  [retiring]  ── 旧鍵は自動で降格し、新しい鍵が即座に active へ
     │           ✘ 新規トークン署名や新規暗号化には使われない
     │           ✔ 猶予期間中は既存 JWT の検証と既存暗号文の復号を継続可能（ゼロダウンタイム！）
     │
     ▼  猶予期間終了または漏えい疑い時 → mgr.Revoke(ctx, purpose, keyID)
  [revoked]   ── 永久無効化
                 ✘ すべての検証と復号を即座に fail-closed 拒否（ErrKeyRevoked）
```

| 組み込み用途定数 | 主な用途 | 推奨アルゴリズム |
|---|---|---|
| `keyring.PurposeJWTSigning` (`"jwt.signing"`) | `modules/identity` / `security/authn.KeyRingJWT` の Access JWT 署名 | `keyring.AlgEd25519` (`"EdDSA"`), `AlgES256`, `AlgRS256`, `AlgHS256` |
| `keyring.PurposeSettingsEncryption` (`"settings.encryption"`) | `platform/settings` の機密設定および TOTP シークレット暗号化 | `keyring.AlgAES256GCM` (`"AES-256-GCM"`) |
| `keyring.PurposeOIDCSecret` (`"oidc.secret"`) | `modules/identity/oidc` 動的 Provider の `client_secret` 暗号化 | `keyring.AlgAES256GCM` (`"AES-256-GCM"`) |
| `keyring.PurposeRequestSigning` (`"request.signing"`) | 内部リクエスト署名や Webhook HMAC 鍵 | `keyring.AlgHS256` または `keyring.AlgEd25519` |

### 保存モードの選び方

| デプロイ形態 | 推奨構成 | メリットと注意点 |
|---|---|---|
| **単一バイナリ／SQLite セルフホスト（ゼロ設定）** | `keyringdb.NewStore(db, dialect, nil)` + `keyring.WithAutoInit(...)` | 初回起動時に自動生成・永続化；複数インスタンス同時起動でも `UNIQUE(active_purpose)` で 1 本に収束 |
| **本番マルチノード環境（PostgreSQL / MySQL）** | `keyringdb.NewStore(db, dialect, kekWrapper)` + `keyring.WithAutoInit(...)` | 環境変数や KMS 由来のマスター鍵（KEK）で二重エンベロープ暗号化し、DB バックアップ流出を防御 |
| **厳格な読み取り専用コンプライアンス** | `keyring.LoadStaticStoreFromConfig(cfg, "keyring")` | DB へ書き込まず、`Rotate`/`Revoke` は `ErrReadOnly` を返す |

---

## 2. マイグレーション適用と `Manager`・`AESGCMEncryptor` の組み立て

### ステップ 1：3DB 対応マイグレーション（`4200001_keyring.sql`）

```go title="KeyRing を 3DB 対応マイグレーション一覧へ追加 ✅"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
)

func migrateKeyRing(ctx context.Context, adminDB *sql.DB, dialect dbport.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"keyring": keyringdb.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4200001, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "keyring", Directory: "keyring"},
	})
}
```

### ステップ 2：`keyring.Manager` と `AESGCMEncryptor` の構築

```go title="永続 KeyRing と AES-256-GCM エンベロープ暗号化器の組み立て ✅"
package main

import (
	"context"
	"database/sql"
	"fmt"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
)

func setupKeyRing(
	ctx context.Context,
	db *sql.DB,
	dialect dbport.Dialect,
	masterKEK []byte, // 任意：32 bytes。nil の場合はゼロ設定の自動初期化モード
) (*keyring.Manager, keyring.EnvelopeEncryptor, error) {
	// 1.（任意）32-byte マスター鍵で DB 内の鍵材料を KEK ラップする。
	var wrapper keyring.EnvelopeEncryptor
	if len(masterKEK) > 0 {
		var err error
		wrapper, err = keyring.NewStaticEncryptor("keyring.wrap", "kek-v1", masterKEK)
		if err != nil {
			return nil, nil, err
		}
	}

	// 2. 3DB 対応 Store を生成（db.Close() の所有権は奪わない）。
	store, err := keyringdb.NewStore(db, dialect, wrapper)
	if err != nil {
		return nil, nil, err
	}

	// 3. Manager を作成し、用途ごとの自動初期化アルゴリズムを宣言する。
	mgr, err := keyring.NewManager(store, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgEd25519,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		keyring.PurposeOIDCSecret:         keyring.AlgAES256GCM,
	}))
	if err != nil {
		return nil, nil, err
	}

	// 4. AES-256-GCM エンベロープ暗号化器を作成（第 2 引数 true は retiring 鍵での復号を許可）。
	enc, err := keyring.NewAESGCMEncryptor(mgr, true)
	if err != nil {
		return nil, nil, err
	}

	if _, err := mgr.Active(ctx, keyring.PurposeSettingsEncryption); err != nil {
		return nil, nil, fmt.Errorf("init keyring: %w", err)
	}
	return mgr, enc, nil
}
```

---

## 3. エンベロープ暗号化と復号（`AAD` 束縛によるクロステナント差し替え防止）

`Encrypt`／`Decrypt` を呼ぶときは、必ず「誰のどの項目か」を `aad` に含めます。`AESGCMEncryptor` は `pgk1:<b64(kid)>.<b64(nonce)>.<b64(ciphertext)>` を生成し、`purpose`・`kid`・`aad` を一括認証します（別テナントへ差し替えると即座に `ErrDecryptFailed`）：

```go title="AES-256-GCM と AAD で機密フィールドを暗号化・復号 ✅"
func sealAndOpenSecret(ctx context.Context, enc keyring.EnvelopeEncryptor, tenantID, keyName string, plaintext []byte) ([]byte, []byte, error) {
	aad := []byte(tenantID + ":" + keyName)

	// 暗号化：現在の active 鍵を使い kid を自動埋め込み
	ciphertext, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, plaintext, aad)
	if err != nil {
		return nil, nil, err
	}

	// 復号：埋め込み kid から鍵を自動探索（active / retiring 対応）し AAD を検証
	opened, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ciphertext, aad)
	return ciphertext, opened, err
}
```

---

## 4. 鍵の輪換と失効（`Rotate` / `Revoke`）

```go title="ゼロダウンタイム輪換（Rotate）と猶予期間後の失効（Revoke） ✅"
// 1. 定期輪換：現在の active 鍵を retiring へ降格し、新しい active 鍵を原子的に作成。
//    猶予期間中は旧 JWT 検証・旧暗号文復号も継続可能。
func rotateEncryptionKey(ctx context.Context, mgr *keyring.Manager) (keyring.KeyMetadata, error) {
	newKey, err := mgr.Rotate(ctx, keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM)
	if err != nil {
		return keyring.KeyMetadata{}, err
	}
	return newKey.Metadata(), nil
}

// 2. 旧データの再暗号化完了後（または漏えい疑い時）に旧鍵を即時失効。
func revokeOldKey(ctx context.Context, mgr *keyring.Manager, oldKeyID string) error {
	return mgr.Revoke(ctx, keyring.PurposeSettingsEncryption, oldKeyID)
}
```

---

## 5. `authn.KeyRingJWT` による単体 JWT 署名・検証

完全な `modules/identity` を使わない構成でも、`keyring.KeyRing` を直接 `security/authn.NewKeyRingJWT`（`EdDSA`・`ES256`・`RS256`・`HS256` 対応）へ渡して `identity.Pipeline` へ接続できます：

```go title="KeyRing 直結の単体 JWT 発行・検証器を作成 ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/security/authn"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func setupStandaloneKeyRingJWT(kr keyring.KeyRing) (*authn.KeyRingJWT, *secid.Pipeline, error) {
	jwtSvc, err := authn.NewKeyRingJWT(kr, authn.KeyRingJWTConfig{
		Purpose:   keyring.PurposeJWTSigning,
		Issuer:    "https://auth.example.com",
		Audience:  "my-api",
		AccessTTL: 15 * time.Minute,
		AccountChecker: func(ctx context.Context, claims authn.TokenClaims) error {
			// 任意：トークン検証ごとにアカウント停止や Revision をリアルタイム照合
			return nil
		},
	})
	if err != nil {
		return nil, nil, err
	}
	pipe, err := secid.NewPipeline(jwtSvc)
	return jwtSvc, pipe, err
}
```

---

## 6. 標準搭載の漏えい防止：`SecretBytes` と `Key`

`keyring.SecretBytes` と `keyring.Key` は 5 種類の出力保護を備えます：
- `fmt.Sprintf("%s", k)` / `fmt.Sprintf("%#v", k)` → 非機密メタデータと `Material:[REDACTED]` のみ出力
- `json.Marshal(k)` → `KeyMetadata` のみシリアライズし、**生の鍵バイトは一切出力しない**
- `slog.Info("loaded key", "key", k)` → `LogValue()` で構造化メタデータのみ記録
- `SecretBytes.Bytes()` は常に防御コピーを返し、`Zero()` でメモリ消去可能

---

## 7. よくある落とし穴

- **❌ 落とし穴：`aad` にいつも `nil` や固定文字列を渡す**
  テナント ID と項目名を `aad` に縛らないと、DB 行を改ざんできる攻撃者がテナント A の暗号文をテナント B へ移植できてしまいます。
- **❌ 落とし穴：`Rotate` 直後に旧鍵をすぐ `Revoke` する**
  旧鍵は少なくとも Access JWT 最大有効期限（または再暗号化完了）まで `retiring` に留めてから `Revoke` してください。
- **❌ 落とし穴：KEK ラップ保存後に `masterKEK` なしで再起動する**
  `wrapped = true` の行は `Wrapper` が無いと明確に fail-closed（`ErrDecryptFailed`）になります。

## 次のステップ

- **[組み込み認証モジュール概要](auth-modules/overview.md)** でユーザーログインや OIDC と接続するか、**[階層型設定と暗号化設定](../platform/settings.mdx)** で機密設定を保護しましょう。
