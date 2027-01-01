---
title: 裝置金鑰登入（modules/deviceauth，已作廢）
sidebar_label: 裝置金鑰登入（已作廢）
description: 完整教學如何組裝 panGOlin 的 modules/deviceauth 模組：跨三庫遷移、瀏覽器核准 URL 與公鑰指紋確認、Challenge-Response 接入 identity.Pipeline、Ed25519 HTTP 請求簽章中介層、CLI 端簽章程式碼與雙重證明金鑰輪換。
---

> **你在架構中的位置**：`本機 CLI / 桌面端（Ed25519 私鑰永不離機）→` **`[ modules/deviceauth（瀏覽器核准 + Challenge-Response + HTTP 請求簽章防重放）]`** `→ PrincipalUser 存取管理 API`
>
> **前置建議**：先閱讀[內建認證模組總覽](overview.md)與[帳號與登入（Identity）](accounts.md)（瀏覽器核准階段需由已登入使用者授權）。

:::caution[Deprecated in v0.6.0]
`modules/deviceauth` 與 `modules/deviceauth/database` 已於 **v0.6.0** 宣告作廢，僅保留作為舊版相容維持編譯與既有測試，**新專案請勿再導入**。其註冊期先產生確認碼的方向與固定 4 標頭時間窗簽章格式不符合 **Public-Key Challenge-Response Authentication with Out-of-Band Enrollment** 與 **RFC 10027 Section 6.1.16** 規範。

請全面改用新模組 **[公鑰帶外註冊與挑戰—回應認證（`modules/pubkeyauth`）](pubkey-auth.md)**。
:::

## 它解決了什麼問題？整體運作流程

開發者操作 CLI 或本機管理工具時，最怕在終端機輸入帳號密碼，或把可重複使用的長效密碼／Token 明文存進 `~/.config`。`modules/deviceauth` 讓私鑰永遠留在裝置本機，只把公鑰註冊給伺服器：

```text
[本機 CLI / 裝置]                             [panGOlin Server]                        [使用者瀏覽器（已登入）]
 1. 本機產生 Ed25519 金鑰對
    （私鑰永不離開裝置！）
 2. POST /device/register (pubKey) ────────► 3. StartRegistration：
    ◄── 取得 approval_url + confirm_code        產出 SHA-256 指紋、確認碼與核准網址
                                                                                        4. 開啟 approval_url
                                                ◄──────────────────────────────────────    核對指紋與確認碼後
                                                ApproveRegistration（啟用裝置）            按下核准按鈕
 5. 輪詢 PollRegistration 取得 device_id
 6. 呼叫管理 API：
    SignHTTPRequest(req, deviceID, priv) ──► 7. VerifyHTTPRequest 中介層：
    自動填入 X-Device-ID / Timestamp /          ✔ 驗證裝置未撤銷 ✔ 驗證時間窗（5 分鐘）
    Nonce / Signature                           ✔ 驗 Ed25519 簽章 ✔ DB Nonce 防重放
                                                ➜ 取得可信 dev.Owner 與 dev.Scope！
```

---

## 步驟 1：套用遷移（`4600001_deviceauth.sql`）與組裝 `Service`

