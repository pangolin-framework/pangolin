---
title: 公鑰帶外註冊與挑戰—回應認證（modules/pubkeyauth）
sidebar_label: 公鑰挑戰認證
description: 完整教學 panGOlin 的 modules/pubkeyauth 模組：Public-Key Challenge-Response Authentication with Out-of-Band Enrollment、RFC 10027 Section 6.1.16 反向確認碼流程、手動匯入公鑰、三標頭 NUL 分隔 Audience 綁定 Ed25519 挑戰與 HTTP 請求驗證，以及雙重證明金鑰輪換。
---

> **你在架構中的位置**：`本機 CLI / Daemon / 桌面端（Ed25519 私鑰永不離機）→` **`[ modules/pubkeyauth（帶外公鑰註冊 + RFC 10027 確認碼 + 單次 32-byte Challenge 簽章驗證）]`** `→ PrincipalUser 控制通道／管理 API`
>
> **前置建議**：先閱讀[內建認證模組總覽](overview.md)與[帳號與登入（Identity）](accounts.md)（瀏覽器核准與手動匯入公鑰階段皆須由已登入使用者授權）。

:::tip[New in v0.6.0]
`modules/pubkeyauth` 與 `modules/pubkeyauth/database` 是 **v0.6.0** 新增的標準化認證模組，實作 **Public-Key Challenge-Response Authentication with Out-of-Band Enrollment（公鑰帶外註冊與挑戰—回應認證）**，100% 基於 Go 標準庫 `crypto/ed25519`，完整通過 **PostgreSQL 18.7、MySQL 8.4 與 SQLite** 整合驗證，並正式取代於 v0.6.0 宣告作廢的舊版 `modules/deviceauth`。
:::

## 協定定位與防誤解聲明

:::warning[重要：本模組不是 OAuth 2.0 Device Authorization Grant（RFC 8628）]
請勿將本模組與 OAuth 2.0 Device Flow（RFC 8628）混淆，兩者在安全模型、確認碼方向與憑證型態上完全不同：
1. **確認碼方向遵循 RFC 10027 Section 6.1.16（Request Initiation Verification）**：
   - 本機客戶端呼叫 `StartEnrollment` 送出公鑰時，**伺服器絕不產生也不回傳確認碼**。
   - 瀏覽器使用者登入並核對公鑰指紋後，點擊核准（`ApproveEnrollment`）時**無須在瀏覽器輸入任何代碼**；若帳號政策開啟 `RequireConfirmCode: true`，伺服器才在**核准當下**產生一次性確認碼（資料庫僅保存 SHA-256 雜湊），將狀態轉為 `awaiting_confirmation` 並**僅顯示一次給瀏覽器**。
   - 使用者再把瀏覽器畫面上的確認碼輸入回 CLI／桌面端，由客戶端送出 `ConfirmEnrollment` 啟用金鑰。此方向可防止未登入的釣魚頁面誘導使用者交出授權碼。
2. **無可重用 Bearer Token**：本機私鑰永不離機，所有控制通道連線與管理 HTTP 請求皆以**伺服器發放的單次 32-byte Challenge** 與 **Audience 綁定的 Ed25519 簽章**認證。
:::

```text
[本機 CLI / 桌面端]                             [panGOlin Server]                        [已登入使用者瀏覽器]
 1. 本機產生 Ed25519 金鑰對（私鑰永不離機）
 2. POST /auth/keys/enroll (pub, hostname) ──► 3. StartEnrollment：
    ◄── handle + login_url + fingerprint          狀態 = pending（絕不回傳確認碼！）
                                                                                        4. 開啟 login_url
                                                  ◄────────────────────────────────────    核對指紋與來源後點擊核准
                                                  ApproveEnrollment：
                                                  ├─ RequireConfirmCode=false ──► 直接 approved（啟用 Key）
                                                  └─ RequireConfirmCode=true  ──► 狀態 = awaiting_confirmation
                                                     ─────────────────────────────►       瀏覽器顯示一次性 confirm_code
 5. PollEnrollment 偵測 awaiting_confirmation
    （絕不外洩 confirm_code 或 hash）
 6. 使用者將瀏覽器上的確認碼輸入 CLI
    POST /auth/keys/enroll/{handle}/confirm ──► 7. ConfirmEnrollment：
    ◄── status = approved + key_id                 常數時間驗碼＋防爆破鎖定 ──► 啟用 Key！
 8. 呼叫控制通道或管理 API：
    POST /auth/challenge (key_id) ───────────► 9. IssueChallenge：簽發單次 32-byte challenge（無 challenge_id）
    SignChallengeRequest / SignHTTPRequest ──► 10. VerifyChallengeRequest / VerifyHTTPRequest：
    填入 3 個可設定標頭（KeyID/Challenge/Sig）     ✔ 先驗 Ed25519 簽章（NUL 分隔＋Audience 綁定）
                                                   ✔ 再原子消耗單次 challenge（防未授權消耗與重放）
                                                   ➜ 回傳可信 Key 與 identity.Result！
```

