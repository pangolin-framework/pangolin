# 04　提供可預檢、保留原 ID 與憑證的批次匯入服務

**已有部分能力** · 建議版本 v0.10.0 · 破壞性 否

核對基線為 `v0.8.5`（`a791ac4`）與本機 `develop`（`9624ea1`）。[回總表](README.md)

## 背景

已上線的應用需要把既有帳號、權限和裝置移入框架，保留外部參照 ID 與仍可用的憑證。營運人員需要在寫入前得知衝突，並能在不洩漏秘密的情況下核對結果。

## 查證與差異

- [帳號 Store](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/identity/database/store.go#L231-L252) 接收 ID 與 PasswordHash，[一般註冊](../../modules/identity/service.go#L423-L454) 則產生新 ID 和雜湊。[VerifyPassword](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/identity/password.go#L90-L154) 解析受限的 Argon2id PHC 格式。任意 PHC 或不相容的單向雜湊都不能靠改字串格式保證原密碼可用。
- 「只能直接呼叫 Store」過於絕對。[policy.Manager](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/security/policy/grants.go#L1030-L1170) 已有 SetGrant、CreateRole、AssignRole。[pubkeyauth.ImportKey](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/pubkeyauth/pubkeyauth.go#L907-L946) 可匯入 32-byte Ed25519 公鑰，但以目前使用者為 owner 並隨機產生 ID。
- [API key Store](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/apikey/database/store.go#L222-L248) 可保存既有摘要。[HashSecret](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/apikey/apikey.go#L1060-L1064) 對完整原始字串做 SHA-256 並轉小寫十六進位。相同演算法名稱仍須確認輸入與編碼一致。
- [SQL view.record](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/database/sql.go#L530-L535) 與 [pgx record](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/postgres/resource.go#L167-L173) 會把經過它們且不屬於對應 ErrNoRows 的錯誤交給 uow.Fail。這只描述受控執行路徑。捕捉唯一鍵錯誤後繼續迴圈無法清除 rollback-only。未找到整合上述資料與衝突報告的公開匯入服務。

## 重現方式

1. 建立同一唯一性範圍的既有帳號 B。準備 A、重複 B、C 三筆，另附角色、grant、API key 摘要及要保留原 ID 的公鑰。
2. 在同一個可寫 UOW 經受控 Store 依序建立帳號，捕捉 B 的唯一鍵錯誤後要求提交。檢查最終 UOW 錯誤及獨立連線中的 A、C。先前的三庫重複鍵 PoC 已確認根回滾，未跑完整匯入流程。
3. 單獨呼叫 ImportKey，核對回傳的隨機 ID。既有公鑰匯入與挑戰流程可由 `go test -count=1 ./modules/pubkeyauth -run TestPortholeQalumExactWireVectorsAndFullFlow` 對照。

## 期望行為

提供受授權的部署用匯入 Port。可指定帳號、角色、金鑰 ID、Tenant、Scope 與 owner，接受相容的密碼雜湊、API key 摘要及 Ed25519 公鑰，並匯入指派與 grant。dry-run 分辨可寫入、已存在、相衝突、不支援與相依項失敗。預期的重複項不應使其他合法資料所在的交易進入 rollback-only。正式匯入時讓無關資料可獨立成功，保留每一組帳號和關聯的一致性。

## 驗收條件

- [ ] 三庫各匯入相同資料，核對原 ID、角色及有效權限。原密碼可登入、原 API key 可驗證、原裝置能用指定 key ID 簽署新 challenge，錯誤憑證及重播被拒。
- [ ] dry-run 不修改資料或發出成功事件。回報既有與批內衝突、欄位、來源列及原因，報告與日誌無密碼、完整雜湊或金鑰秘密。
- [ ] A、重複 B、C 的結果為 A 與 C 成功、B 保持原值。B 的相依資料不得錯掛到既有帳號。重跑不重複建立或擴權。
- [ ] 預檢後另一連線搶先寫入時，唯一約束仍生效。不得吞掉 SQL 錯誤後繼續提交失敗的根交易。真正的儲存故障及提交結果未知須與一般衝突分開回報。
- [ ] 過大或不相容的 PHC 參數、無法轉換的舊雜湊、錯誤摘要及公鑰長度、跨 owner 或未授權操作皆拒絕。提供安全重設或受控遷移說明。

## 影響範圍

Identity、Policy、API key、PubkeyAuth、對應三庫 Store 與部署工具。名稱判定沿用 [第 2 項](02-username-case.md) 的目標政策。

## 相容性說明

新增獨立 Port，保持一般註冊、簽發、Store 介面與 UOW 失敗語意。不得透過一般公開註冊端點接受自訂憑證或權限。
