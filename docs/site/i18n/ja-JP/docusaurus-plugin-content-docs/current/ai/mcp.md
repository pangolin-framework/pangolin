---
title: マルチ組織単一インストール MCP サーバー＆クライアント（modules/mcp）
sidebar_label: マルチ組織 MCP
description: 台北組織 Admin・高雄組織 Viewer の Alice を例に、1 つの MCP インストールと 1 回のログインで複数組織の権限を自動制御する手順、JSON 送受信例、OIDC 連携、SSRF 防御を解説します。
---

> **アーキテクチャ上の位置**　IDE / Claude / Cursor → **`oidcserver.ProtectMCP`** → **`modules/mcp`（`TokenBridge` + `ScopeSelector`）** → `aitools.Executor`
>
> **前提知識**　[AI モデルとツール](overview-and-tools.md) · [企業と組織の管理](../security/organizations.md) · [SSO・拡張・運用](../security/auth-modules/oidcserver/operations.md)

:::tip[New in v0.9.0]
`modules/mcp` は `github.com/modelcontextprotocol/go-sdk v1.9.1` をラップする独立ネスト Go サブモジュールです。ルート `go.mod` への新規サードパーティパッケージ追加はありません（`go get github.com/pangolin-framework/pangolin/modules/mcp@v0.10.0`）。
:::

社員の **Alice** が台北本社（`org-a`）では **Admin**（検索も返金も可能）、高雄支店（`org-b`）では **Viewer**（検索のみ・返金不可）だと想定します。

**利用者は 2 つの MCP サーバーを導入したり、2 つのログイン状態を管理したりできません。** そのため `modules/mcp` は既定で `ScopeModeMultiOrg` を採用し、Alice は **1 回のインストールと 1 回の OIDC ログイン**で両組織を操作しつつ、呼び出しごとに対象組織のリアルタイム権限が強制されます。

```text
  Alice の IDE (単一 MCP インストール + 1 回 OIDC ログイン)
        │  Authorization: Bearer <access_token (client_id, grant_id, scopes)>
        ▼
  oidcserver.ProtectMCP        ── JWT 署名・resource/aud・grant_id を検証
        ▼
  mcp.TokenBridge              ── security/identity.Pipeline へ橋渡し (KeyDelegation 不変)
        ▼
  mcp.ScopeSelector            ── Header / _meta / _pangolin_scope を突合
        │                         • ヒント矛盾時は即 SCOPE_HINT_CONFLICT
        │                         • _pangolin_scope を除去して業務ハンドラへ渡す
        ▼
  mcp.OAuthCeilingAuthorizer   ── 実効権限 = OAuth Scopes ∩ 現在の panGOlin 組織権限
        ▼
  aitools.Executor             ── org-a Admin 許可(または承認待ち) / org-b Viewer 拒否
```

---

## ステップ 1　サブモジュールを追加し `oidcserver` と接続

開発時は `go work` で `modules/mcp` を追加します。

```sh
go work init . ../pangolin ../pangolin/modules/mcp ../pangolin/modules/oidcserver
```

`TokenBridge` と `Server` を作成し、`StreamableHTTPHandler` を `opServer.ProtectMCP` でラップします。遅延承認時の失効確認には `GrantRevalidator` を用意します。

```go title="mcp_server.go"
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	pmcp "github.com/pangolin-framework/pangolin/modules/mcp"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func MountMultiOrgMCP(
	resourceURL string,
	opServer *op.Server,
	cat *aitools.Catalog,
	exec *aitools.Executor,
	scopeReg *scope.Registry,
	authz policy.Authorizer,
	clk clock.Clock,
) (http.Handler, pmcp.GrantRevalidator, error) {
	bridge, err := pmcp.NewTokenBridge(resourceURL)
	if err != nil {
		return nil, pmcp.GrantRevalidator{}, err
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
		return nil, pmcp.GrantRevalidator{}, err
	}
	protected, err := opServer.ProtectMCP(srv.StreamableHTTPHandler(nil), "read", "write")
	if err != nil {
		return nil, pmcp.GrantRevalidator{}, err
	}
	revalidator := pmcp.GrantRevalidator{
		Resource: resourceURL,
		Check:    opServer.CheckMCPGrant,
	}
	return protected, revalidator, nil
}
```

> **ヒント**：ローカル CLI／stdio MCP として公開する場合は `srv.ServeStdio(ctx, transport)` と `ServerConfig.StdioIdentity` を使用します。ログは既定で `os.Stderr` に出力されるため、JSON-RPC の `stdout` を壊しません。

## ステップ 2　スコープモードと能力ディスカバリ

