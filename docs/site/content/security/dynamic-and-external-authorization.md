---
title: 動態與外部權限授權（Mode C）
sidebar_label: 動態與外部權限授權
description: 依四級授權決策階梯整合 security/scope/external、policy.RoleResolver、RoleTemplateStore、modules/externalcred 與 modules/decisions/policy。
---

# 動態與外部權限授權（Dynamic & External Authorization）

:::tip[New in v0.12.0]
本頁介紹 Mode C 外部權威授權（`security/scope/external`）、三層角色模板（`4980001`）、外部憑證庫（`modules/externalcred`，`4980002`–`4980003`）與 CEL 決策橋接（`modules/decisions/policy`）（ADR28）。
:::

當你的平台需要即時對接外部權威（如 **Drone CI** 讀取 Git Server 權限、**K8s 控制面** `SubjectAccessReview`、**IAM / LDAP** 群組），或依動態脈絡（維護時段、IP CIDR、受保護分支）執行授權時，請遵循 panGOlin 的**四級授權決策階梯**，避免在 `ScopeProvider.Authorize` 中硬寫規則而繞過 `*policy.GrantAuthorizer`。

## 1. 四級授權決策階梯

| 順位 | 適用情境 | 標準選型 | 經由 `*policy.GrantAuthorizer` |
|---|---|---|---|
| **第 1 順位（首選）** | 外部系統決定角色／能力等級（Git `pull`/`push`/`admin`、K8s `view`/`edit`/`admin`） | `security/scope/external` + `policy.RoleResolver` + `policy.RoleTemplateStore` | 是 |
| **第 2 順位** | 動態屬性／時段／決策表規則 | `policy.RuleEvaluator`／`BatchRuleEvaluator` 或 `modules/decisions/policy`（CEL/DMN） | 是（`Undetermined` fail-closed） |
| **第 3 順位** | 單筆資料列歸屬／狀態判斷 | `policy.ResourcePolicy`（雙權限 `*.update` / `*.update.any`） | 是 |
| **第 4 順位（最後退路）** | 無法對應 `policy.Registry` 之遺留協定 | `external.ProviderConfig.CustomAuthorizeEscapeHatch`（必填 `CustomAuthorizeReason`） | 執行期仍強制先過 `identity.CheckDelegation` 與 `Restrictions` |

## 2. Mode C：`security/scope/external` 與 `RoleTemplateStore`

- **零 DB 交易耦合**：在 `uow.Within` 開始前呼叫 `FetchAuthority` 抓取權威快照，以 HMAC-SHA256 簽入 `ScopeBinding.AuthorityRevision`；進入 UOW 後 `ResolveRoles`／`EvaluateBatch` **只驗簽讀取快照，0 次網路 I/O**。
- 每次接受快取前，`CatalogRequireActive` 都會查核本機資源狀態。請在 UOW 外預取快照。進入唯讀或可寫 UOW 後，缺少有效快照會回傳 `scope.ErrAuthorityUnavailable`。`ForbidFetchInWriteTx` 已棄用，設為 false 也無法在交易中重新抓取。共用授權器會依 `Kinds()` 套用動態拒絕規則，其他 kind 保留靜態優先序。已綁定租戶的模板 Store 可讀系統預設值，只能改動自己的模板。
- **嚴格錯誤映射**：外部 `401`／`403`／`404` 統一收斂為 `scope.ErrDenied`（HTTP `403`）；`429`／`5xx`／逾時一律回 `scope.ErrAuthorityUnavailable`（HTTP `503`），L2 快取嚴格 `MaxStale = 0`。
- **三層模板覆寫（遷移 `4980001_policy_role_templates.sql`）**：同角色覆寫順序為 `單一實例 permission_grants > 租戶 role_template_grants > 系統 role_template_grants (tenant_id='')`；跨角色仍採 `Deny` 優先。`policy.Manager` 管理模板時要求呼叫端位於 `tenant` Scope，並以 `targetScopeKind` 驗證 `AllowedScopeKinds`。

### 最小完整接線範例

完整可執行範例見 `examples/basics/external-authz/main.go`（執行 `go -C examples/basics run ./external-authz`）：

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
)

