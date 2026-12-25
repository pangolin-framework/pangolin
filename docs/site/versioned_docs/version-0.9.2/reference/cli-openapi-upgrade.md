---
title: 規格輸出：pangolin generate openapi
sidebar_label: generate openapi
description: 使用 pangolin generate openapi 輸出目前 Profile 的 OpenAPI 3.1 JSON 規格，並透過冪等重入與差異保護避免覆寫手動修改。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

這一頁說明 `pangolin generate openapi` 指令：輸出目前 Profile 的 OpenAPI 3.1 JSON 規格並保護既有修改。

> **相關指令**：安全升級生成專案內附的 `framework/` Runtime 已拆至 **[安全升級：`pangolin upgrade`](cli-upgrade.md)**。
>
> **工作目錄提醒**：本頁指令一律在**生成專案根目錄**執行。

---

## 指令語法

```text
pangolin generate openapi
```

## 行為與重入保護

- 在生成專案根目錄讀取 `pangolin.json` 的 `profile`（`tenant-only` 或 `organization-enabled`），輸出對應的 OpenAPI 3.1 JSON 檔案至專案根目錄 **`openapi.json`**。
  - `tenant-only` 包含基礎 Bookstore API（`POST /books`、`GET /books/{id}`、健康檢查）。
  - `organization-enabled` 額外包含完整 Enterprise／Organization 治理端點與 Scope 標頭定義。
- **冪等重入**：若 `openapi.json` 已存在且內容與範本完全一致，命令會安全成功（exit code 0）且不改動檔案。
- **不覆寫使用者修改**：若 `openapi.json` 已存在且你手動修改過內容，CLI 會保留原檔並直接回傳錯誤：
  ```text
  openapi.json differs; existing file preserved
  ```

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 在生成專案根目錄產生 openapi.json
pangolin generate openapi
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 在生成專案根目錄產生 openapi.json
pangolin generate openapi
```

</TabItem>
</Tabs>

## 下一步

- 安全升級內附的 `framework/` Runtime：前往 **[安全升級：`pangolin upgrade`](cli-upgrade.md)**。
