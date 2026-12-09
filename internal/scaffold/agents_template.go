package scaffold

import (
	"fmt"
	"strings"
)

func generatedProjectAgentsMD(projectName, profile string, realtime bool) string {
	rtLine := "- Realtime (SignalR): disabled"
	if realtime {
		rtLine = "- Realtime (SignalR): enabled (`modules/realtime`)"
	}
	const tpl = `# %s — AI Agent & Engineering Guardrails

This project was scaffolded with **panGOlin Framework** (profile: «%s»).
%s

> **STOP — READ RULE 0 BEFORE WRITING ANY CODE**
> panGOlin is a **Modular Monolith Application Framework**, NOT a loose bag of Go utility packages.
> Do **NOT** follow plain-Go habits (splitting arbitrary folders under «internal/» and wiring «NewService(...)» manually in «main.go»).
> Automated guardrail tests in «archguard_test.go» run on every «go test ./...» and will FAIL any non-compliant code. **NEVER delete, skip, or weaken «archguard_test.go».**

## Mandatory Architecture Invariants

0. **Every business domain MUST implement the panGOlin Module Contract (NON-NEGOTIABLE)**:
   - The starter «books» files under «internal/» are ONLY the minimal root-app demo. **Never add new business domains by copying «internal/» folders.**
   - Every new business feature MUST live under «modules/<name>/» and implement a panGOlin Module («ModuleMetadata() module.Metadata», «DependsOn() []module.Ref», «Configure(b module.RootBuilder) error»).
   - **Preferred command**: run «pangolin module add <name> --preset service» (or write «modules/<name>/module.go» and register «module.Of[m_<name>.Module]()» in «modules/registry.go» under «UserRoot.DependsOn()»).
   - **Strict visibility & export discipline**:
     - Export ONLY public Application Services, Query Ports, or «modules/<name>/contracts» types via «Export(...)».
     - **NEVER export adapters from «infrastructure/» / «database/» or any «*Repository» / «*DAO» port** — keep persistence module-private (public contract interfaces such as «contracts.ObjectStore» are fine).
     - **NEVER import another module's private subpackages** («infrastructure/», «database/», «internal/», «domain/», «application/»); cross-module dependencies MUST declare «DependsOn()» + «module.Of[...]» and import only «modules/<other>/contracts» or exported interfaces.

   **WRONG (Plain Go habit — FAILS «archguard_test.go»)**:
   «««go
   // BAD: plain folder with no ModuleMetadata(), or wiring repo directly in main/app
   // modules/orders/service.go (no module.go, not in modules/registry.go)
   repo := ordersinfra.NewRepository(pool)
   svc := orders.NewService(repo)
   »»»

   **RIGHT (panGOlin Module Contract — PASSES «archguard_test.go»)**:
   «««go
   // modules/orders/module.go (and registered via module.Of[m_orders.Module]() in modules/registry.go)
   type Module struct{}

   func (m *Module) ModuleMetadata() module.Metadata {
       return module.Metadata{Name: "orders", Version: "0.1.0", RequiredScopeKinds: []string{"tenant"}}
   }
   func (m *Module) DependsOn() []module.Ref {
       return []module.Ref{module.Of[foundation.Module]()}
   }
   func (m *Module) Configure(b module.RootBuilder) error {
       return module.Register(b.Services()).
           Singleton(infrastructure.NewRepository, module.As(module.Contract[application.Repository]())).
           Singleton(application.NewOrderService).
           Export(module.Service[*application.OrderService]()). // export service ONLY, never Repository
           Err()
   }
   »»»

1. **Always use Unit of Work («persistence/uow»)**:
   - Never call «sql.Open», «pgxpool.New», «.BeginTx()», or «.Pool()» in business modules.
   - Wrap commands in «uow.Options{Mode: uow.ReadWrite}» and queries in «uow.Options{Mode: uow.ReadOnly}».
   - Obtain SQL executors exclusively via «database.Current(ctx)».
2. **Never trust DTO owner fields**:
   - Resolve tenant/scope owners only from «database.CurrentOwner(ctx)» or validate hints with «database.ResolveOwner(ctx, hint)».
   - Never attempt to disable tenant/scope isolation via «persistence/datafilter» (protected security boundary).
3. **Prevent DataFilter escape & zero-value optimistic locks**:
   - Prefer «database.QuerySpec» / «WhereBuilder» (or optional «persistence/bob» with «ContextualOwnerMod» + «ContextualSoftDeleteMod»).
   - Embed «domain.Versioned», initialize with «domain.StampNewVersion» (starts at «1»), and reject «expected <= 0».
4. **Keep layers pure & run «tools/archguard»**:
   - «domain/» depends only on stdlib and pure domain primitives.
   - «application/» depends on domain/ports and «persistence/uow», never concrete DB drivers or HTTP adapters.
   - «archguard_test.go» runs automatically on «go test ./...» to enforce layer boundaries, UOW safety, and module contracts.
5. **Always inject «kernel/clock.Clock» / «TimerClock» (NEVER call «time.Now» / «time.Sleep» / SQL «now()» directly)**:
   - «kernel/runtime» provides «clock.Clock» and «clock.TimerClock» as built-in DI Singletons; accept «clk clock.Clock» in module constructors.
   - Never call «time.Now», «time.Since», «time.Until», «time.Sleep», «time.NewTimer», «time.NewTicker», inline «clock.System()», or SQL «NOW()» / «CURRENT_TIMESTAMP» / «datetime('now')» in DML queries («archguard_test.go» fails CI immediately).
   - In tests, inject «clock.NewFake(...)» / «clock.NewSentinelFake()» and advance virtual time instead of «time.Sleep».
6. **Idempotent seeding & verification**:
   - Register module seeders with «persistence/seed.Runner» and run «pangolin seed --dry-run» before applying.
   - Run «go test ./...» and «pangolin doctor» before committing.
`
	body := fmt.Sprintf(tpl, projectName, profile, rtLine)
	body = strings.ReplaceAll(body, "«««", "```")
	body = strings.ReplaceAll(body, "»»»", "```")
	body = strings.ReplaceAll(body, "«", "`")
	body = strings.ReplaceAll(body, "»", "`")
	return body
}