---

## 步驟 1：套用遷移（`4900001_pubkeyauth.sql`）與設定 `Protocol`

`pubkeyauth.Protocol` 讓你以設定定義 Domain-Separation Tag、Audience、3 個 HTTP 標頭名稱與 Base64 編碼，無須修改任何框架原始碼即可對接既有客戶端協定：

- **控制通道挑戰簽章負載**：`<ChallengeDomain>\x00<Audience>\x00<keyID>\x00<raw32ByteNonce>`
- **HTTP 管理請求簽章負載**：`<RequestDomain>\x00<Audience>\x00<keyID>\x00<METHOD>\x00<requestURI>\x00<sha256Hex(body)>\x00<raw32ByteNonce>`
- **雙重證明輪換簽章負載**：`<RotationDomain>\x00<Audience>\x00<keyID>\x00<targetFingerprint>`

```go title="安裝 pubkeyauth 遷移、註冊權限並組裝 Service ✅"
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
	// 1. 套用 4900001_pubkeyauth.sql（enrollments、keys、challenges 三張跨三庫資料表）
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

	// 2. 宣告 pubkeyauth.keys.manage 權限（實務上註冊進共用 policy.NewRegistry）
	_, _ = policy.NewRegistry(policy.DefinitionProviderFunc(pubkeyauth.RegisterPermissions))

	// 3. 建立跨三庫 Store 與 Service（必填 Accounts 直通 *identity.Service；選配 Membership 重驗 Scope 資格）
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
			// 可在此同步中斷該金鑰對應的既有 WebSocket／控制通道連線
			_, _, _ = ctx, tenantID, keyID
		},
	})
}
```

---

## 步驟 2：Server 端完整 HTTP 接入（帶外註冊、核准、確認、手動匯入與簽章中介層）

