---
title: 本機登入與兌碼
sidebar_label: 本機登入與兌碼
description: 從 SQLite 和 HTTPS 開始，註冊報表系統，確認同意、拒絕和 Token 驗證。
---

:::tip[New in v0.9.0]
本篇對應 **v0.10.0**。OIDC Server 為獨立 Go 子模組，可透過 `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0` 安裝。
:::

用兩個終端機分別扮演登入服務和報表系統。兩邊都從 **panGOlin 倉庫根目錄** 開始，需要 Go 1.27、OpenSSL 和 curl。範例自帶 SQLite，無須 Docker、外部 IdP 或前端專案。

## 1. 啟動租戶 acme 的登入服務

在終端機 A 建立只供本機使用的 HTTPS 憑證，然後啟動 `oidcserver.go`。下列命令適用於 PowerShell。

```powershell
New-Item -ItemType Directory -Force .cache/oidc-guide | Out-Null
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=127.0.0.1 -addext "subjectAltName=IP:127.0.0.1" -keyout .cache/oidc-guide/key.pem -out .cache/oidc-guide/cert.pem
go -C modules/oidcserver run ../../docs/site/static/examples/oidcserver.go ../../.cache/oidc-guide/cert.pem ../../.cache/oidc-guide/key.pem
```

<details>
<summary>使用 macOS 或 Linux 終端機</summary>

```bash
mkdir -p .cache/oidc-guide
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=127.0.0.1 -addext "subjectAltName=IP:127.0.0.1" -keyout .cache/oidc-guide/key.pem -out .cache/oidc-guide/cert.pem
go -C modules/oidcserver run ../../docs/site/static/examples/oidcserver.go ../../.cache/oidc-guide/cert.pem ../../.cache/oidc-guide/key.pem
```

</details>

保持服務執行。終端機會印出三行，第一行是固定的 Issuer，另外兩行每次啟動都會改變。

```text
Issuer https://127.0.0.1:18443/t/acme
Admin session <管理員的本機 Session>
alice password <員工 alice 的密碼>
```

:::caution[只在自己的本機終端機操作]
範例只監聽 `127.0.0.1`，在私有終端機顯示臨時憑證，輸入時也會顯示明文。請勿輸入真實帳密或分享終端機紀錄。按 Ctrl+C 停止後，再次啟動會產生新的資料庫、帳號與金鑰，需重新註冊 Client。部署到既有系統時，請使用[宿主組裝方式](host.md)。
:::

在終端機 B 讀取探索文件。macOS 或 Linux 請將 `curl.exe` 改成 `curl`。

```powershell
curl.exe --cacert .cache/oidc-guide/cert.pem https://127.0.0.1:18443/t/acme/.well-known/openid-configuration
```

確認 `issuer` 等於 `https://127.0.0.1:18443/t/acme`。報表系統會從這份 JSON 讀取 `authorization_endpoint`、`token_endpoint`、`jwks_uri` 和 `userinfo_endpoint`。把含租戶路徑的完整 Issuer 交給報表系統，別只填主機名稱。

## 2. 註冊報表系統

在終端機 B 執行以下命令，在 `Admin session >` 貼入 A 的第二行值。只貼值，保留 A 中的員工密碼供下一步使用。

```powershell
go -C modules/oidcserver run ../../docs/site/static/examples/oidc-login.go ../../.cache/oidc-guide/cert.pem register
```

看到 `201 Created` 表示已註冊。這一步只做一次。管理員向 `POST /t/acme/api/v1/oidc-admin/clients` 送出以下 JSON。

```json
{
  "id": "reports",
  "name": "Reports",
  "kind": "public",
  "redirectUris": ["https://reports.example.org/callback"],
  "scopes": ["openid", "reports.read"]
}
```

`reports` 是公開 Client，無須保存 Client Secret。`openid` 表示需要登入身分，`reports.read` 代表報表 API 的讀取範圍。回呼網址必須與授權及換碼時傳入的值完全一致。

## 3. 以 alice 登入並同意授權

```powershell
go -C modules/oidcserver run ../../docs/site/static/examples/oidc-login.go ../../.cache/oidc-guide/cert.pem login
```

1. 出現 `alice password >` 時，貼入 A 的第三行值。
2. 看見 `Reports openid reports.read`，確認應用名稱和它要讀取的資料。
3. 輸入 `allow`。程式會驗證回呼、以 PKCE 換碼、取得公鑰驗簽，並比對 UserInfo 與 ID Token 的 `sub`。

```text
Issuer https://127.0.0.1:18443/t/acme
Client reports
ID Token verified, UserInfo sub matches
```

再執行一次 `login` 並輸入 `deny`，會看到 `access_denied`，報表系統拿不到授權碼。

**實際應用的分工**　範例的 `oidc-login.go` 讓你在同一個終端機操作兩個角色。`interact` 模擬瀏覽器與 OP 的互動，讀取回呼位置後就停下來，不會連到 `reports.example.org`。真正的報表系統應把瀏覽器導向 OP，讓 OP 處理密碼與 MFA，報表系統只接收回呼。請把範例網址換成你真正的 HTTPS 回呼端點。

下一篇　[接入既有 Go 專案](host.md)
