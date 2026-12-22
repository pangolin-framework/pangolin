# modules/aiworkspace

Optional template-based AI workspaces, reference-only MCP connection configs, coarse AI switches (`platform/settings` & `platform/features`), and batch per-tool policy resolution.

## Key Guarantees

- **Hard Ceilings First**: `platform/features` (`Ceiling: true`), `platform/settings.IsLocked(key)` locked configuration keys, code `AllowAutoApprove == false`, and `OriginExternal` can never be weakened by Workspace or Scope overrides.
- **Per-Field Independent Inheritance**: `Workspace > Current Scope > Parent Enterprise (via trusted settings.Ancestry) > Tenant > Global > unlocked Config / Code Default`, resolved in one batch read for both static local and dynamic external MCP tools.
- **Reference-Only Secrets**: `MCPConnection.SecretRef` accepts only `keyring://`, `env://`, or `vault://` references and rejects inline credentials, SSRF IP literals, userinfo URLs, and shell metacharacters.
- **Zero Organization Dependency**: Never imports `modules/organization`, `modules/aiagent`, or `modules/mcp`.
