---
title: ローカルログインとコード交換
sidebar_label: ローカル起動と交換
description: SQLite と HTTPS を使ってアプリを登録し、同意、拒否、トークン検証を確認します。
---

:::tip[New in v0.9.0]
本ガイドは **v0.10.0** を対象としています。OIDC Server サブモジュールは `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0` でインストールできます。
:::

**panGOlin リポジトリのルート**でターミナルを 2 つ開きます。Go 1.27、OpenSSL、curl を用意してください。SQLite を使うため、Docker、外部 IdP、フロントエンドは不要です。

## 1. テナント acme のサーバーを起動する

ターミナル A で PowerShell を使ってローカル用の証明書を作成し、サーバーを起動します。

```powershell
New-Item -ItemType Directory -Force .cache/oidc-guide | Out-Null
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=127.0.0.1 -addext "subjectAltName=IP:127.0.0.1" -keyout .cache/oidc-guide/key.pem -out .cache/oidc-guide/cert.pem
go -C modules/oidcserver run ../../docs/site/static/examples/oidcserver.go ../../.cache/oidc-guide/cert.pem ../../.cache/oidc-guide/key.pem
```

<details>
<summary>macOS または Linux の場合</summary>

```bash
mkdir -p .cache/oidc-guide
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=127.0.0.1 -addext "subjectAltName=IP:127.0.0.1" -keyout .cache/oidc-guide/key.pem -out .cache/oidc-guide/cert.pem
go -C modules/oidcserver run ../../docs/site/static/examples/oidcserver.go ../../.cache/oidc-guide/cert.pem ../../.cache/oidc-guide/key.pem
```

</details>

サーバーを起動したままにします。下の 2 つの値は起動ごとに変わります。

```text
Issuer https://127.0.0.1:18443/t/acme
Admin session <ローカル管理者のセッション>
alice password <社員のパスワード>
```

:::caution[自分専用の端末で実行してください]
サンプルは `127.0.0.1` のみで待ち受け、一時的な認証情報を表示します。入力も画面に表示されます。実際のパスワードを入力したり、端末のログを共有したりしないでください。Ctrl+C で終了します。再起動するとデータベース、アカウント、鍵が新しくなるため、クライアントを再登録してください。既存アプリでは[組み込み手順](host.md)を使います。
:::

ターミナル B で Discovery 文書を取得します。macOS と Linux では `curl.exe` を `curl` に変更してください。

```powershell
curl.exe --cacert .cache/oidc-guide/cert.pem https://127.0.0.1:18443/t/acme/.well-known/openid-configuration
```

`issuer` が `https://127.0.0.1:18443/t/acme` であることを確認します。テナントのパスを含む値を RP に設定すると、RP はこの JSON から `authorization_endpoint`、`token_endpoint`、`jwks_uri`、`userinfo_endpoint` を取得します。

## 2. レポートアプリを登録する

B で次のコマンドを実行し、`Admin session >` に A の 2 行目の値だけを貼り付けます。

```powershell
go -C modules/oidcserver run ../../docs/site/static/examples/oidc-login.go ../../.cache/oidc-guide/cert.pem register
```

`201 Created` が表示されたら登録完了です。登録は 1 回だけ行います。管理者は次の JSON を `POST /t/acme/api/v1/oidc-admin/clients` に送信します。

```json
{
  "id": "reports",
  "name": "Reports",
  "kind": "public",
  "redirectUris": ["https://reports.example.org/callback"],
  "scopes": ["openid", "reports.read"]
}
```

公開クライアント `reports` はシークレットを保持しません。`openid` で本人確認を、`reports.read` でレポートの読み取りを要求します。認可とコード交換の両方で登録済みのコールバック URL と完全に一致する値を使います。

## 3. alice としてログインして同意する

```powershell
go -C modules/oidcserver run ../../docs/site/static/examples/oidc-login.go ../../.cache/oidc-guide/cert.pem login
```

1. `alice password >` に A の 3 行目の値を貼り付けます。
2. `Reports openid reports.read` でアプリ名と要求範囲を確認します。
3. `allow` と入力します。プログラムはコールバックを検査し、PKCE でコードを交換して公開鍵で署名を検証し、ID トークンと UserInfo の `sub` を比較します。

```text
Issuer https://127.0.0.1:18443/t/acme
Client reports
ID Token verified, UserInfo sub matches
```

再び `login` を実行して `deny` を選ぶと、コードは発行されず `access_denied` が返ります。

**実際のアプリでの役割分担**　`oidc-login.go` の `interact` はブラウザーの操作を端末上で再現します。リダイレクト先を読み取った時点で停止し、`reports.example.org` には接続しません。実際の RP はブラウザーを OP に誘導し、OP がパスワードと MFA を処理します。RP はコールバックだけを受け取ります。実際の HTTPS コールバック URL を登録してください。

次へ　[既存の Go アプリに組み込む](host.md)
