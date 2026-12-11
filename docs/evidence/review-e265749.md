# e265749 審查清單修補對照

審查基準：`e26574957c4e0aa5fb4d9cfd38295356e68de49c`。本文件描述實作與驗證入口；不是已發布版本或乾淨候選 commit 的 Verified 證據。開發中原始 logs 保存在 `artifacts/review-e265749/`，包含先前失敗，不覆寫成成功紀錄。最終執行結果、來源 SHA256、profile 與 raw log SHA256 由該目錄的結果檔記錄。

## 產品缺陷

| 審查項目 | 修補／驗證 |
|---|---|
| N-01 | 未分類舊授權阻擋 `4920005`；使用者選擇明確對帳，不推斷 manual。`UC-POL-10` 以舊 schema、真實三庫、雙來源與撤權驗證；[升級對帳操作](../guides/oidc-origin-reconciliation.md) |
| N-02 | Provider 有 live link 時拒絕刪除；解除連結先撤指定來源再移除 link。`UC-OIDC-04` |
| N-03 | Provider generation 使用條件 CAS，拒絕 stale writer；`UC-OIDC-04` 及 `TestReviewProviderCASRejectsStaleWritersAndDeleteRetainsRevocationEvidence` |
| N-04 | GC 進入時拒絕 active UOW；`UC-BLB-09` 驗證 rollback 後實體仍可讀 |
| N-05 | 內建 store 的 Replace 在單一交易替換 metadata 與配額；`UC-BLB-09` 驗證新檔失敗後舊檔仍可讀；`UC-BLB-10` 驗證捕捉錯誤仍 rollback-only，且配額釋放讀取 DB 保存的大小 |
| N-06 | Late Put 清理失敗恢復 durable tombstone；`UC-BLB-09` 驗證後續 GC 可恢復 |
| N-07 | App role 檢查 tenant 資料表的全域 RLS policy 與可切換 membership；`UC-PG-05` 使用真實非 BYPASSRLS worker／NOINHERIT member |
| N-08 | Origin 空集合先建立並鎖定穩定列；`UC-POL-09` 在第一筆交易尚未提交時啟動第二個 set writer |
| N-09 | Origin 包含 provider、generation 與 subject 的雜湊；`UC-OIDC-04` 驗證同 account 多 subject、manual 與最後一個 IdP-only 來源 |

公開 API 與相容性決策見 [ADR17](../adr/ADR17-review-regression-boundaries.md)。未修改任何 v0.7.1 已發布 migration；API surface baseline 與 scaffold runtime bundle 同步維護。

## 使用案例與證據閘門

