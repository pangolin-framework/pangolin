# panGOlin Use-Case Suite Defects & API Gaps

| UC-ID | 需求 ID | 現象 | 重現指令 | 失敗輸出摘錄 | 嚴重度(Critical/High/Medium/Low) |
|---|---|---|---|---|---|
| UC-AUD-03 | A62, AUD-001 | detection works (`ChainReport{Valid: false, BrokenAtSeq: 3, Reason: ...}`); exported sentinel `audit.ErrTampered` never returned (dead API / fail-open for `errors.Is` callers) | `go test -count=1 -run TestUC_AUD_03 ./tests/usecases/platform/audit` | `audit_uc_test.go:199: VerifyChain after tamper err = <nil>, want ErrTampered` | Medium |
| UC-TAG-02 | - | `objecttags.Service.AssignTags` does not enforce `TaggableSpec.VisibleFilter` (only HTTP `PUT` route `CheckVisible` and `Search` enforce visibility), allowing direct Go callers to attach tags to hidden objects | `go test -count=1 -run TestUC_TAG_02 ./tests/usecases/modules/objecttags` | `objecttags_uc_test.go:177: expected Service.AssignTags on VisibleFilter-rejected object to fail` | High |