```go title="Server 端掛載帶外註冊、瀏覽器核准、確認碼完成、手動匯入公鑰與驗證中介層 ✅"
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
	// 1. CLI / 桌面端發起帶外註冊（不回傳確認碼）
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

	// 2. 已登入使用者於瀏覽器核准（無須輸入代碼；若開啟 RequireConfirmCode，僅於此時回傳 confirm_code 給瀏覽器顯示）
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

	// 3. CLI / 桌面端輪詢註冊狀態（永不洩漏 confirm_code 或 hash）
	mux.HandleFunc("GET /auth/keys/enroll/{handle}", func(w http.ResponseWriter, r *http.Request) {
		enrollment, err := svc.PollEnrollment(r.Context(), r.PathValue("handle"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(enrollment)
	})

	// 4. CLI / 桌面端提交瀏覽器顯示的確認碼，完成註冊並啟用金鑰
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

	// 5. 手動匯入公鑰（已登入使用者直接貼上 Ed25519 公鑰，略過帶外註冊與輪詢）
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

	// 6. 簽發單次 32-byte 伺服器挑戰（無額外 challenge_id）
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

// 保護管理端 HTTP API 的單次挑戰 Ed25519 簽章驗證中介層（自動復原 r.Body）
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

> **控制通道／WebSocket 連線與 `identity.Pipeline` 整合**：
> - 若端點是控制通道或 WebSocket Upgrade（無 HTTP Body），改用 `svc.VerifyChallengeRequest(r.Context(), r)`。
> - `*pubkeyauth.Service` 同時直接實作 `security/identity.Verifier`（`Kind() == identity.PublicKeyKind`、`Method == identity.MethodPublicKey`），支援以 `<key_id>.<challenge>.<signature>` 接入共用的 `security/identity.Pipeline`。

---

## 步驟 3：客戶端簽章與 Audience 綁定雙重證明輪換

```go title="CLI / 桌面端：以單次 Challenge 簽章請求，並以雙重證明安全輪換金鑰 ✅"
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

	// 以 Protocol 內設定的 Audience / RequestDomain / 3 個標頭自動計算 Body SHA-256 並簽章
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

	// 舊私鑰簽署新指紋 + 新私鑰簽署舊指紋（皆綁定 RotationDomain 與 Audience）
	oldProof := ed25519.Sign(oldPriv, proto.RotationPayload(keyID, newFP))
	newProof := ed25519.Sign(newPriv, proto.RotationPayload(keyID, oldFP))

	if _, err := svc.RotateKey(ctx, keyID, newPub, oldProof, newProof); err != nil {
		return nil, nil, err
	}
	return newPub, newPriv, nil
}
```

---

## v0.7.0 強化：撤銷原因與時間、管理查詢、核准視圖與 Base64 相容

:::tip[New in v0.7.0]
`v0.7.0` 透過附加跨三庫遷移 **`4910003_pubkeyauth_revoke_meta.sql`** 與 `pubkeyauth/database` UOW 交易感知，補齊企業營運與跨客戶端相容需求：
:::

- **撤銷中繼資料**：`Key.RevokedAt`、`Key.RevokeReason` 與 `Service.RevokeKeyWithReason(ctx, authz, keyID, reason)`（`RevokeKey` 維持呼叫相容）。
- **管理查詢與瀏覽器核准視圖**：`ListKeysForOwner(ctx, authz, owner)`（自助查本人免管理權限，查他人需管理權限）與 `GetEnrollmentForViewer(ctx, handle)`（強制已認證且同租戶，自動遮罩 `ConfirmCodeHash` 同時保留 `ApprovedOwner`／`ApprovedScope`）。
- **協定相容與設定彈性**：`Protocol.AllowPaddedBase64`（嚴格接受含 `=` 填充的 Challenge／Signature 並正規化消耗防止重放）、`Config.AllowEmptyDeviceLabel` 與 `Config.PermissionManage`（覆寫預設 `pubkeyauth.keys.manage`）。

---

## 常見誤區與安全紀律

- **❌ 誤區：把 `ConfirmCode` 在 `StartEnrollment` 就產生並交給 CLI，再叫使用者輸入到瀏覽器**
  那是 OAuth 2.0 Device Flow 的反向做法；`modules/pubkeyauth` 強制遵循 **RFC 10027 Section 6.1.16**，確認碼只能於已登入瀏覽器呼叫 `ApproveEnrollment(..., RequireConfirmCode: true)` 時由伺服器產生並只回傳瀏覽器一次，再由使用者輸入回 CLI。
- **❌ 誤區：重複使用同一個 `challenge` 發送多筆請求或自動重試**
  每個伺服器 Challenge 為單次 32-byte 隨機數，驗證通過後立即原子標記為已使用（`ErrReplayDetected`）。每次請求或重試都必須重新呼叫 `IssueChallenge` 取得新 Challenge 再簽章。
- **❌ 誤區：省略 `Protocol.Audience` 而直接沿用不同環境的相同設定**
  正式環境請務必設定對應服務的唯一 `Audience`（例如 API 主機名或環境識別），防止簽章在不同環境間被跨站重播。
- **❌ 誤區：忘記在 `pubkeyauth.Config` 接上 `Accounts: idSvc`**
  `NewService` 採預設 fail-closed：未提供 `Config.Accounts`（含 typed-nil `*identity.Service`）會直接回傳 `ErrAccountCheckerRequired` 拒絕啟動。`*identity.Service` 可直接傳入無須額外包裝；選配 `Config.Membership`（如 `*scope.Registry`）可同步重驗 `Key.Scope` 成員資格。驗證順序固定為「先驗 Ed25519 簽章 → 再驗帳號活性 → 最後才消耗 Challenge／更新 `last_used_at`」，停權帳號無法通過驗證也不會被未持私鑰者探測狀態。僅在無本地帳號表或純協定測試時才顯式使用 `pubkeyauth.WithoutAccountCheck()`；離職／刪帳清退可呼叫 `svc.RevokeOwnerKeys(ctx, authz, owner, reason)` 一次撤銷該使用者名下所有未撤銷金鑰。
- **❌ 誤區：忘記排程呼叫 `PruneExpiredChallenges`**
  請於背景定期呼叫 `svc.PruneExpiredChallenges(ctx)` 清理過期挑戰列，保持 `pangolin_pubkeyauth_challenges` 表精簡。

## 下一步

接下來可前往 **[認證模組總覽](overview.md)** 繼續探索 **[WebAuthn / Passkeys](webauthn.md)** 與 **[SCIM 2.0 目錄同步](scim.md)**，或前往 **[持久化金鑰庫（KeyRing）](../keyring.md)** 確認金鑰生命週期管理，以及 **[稽核紀錄與雜湊鏈（Audit Logging）](../../platform/audit-logging.md)** 了解 v0.6.0 新增的稽核擴充屬性與遊標分頁。
