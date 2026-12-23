# 06　讓長連線在強制取消前有機會送出 WebSocket 1001

**通用停止通知缺口** · 建議版本 v0.9.0 · 破壞性 否

核對基線為 `v0.8.5`（`a791ac4`）與本機 `develop`（`9624ea1`）。[回總表](README.md)

## 背景

下游同時維護 WebSocket 控制通道與 L4 負載平衡器後的原始 TCP listener，後者採 PROXY protocol v1/v2。停機時希望可用的連線先收到協定層結束通知，避免把正常停機當成網路故障。升級前的拒收另見 [第 5 項](05-http-quiesce.md)。

## 查證與差異

- [Host.shutdown](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/runtime/host.go#L316-L338) 先對全部參與者 Quiesce 再 Drain，逾時或有錯時執行 Cancel，再以清理期限 Drain。
- [WorkGroup.Cancel](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/runtime/work.go#L74-L80) 只取消活躍 context。[ServerParticipant.Cancel](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/transport/http/server.go#L131-L143) 還會呼叫 extras 的 Cancel，但順序為先取消 work、再通知 extras，不能保證 handler 有時間先送 close frame。
- [Add、Wrap](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/transport/http/server.go#L52-L82) 已能掛接自訂 Participant，且 Wrap 只追蹤到 handler 返回。[Drain](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/transport/http/server.go#L111-L129) 也會先呼叫 extras。這提供主動提早關閉的途徑，缺口在排空到期時，通用 handler 沒有保證先於取消的通知。SignalR [Endpoint](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/realtime/signalr/endpoint.go#L303-L312) 另有自身生命週期。
- 下游觀察到 EOF 與函式庫回報 `-1`。這並非線上傳送的 WebSocket 狀態碼，實際結果取決於 handler 及連線狀態。本次未重跑下游的真實 WebSocket 客戶端。

## 重現方式

1. 使用短 DrainTimeout、非零 CleanupTimeout，將已 Attach 的 HTTP server 交給 Host，透過 Wrap 升級連線。讓 handler 等待工作 context 取消後直接關閉 socket，不主動送 close frame。
2. 用屏障確認客戶端完成握手並有未結束工作，呼叫 Stop，持續讀取直到結束。記錄 close frame、原因、EOF 與 handler 收到取消的順序。
3. 對照 `go test -count=1 ./transport/http -run TestServerParticipantLifecycle`。現有案例通過只證明一般工作的排空與取消，未驗證 frame。

## 期望行為

提供可選、有界的取消前通知。讓擁有連線的 handler 在工作 context 失效之前，以自身的序列化寫入機制送出 `1001 Going Away` 與安全原因。逾期或對端失聯時仍可取消並釋放資源。一般串流與 TCP 由各協定自行處理結束訊號。

## 驗收條件

- [ ] 真實 WebSocket 用戶端在連線健康、持續讀取且排空逾時時收到一次 1001 和可辨識的停機原因，先於底層連線結束。不得只斷言回呼被執行。
- [ ] 已自然結束、不讀取、斷線、寫入錯誤與重複 Cancel 均不重複關閉。通知和寫入受期限約束，慢連線不拖住其他連線與 Host。
- [ ] 一般 HTTP 工作照常排空。升級後 handler 提前返回時，另有擁有者追蹤連線直到釋放，無遺留 goroutine 或重複 done。
- [ ] 文件與範例涵蓋原始 TCP、PROXY v1/v2 標頭尚未讀完、WebSocket 與 hijack。交代停止 Accept、登記活躍連線、排空、取消、解除阻塞及誰負責最後關閉。TCP 不送 WebSocket frame。

## 影響範圍

HTTP ServerParticipant、Runtime WorkGroup 與 Host 的清理期限、協定轉接器及自訂 listener 文件。SignalR 僅需核對既有停機順序與重複關閉風險。

## 相容性說明

透過可選通知保留現有 Participant 與未註冊 handler 的行為。不得直接在現有 Participant 介面增加必填方法，亦不承諾在已中斷的網路上送達 frame。
