---
title: "ローカル開発シークレット：pangolin secrets"
sidebar_label: "secrets（開発シークレット）"
description: "pangolin secrets CLI のサブコマンド、フラグ、--service 自動解決ルール、user-secrets と oskeyring を使った安全な管理手順を解説します。"
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

:::tip[New in 0.12.0-dev]
本ページは `v1.0.0` 凍結前に提供される **0.12.0-dev** の機能を紹介します（追加の外部依存ゼロ・純 Go・CGO ゼロ）。
:::

> **関連コンセプト**: 並べ替え可能な `config.Builder`、参照専用マッピングファイル `appsettings.secrets.json`、コンテナマウント、および各種 `SecretStore` については、先に **[並べ替え可能な設定とマルチソース Secrets](../fundamentals/secrets.md)** を参照してください。

---

## 1. 作業ディレクトリと `--service` 自動解決ルール

`pangolin secrets` は外部サービスの起動や `pangolin doctor` の事前実行を必要とせず、次の場所から実行できます：

- `pangolin.json` を含む生成プロジェクトのルート（または配下のディレクトリ）。
- `go.mod` を含む Go モジュールのルート（または配下のディレクトリ）。
- `--service <name>` を明示指定する場合は任意のディレクトリ。

`--service` を省略した場合、CLI は現在のディレクトリから親方向へたどり、次の優先順位でサービス名を自動解決します：

1. 明示指定した `--service <name>` フラグ。
2. 最も近い `pangolin.json` の `"name"` フィールド。
3. 最も近い `go.mod` の `module` パス。

いずれも見つからない場合、CLI は即座に終了し `--service <name>` の指定を求めます。

---

## 2. 構文とサブコマンド一覧

```text
pangolin secrets <command> [account] [options]
```

位置引数（`<account>`）とフラグは順不同で指定できます（例：`set db.password --store oskeyring` と `set --store oskeyring db.password` はどちらも有効です）。

| サブコマンド | 構文 | 説明 |
|---|---|---|
| `set` | `pangolin secrets set <account>` | シークレットを保存または上書きします。既定では非表示の TTY 入力プロンプトを使用し、パイプ入力では `--stdin` を付けます。**平文シークレットをコマンドライン引数（argv）で渡すことは禁止**されています（余分な位置引数は拒否されます）。 |
| `get` | `pangolin secrets get <account>` | 既定では設定済みか否かのみを表示します。平文を出力するには `--reveal` を指定します。 |
| `remove`（別名 `delete`） | `pangolin secrets remove <account>` | 指定したアカウントのシークレットを削除し、元々存在していたかどうかを報告します。 |
| `list` | `pangolin secrets list` | このサービスに設定済みのアカウント名を昇順で一覧表示します。`--map <file>` を指定すると、JSON/JSONC マッピングファイルの各参照を検証し、値を出さずに `configured`／`missing` を表示します。 |
| `clear` | `pangolin secrets clear` | 選択したストア内でこのサービスに紐付くすべてのシークレットを削除します。 |

---

## 3. フラグ一覧

| フラグ | 既定値 | 対象コマンド | 説明 |
|---|---|---|---|
| `--store <kind>` | `user-secrets` | すべて | `user-secrets`（クロスプラットフォーム `0600` JSON ファイル）または `oskeyring`（OS 標準資格情報マネージャー）を選択します。 |
| `--service <name>` | 自動解決 | すべて | `pangolin.json` や `go.mod` に頼らず、サービス名を明示上書きします。 |
| `--dir <path>` | ユーザー設定ディレクトリ | すべて（`user-secrets` のみ） | `user-secrets` の基底ディレクトリを上書きします（既定は `<os.UserConfigDir>/pangolin/secrets`）。`--store oskeyring` との併用は拒否されます。 |
| `--stdin` | `false` | `set` | 標準入力から 1 行のシークレット値を読み込みます（末尾の `\n` または `\r\n` は自動除去）。 |
| `--reveal` | `false` | `get` | シークレットの平文を標準出力へ表示します（既定では非表示）。 |
| `--map <file>` | なし | `list` | JSON/JSONC マッピングファイルの各参照状態を、値を一切出力せずに確認します。 |

---

## 4. 一連の操作サンプル

