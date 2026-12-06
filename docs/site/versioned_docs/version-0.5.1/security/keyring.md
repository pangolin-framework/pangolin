---
title: 持久化金鑰庫與信封加密（KeyRing）
sidebar_label: 金鑰庫（KeyRing）
description: 從零理解為什麼正式應用需要統一的 KeyRing，學會用純標準庫的 security/keyring 與跨三庫持久化管理 JWT 簽章、設定加密與 OIDC 憑證金鑰，並安全完成零停機輪換與即時撤銷。
---

> **你在架構中的位置**：`應用啟動組裝` **`[ security/keyring（統一金鑰生命週期 + AES-256-GCM 信封加密）]`** `→ 供 JWT 簽發 / 加密設定 / OIDC Provider 共用`
>
> **前置建議**：先閱讀[應用設定](../fundamentals/configuration.mdx)與[中立資料存取](../data/database.md)。

:::tip[New in v0.3.0]
本頁介紹 **v0.3.0** 新增的 `security/keyring` 與 `security/keyring/database`，全程僅使用 Go 標準庫（零外部加密相依），並支援 **PostgreSQL、MySQL 8.4 與 SQLite**。
:::

## 為什麼不能只把一把密鑰寫在環境變數裡？

第一次開發後端系統時，大家最直覺的做法通常是寫一個 `JWT_SECRET=my-secret` 環境變數，同時拿它來簽 Token、甚至拿來加密資料庫裡的第三方 API Key。但系統上線後很快會遇到四個棘手問題：

1. **換金鑰會讓全站使用者瞬間被登出**：直接改環境變數重啟，所有舊 Token 馬上驗簽失敗、資料庫裡用舊金鑰加密的設定全部解不開。
2. **多用途混用金鑰風險極高**：JWT 簽章（例如 `EdDSA`／`HS256`）與資料加密（`AES-256-GCM`）混用同一把密鑰，一旦某處洩漏就全面失守。
3. **日誌與除錯意外外洩**：一不小心把包含密鑰的 struct 印進 `slog.Info` 或回傳成 JSON，明文金鑰就直接留在 log 系統裡。
4. **單一 Binary／自架部署門檻高**：對想用單一執行檔 + SQLite 快速自架的使用者來說，每次安裝前都得手動產生三四組 Base64 金鑰非常容易配錯。

panGOlin 的 `security/keyring` 用**用途（`purpose`）**隔離每類金鑰，用**三態生命週期**實現零停機輪換，並在型別層從根本封死密鑰外洩路徑。

---

## 1. 金鑰的三態生命週期與用途常數

在 `security/keyring` 中，每個用途（例如 `keyring.PurposeJWTSigning`、`keyring.PurposeSettingsEncryption`、`keyring.PurposeOIDCSecret`）都各自獨立管理自己的金鑰版本：

```text
  [active]    ── 每個 purpose 同時「最多只有一把」
     │           ✔ 用於簽發新 JWT／加密新資料
     │           ✔ 用於驗證舊 JWT／解密舊資料
     │
     ▼  呼叫 mgr.Rotate(ctx, purpose, alg)（單一資料庫交易內原子切換）
  [retiring]  ── 舊金鑰自動降級，新金鑰立即成為 active
     │           ✘ 不再簽發新 Token 或加密新資料
     │           ✔ 寬限期內仍可驗證既有 JWT、解密既有密文（零停機！）
     │
     ▼  寬限期結束或發生外洩，呼叫 mgr.Revoke(ctx, purpose, keyID)
  [revoked]   ── 永久失效
                 ✘ 所有驗證與解密立即 fail-closed 拒絕（ErrKeyRevoked）
```

| 內建用途常數 | 常見用途 | 建議演算法 |
|---|---|---|
| `keyring.PurposeJWTSigning` (`"jwt.signing"`) | `modules/identity` / `security/authn.KeyRingJWT` 自簽 Access JWT | `keyring.AlgEd25519` (`"EdDSA"`)、`AlgES256`、`AlgRS256`、`AlgHS256` |
| `keyring.PurposeSettingsEncryption` (`"settings.encryption"`) | `platform/settings` 敏感設定與 TOTP 密鑰加密 | `keyring.AlgAES256GCM` (`"AES-256-GCM"`) |
| `keyring.PurposeOIDCSecret` (`"oidc.secret"`) | `modules/identity/oidc` 動態 Provider `client_secret` 加密 | `keyring.AlgAES256GCM` (`"AES-256-GCM"`) |
| `keyring.PurposeRequestSigning` (`"request.signing"`) | 內部簽章或 Webhook 密鑰 | `keyring.AlgHS256` 或 `keyring.AlgEd25519` |

