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

## Mandatory Architecture Invariants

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
4. **Keep layers pure**:
   - «domain/» depends only on stdlib and pure domain primitives.
   - «application/» depends on domain/ports and «persistence/uow», never concrete DB drivers or HTTP adapters.
   - Run «tools/archguard» in your test suite to enforce these rules automatically.
5. **Idempotent seeding & verification**:
   - Register module seeders with «persistence/seed.Runner» and run «pangolin seed --dry-run» before applying.
   - Run «go test ./...» and «pangolin doctor» before committing.
`
	body := fmt.Sprintf(tpl, projectName, profile, rtLine)
	body = strings.ReplaceAll(body, "«", "`")
	body = strings.ReplaceAll(body, "»", "`")
	return body
}
