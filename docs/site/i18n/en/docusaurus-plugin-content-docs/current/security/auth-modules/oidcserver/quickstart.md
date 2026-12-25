---
title: Local sign-in and code exchange
sidebar_label: Local Quickstart
description: Start with SQLite and HTTPS, register the reports app and verify the result.
---

:::tip[New in v0.9.0]
This guide targets **v0.10.0**. Install the OIDC Server Go sub-module via `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0`.
:::

Open two terminals in the **panGOlin repository root**. Install Go 1.27, OpenSSL and curl. The example uses SQLite and runs without Docker, an external IdP or a frontend.

## 1. Start the acme tenant

Run these PowerShell commands in terminal A.

```powershell
New-Item -ItemType Directory -Force .cache/oidc-guide | Out-Null
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=127.0.0.1 -addext "subjectAltName=IP:127.0.0.1" -keyout .cache/oidc-guide/key.pem -out .cache/oidc-guide/cert.pem
go -C modules/oidcserver run ../../docs/site/static/examples/oidcserver.go ../../.cache/oidc-guide/cert.pem ../../.cache/oidc-guide/key.pem
```

<details>
<summary>macOS or Linux shell</summary>

```bash
mkdir -p .cache/oidc-guide
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=127.0.0.1 -addext "subjectAltName=IP:127.0.0.1" -keyout .cache/oidc-guide/key.pem -out .cache/oidc-guide/cert.pem
go -C modules/oidcserver run ../../docs/site/static/examples/oidcserver.go ../../.cache/oidc-guide/cert.pem ../../.cache/oidc-guide/key.pem
```

</details>

Keep the server running. The last two values change each time you start it.

```text
Issuer https://127.0.0.1:18443/t/acme
Admin session <local operator session>
alice password <employee password>
```

:::caution[Use a private local terminal]
The sample listens on `127.0.0.1` and prints temporary credentials. Input is visible. Never enter a real password or share terminal logs. Stop with Ctrl+C. Each start creates a fresh database, accounts and keys, so register the client again after restarting. For an existing application use [host integration](host.md).
:::

In terminal B, fetch the discovery document. Use `curl` on macOS and Linux.

```powershell
curl.exe --cacert .cache/oidc-guide/cert.pem https://127.0.0.1:18443/t/acme/.well-known/openid-configuration
```

Check that `issuer` is `https://127.0.0.1:18443/t/acme`. Configure the RP with this full value, including the tenant path. It reads `authorization_endpoint`, `token_endpoint`, `jwks_uri` and `userinfo_endpoint` from discovery.

## 2. Register the reports app

Run the following in B. At `Admin session >` paste just the value from the second line in A.

```powershell
go -C modules/oidcserver run ../../docs/site/static/examples/oidc-login.go ../../.cache/oidc-guide/cert.pem register
```

Expect `201 Created`. Register once. The operator sends this JSON to `POST /t/acme/api/v1/oidc-admin/clients`.

```json
{
  "id": "reports",
  "name": "Reports",
  "kind": "public",
  "redirectUris": ["https://reports.example.org/callback"],
  "scopes": ["openid", "reports.read"]
}
```

The public client `reports` has no secret. `openid` requests authentication and `reports.read` requests read access to reports. Use the exact registered callback for both authorization and code exchange.

## 3. Sign in as alice and grant access

```powershell
go -C modules/oidcserver run ../../docs/site/static/examples/oidc-login.go ../../.cache/oidc-guide/cert.pem login
```

1. At `alice password >` paste the third value from A.
2. Review `Reports openid reports.read`.
3. Enter `allow`. The program checks the callback, exchanges the code with PKCE, verifies the ID token using the public key and compares its `sub` with UserInfo.

```text
Issuer https://127.0.0.1:18443/t/acme
Client reports
ID Token verified, UserInfo sub matches
```

Run `login` again and enter `deny`. Expect `access_denied` without a code.

**In a real deployment** the RP redirects the browser to the OP, which handles passwords and MFA. The RP only receives the callback. In `oidc-login.go`, `interact` plays the browser in the same terminal and stops at the redirect without contacting `reports.example.org`. Register your actual HTTPS callback when integrating the app.

Next　[Integrate with a Go application](host.md)
