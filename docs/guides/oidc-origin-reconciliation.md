# OIDC 歷史角色來源對帳

從不含 `origin` 的舊 policy schema 升級時，先停止登入、角色管理與背景 writer，備份並以獨立連線匯出完整 role assignments、OIDC providers 與 external links。僅憑舊 assignment 不能證明它是人工授權或 IdP 授權；未完成對帳時 migration `4920005` 必須失敗。

在套用 `4920005` 前，以 migration 管理者建立它第一條 `CREATE TABLE IF NOT EXISTS ...legacy_role_origins` 所定義的對帳表。使用目標引擎的原始 SQL：`security/policy/database/migrations_{postgres,mysql,sqlite}/4920005_policy_role_assignment_origin.sql`。不要先執行後續 ALTER／回填語句。

每筆舊 assignment 的完整 `(tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id)` 至少填入一筆經核准來源：

- 有人工核准紀錄才填 `origin = manual`。
- 有 IdP 授權紀錄時，使用 `oidc.LinkRoleOrigin(providerID, generation, externalSubject)` 產生來源。使用舊 link 保存的世代與 subject，不用目前 provider 的世代替換歷史值。
- 同時有兩種核准來源時填兩筆；撤掉一個來源後，另一個仍應保留。
- 無法確認時保持未分類並停止升級；不要猜測、不因角色名稱相同就當作人工授權，也不要刪資料使 guard 通過。

以獨立覆核者確認每一舊指派都有決策、沒有錯置 tenant／owner／account，保存匯出與決策表的 SHA256、審核者及時間，再執行正常 migration runner。升級後對帳 distinct role assignments 與每個來源，驗證撤除單一 IdP subject 不移除 manual 或其他 subject 的授權。最後才恢復 writer。

PostgreSQL 的失敗 migration 會回滾建表；MySQL DDL 可能已保留中間表。以相同 reviewed SQL 與正常 runner 重試，不能直接寫入成功 ledger。v0.7.1 沒有發布 `4920005`；若曾安裝舊版開發 migration，checksum 不符會拒絕啟動，須先備份與評估實際 schema，不能以修改 ledger 代替升級。

執行證據：`TestUC_POL_10_LegacyOriginsRequireExplicitReconciliation` 在真實三引擎先驗證阻擋，再以雙來源對帳升級、撤除 IdP、確認 manual 保留及 exact migration ledger。
