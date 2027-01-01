# 動態與外部權限授權（Mode C）

本例使用公開 API 串接 `security/scope/external` → `policy.RoleResolver` → `policy.RoleTemplateStore` → `*policy.GrantAuthorizer`，不需要 PostgreSQL、Broker 或外部 Git 伺服器。

前置條件是倉庫指定版本的 Go，以及本機 Framework checkout。`examples/basics` 是既有的獨立使用者 module，透過 `require`／本機 `replace` 使用 Framework。從倉庫根目錄執行：

```powershell
Set-Location examples/basics
go run ./external-authz
```

預期輸出：

```text
external authorization allowed
```

完整程式位於 [main.go](main.go)。本例以教學用假時鐘 `clock.NewSentinelFake()` 與 `policy.NewMemoryGrantStore` 示範 Mode C 的完整接線：

1. 在 `RoleTemplateStore` 建立 `git.repo` 範圍的角色模板 `git.writer`，授予 `ci.build.trigger`。
2. 建立 `external.Provider`，由 `FetchAuthority` 回傳外部權威快照（`Roles: []string{"git.writer"}`），並註冊為 `ga.RoleResolvers` 與 `ga.RuleEvaluators`。
3. 透過 `scope.RegistryBuilder` 註冊 `tenant` 與 `git.repo`，在 `Bind` 時擷取並簽署快照，於 `Authorize` 內零網路 I/O 完成授權判斷。

驗證方式：從倉庫根目錄執行 `python scripts/docs_examples.py`。工具會建立另一個獨立 consumer module、複製完整程式並核對上述輸出。