### 怎麼挑最適合的儲存模式？

| 部署情境 | 建議方案 | 優點與注意事項 |
|---|---|---|
| **單一 Binary／SQLite 自架（零配鑰開箱即用）** | `keyringdb.NewStore(db, dialect, nil)` + `keyring.WithAutoInit(...)` | 首次啟動自動產生並寫入資料庫；多實例同時啟動也會靠 `UNIQUE(active_purpose)` 原子收斂到同一把金鑰 |
| **正式多節點環境（PostgreSQL / MySQL）** | `keyringdb.NewStore(db, dialect, kekWrapper)` + `keyring.WithAutoInit(...)` | DB 裡存的是被主金鑰（KEK，來自環境變數或外部 KMS）再次信封加密後的密文，即使 DB 備份外洩也無法解出金鑰 |
| **高合規唯讀環境（金鑰全由 KMS／環境變數管控）** | `keyring.LoadStaticStoreFromConfig(cfg, "keyring")` | 金鑰不落地資料庫；`Rotate`/`Revoke` 回 `ErrReadOnly`，由外部 Secret Manager 負責輪換 |

---

## 2. 安裝資料庫遷移並組裝 `Manager` 與 `AESGCMEncryptor`

### 步驟 1：套用跨三庫遷移（`4200001_keyring.sql`）

```go title="將 KeyRing 加入跨三庫遷移清單 ✅"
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

### 步驟 2：建立 `keyring.Manager` 與 `AESGCMEncryptor`

```go title="組裝持久化 KeyRing 與 AES-256-GCM 信封加密器 ✅"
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
	masterKEK []byte, // 選填：32 bytes；傳 nil 則採零配鑰模式直接落地
) (*keyring.Manager, keyring.EnvelopeEncryptor, error) {
	// 1.（選用）若有 32-byte 主金鑰，建立 KEK 包裝器保護 DB 中的金鑰材料。
	var wrapper keyring.EnvelopeEncryptor
	if len(masterKEK) > 0 {
		var err error
		wrapper, err = keyring.NewStaticEncryptor("keyring.wrap", "kek-v1", masterKEK)
		if err != nil {
			return nil, nil, err
		}
	}

	// 2. 建立跨三資料庫 Store（不接管 db.Close()）。
	store, err := keyringdb.NewStore(db, dialect, wrapper)
	if err != nil {
		return nil, nil, err
	}

	// 3. 建立 Manager 並宣告各用途的自動初始化演算法。
	mgr, err := keyring.NewManager(store, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgEd25519,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		keyring.PurposeOIDCSecret:         keyring.AlgAES256GCM,
	}))
	if err != nil {
		return nil, nil, err
	}

	// 4. 建立 AES-256-GCM 信封加密器（第二參數 true 表示允許解密 retiring 舊金鑰密文）。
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

## 3. 信封加密與解密（綁定 `AAD` 防止跨租戶密文移植）

呼叫 `Encrypt`／`Decrypt` 時，請把「這筆密文的擁有者與欄位鍵」寫進 `aad`（Additional Authenticated Data）。`AESGCMEncryptor` 會產出 `pgk1:<b64(kid)>.<b64(nonce)>.<b64(ciphertext)>`，並將 `purpose`、`kid` 與 `aad` 一併認證——若密文被移植到其他租戶或欄位，解密會立即回傳 `ErrDecryptFailed`：

