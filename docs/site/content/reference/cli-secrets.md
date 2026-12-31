---
title: "本機開發密鑰：pangolin secrets"
sidebar_label: "secrets（開發密鑰）"
description: "說明 pangolin secrets CLI 子命令、旗標、--service 自動推導規則，以及如何使用 user-secrets 或 oskeyring 安全管理本機開發密鑰。"
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

:::tip[New in 0.12.0-dev]
本頁介紹即將於 `v1.0.0` 前凍結的 **0.12.0-dev** 功能（零新增外部依賴、純 Go 無 CGO）。
:::

> **相關概念**：若想了解可重排 `config.Builder`、參照檔 `appsettings.secrets.json`、容器掛載目錄與多種 `SecretStore`，請先閱讀 **[可重排組態與多來源密鑰（Secrets）](../fundamentals/secrets.md)**。

---

## 1. 工作目錄與 `--service` 自動推導規則

`pangolin secrets` 不要求專案必須先執行 `pangolin doctor` 或啟動外部服務，可在以下位置執行：

- 任何包含 `pangolin.json` 的生成專案目錄（或其子目錄）。
- 任何包含 `go.mod` 的 Go 模組目錄（或其子目錄）。
- 任何資料夾（只要明確傳入 `--service <name>`）。

未指定 `--service` 時，CLI 會依下列順序**由目前目錄向上逐層尋找**並自動決定服務名稱：

1. 明確傳入的 `--service <name>`。
2. 最近的 `pangolin.json` 中的 `"name"` 欄位。
3. 最近的 `go.mod` 中的 `module` 路徑。

若三者皆找不到，CLI 會立即中止並回報錯誤，要求傳入 `--service <name>`。

---

## 2. 指令語法與子命令總覽

```text
pangolin secrets <command> [account] [options]
```

位置參數（`<account>`）與旗標可以任意順序排列（例如 `set db.password --store oskeyring` 與 `set --store oskeyring db.password` 皆合法）。

| 子命令 | 用法 | 說明 |
|---|---|---|
| `set` | `pangolin secrets set <account>` | 儲存或覆寫密鑰。預設使用隱藏輸入提示（TTY）；自動化管線請加 `--stdin`。**禁止把明文密鑰當作命令列參數傳入**（多餘位置參數會被拒絕）。 |
| `get` | `pangolin secrets get <account>` | 預設僅檢查密鑰是否已設定，不印出明文；加上 `--reveal` 才會輸出明文。 |
| `remove`（別名 `delete`） | `pangolin secrets remove <account>` | 刪除指定帳號名稱的密鑰，並回報原本是否存在。 |
| `list` | `pangolin secrets list` | 依字母排序列出此服務所有已設定的帳號名稱。加上 `--map <file>` 時會逐項檢查 JSON/JSONC 映射檔中的參照狀態（只印 `configured`／`missing`，不印明文）。 |
| `clear` | `pangolin secrets clear` | 清空此服務在所選儲存庫中的所有密鑰。 |

---

## 3. 旗標說明

| 旗標 | 預設值 | 適用子命令 | 說明 |
|---|---|---|---|
| `--store <kind>` | `user-secrets` | 全部 | 選擇 `user-secrets`（跨平台 `0600` JSON 檔）或 `oskeyring`（作業系統原生憑證管理員）。 |
| `--service <name>` | 自動推導 | 全部 | 覆寫服務名稱，避免仰賴 `pangolin.json` 或 `go.mod`。 |
| `--dir <path>` | 使用者組態目錄 | 全部（僅 `user-secrets`） | 覆寫 `user-secrets` 的基底目錄（預設為 `<os.UserConfigDir>/pangolin/secrets`）。與 `--store oskeyring` 併用會被拒絕。 |
| `--stdin` | `false` | `set` | 從標準輸入讀取一行密鑰值（自動移除結尾 `\n` 或 `\r\n`）。 |
| `--reveal` | `false` | `get` | 在標準輸出印出密鑰明文（預設隱藏）。 |
| `--map <file>` | 無 | `list` | 讀取 JSON/JSONC 參照映射檔並檢查每個鍵的參照狀態，全程不印出密鑰值。 |

---

## 4. 完整操作範例

以下假設在 `bookstore` 專案根目錄操作（`pangolin.json` 的 `name` 為 `bookstore`，或已加上 `--service bookstore`）。

### 互動式寫入（建議）

