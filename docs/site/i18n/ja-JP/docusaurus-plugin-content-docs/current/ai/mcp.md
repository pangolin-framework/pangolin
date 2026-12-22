---
title: マルチ組織単一インストール MCP サーバー＆クライアント（modules/mcp）
sidebar_label: マルチ組織 MCP
description: 1 つの MCP エンドポイントと 1 回のログインで、異なる権限を持つ複数組織を自動制御。OIDC grant_id 連携・SSRF 防御・分離 stdio クライアント。
---

:::tip[New in v0.9.0]
`modules/mcp` は `github.com/modelcontextprotocol/go-sdk v1.9.1` をカプセル化するオプションのネスト Go サブモジュールです。ルート `go.mod` には影響しません（`go get` 用の正式タグはまだ未公開）。
:::

## 1. 単一インストール・単一ログインで複数組織へ自動対応

利用者は組織ごとに別々の MCP サーバーをインストールしたり、複数のログイン状態を切り替えたりできません。そのため `modules/mcp` は既定で **`ScopeModeMultiOrg`** を採用しています。

- **1 回のインストールとログイン**：IDE／クライアントで MCP エンドポイントを 1 つ設定し、OIDC で 1 回ログインするだけです。
- **呼び出しごとのリアルタイム認可**：同じユーザーが Org A では Admin、Org B では Viewer である場合、ツール呼び出しごとに対象組織を `security/scope` で解決し、`OAuthCeilingAuthorizer` で積集合を評価します：**実効権限 = OAuth スコープ ∩ 現在の panGOlin 組織権限**。
- **3 つのスコープモード**：
  - `ScopeModeMultiOrg`：組織モード有効時の既定値。1〜N 組織をシームレスに切り替えます。
  - `ScopeModeTenantOnly`：呼び出し元のテナントスコープに固定します。
  - `ScopeModeFixedOwner`：専用 OAuth クライアントを token の `Extra["owner"]` に厳格固定します。

## 2. 3 つのスコープヒント経路と競合拒否

`ScopeSelector` は 3 つのヒント経路を突き合わせ、異なる組織が指定された場合や `FixedOwner` と矛盾する場合は即座に `SCOPE_HINT_CONFLICT` で拒否します。

1. HTTP ヘッダー：`X-Scope-Kind` と `X-Scope-ID`
2. MCP `_meta`：`pangolin/scope`
3. 引数エンベロープ：`_pangolin_scope`（検証・バインド後、業務ハンドラへ渡る前に自動除去）

任意の `NewCapabilityDiscoveryDef` で `mcp.capabilities` を登録すると、単一接続内から指定組織で有効なツールと承認要件を問い合わせできます。

## 3. OIDC 連携と権限の再検証

`modules/oidcserver` の MCP 保護フローと組み合わせます（[SSO・拡張・運用](../security/auth-modules/oidcserver/operations.md) を参照）。

- `oidcserver.ProtectMCP` は `grant_id` を付与し、`CheckMCPGrant` で失効状態を即時確認します。
- `mcp.TokenBridge` は検証済みトークンを標準の `security/identity.Pipeline` へ橋渡しし、API キー用の `security/identity.KeyDelegation` を変更しません。
- `mcp.GrantRevalidator` は承認待ちコマンドの遅延実行前に OIDC 付与の有効性を再確認します。

## 4. トランスポートと外部 MCP クライアントの防御

- **Streamable HTTP（`StreamableHTTPHandler`）**：`http.ResponseController` でレスポンスの書き込み期限を解除し、ホスト既定の `WriteTimeout` による SSE 切断を防ぎます。
- **Stdio サーバー（`ServeStdio`）**：ログ出力先を `os.Stderr` に隔離し、JSON-RPC の `stdout` を汚染しません。
- **外部 MCP クライアント（`NewExternalToolAdapter`）**：
  - `ValidateTargetURL` と `NewSSRFProtectedHTTPClient` がプライベート／予約 IP、内部ホスト名、URL userinfo、IPv6 zone ID、DNS リバインディング、クロスオリジンリダイレクトを遮断します。
  - `BuildStdioCommand` はバイナリと環境変数のホワイトリストを強制し、キャンセル時に子プロセスツリーを確実に終了します。
  - 外部ツールのスキーマや説明が予期せず変化した場合は呼び出しを拒否します。

```go
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	pmcp "github.com/pangolin-framework/pangolin/modules/mcp"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func NewMultiOrgMCPHandler(
	resourceURL string,
	cat *aitools.Catalog,
	exec *aitools.Executor,
	scopeReg *scope.Registry,
	authz policy.Authorizer,
	clk clock.Clock,
) (http.Handler, error) {
	bridge, err := pmcp.NewTokenBridge(resourceURL)
	if err != nil {
		return nil, err
	}
	srv, err := pmcp.NewServer(pmcp.ServerConfig{
		Name:       "pangolin-mcp",
		Version:    "1.0.0",
		Catalog:    cat,
		Executor:   exec,
		Registry:   scopeReg,
		Bridge:     bridge,
		Authorizer: authz,
		Selector:   pmcp.ScopeSelector{Mode: pmcp.ScopeModeMultiOrg},
		Clock:      clk,
	})
	if err != nil {
		return nil, err
	}
	return srv.StreamableHTTPHandler(nil), nil
}
```

## 次のステップ

- [AI モデル抽象とツールガバナンス](overview-and-tools.md)
- [AI ワークスペースとポリシーガバナンス](workspaces-and-policies.md)
- [SSO・拡張・運用（OIDC サーバーの MCP 設定）](../security/auth-modules/oidcserver/operations.md)