以下の例は `bookstore` プロジェクトのルートディレクトリ（`pangolin.json` の `name` が `bookstore`、または `--service bookstore` 指定時）での実行を想定しています。

### 対話式の非表示入力（推奨）

端末へのエコー表示やシェル履歴への残留を防ぐため、通常は対話式入力を使用してください：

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

期待される出力：

```text
Secret "db.password" saved (user-secrets, service "bookstore").
```

### `--stdin` での登録・確認・一覧・削除

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. stdin から登録（pangolin secrets set db.password s3cr3t のように平文を引数に渡さないこと）
's3cr3t' | pangolin secrets set db.password --stdin

# 2. 平文を出さずに登録有無を確認
pangolin secrets get db.password

# 3. 必要な場合のみ平文を表示
pangolin secrets get db.password --reveal

# 4. アカウント一覧、またはマッピングファイルの整合性確認
pangolin secrets list
pangolin secrets list --map appsettings.secrets.json

# 5. 単一削除またはサービス単位で全削除
pangolin secrets remove db.password
pangolin secrets clear
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. stdin から登録（pangolin secrets set db.password s3cr3t のように平文を引数に渡さないこと）
printf '%s\n' 's3cr3t' | pangolin secrets set db.password --stdin

# 2. 平文を出さずに登録有無を確認
pangolin secrets get db.password

# 3. 必要な場合のみ平文を表示
pangolin secrets get db.password --reveal

# 4. アカウント一覧、またはマッピングファイルの整合性確認
pangolin secrets list
pangolin secrets list --map appsettings.secrets.json

# 5. 単一削除またはサービス単位で全削除
pangolin secrets remove db.password
pangolin secrets clear
```

</TabItem>
</Tabs>

期待される出力概要：

```text
Secret "db.password" saved (user-secrets, service "bookstore").
Secret "db.password" is configured.
s3cr3t
db.password
database:password -> db.password: configured
Secret "db.password" removed.
Cleared secrets (user-secrets, service "bookstore").
```

`appsettings.secrets.json` の参照先が未登録の場合は次のように表示されます：

```text
database:password -> db.password: missing
```

---

## 5. `--store user-secrets` と `--store oskeyring` の使い分け

| ストア | 保存先と保護方式 | 制限と適した用途 |
|---|---|---|
| `user-secrets`（既定） | `<os.UserConfigDir>/pangolin/secrets/<service>/secrets.json`（権限 `0600`・一時ファイルによるアトミック置換・シンボリックリンクと破損 JSON を拒否） | クロスプラットフォームで一貫し、サイズ上限なし（長大な証明書や JSON 鍵に適切）。GUI のないサーバーや CI コンテナでも動作します |
| `oskeyring` | Windows：`advapi32.dll` Credential Manager<br/>macOS：`/usr/bin/security -i`（stdin バッチと `-X <hex>`、argv 非経由）<br/>Linux：`secret-tool`（Freedesktop Secret Service） | OS 標準のキーリングで保護されます。注意点：**Windows は 1 件あたり 2560 bytes 上限**（超過時は `ErrSecretTooLarge`）、**D-Bus デーモンがないヘッドレス Linux では `ErrUnavailable` で失敗**するため、`user-secrets`・マウントファイル・環境変数を使用してください |

OS キーリングを使う場合は `--store oskeyring` を追加します：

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

## 6. セキュリティ上の注意

- **平文をコマンドライン引数に渡さない**：`pangolin secrets set db.password mypass` のような指定はプロセス一覧（`ps`）や履歴への漏洩防止のため即座に拒否されます。
- **`--reveal` の常用を避ける**：画面共有・CI ログ・デバッグ出力では `--reveal` なしの `get` や `list --map` を使用してください。
- **本番環境でローカル開発ストアを使わない**：本番デプロイではマウント済みシークレットディレクトリ（`DirStore` / `KeyPerFileProvider`）、信頼済み環境変数、またはクラウド Secret Manager を利用してください。

## 次のステップ

- **[並べ替え可能な設定とマルチソース Secrets](../fundamentals/secrets.md)** に戻り、これらのローカルシークレットを `config.Builder` と `app.WithConfigBuilder` に接続します。
- サブコマンド全体を確認する：**[pangolin CLI リファレンス](cli.md)**。
