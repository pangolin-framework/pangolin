# platform/tabular/excel

Independent Go sub-module isolating `github.com/xuri/excelize/v2` from the core panGOlin `go.mod`. Implements `platform/tabular.Exporter[T]` and `platform/tabular.Importer[T]` via `XLSXCodec[T]` using streaming `StreamWriter` / `Rows` iterators, default-on formula-injection neutralization (`=`, `+`, `-`, `@`, `\t`, `\r`), and bounded `RowError` reporting.
