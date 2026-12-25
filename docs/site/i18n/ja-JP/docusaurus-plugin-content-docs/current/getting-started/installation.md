---
title: インストールとプロジェクト作成
sidebar_label: インストール
description: Go 環境を準備し、独立したアプリケーションプロジェクトを作成して標準 Go module から panGOlin v0.10.0 パッケージと CLI をインストールします。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

このページを完了すると、作業ディレクトリ配下に新しい Go プロジェクト **`hello-pangolin`** が作成され、`panGOlin v0.10.0` の公開パッケージ（および必要に応じてプロジェクト雛形生成用の `pangolin` CLI）がインストールされた状態になります。

---

## 1. 環境とツールの準備

### 基本的な導入（このページと最初のチュートリアル群）で必要なもの：
- **Go 1.27.4**（または互換性のある上位バージョン）：ターミナルで `go version` を実行して確認してください。
- お好みの Go エディタ（Go 拡張機能付き VS Code や GoLand など）。

### まだ**不要**なもの：
- Docker、PostgreSQL、NATS、Node.js、Python —— これらは [Bookstore 実践チュートリアル](../tutorials/bookstore.md) や [トランザクション伝播チュートリアル](../tutorials/transactions.mdx) に進んだ段階で必要になります。
- リポジトリ同梱の完全なサンプル群（`examples/basics`、`examples/moduleapp`、`examples/bookstore`）を後ほど実行する場合は、サンプルリポジトリの取得に **Git** が必要です。

---

## 2. プロジェクトの作成と panGOlin のインストール

任意の作業ディレクトリに自分のプロジェクト **`hello-pangolin`** を作成し、標準の `go get` で `v0.10.0` を導入します：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
mkdir hello-pangolin
cd hello-pangolin
go mod init example.com/hello-pangolin
go get github.com/pangolin-framework/pangolin@v0.10.0
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
mkdir -p hello-pangolin
cd hello-pangolin
go mod init example.com/hello-pangolin
go get github.com/pangolin-framework/pangolin@v0.10.0
```

</TabItem>
</Tabs>

完了すると、`go.mod` に `github.com/pangolin-framework/pangolin v0.10.0` が固定されます。

> **この時点ではまだ `go mod tidy` を実行しないでください**：`hello-pangolin` 内にはまだ `.go` ファイルが存在しないため、今 `go mod tidy` を実行すると未 import の `require` 行が自動的に削除されてしまいます。次のページで `main.go` を作成してから `go mod tidy` を実行します。

---

## 3. `pangolin` CLI のインストール（任意）

フレームワーク CLI を使ってモジュラーモノリスプロジェクトのスケルトンを一発生成したり、業務モジュール追加やプロジェクト診断を行いたい場合は、`go install` で同バージョンの CLI をインストールできます：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.10.0
pangolin --version
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.10.0
pangolin --version
```

</TabItem>
</Tabs>

期待される出力は `0.10.0` です（`go env GOPATH` 配下の `bin` ディレクトリがシステムの `PATH` に含まれていることを確認してください）。コマンドとオプションの詳細は [pangolin CLI リファレンス](../reference/cli.md) を参照してください。

---

## 4. 次のステップを選択

目的に合わせて適切なスタート地点を選んでください：

- **ゼロから最初のアプリを手書きする（初心者に最もおすすめ）**：ターミナルを `hello-pangolin` に置いたまま **[最初のアプリケーション](quickstart.mdx)** に進み、3 分で `Hello, panGOlin!` を動かしましょう。
- **完全なプロジェクト雛形をすぐ生成したい**：手動組み立てをスキップし、CLI で認証・PostgreSQL・マルチテナント分離を備えた独立プロジェクトを生成したい場合は **[CLI で自分の Bookstore を作る](../tutorials/generated-bookstore.md)** へ進んでください（コマンド詳細は [pangolin CLI リファレンス](../reference/cli.md)）。
- **リポジトリの既存サンプルを直接動かしたい**：`v0.10.0` リポジトリを clone して `pangolin/examples/basics` に移動し、`go run ./hello` を実行します。DB 不要の全サンプルは **[パッケージサンプル一覧](../samples/index.md)** にまとまっています。
