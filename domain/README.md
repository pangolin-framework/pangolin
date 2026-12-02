# `domain`

Pure, stdlib-only domain entity mixins (`Audited`, `SoftDeletable`, `Versioned`) and explicit `Stamp*` helpers.

- `Versioned` enforces `InitialVersion = 1` and rejects `expected <= 0` (`ErrInvalidVersion`) to eliminate Go zero-value optimistic lock overwrites.
- Zero dependencies on runtime, persistence, HTTP, or third-party packages.