| 審查項目 | 實作／驗證入口 |
|---|---|
| UC-FIX-01–03 | `scripts/usecase_evidence.py` 由 reviewed manifest／source 建 expected paths，驗證 unique run/pass、package terminal、未知與缺失 leaf、profile、SHA；17 項 verifier 反例。catalogued 不等於 PASS；補列 AK-07/08 與原有 PKA-01 |
| UC-FIX-04 | full runner 先驗必要 DB／live service 設定，再跑全部 root、Bob、OIDC、Redis、S3 UCs，release 禁止 skip |
| UC-FIX-05–07 | PG 分離 migration、app、worker、observer pools；app role 驗證；MySQL 禁止清空配置 DB fallback；observer 獨立連線及有界 context |
| UC-FIX-08 | 有界 Barrier，缺參與者會失敗且不產生額外永久 WaitGroup waiter；角色同步／API Key final guard 在關鍵操作點控制競爭 |
| UC-FIX-09–10 | 真實 inner Commit／Rollback 後回報 Unknown；`UC-UOW-12` 獨立核對 sequence、Outbox、Audit、idempotency 與同 key 重試 |
| UC-FIX-11–13 | `UC-BLB-02/09` fresh fixture、真三庫、精確配額及併發、rollback/GC、overwrite 與晚到上傳故障歷史 |
| UC-FIX-14–15 | `UC-SN-08` 只在 Within 成功後紀錄號碼；獨立 boundary fixture；`scripts/history_regressions.py` 建置固定 v0.5.0 舊版及候選 binary，實際升級／重啟／設定更新／分鍵及跨程序 writer，另以 Python SQLite reader 核對高水位 |
| UC-FIX-16 | `UC-SET-08` 在同一案例驗證多鍵原子性、tx view 關閉、提交後通知、rollback 與通知故障後的 authoritative cache |
| UC-FIX-17–18 | OIDC fixture 套用最新 migrations；`UC-OIDC-04` 真三庫 CAS 與來源 lineage；`UC-POL-10` 歷史對帳升級 |
| UC-FIX-19–20 | `UC-WH-07` 逐 delivery ID 對帳；`UC-WH-11` 真實第二步 SQL fault 原子 rollback、舊 lease fence、HTTP success／DB failure 後穩定 ID 重送 |
| UC-FIX-21 | `UC-AK-08` 在 worker admission 之後、final Revalidate 之前撤 creator grant，獨立確認 activation 未提交 |
| UC-FIX-22 | migration exact expected versions／normalized checksums；依引擎 source 計算最新版本，避免把 PG-only migration 當成其他引擎必有版本 |
| UC-FIX-23 | `tests/quality/invariants.json` 與每個高風險 UC 雙向對照；`scripts/regression_governance.py` 檢查 owner、權威 anchor、oracle declaration 與完整 inventory。登錄與靜態檢查本身不構成 runtime PASS |
| UC-FIX-24 | `scripts/regression_mutations.py` 在隔離副本逐一恢復 N-01–N-09 回歸；positive control 必須通過，mutant 必須由指定真實測試失敗，compile failure／skip 不算攔截。保存兩份原始 JSON |
| UC-FIX-25 | `UC-JRN-02` 在 Saga 已排 timeout 後故障，獨立確認 Saga／Jobs／Inbox 全回滾，重建 runner 再恢復恰一次；序號另跑真正舊版跨程序歷史 |
| UC-FIX-26 | 所有 root UCs 擴展真三庫；修正 tenantdb、object tags/versioning、workflow、jobs、organization、NATS／Realtime fixtures 與有名無實的協定斷言；外部 S3 單 slash 差異記於 `deviations.md` |

## 治理與遠端剩餘步驟

- G-01：保留原 RFC 為 PROPOSED，採納範圍與六條規則記錄於 `tests/quality/governance.json`。目前 ACCEPTED，沒有把尚未取得 clean commit／遠端 gate 證據的條款標成 ENFORCED。
- G-02：`ci.yml`／`docs.yml` 已對 main、develop 的 PR 與 push 觸發；docs 必要 job 不受 paths filter 略過。`deploy/develop-ruleset.json` 是待套用的具體 develop 規則：禁止刪除／force push、經 PR 合併、要求 `cumulative-gates`、`windows-portability`、`static-docs`、`consumer-examples` 且分支為最新。
- G-03：runner 重新驗證 raw logs、預期 UC paths、歷史及 mutation 證據、同候選 SHA 與 SHA256；不解析 checkbox 推導成功。證據 verifier 自身包含缺失、錯 SHA、hash tamper、compile-only mutant、skip 與錯誤高水位反例。

G-02 的實際遠端 ruleset 套用、推送候選 branch、建立 develop 測試 PR、刻意讓必要 check FAIL／NOT_RUN／缺失並驗證 merge 被阻擋，仍需明確推送／遠端修改授權。先前 read-only 查詢沒有找到 develop protection 或 repository ruleset；這不能用本機 JSON 代替。完成後保存 API 狀態、checks、mergeability 與 artifact URL，才可將該項升級為 ENFORCED。不得執行真的 merge 來測試拒絕。

完整 Linux race、覆蓋率、官方 SignalR client、演練與三語 Docusaurus 發布驗證，依倉庫政策由遠端 GitHub Actions 執行；本機單元／UC 通過不能替代該證據。