```go title="以 AES-256-GCM 信封加密與解密敏感欄位 ✅"
func sealAndOpenSecret(ctx context.Context, enc keyring.EnvelopeEncryptor, tenantID, keyName string, plaintext []byte) ([]byte, []byte, error) {
	aad := []byte(tenantID + ":" + keyName)

	// 加密：自動使用目前 active 金鑰並嵌入 kid
	ciphertext, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, plaintext, aad)
	if err != nil {
		return nil, nil, err
	}

	// 解密：自動依密文內嵌 kid 查找對應金鑰（支援 active 與 retiring）並驗證 AAD
	opened, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ciphertext, aad)
	return ciphertext, opened, err
}
```

---

## 4. 輪換與撤銷金鑰（`Rotate` / `Revoke`）

當你需要定期輪換金鑰，或在寬限期結束／懷疑外洩時撤銷舊金鑰，各自呼叫對應管理操作即可：

```go title="零停機輪換金鑰（Rotate）與寬限期後撤銷舊金鑰（Revoke） ✅"
// 1. 定期輪換：原子將目前 active 金鑰降級為 retiring，並啟用全新 active 金鑰。
//    寬限期內舊 JWT 仍可驗簽、舊密文仍可解密，全站零停機。
func rotateEncryptionKey(ctx context.Context, mgr *keyring.Manager) (keyring.KeyMetadata, error) {
	newKey, err := mgr.Rotate(ctx, keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM)
	if err != nil {
		return keyring.KeyMetadata{}, err
	}
	return newKey.Metadata(), nil
}

// 2. 確認舊資料已重加密（或發生金鑰外洩）後立即撤銷指定 keyID；之後所有驗證／解密即刻拒絕。
func revokeOldKey(ctx context.Context, mgr *keyring.Manager, oldKeyID string) error {
	return mgr.Revoke(ctx, keyring.PurposeSettingsEncryption, oldKeyID)
}
```

---

## 5. 直接搭配 `authn.KeyRingJWT` 簽發與驗證 JWT

如果你不使用完整的 `modules/identity`，也可以直接把 `keyring.KeyRing` 傳給 `security/authn.NewKeyRingJWT`（支援 `EdDSA`、`ES256`、`RS256`、`HS256`）並掛進 `identity.Pipeline`：

```go title="用 KeyRing 直接建立自簽 JWT 簽發與驗證器 ✅"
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
			// 選填：每次驗簽時即時核對帳號是否停權或 Revision 變更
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

## 6. 內建防洩漏設計：`SecretBytes` 與 `Key`

`keyring.SecretBytes` 與 `keyring.Key` 已實作五種標準輸出防護，避免除錯或序列化意外把密鑰寫進日誌：
- `fmt.Sprintf("%s", k)` / `fmt.Sprintf("%#v", k)` → 只印出非機密欄位與 `Material:[REDACTED]`
- `json.Marshal(k)` → 只序列化 `KeyMetadata`（`id`、`purpose`、`algorithm`、`state`、`created_at`、`expires_at`），**完全不含金鑰位元組**
- `slog.Info("loaded key", "key", k)` → 透過 `LogValue()` 只寫出結構化 metadata
- `SecretBytes.Bytes()` 永遠回傳防禦性副本，且使用完可呼叫 `Zero()` 清除記憶體

---

## 7. 常見誤區

- **❌ 誤區：把 `aad` 永遠傳 `nil` 或固定常數**
  若不把租戶 ID 與欄位名稱放進 `aad`，攻擊者若能竄改資料庫某列，就能把租戶 A 的加密欄位複製到租戶 B 騙系統解密。
- **❌ 誤區：輪換金鑰後立刻 `Revoke` 舊金鑰**
  若有 15 分鐘效期的 Access JWT 或尚未重加密的設定列，請讓舊金鑰先停在 `retiring` 至少大於 Access JWT 最大效期（或完成資料重加密）後再 `Revoke`。
- **❌ 誤區：用 KEK 加密存入 DB 後，重啟時忘了帶原本的 `masterKEK`**
  資料庫中標記 `wrapped = true` 的列在沒有 `Wrapper` 時會明確 fail-closed 回 `ErrDecryptFailed`，不會靜默降級。

## 下一步

- 前往 **[內建認證模組總覽](auth-modules/overview.md)** 把這座 KeyRing 接上帳號登入與 OIDC，或前往 **[分層設定與加密設定](../platform/settings.mdx)** 保護應用程式機密參數。
