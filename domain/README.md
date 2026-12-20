# `domain`

Pure, stdlib-only domain entity mixins (`Audited`, `SoftDeletable`, `Versioned`) and explicit `Stamp*` helpers.

- `Versioned` enforces `InitialVersion = 1` and rejects `expected <= 0` (`ErrInvalidVersion`) to eliminate Go zero-value optimistic lock overwrites.
- Zero dependencies on runtime, persistence, HTTP, or third-party packages.

## v0.9.0 開發版

不可變值直接嵌入 ValueObject 並用值接收者實作 Validate。Check 逐一驗證私有欄位及 NestedValues，Equal、Hash、List、Set 與 Dict 共用 EqualityComponents。Set 保留首筆，FromEntries 拒絕重複語意鍵。Hash 只供程序內使用。完整狀態的變化仍須 Store。
