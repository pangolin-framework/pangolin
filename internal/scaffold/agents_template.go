package scaffold

import (
	"fmt"
	"strings"
)

const sharedAIGuardrailRules = `## Mandatory Architecture Invariants

0. **Every business domain MUST implement the panGOlin Module Contract under «modules/<name>/»**:
   - Implement «ModuleMetadata() module.Metadata», «DependsOn() []module.Ref», and «Configure(b module.RootBuilder) error», registered in «modules/registry.go».
   - The starter «books» module lives in «modules/books/» («contracts/», «domain/», «application/», «infrastructure/», «module.go»). Never create shadow packages under «internal/», «pkg/», «api/», «handlers/», or «services/».
   - **Preferred command**: run «pangolin module add <name> --preset crud --depends persistence,authorization» (or «--preset service»).
   - Export ONLY public Application Services or «modules/<name>/contracts» interfaces via «Export(...)». NEVER export «*Repository»/«*DAO» or import another module's private subpackages.
   - «cmd/*/main.go» must stay a pure startup shell calling «app.Run(ctx)» — never open DB pools or register business HTTP handlers in «cmd/».

1. **Built-in Module Anti-Reinvention Cheat Sheet**:
   - Time & timers: «kernel/clock» («clock.Clock» / «clock.TimerClock», tests use «clock.NewSentinelFake()»).
   - Optional UUIDs: «kernel/uid» («uid.Generator», «uid.NewV7(clk)», tests use «uid.NewSequentialFake(...)»).
   - Integration tests: «pangolintest» (real SQLite + real Goose migrations + real UOW/policy/audit/outbox — never write fake no-op stubs).
   - Transactions: «persistence/uow» + «database.Current(ctx)» / «database.CurrentWithScope(ctx)» and «database.CurrentOwner(ctx)».
   - Seeding: «persistence/seed.Runner» via «pangolin seed --dry-run» before applying.
   - Guardrails: «tools/archguard» (static checks enforced by «pangolin check» and «archguard_test.go»).
   - Authorization: «security/policy» («PermissionDefinition», «policy.Require», «ResourcePolicy», «RoleTemplateStore», «RoleResolver», «BatchRuleEvaluator»), «security/scope/external» (Mode C external authority), «modules/externalcred» (OAuth2 PKCE without «id_token» + machine tokens), and «modules/decisions/policy» (CEL/DMN bridge).
   - With «externalcred», apply migrations through «4980003». Use «OAuthFlowStore» for PKCE and keep exchanges outside UOWs. Preload external authority before opening a UOW, including read-only transactions.
   - Validate the full query with «DecodeQuery» or «ParsePageRequestRaw» before selecting a pagination path.
   - Outbound HTTP: «platform/httpclient» (dial-time SSRF guard, circuit breaker, idempotent retries).
   - HTTP web edge: «transport/http» («NewCORSMiddleware», «NewCSRFProtector», «NewVersionedRouterWithConfig», «TypedQueryEndpoint», «SSEEndpoint», «StreamUploadEndpoint», «StreamDownloadEndpoint»).
   - Paging & DTO ergonomics: «application/paging» («PageRequest», «PageResult[T]», «Config.Normalize», bound cursors «EncodeCursor»/«DecodeCursor», explicit zero-reflection «MapSlice»/«MapPage»), «persistence/database» («DefaultMaxOffset», «WhereBuilder.KeysetAfter», «EntitySelect.After» — never import «application/paging» from «persistence/*»), and «transport/http» («ParsePageRequest», «DecodeQuery[Req]», «TypedQueryEndpoint[Req, Res]», automatic OpenAPI 3.1 DTO schemas on «VersionedRouter»).

2. **Fine-Grained Permission Model (NO RBAC «isAdmin» Bypasses)**:
   - NEVER add «IsAdmin»/«HasRole»/«RequireRole» fields or helpers, and NEVER compare role strings («"admin"», «"superadmin"», «"owner"») in business code (breaks creator-bound API key ceilings and explicit denies).
   - Use dual permissions for owner-or-privileged actions: check «<module>.update» at endpoint entry and, when «existing.CreatorID != principal.ID», call «policy.Require(ctx, authz, "<module>.update.any", nil)».
   - Every «transport/*Endpoint» call must supply «transport.WithPermission(...)» or «transport.WithPublicEntry("reason", fn)».
   - **4-Tier Dynamic Authorization Decision Ladder (NEVER jump straight to custom «ScopeProvider.Authorize»)**:
     1. External role mapping (Git/K8s/IAM) -> «security/scope/external» + «policy.RoleResolver» + «RoleTemplateStore» -> «*policy.GrantAuthorizer» (scaffold: «pangolin module add <name> --preset scope --kind <kind> --parent tenant --authority external»).
     2. Attribute/time/decision-table rules -> «policy.RuleEvaluator» / «BatchRuleEvaluator» or «modules/decisions/policy» (CEL/DMN, «Undetermined» fails closed).
     3. Single-row ownership/state -> «policy.ResourcePolicy» inside UOW (no remote HTTP inside write tx).
     4. Last resort only -> «external.ProviderConfig.CustomAuthorizeEscapeHatch» (requires non-empty «CustomAuthorizeReason» and a non-nil «policy.RestrictionChecker», emits startup warning, still enforces «identity.CheckDelegation» and «Restrictions»).
   - The external scope preset registers its kind, parent and permissions with foundation. Implement «FetchAuthority» and seed role templates and grants per tenant. Keep OAuth2 exchange and refresh outside UOWs. Replicas must share «StateSigningKey» and an atomic «StateStore».
   - Minimal external-authority wiring (< 30 lines):
     «««go
     ga := &policy.GrantAuthorizer{Store: store, Registry: polReg}
     prov, err := external.NewProvider(external.ProviderConfig{
         Kind: "git.repo",
         Parents: []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
         Identity: idFn, Permissions: ga, Clock: clk,
         FetchAuthority: func(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
             return external.ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"git.repo.writer"}}, nil
         },
     })
     ga.RoleResolvers = []policy.RoleResolver{prov}
     ga.RuleEvaluators = []policy.RuleEvaluator{prov}
     »»»

3. **Zero Escape Budget & External Gate**:
   - Run «pangolin check» and «go test ./...» before committing (also wired in «.githooks/pre-commit» and «pangolin doctor»).
   - NEVER delete, skip, add build constraints to, or weaken «archguard_test.go».
   - NEVER add unapproved «//archguard:allow-*» directives or competing stacks («gorm», «sqlx», «gin», «echo», «fiber», «chi», «viper», «robfig/cron»).

4. **Think & Align Before Coding**:
   - Before writing code, confirm: (a) target «modules/<name>/» boundary & «contracts/» API; (b) «PermissionDefinition» codes & dual-permission «ResourcePolicy»; (c) «ReadWrite»/«ReadOnly» UOW boundaries, idempotency keys, and PG/MySQL/SQLite portability (no «CHECK(scope_kind='tenant')»).

5. **Zero Runtime Tampering in Browser/E2E Verification**:
   - NEVER use Playwright/DevTools «evaluate», «addInitScript», console scripts, «window.fetch» overrides, forged «localStorage» state, or direct DOM edits to fake verification passing.
   - Every write verification must complete: (a) real UI interaction -> (b) browser Hard Reload confirming persisted backend state -> (c) database row and «platform/audit» record reconciliation.
   - Keep Author and read-only Verifier roles separate; a Verifier must not edit business code or guardrails.
`