```go title="安裝 deviceauth 資料庫遷移、權限定義並建立 Service ✅"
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
	// 1. 套用 4600001_deviceauth.sql（包含 registrations、devices、challenges、request_nonces 四張表）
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

	// 2. 宣告 deviceauth.devices.manage 權限（實際上放進你共用的 policy.NewRegistry）
	_, _ = policy.NewRegistry(policy.DefinitionProviderFunc(deviceauth.RegisterPermissions))

	// 3. 建立跨三庫 Store 與 Service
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

## 步驟 2：Server 端完整 HTTP 接入（註冊、瀏覽器核准、簽章 API 中介層）

`modules/deviceauth` 支援兩種驗證模式：
1. **HTTP 請求簽章（推薦給 CLI 管理 API）**：每個請求由裝置私鑰簽章 `Method + URI + SHA256(Body) + Timestamp + Nonce`，透過 `VerifyHTTPRequest` 驗證並自動把 `r.Body` 復原給下游 Handler。
2. **Challenge-Response（適合登入換取 Session/JWT 或接入 `identity.Pipeline`）**：`IssueChallenge` → 裝置 `SignChallenge` → `VerifyChallenge`（或將 `<challenge_id>.<sig>` 交給註冊了 `devSvc` 的 `identity.Pipeline`）。

以下示範如何在 Server 端把瀏覽器核准流程與簽章中介層全部接起來：

```go title="Server 端掛載裝置註冊、瀏覽器核准與 Ed25519 簽章驗證中介層 ✅"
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
	// 1. CLI 呼叫：送出本機公鑰發起註冊（取得 approval_url 與 confirm_code）
	mux.HandleFunc("POST /device/register", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID   string `json:"tenant_id"`
			DeviceName string `json:"device_name"`
			PublicKey  string `json:"public_key"` // Base64 RawURL 編碼的 32-byte Ed25519 公鑰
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

	// 2. 瀏覽器端（須先經過一般帳號登入 + Scope 綁定）：使用者核對指紋與確認碼後核准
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

	// 3. CLI 輪詢註冊狀態（核准後取得 dev.ID）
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

// 保護管理端 API 的 Ed25519 簽章驗證中介層
func deviceSignedMiddleware(devSvc *deviceauth.Service, next func(http.ResponseWriter, *http.Request, deviceauth.Device)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 自動驗證裝置未撤銷、時間窗（ReplayWindow）、Ed25519 簽章與 DB Nonce 防重放，並復原 r.Body！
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

## 步驟 3：CLI 客戶端程式碼（產生金鑰、簽章請求與雙重證明輪換）

在你的 CLI 工具裡，完全不需要第三方加密套件，只要用標準庫 `crypto/ed25519` 搭配 `deviceauth.SignHTTPRequest` 即可簽署所有管理 API 請求：

```go title="CLI 端：產生金鑰、簽署 HTTP 請求與雙重證明安全輪換金鑰 ✅"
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

	// 自動計算 Body SHA-256 並填入 X-Device-ID / X-Device-Timestamp / X-Device-Nonce / X-Device-Signature
	if err := deviceauth.SignHTTPRequest(req, deviceID, priv, time.Now().UTC()); err != nil {
		return nil, err
	}
	return client.Do(req)
}

// 定期安全輪換裝置金鑰（需同時用「舊私鑰」與「新私鑰」提出雙重持有證明，防止中間人偷換公鑰）
func cliRotateDeviceKey(ctx context.Context, devSvc *deviceauth.Service, deviceID string, oldPub ed25519.PublicKey, oldPriv ed25519.PrivateKey) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	newPub, newPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	oldFP := deviceauth.PublicKeyFingerprint(oldPub)
	newFP := deviceauth.PublicKeyFingerprint(newPub)

	// 舊私鑰簽署新指紋 + 新私鑰簽署舊指紋
	oldProof := ed25519.Sign(oldPriv, deviceauth.RotationProofPayload(deviceID, newFP))
	newProof := ed25519.Sign(newPriv, deviceauth.RotationProofPayload(deviceID, oldFP))

	if _, err := devSvc.RotateKey(ctx, deviceID, newPub, oldProof, newProof); err != nil {
		return nil, nil, err
	}
	return newPub, newPriv, nil
}
```

---

## 常見誤區

- **❌ 誤區：重送同一個已簽章的 HTTP 請求做自動重試**
  `VerifyHTTPRequest` 會在資料庫記錄 `(device_id, nonce)`；重送同一份已簽章的請求會立即被判為重放攻擊（`ErrReplayDetected`）。若 CLI 需要重試，請重新呼叫 `deviceauth.SignHTTPRequest` 產生新的 Timestamp 與 Nonce！
- **❌ 誤區：把 `ApprovalURL` 在瀏覽器自動按核准、跳過公鑰指紋與確認碼比對**
  瀏覽器畫面務必把 `reg.Fingerprint`（`SHA256:...`）與裝置名稱清楚顯示給使用者核對，並要求輸入終端機上看到的 `XXXX-XXXX` 確認碼，防堵釣魚核准攻擊。
- **❌ 誤區：遺失筆電卻沒呼叫 `devSvc.Revoke`**
  一旦裝置遺失，使用者可在網頁端呼叫 `devSvc.Revoke(ctx, authz, deviceID)`；所有已核發 Challenge 與後續簽章 HTTP 請求會立刻 fail-closed 回傳 `ErrRevoked`。

## 下一步

你已了解 `deviceauth` 的遷移脈絡；請改用 **[公鑰帶外認證（`modules/pubkeyauth`）](pubkey-auth.md)**，並參閱 **[認證模組總覽](overview.md)** 瀏覽所有 7 個現役認證模組（含 **[WebAuthn / Passkeys](webauthn.md)** 與 **[SCIM 2.0](scim.md)**），或前往 **[持久化金鑰庫（KeyRing）](../keyring.md)** 與 **[反向代理信任與安全標頭](../http-hardening.md)**。