直接執行以下指令並依提示輸入密碼，輸入內容不會顯示在終端機，也不會留在 Shell 歷史紀錄中：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pangolin secrets set db.password
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
pangolin secrets set db.password
```

</TabItem>
</Tabs>

預期輸出：

```text
Secret "db.password" saved (user-secrets, service "bookstore").
```

### 透過 `--stdin` 寫入、查詢、檢查與清除

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. 從 stdin 寫入（切勿改用 pangolin secrets set db.password s3cr3t）
's3cr3t' | pangolin secrets set db.password --stdin

# 2. 檢查是否已設定（預設不印明文）
pangolin secrets get db.password

# 3. 必要時才印出明文
pangolin secrets get db.password --reveal

# 4. 列出所有帳號名稱，或對照映射檔檢查完整性
pangolin secrets list
pangolin secrets list --map appsettings.secrets.json

# 5. 刪除單筆或清空整個服務
pangolin secrets remove db.password
pangolin secrets clear
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. 從 stdin 寫入（切勿改用 pangolin secrets set db.password s3cr3t）
printf '%s\n' 's3cr3t' | pangolin secrets set db.password --stdin

# 2. 檢查是否已設定（預設不印明文）
pangolin secrets get db.password

# 3. 必要時才印出明文
pangolin secrets get db.password --reveal

# 4. 列出所有帳號名稱，或對照映射檔檢查完整性
pangolin secrets list
pangolin secrets list --map appsettings.secrets.json

# 5. 刪除單筆或清空整個服務
pangolin secrets remove db.password
pangolin secrets clear
```

</TabItem>
</Tabs>

預期輸出摘要：

```text
Secret "db.password" saved (user-secrets, service "bookstore").
Secret "db.password" is configured.
s3cr3t
db.password
database:password -> db.password: configured
Secret "db.password" removed.
Cleared secrets (user-secrets, service "bookstore").
```

若 `appsettings.secrets.json` 參照的某個密鑰尚未設定，`list --map` 會顯示：

```text
database:password -> db.password: missing
```

---

## 5. 如何選擇 `--store user-secrets` 與 `--store oskeyring`？

| 儲存庫 | 底層位置與安全性 | 限制與適用情境 |
|---|---|---|
| `user-secrets`（預設） | `<os.UserConfigDir>/pangolin/secrets/<service>/secrets.json`，權限 `0600`、原子暫存檔替換、拒絕符號連結與損毀 JSON | 跨平台一致、無大小限制（適合較長的憑證或 JSON 金鑰），也能在無桌面環境的伺服器與 CI 容器運作 |
| `oskeyring` | Windows：`advapi32.dll` Credential Manager<br/>macOS：`/usr/bin/security -i`（stdin 批次模式與 `-X <hex>`，不經 argv）<br/>Linux：`secret-tool`（Freedesktop Secret Service） | 透過作業系統金鑰圈保護。注意：**Windows 單筆上限 2560 bytes**（超過會回傳 `ErrSecretTooLarge`）；**Linux 無桌面／無 D-Bus 環境會回報 `ErrUnavailable`**，請改用 `user-secrets`、容器掛載目錄或環境變數 |

改用 OS 金鑰圈的指令只需加上 `--store oskeyring`：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pangolin secrets set oauth.client_secret --store oskeyring
pangolin secrets list --store oskeyring
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
pangolin secrets set oauth.client_secret --store oskeyring
pangolin secrets list --store oskeyring
```

</TabItem>
</Tabs>

---

## 6. 安全注意事項

- **不要把明文放在命令列參數**：例如 `pangolin secrets set db.password mypass` 會立即被 CLI 拒絕，避免密碼外洩至程序清單（`ps`）與 Shell 歷史紀錄。
- **不要隨意使用 `--reveal`**：分享螢幕、CI 日誌與除錯紀錄中請使用不加 `--reveal` 的 `get` 或 `list --map`。
- **正式環境不要依賴本機開發密鑰**：正式部署請改用容器掛載密鑰目錄（`DirStore` / `KeyPerFileProvider`）、受信任環境變數或雲端 Secret Manager。

## 下一步

- 回到 **[可重排組態與多來源密鑰（Secrets）](../fundamentals/secrets.md)**，把這些本機密鑰接進你的 `config.Builder` 與 `app.WithConfigBuilder`。
- 查看所有子命令總覽：**[pangolin CLI 參考](cli.md)**。
