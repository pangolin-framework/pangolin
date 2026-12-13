# ADR19：Permission store 的 UOW 外操作依可信 binding 設定 RLS

狀態：Accepted，適用 `0.8.0-dev`；實際驗證狀態由同來源 CI 證據決定。

依據實作規範 §5、§7 與 §13，補完 [ADR18](ADR18-review-5a4ca2e-fences.md) M-07 只修補授權讀取（`PrincipalRoleIDs`、`SnapshotRules`）而遺留的同類缺陷。

## 問題

`security/policy/database.Store` 其餘方法在 UOW 外仍直接使用 pool，未設定 transaction-local RLS 參數。PostgreSQL 應用角色在 `FORCE RLS` 下因此：

- `ListGrants`、`ListRoles`、`GetRole(ByName)`、`RoleHolders`、`RoleHolderCounts`、`ListRoleAssignments` 靜默回傳空結果或 `ErrNotFound`；
- `SetGrant`、`CreateRole`、`UpdateRole`、`DeleteRole(Cascade)`、`AssignRole`、`UnassignRole(ByOrigin)`、`SyncOriginRoles` 回傳 `404`、刪除 0 筆或違反 RLS `WITH CHECK`。

`policy.Manager` 與 `security/policy/http` 支援 standalone 掛載（`Options.ResolveContext`），未包 UOW 時管理端在 PostgreSQL 上整體失效；舊 `UC-POL-06` 只在 SQLite 執行，未能揭露。

## 決策

- Store 內所有讀寫統一經 `withExec`：
  - ctx 已有 UOW executor 時加入它，交易、RLS 與完成責任仍屬 UOW Manager（行為不變）。
  - UOW 外、PostgreSQL 且有可信 binding（`scope.Current`）時，開 store 自有的短交易（讀取為唯讀交易），以 binding 設定 `app.tenant_id`／`app.scope_kind`／`app.scope_id`。RLS 依 binding 而非呼叫參數 `target`，跨租戶參數不會放寬可見範圍。
  - 沒有 binding 時不設定任何參數：應用角色看不到、也寫不進租戶資料（fail closed）；部署／host 等特權角色仍依其明示 policy 運作（seed、migration、OIDC 補償模式不受影響）。
  - UOW 外的寫入在三庫一律使用單一交易，不再退回 pool 自動提交；`UpdateRole`、`AssignRole` 的「讀取驗證＋寫入」因此原子化。
- 多個 Manager 呼叫需要一起提交時仍應包在業務 UOW（transport Command）內；standalone 只保證單一呼叫的正確性與原子性。
- 不新增公開 API、不變更 schema 或 migration。

## 驗證入口

- `UC-POL-11`（真實三庫；PostgreSQL 以 app 角色、HTTP adapter 不包 UOW）：完整管理流程、跨租戶與無 binding 的 fail closed、失敗寫入無殘留、UOW 內加入 executor 與唯讀 UOW 拒絕寫入。以修補前的 store 執行時 PostgreSQL 葉節點失敗（`POST /roles` 回 `500`）。
- `scripts/regression_mutations.py`：`M07-unscoped-entry-authorization-read` 錨點改到 `withExec`，新增 `S01-unscoped-standalone-policy-management`（移除 RLS 參數設定，`UC-POL-11` 必須失敗）。
