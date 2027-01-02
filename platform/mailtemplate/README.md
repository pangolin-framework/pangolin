# platform/mailtemplate

Mail-specific template engine built on `kernel/vfs`, `platform/i18n`, and `platform/mail`. Natively models `Subject`, `HTML` (auto-escaped via `html/template`), `Text` (`text/template`), and reusable wrapper layouts (including built-in `standard.layout`).

## Resolution Order

1. `ContentProvider` overrides in registration order (e.g. `modules/mailtemplate` DB + cache overrides) across the BCP-47 locale fallback chain.
2. `io/fs.FS` (typically `kernel/vfs.Overlay`) files: `<VirtualPath>.<locale>.subject.txt`, `.html`, `.txt`, falling back to `<VirtualPath>.subject.txt`, `.html`, `.txt`.
3. Inline `Definition` / `LayoutDefinition` defaults.

## Safety Guarantees

- Rejects `{{define}}`, `{{block}}`, and `{{template}}` directives (`ErrUnsafeTemplate`).
- Enforces template source size caps (`DefaultMaxTemplateBytes`, 256 KiB) and bounded output buffers (`DefaultMaxRenderBytes`, 1 MiB; `DefaultMaxSubjectBytes`, 998 bytes).
- Auto-escapes HTML data in both body and layout; no raw/unescaped HTML helper is exposed.
- Rejects `\r`, `\n`, `\x00` in rendered subjects (`mail.ErrHeaderInjection`).
- Defaults to `missingkey=error`.

## Helpers

`L(key, args...)`, `LT(resource, key, args...)`, `FormatTime(t, layout)` (tenant timezone-aware), `upper`, `lower`, `trim`, `default`.

## Verification

```powershell
go test -count=1 -cover ./platform/mailtemplate
```
