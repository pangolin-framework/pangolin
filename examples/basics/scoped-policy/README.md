# 多層 Scope 階層與雙權限 `ResourcePolicy`

本例在無需 Docker 的 SQLite 環境下串接 `scope.RegistryBuilder`（`tenant` → `org.enterprise` → `org.organization`，`GovernanceOnly` 父邊）、`*policy.GrantAuthorizer`、`application.AuthorizedCommandResult` 與雙權限 `ResourcePolicy`（`docs.update` / `docs.update.any`），驗證六項安全不變條件：

1. Enterprise 治理角色不會取得子 Organization 的業務內容權限。
2. 同租戶下兄弟 Organization（`org-a` / `org-b`）資料嚴格隔離。
3. 建立者憑 `docs.update` 即可修改自己的文件。
4. 同組織其他成員缺乏 `docs.update.any` 時被拒絕修改他人文件。
5. 具備角色授權 `docs.update.any` 的成員可修改他人文件（全程零 `IsAdmin` 或角色字串判斷）。
6. 使用者層明確 `Deny` 優先於角色層 `Allow`。

前置條件是倉庫指定版本的 Go，以及本機 Framework checkout。從倉庫根目錄執行：

```powershell
Set-Location examples/basics
go run ./scoped-policy
```

預期輸出：

```text
enterprise_governance_denied_org_content=true
sibling_org_isolated=true
creator_update_allowed=true
peer_without_update_any_denied=true
privileged_with_update_any_allowed=true
user_deny_overrides_role=true
```

完整程式位於 [main.go](main.go)。驗證方式：從倉庫根目錄執行 `python scripts/docs_examples.py`。
