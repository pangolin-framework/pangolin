---
title: 永続化キーリングとエンベロープ暗号化（KeyRing）
description: 標準ライブラリのみの security/keyring と3データベース対応ストアにより、JWT署名鍵・暗号化設定・OIDCシークレットのライフサイクルを一元管理します。
---

:::tip[New in v0.3.0]
本ページでは **v0.3.0** で追加された `security/keyring` と `security/keyring/database` による鍵ローテーション、即時失効、冪等な自動初期化、AES-256-GCM エンベロープ暗号化を解説します。
:::

## 統一された KeyRing が必要な理由

実運用アプリケーションでは複数の暗号鍵を同時に管理する必要があります：
- 自前発行 Access JWT の署名鍵（`HS256`、`EdDSA`、`ES256`、`RS256`）、
- 機密設定を暗号化保存する鍵（`AES-256-GCM`）、
- 動的 OIDC プロバイダーの `client_secret` 暗号化鍵。

`security/keyring` はすべての用途の鍵ライフサイクル（`active` → `retiring` → `revoked`）を単一ポートに集約し、ログ・監査・APIレスポンスへの漏洩を防ぎます。

---

## 1. 漏洩防止プリミティブ（`SecretBytes` と `Key`）

- `keyring.SecretBytes` および `keyring.Key` は、`String()`、`GoString()`、`MarshalJSON()`、`MarshalText()`、`slog.LogValue()` のすべてで `"[REDACTED]"` または非機密の `KeyMetadata` のみを出力します。

---

## 2. 3データベース永続化と冪等な自動初期化

`security/keyring/database` は `persistence/database.Dialect` を通じて **PostgreSQL / MySQL 8.4 / SQLite** に対応します（マイグレーション `4200001_keyring.sql`、`MigrationsFor(engine)`）：

```go
package main

import (
	"context"
	"database/sql"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
)

func setupKeyRing(ctx context.Context, db *sql.DB, dialect dbport.Dialect, kek keyring.EnvelopeEncryptor) (*keyring.Manager, keyring.EnvelopeEncryptor, error) {
	store, err := keyringdb.NewStore(db, dialect, kek)
	if err != nil {
		return nil, nil, err
	}
	mgr, err := keyring.NewManager(store, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgEd25519,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		keyring.PurposeOIDCSecret:         keyring.AlgAES256GCM,
	}))
	if err != nil {
		return nil, nil, err
	}
	enc, err := keyring.NewAESGCMEncryptor(mgr, true)
	return mgr, enc, err
}
```

- **競合しない自動初期化**：`UNIQUE(active_purpose)` + `CHECK` 制約により、複数インスタンス同時起動でも用途ごとに唯一の `active` 鍵へ収束します。
- **無停止ローテーションと即時失効**：`Rotate` は旧鍵を `retiring` へ降格して検証・復号の猶予期間を確保し、`Revoke` は即座に利用を拒否します。
- **静的設定モード**：DB保存を避ける環境では `keyring.LoadStaticStoreFromConfig` を利用できます。

---

## 3. エンベロープ暗号化フォーマット（`EnvelopeEncryptor`）

`keyring.AESGCMEncryptor` は `pgk1:<base64url(kid)>.<base64url(nonce)>.<base64url(ciphertext)>` 形式を出力し、`purpose`・`kid`・呼び出し元の `aad` を GCM Associated Data に束縛してテナント間・キー間の暗号文移植攻撃を防ぎます。