func renderRuleBody(body string) string {
	body = strings.ReplaceAll(body, "«««", "```")
	body = strings.ReplaceAll(body, "»»»", "```")
	body = strings.ReplaceAll(body, "«", "`")
	body = strings.ReplaceAll(body, "»", "`")
	return body
}

func generatedProjectAgentsMD(projectName, profile string, realtime bool) string {
	rtLine := "- Realtime (SignalR): disabled"
	if realtime {
		rtLine = "- Realtime (SignalR): enabled (`modules/realtime`)"
	}
	header := fmt.Sprintf("# %s — AI Agent & Engineering Guardrails\n\nThis project was scaffolded with **panGOlin Framework** (profile: `%s`).\n%s\n\n> **STOP — READ RULE 0 BEFORE WRITING ANY CODE**\n> Automated guardrails run via both `pangolin check` and `archguard_test.go` (`go test ./...`). **Never delete, skip, or weaken `archguard_test.go`.**\n\n", projectName, profile, rtLine)
	return header + renderRuleBody(sharedAIGuardrailRules)
}

func generatedClaudeMD(projectName string) string {
	return fmt.Sprintf("# %s — Claude Code Instructions\n\nAlways follow `AGENTS.md` at the repository root.\n\n", projectName) + renderRuleBody(sharedAIGuardrailRules)
}

func generatedCopilotInstructionsMD(projectName string) string {
	return fmt.Sprintf("# %s — GitHub Copilot Instructions\n\nAlways read and follow `AGENTS.md` at the repository root before creating or editing any files.\n\n", projectName) + renderRuleBody(sharedAIGuardrailRules)
}

func generatedCursorRulesMDC(projectName string) string {
	return fmt.Sprintf("---\ndescription: panGOlin Framework architecture and AI iron-cage rules for %s\nalwaysApply: true\n---\n\n", projectName) + renderRuleBody(sharedAIGuardrailRules)
}

func generatedArchguardTest(projectName string) string {
	return fmt.Sprintf(`package app_test

import (
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
	"example.com/%s/foundation"
	_ "example.com/%s/modules"
)

// TestArchitectureGuardrails enforces panGOlin layer purity, UOW boundaries,
// injectable clock discipline, module-contract compliance, AI iron-cage rules,
// permission definitions, and zero unapproved escape directives. Do not remove or skip.
func TestArchitectureGuardrails(t *testing.T) {
	violations, err := archguard.Check(archguard.Config{
		RootDir:                    ".",
		ModulePath:                 "example.com/%s",
		SkipDirs:                   []string{"framework"},
		AllowRawSQLDirs:            []string{"foundation", "internal/app", "internal/devidp"},
		DefinedPermissions:         foundation.RegisteredPermissionCodes(),
		EnforceModuleContracts:     true,
		EnforceClockDiscipline:     true,
		EnforceTestClockDiscipline: true,
		EnforceAppArchitecture:     true,
		EnforceZeroEscapeBudget:    true,
	})
	if err != nil {
		t.Fatalf("archguard check failed: %%v", err)
	}
	for _, v := range violations {
		t.Errorf("%%s", v)
	}
}
`, projectName, projectName, projectName)
}
