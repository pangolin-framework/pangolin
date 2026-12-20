# tools/vogen

在模組內執行 pangolin vo -dir ./model -versions 2。第一欄直接嵌入 domain.ValueObject，私有欄位例如 cents int64 `wire:"cents" since:"2"`。版本上下限皆含邊界。重生後提交 zz_pangolin_vo.gen.go，CI 加 -check。可手寫 NestedValues 或成對的 EncodeV1 和 ReadV1。解碼失敗保留原值。
