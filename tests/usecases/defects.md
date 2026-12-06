# panGOlin Use-Case Suite Defects & API Gaps

| UC-ID | 需求 ID | 現象 | 重現指令 | 失敗輸出摘錄 | 嚴重度(Critical/High/Medium/Low) |
|---|---|---|---|---|---|
| UC-AUD-03 | A62, AUD-001 | `audit.Manager.VerifyChain` 偵測到竄改並回報 `ChainReport{Valid: false, BrokenAtSeq: 3}`，但回傳 `err == nil` 而非 `audit.ErrTampered`（宣告了 sentinel 卻未回傳） | `go test -count=1 -run TestUC_AUD_03 ./tests/usecases/platform/audit` | `audit_uc_test.go:192: VerifyChain after tamper err = <nil>, want ErrTampered` | Medium |
