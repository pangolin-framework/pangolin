# `kernel/vfs`

`kernel/vfs` provides a minimal, stdlib-only `io/fs.FS` overlay for modular embedded resources.

- Mount `embed.FS` (or any non-nil `io/fs.FS`; both untyped `nil` and typed-nil `fs.FS` fail closed with `ErrNilFS`) under virtual prefixes in Module DAG topological order using `Builder` or `BuildOrdered`.
- Standard `Open`, `Stat`, `ReadFile`, and `ReadDir` resolve highest-precedence layers first and merge directories across layers.
- `OpenAll` and `ReadAll` return all matching layers in base-to-override order for key-level merging (such as localization files or templates).
- Development setups can mount `os.DirFS(...)` as an override layer without modifying module code.

## Immutability & Security Boundaries

- **Immutable mount configuration**: Once `Builder.Build()` seals an `*Overlay`, its mount list and precedence order are immutable and safe for concurrent reads (`Layers()` returns a defensive copy; later `Builder.Mount` calls do not alter already-built overlays).
- **Mutable underlying filesystems**: `Overlay` immutability does **not** make underlying mutable filesystems (such as `os.DirFS` in development) immutable or atomic if files are modified on disk concurrently. Production deployments should mount immutable `embed.FS` layers.
- **Path traversal & symlinks**: `Overlay` enforces `io/fs.ValidPath` on prefixes and lookup paths. Symlink resolution semantics inside mounted OS directories follow Go's `os.DirFS` contract.
