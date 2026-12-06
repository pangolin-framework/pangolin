# panGOlin Use-Case Suite Defects & API Gaps

| UC-ID | 需求 ID | 現象 | 重現指令 | 失敗輸出摘錄 | 嚴重度(Critical/High/Medium/Low) |
|---|---|---|---|---|---|
| UC-AUD-03 | A62, AUD-001 | detection works (`ChainReport{Valid: false, BrokenAtSeq: 3, Reason: ...}`); exported sentinel `audit.ErrTampered` never returned (dead API / fail-open for `errors.Is` callers) | `go test -count=1 -run TestUC_AUD_03 ./tests/usecases/platform/audit` | `audit_uc_test.go:199: VerifyChain after tamper err = <nil>, want ErrTampered` | Medium |
| UC-TAG-02 | SEC-002 | Service write methods (`AssignTags`, `ReplaceTags`, `UnassignTags`) are fail-open on visibility (`VisibleFilter`); protection exists only in `objecttags/http` and via manual `CheckVisible(ctx, type, id, false)` — violates SEC-002 'bypassing Transport must not bypass authorization' unless design intends Service as a low-level port (needs design confirmation) | `go test -count=1 -run TestUC_TAG_02 ./tests/usecases/modules/objecttags` | `objecttags_uc_test.go:181/193/202: expected Service.{Assign,Replace,Unassign}Tags on VisibleFilter-rejected object to fail` | High |
