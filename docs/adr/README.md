# 架構決策記錄

2026-11-21 建立的開發基線；依使用者「開始 M0」授權作可逆工程選擇，並非團隊人員已簽核或 Runtime 已通過驗收。產品語意仍以實作規範 v1.3 為準。

| 決策 | 內容 | 責任角色 |
|---|---|---|
| [ADR01](ADR01-package-boundaries.md) | Package、Port 與依賴規則 | 技術負責人／Go A |
| [ADR02](ADR02-module-lifecycle.md) | 模組版本語法、生命週期 fixture | Go A |
| [ADR03](ADR03-uow-profile.md) | UOW 契約及 timeout profile | Go A／QA |
| [ADR04](ADR04-database-roles.md) | DB 角色、RLS 與 Scope admission | Go C／Go A |
| [ADR05](ADR05-broker.md) | NATS JetStream 與可靠確認 | Go B／SRE |
| [ADR06](ADR06-errors-idempotency.md) | 錯誤、冪等與保留配置 | Go A／Go C |
| [ADR07](ADR07-migrations.md) | Goose、執行鎖與 schema ownership | Go A／SRE |
| [ADR08](ADR08-distribution.md) | module path、版本與發行平台 | 技術負責人／Go C |
| [ADR09](ADR09-scope-profiles.md) | 組織模組與替換 fixture | Go C／QA |
| [ADR10](ADR10-source-ownership.md) | M1 後續：程式碼歸屬、範例集中與搬移相容性 | 技術負責人／Go A |
| [ADR11](ADR11-product-version.md) | M1–M6 的產品版本固定 0.1.0，與文件／工具／schema 版本分離 | 技術負責人／Go A |
| [ADR12](ADR12-documentation-site.md) | Docusaurus 官方文件、版本快照、本機搜尋與 Docker | 技術負責人／Go A |
| [ADR13](ADR13-m3-security-and-delivery.md) | M3 當前權威、治理、可靠配送與 Goose 完整操作鎖 | 技術負責人／Go A |
| [ADR14](ADR14-settings-and-database-ports.md) | Settings 五至七層、Feature 授權方向與中立資料存取 | 技術負責人／Go A |
| [ADR15](ADR15-injectable-clock-and-enforcement.md) | 可 DI 注入統一時鐘（`kernel/clock`）、反繞過靜態檢查與兩段式發版硬鎖 | 技術負責人／Go A |
| [ADR16](ADR16-apikey-creator-bound-and-policy-composition.md) | Creator-bound API Key 授權、穩定 Policy 組合與非同步憑證重驗 | 技術負責人／Go A |
| [ADR17](ADR17-review-regression-boundaries.md) | Blob 原子替換、OIDC 來源／CAS、明確歷史對帳與最小 worker 排程權限 | panGOlin maintainers |
| [ADR18](ADR18-review-5a4ca2e-fences.md) | OIDC 設定 revision／provider incarnation／link fence、Blob 硬租約與晚到寫入 tombstone、UC fixture 容量與角色 | panGOlin maintainers |
| [ADR19](ADR19-policy-store-standalone-rls.md) | Permission store 的 UOW 外讀寫依可信 binding 設定 RLS 並以單一交易提交 | panGOlin maintainers |
| [ADR20](ADR20-review-8aa3c5b-fences.md) | OIDC LinkID 實例圍欄與無角色登入圍欄、Blob 墓碑圍欄重驗／上傳租約保護／清理所有權確認、版本修剪交易墓碑與候選分支 CI 觸發 | panGOlin maintainers |
| [ADR21](ADR21-v082-framework-gap-remediation.md) | Migration 補跑與完整集合相容性、Runner 交易內授權、跨三庫列鎖與交易級 Advisory Lock、API Key 分頁、OIDC subject 精確識別、OAuth AS 範圍決策 | panGOlin maintainers |

責任角色尚未指派實際人員。核心公開 Port 已凍結為可編譯宣告並以 API surface gate 保護；95 組案例已拆成 421 個具名子情境，fixture、Profile 適用性、排程假設及驗證入口已固定。同 commit 的 M0 gate 證據由 `scripts/m0.py` 收集。Runtime 功能依原正式交付節點實作，不以 M0 通過取代。

- [ADR13：首版 CLI 的同版 Runtime Bundle](ADR13-cli-runtime-bundle.md)

[ADR22 交易內的局部復原與值快照](ADR22-nested-uow-values.md)

[ADR23 選配 OIDC Server](ADR23-oidcserver.md)

[ADR24 選配 HTTP Middleware 組裝、Root Options 與靜態順序警告](ADR24-middleware-and-options.md)

[ADR25 MVC、Pages、靜態檔、隔離模板與模組 Web 資源](ADR25-mvc-pages-web-resources.md)

[ADR26 AI Agent、工具治理、Workspace 與多組織 MCP](ADR26-ai-agent-tools-and-mcp.md)

[ADR27 分散式快取統一抽象、Host 內建 DI 注入與熱路徑效能修正](ADR27-distributed-cache-injection-and-hotpath.md)

[ADR28 外部與動態權限授權體系](ADR28-dynamic-external-authorization.md)

[ADR29 統一分頁契約、強型別 Query DTO、OpenAPI 3.1 自動 Schema 與模組整合](ADR29-application-paging-and-dto-ergonomics.md)

[ADR30 雙層郵件與郵件樣板模組（wneessen/go-mail 子模組）](ADR30-mail-and-mailtemplate.md)