func wireExternalScope(
	idFn scope.IdentityReader,
	store policy.GrantStore,
	polReg *policy.Registry,
	clk clock.Clock,
) (*external.Provider, *policy.GrantAuthorizer, error) {
	ga := &policy.GrantAuthorizer{Store: store, Registry: polReg}
	prov, err := external.NewProvider(external.ProviderConfig{
		Kind:        "git.repo",
		Parents:     []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		Identity:    idFn,
		Permissions: ga,
		Clock:       clk,
		FetchAuthority: func(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"git.repo.writer"}}, nil
		},
	})
	if err != nil {
		return nil, nil, err
	}
	ga.RoleResolvers = []policy.RoleResolver{prov}
	ga.RuleEvaluators = []policy.RuleEvaluator{prov}
	return prov, ga, nil
}
```

## 3. CLI 骨架、非阻斷診斷與延伸模組

- **一鍵腳手架**：`pangolin module add gitrepo --preset scope --kind git.repo --parent tenant --authority external`（零 `AuthorizeFunc`）。
- **非阻斷診斷**：`pangolin check` 與 `pangolin doctor` 會執行 `archguard.CheckAuthzDesign`，對硬寫 `ScopeProvider.Authorize`／`AuthorizeFunc`／`CustomAuthorizeEscapeHatch` 輸出 `[ADVISORY][AUTHZ_CUSTOM_SCOPE_AUTHORIZE_ADVISORY]`，預設結束碼維持 `0`（進階團隊可在 `pangolin.json` 顯式設定 `"strictAuthzDesign": true`）。
- **外部憑證庫（`modules/externalcred`，遷移 `4980002`–`4980003`）**：純標準庫支援無 `id_token` 的 S256 PKCE OAuth2 與機器憑證，搭配 `keyring.PurposeExternalCred`、`singleflight` + `platform/lock` 刷新與 `RevokeAccountTokensHook()`。
- **CEL 決策橋接（`modules/decisions/policy`）**：單向橋接 `modules/decisions` 至 `policy.BatchRuleEvaluator`，支援 `RestrictOnly: true`，且 `Undetermined` 一律 fail-closed 回傳錯誤。

動態授權時，系統與租戶對目標權限或父權限的明確拒絕會阻止放行，也會反映在有效權限清單。共用授權器的外部 provider 只對自己的 kind 提供角色與決策。寫入准入只可複用同一請求內直接取得且仍在新鮮度視窗內的快照，L2 命中無法延長視窗。

`CustomAuthorizeEscapeHatch` 需要非空白理由和有效的 `RestrictionChecker`，可由 `Restrictions` 提供或由 `Permissions` 實作。匿名回呼也須通過檢查。快照明確拒絕時不會呼叫回呼。

`StartOAuth2` 將 PKCE verifier 留在伺服器端。`CompleteOAuth2` 在兌碼前一次性取用，兌碼失敗須重新開始。預設每個 Service 最多保留 4096 筆待完成授權，重啟後失效。多副本須共用 `StateSigningKey` 和可原子取用的 `Config.StateStore`。兌碼、刷新和交換機器憑證須在 UOW 外進行，唯讀 UOW 也會在送出請求前遭拒。憑證存取限於已綁定的租戶，已結束的 UOW 不會退回獨立 SQL 交易。
請先套用 `4980003_oauth_generations.sql`，再一起升級所有副本並重新開始待完成的授權。自訂 PKCE 儲存區須實作 `OAuthFlowStore`。撤銷帳號憑證、更新連線或刪除後重建同一 ID 都會使舊回呼失效。服務在兌碼前與寫入時分別核對版本。權杖回應可省略 `expires_in`，提供時須為可表示的正整數秒數。

## 下一步

- 搭配決策表與 CEL 規則引擎：**[決策引擎與狀態化規則](../modules/decisions-and-rules.md)**。
- 回顧權限定義、Grant 與角色模板管理：**[權限定義與授予](permissions/definitions-and-grants.md)**。
- 透過 CLI 建立外部權威 Scope 模組骨架：**[新增模組：`pangolin module add`](../reference/cli-module.md)**。
