# modules/objectversioning/blob

Independent bridge module connecting `platform/blob` with `modules/objectversioning` via `blob.OverwritePolicy` and `objectversioning.OnPrunedHook`.

The archived snapshot and the blob replacement must commit together: `BeforeOverwrite` requires an active ReadWrite UOW and otherwise returns `UOW_REQUIRED` before anything is written. Stage the new content outside the UOW, then call `Container.OverwriteFromStaged` inside it; a standalone `Container.Overwrite` with this hook is refused. See [ADR18](../../../docs/adr/ADR18-review-5a4ca2e-fences.md).
