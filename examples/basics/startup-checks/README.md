# 啟動期 `app.StartupChecks` 與 Schema 相容性檢查

本例示範如何將資料庫 Schema 相容性檢查（`migration.New(...).CheckCompatibility`）註冊到 `app.StartupChecks(...)`（對應 `runtime.Options.StartupChecks`），確保在 DI 容器封存後、**任何模組 `Start` 執行之前**完成相容性攔截。

前置條件是倉庫指定版本的 Go，以及本機 Framework checkout。從倉庫根目錄執行：

```powershell
Set-Location examples/basics
go run ./startup-checks
```

預期輸出：

```text
incompatible_rejected=true started_before_migration=false
compatible_started=true started_after_migration=true
```

完整程式位於 [main.go](main.go)。驗證方式：從倉庫根目錄執行 `python scripts/docs_examples.py`。