| モード | 適した構成 | 対象スコープの決定元 |
|---|---|---|
| `ScopeModeMultiOrg`（推奨既定） | 組織機能を有効化し 1〜N 組織を操作 | 呼び出しごとの Header / `_meta` / `_pangolin_scope` |
| `ScopeModeTenantOnly` | 組織無効のシンプルなマルチテナント | 呼び出し元のテナントへ自動固定 |
| `ScopeModeFixedOwner` | 専用ボット／単一組織専用 OAuth クライアント | token の `Extra["owner"]` に厳格固定 |

「Alice が `org-a` で使えるツールと承認必須ツール」をクライアントに問い合わせさせたい場合は、`Catalog` のシール前に `mcp.capabilities` を登録します。

```go
capDef := pmcp.NewCapabilityDiscoveryDef(cat, authz, policyStore, []string{"org.organization"})
// capDef を aitools.RegisterQuery(reg, capDef) へ渡してから reg.Seal() を実行
```

## ステップ 3　送受信例（JSON ウォークスルー）

同じ 1 本の接続とトークンでの挙動です。

### ケース A：対象組織を指定しない → `SCOPE_REQUIRED`

```json
// scope ヒントなしで docs.search を呼び出し
{ "keyword": "SLA" }

// 応答 (isError: true)
{ "code": "SCOPE_REQUIRED", "message": "target organization scope required; call organization discovery tool first" }
```

### ケース B：台北本社 `org-a`（Admin）→ 許可または承認待ち

```json
// _pangolin_scope で org-a を指定 (業務ハンドラへ渡る前に自動除去)
{
  "order_id": "ORD-1001",
  "amount": 500,
  "_pangolin_scope": { "kind": "org.organization", "id": "org-a" }
}

// 高リスク書き込みの応答 (isError: true)
{
  "code": "APPROVAL_REQUIRED",
  "message": "tool execution paused pending human approval; not executed yet",
  "approval_id": "ap-01J..."
}
```

### ケース C：同じ接続から高雄支店 `org-b`（Viewer）→ `PERMISSION_DENIED`

```json
{
  "order_id": "ORD-2002",
  "amount": 300,
  "_pangolin_scope": { "kind": "org.organization", "id": "org-b" }
}

// 応答 (isError: true)
{ "code": "PERMISSION_DENIED", "message": "permission denied for target scope" }
```

### ケース D：Header と引数で別組織を指定 → `SCOPE_HINT_CONFLICT`

HTTP ヘッダー `X-Scope-ID: org-a` と引数 `_pangolin_scope.id: org-b` が矛盾した場合、推測実行せず即座に拒否します。

## ステップ 4　外部 MCP サーバーへ安全に接続（クライアント側）

- **HTTPS と SSRF 防御**：`pmcp.ValidateTargetURL(rawURL, false, false)` と `pmcp.NewSSRFProtectedHTTPClient(timeout, false)` で接続時に解決済み IP をピン留めし、プライベート／予約 IP、内部ホスト、userinfo、IPv6 zone ID、DNS リバインディング、クロスオリジンリダイレクトを遮断します。
- **Stdio 分離**：`pmcp.BuildStdioCommand(ctx, cfg)` で `AllowedBinaries` と `EnvAllowlist` を強制し、キャンセル時に子プロセスツリーをまとめて停止します。
- **スキーマドリフト拒否**：`pmcp.NewExternalToolAdapter(sourceID, clientSession)` はリモートツールの説明やスキーマが予期せず変化した場合に実行を拒否します。

## トラブルシューティング

| 現象 | 原因と対処 |
|---|---|
| Streamable HTTP が約 6 秒で切れる | ホストの `WriteTimeout` が SSE を切断しています。`srv.StreamableHTTPHandler(...)` 経由にしてください（内部で `http.ResponseController` が期限解除） |
| Stdio の JSON-RPC 解析失敗 | ログが `os.Stdout` に混入しています。ログ先を `os.Stderr` に保ってください |
| 承認後の再開が拒否される | `GrantRevalidator` が `opServer.CheckMCPGrant` を向いているか、待機中に OIDC 付与が失効していないか確認してください |
| `SCOPE_HINT_CONFLICT` | `X-Scope-Kind`/`X-Scope-ID`、`_meta["pangolin/scope"]`、`_pangolin_scope` の値が一致しているか確認してください |

## 次のステップ

- **[AI Agent ランタイムと SSE ストリーミング](agent-runtime.md)**：アプリ内へ承認一時停止／再開対応のチャット助理を組み込みます。
- **[AI ワークスペースとポリシーガバナンス](workspaces-and-policies.md)**：`ai.mcp.enabled` の全体スイッチとツール別ポリシーを管理します。
