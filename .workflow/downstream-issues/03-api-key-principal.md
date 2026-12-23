# 03　讓 creator_bound 金鑰可選擇以建立者為有效主體

**涉及既有身分契約** · 建議版本 v0.10.0 · 破壞性 是

核對基線為 `v0.8.5`（`a791ac4`）與本機 `develop`（`9624ea1`）。[回總表](README.md)

## 背景

下游把 API key 當成擁有者本人的憑證。透過金鑰建立的資源與稽核事件要歸屬於該使用者，同時必須能追查實際使用的金鑰。此項限於持久化的 creator 即為擁有者的情境，不推定代發者等同擁有者。

## 查證與差異

[PrincipalRef](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/apikey/apikey.go#L176-L191) 組出 `service:apikey:<id>`。[Verify](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/apikey/apikey.go#L749-L799) 在 creator_bound 下已檢查建立者活性與 Scope 資格，仍回傳金鑰服務主體、MethodAPIKey 與 `["apikey"]`。每個權限的即時檢查在 [Authorizer](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/apikey/apikey.go#L846-L909)。[稽核鏈](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/platform/audit/chain.go#L573-L589) 取用 binding 的主體 ID。

這是 [實作規範 §7.13](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/design/panGOlin-framework_實作規範書.md) 及 [AK-009 測試](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/apikey/creator_bound_test.go#L675-L709) 明訂的邊界。[Actor](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/security/identity/identity.go#L51-L69) 已用於管理員模擬。直接替換 Principal 會使 KeyPrincipalID 辨識失敗，授權有機會落入一般 base policy，CurrentKey 也無法識別該金鑰。

## 重現方式

1. 建立在相同 Scope 有讀寫權限的使用者，簽發只有讀權限的 creator_bound key。
2. 用該 key 通過驗證管線，查看 Result、安裝後的 Identity 與目前 Scope。主體為金鑰服務，IsImpersonating 為 false。
3. 經金鑰授權器驗證讀取通過、寫入被拒，撤銷建立者讀權後再讀也被拒。可跑 `go test -count=1 ./modules/apikey -run 'TestAPIKey(TransparentDecoratorInvarianceAndIdentityBoundaries|CreatorBoundLiveGrantRevocationSuspensionAndDualInstance)'`，兩項均已通過現行行為測試。

## 期望行為

僅在明確選用且符合 creator_bound 條件時，讓 Result.Principal 與有效身分為持久化 creator。使用經驗證且不可由請求偽造的憑證資訊保留 key ID、方法與原 Scope，可透過 Assurances 提供非機密標記。不得挪用 impersonation Actor，也不得只憑顯示用標記授權。若現行身分契約必須保留，可另議僅增加資源與稽核歸屬欄位，但該替代方案不滿足指定 Result.Principal 的要求。

## 驗收條件

- [ ] 未啟用或 independent_service 時維持原金鑰主體。啟用時 Verify、Identity、Scope binding、資源歸屬與稽核主體一致，能區分同一人持有的兩把 key，紀錄不含秘密。
- [ ] 建立者可寫、key 只讀時寫入必拒。反向情境、顯式 deny、跨 Scope、缺少可信金鑰資訊及權威不可用均不得放行。
- [ ] 建立者停權、退組、撤權、金鑰撤銷或過期後，下次驗證或對應授權立即失效，涵蓋跨實例及已驗證請求的最終重驗。
- [ ] CurrentKey、背景 Revalidate、禁止遞迴簽發與禁止冒充互動式登入的限制仍有效。稽核可回溯到非機密 key ID。

## 影響範圍

API key 驗證、身分管線、Scope 綁定、授權組合、非同步重驗、稽核與依賴 Principal 的下游資源歸屬。

## 相容性說明

預設及既有金鑰資料不變。仍列為破壞性契約變更，因為現行規範保證金鑰登入一律得到服務主體。新模式會影響按 Principal 分區的權限、快取與冪等鍵，必須能辨識憑證來源。
