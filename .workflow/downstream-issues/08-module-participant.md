# 08　允許模組在 Start 登記 Host 停機參與者

**Host 登記能力缺口** · 建議版本 v0.9.0 · 破壞性 否

核對基線為 `v0.8.5`（`a791ac4`）與本機 `develop`（`9624ea1`）。[回總表](README.md)

## 背景

模組在 Start 才能建立 TCP listener，並在服務端接收 PROXY protocol v1/v2 連線。模組希望擁有從開啟、停止接收、排空到最後關閉的完整責任，不要求組裝端預先持有它的連線集合。

## 查證與差異

- [runtime.New](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/runtime/host.go#L39-L55) 複製傳入的 participants。[module.Builder 與 Runtime](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/module/contracts.go#L16-L36) 都沒有 Host 停機登記能力。Host 啟動後也未提供新增入口。
- [app.Participants](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/app/app.go#L68-L71) 已提供組裝端選項，最終仍傳入 runtime.New。[ServerParticipant.Add](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/transport/http/server.go#L52-L64) 可登記 HTTP 參與者的附屬工作。這兩者均須外部先提供載體，未涵蓋獨立 TCP module 直接向 Host 登記。
- [一般啟動](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/runtime/host.go#L116-L137) 與 [Root 啟動](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/runtime/root.go#L104-L123) 遇錯都走 shutdown。只有 Start 成功的模組才列入反序 Stop，見 [host.go](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/runtime/host.go#L181-L196) 和 [root.go](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/runtime/root.go#L187-L200)。若同一個 Start 登記後才報錯，不能只依靠該模組的 Stop。

## 重現方式

1. 使用未傳入 participants 的 runtime.New，註冊一個在 Start 建立 listener 和 WorkGroup 的模組。確認傳入的 module.Runtime 只能取得服務、開啟 scope 及讀取設定。
2. 讓一筆工作保持活躍，呼叫 Host.Stop。若沒有手動接線或自行在 Stop 排空，Host 的全域 Quiesce、Drain 看不到該工作。
3. 對照 `go test -count=1 ./kernel/runtime -run '^TestStartFailureDrainsPreviouslyStartedWorker$'`。已重跑通過，案例由組裝端預先傳入 WorkGroup，不能證明 Start 可自行登記。

## 期望行為

提供 Host 所屬的可選停機登記能力，至少允許在 Start 成功返回前登記。若支援 Configure，仍只做宣告，不提早解析服務。與 runtime.New 傳入的參與者共享 [停機流程](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/runtime/host.go#L316-L338)，維持 DI 封存及每個資源單一關閉責任。模組可判斷登記是否成功，失敗時仍能自行釋放尚未移交的資源。

## 驗收條件

- [ ] 一般 Start 與 StartRoot 均能在模組 Start 登記新開的 listener，無需預先注入同一個 Participant。建構時傳入的工作仍一起受管。
- [ ] 所有參與者先 Quiesce 再 Drain。停止新連線後，已接收工作可在期限內完成。正常完成不強制取消。
- [ ] 阻塞工作於逾時後收到 Cancel，再以有界清理期限排空。模組反序 Stop 和 DI 關閉均在其後，重複 Stop 不重複釋放。
- [ ] 同一 Start 登記後返回錯誤、後續模組失敗、啟動 panic 三種情境都回收已登記資源，保留原錯誤或重拋 panic，不進入 Ready。
- [ ] 對 nil、重複、階段結束後及停機競爭中的登記有明確規則。以屏障驗證不死鎖、不漏登記、不重複清理，涵蓋 race。

## 影響範圍

kernel/module 的生命週期能力、kernel/runtime 兩種啟動路徑、kernel/app 組裝與使用方式。原始 TCP 的協定收尾另見 [第 6 項](06-graceful-close.md)。

## 相容性說明

保留 runtime.New、app.Participants 和現有 Participant。採可選能力可避免破壞自訂 Builder、Runtime、Host 及測試替身。直接在既有介面增加必填方法會造成來源不相容。