func generatedCopilotInstructionsMD(projectName string) string {
	return fmt.Sprintf(`# %s — Copilot & AI Agent Instructions

Always read and follow `+"`AGENTS.md`"+` at the repository root before creating or editing any files.

## Hard Rules (Enforced by `+"`archguard_test.go`"+` on `+"`go test ./...`"+`)

1. **Never treat panGOlin as plain Go utility packages**: every new business domain MUST live under `+"`modules/<name>/`"+` and implement `+"`ModuleMetadata() module.Metadata`"+`, `+"`DependsOn() []module.Ref`"+`, and `+"`Configure(b module.RootBuilder) error`"+`, registered via `+"`module.Of[m_<name>.Module]()`"+` in `+"`modules/registry.go`"+`.
2. **Never copy `+"`internal/`"+` for new domains**: `+"`internal/`"+` holds only the root starter demo (`+"`books`"+`). Prefer `+"`pangolin module add <name> --preset service`"+`.
3. **Never export persistence adapters** (types from `+"`infrastructure/`"+` or `+"`database/`"+`, or any `+"`*Repository`"+` / `+"`*DAO`"+`) from `+"`Export(...)`"+`, and **never import another module's private subpackages** (`+"`infrastructure/`"+`, `+"`database/`"+`, `+"`internal/`"+`). Optional modules that are intentionally not registered must carry `+"`//archguard:allow-unregistered-module reason=...`"+`.
4. **Always use `+"`persistence/uow`"+` + `+"`database.Current(ctx)`"+`** — never call `+"`sql.Open`"+`, `+"`pgxpool.New`"+`, or `+"`BeginTx`"+` in business modules.
5. **Always inject `+"`kernel/clock.Clock`"+` / `+"`TimerClock`"+`** — never call `+"`time.Now`"+`, `+"`time.Since`"+`, `+"`time.Until`"+`, `+"`time.Sleep`"+`, inline `+"`clock.System()`"+`, or SQL `+"`NOW()`"+`/`+"`CURRENT_TIMESTAMP`"+` directly; use `+"`clock.NewFake`"+` in tests.
6. **Never delete, skip, or weaken `+"`archguard_test.go`"+`**. Run `+"`go test ./...`"+` and fix every reported `+"`archguard`"+` violation.
`, projectName)
}

func generatedArchguardTest(projectName string) string {
	return fmt.Sprintf(`package app_test

import (
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

// TestArchitectureGuardrails enforces panGOlin layer purity, UOW boundaries,
// injectable clock discipline (CLOCK_NO_DIRECT_WALL_CLOCK, CLOCK_NO_DIRECT_SLEEP_OR_TIMER,
// CLOCK_NO_INLINE_SYSTEM_CLOCK, CLOCK_NO_SQL_WALL_CLOCK, TEST_NO_WALL_CLOCK_WAIT),
// and module-contract compliance (MODULE_CONTRACT_MISSING, MODULE_UNREGISTERED,
// MODULE_PRIVATE_IMPORT, MODULE_PRIVATE_PORT_EXPORT). Do not remove or skip.
func TestArchitectureGuardrails(t *testing.T) {
	violations, err := archguard.Check(archguard.Config{
		RootDir:                    ".",
		ModulePath:                 "example.com/%s",
		SkipDirs:                   []string{"framework"},
		AllowRawSQLDirs:            []string{"cmd", "foundation", "internal/app", "internal/devidp"},
		EnforceModuleContracts:     true,
		EnforceClockDiscipline:     true,
		EnforceTestClockDiscipline: true,
	})
	if err != nil {
		t.Fatalf("archguard check failed: %%v", err)
	}
	for _, v := range violations {
		t.Errorf("%%s", v)
	}
}
`, projectName)
}
