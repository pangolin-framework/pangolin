# 05　停止接收請求後，HTTP 與 WebSocket 升級回覆 503

**已重現既有 500 行為** · 建議版本 v0.9.0 · 破壞性 是

核對基線為 `v0.8.5`（`a791ac4`）與本機 `develop`（`9624ea1`）。[回總表](README.md)

## 背景

負載平衡器摘除節點期間，仍可能有請求進到已開始排空的 HTTP handler。若 WebSocket 升級被當成內部錯誤，客戶端與監控難以分辨停機和應用故障。

## 查證與差異

[Quiesce](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/transport/http/server.go#L91-L109) 關閉接收新工作。[WorkGroup.Enter](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/kernel/runtime/work.go#L24-L32) 對已關閉和空 context 回傳同一段普通錯誤文字，也可能回傳 context 本身的錯誤。[Wrap](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/transport/http/server.go#L66-L82) 將錯誤直接交給 [WriteError](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/transport/http/response.go#L33-L79)，未分類時預設 500／INTERNAL。[既有測試](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/transport/http/endpoints_test.go#L189-L201) 明確斷言 500，本次已重跑通過。

這可證實已進入 Wrap 的請求行為。listener 已關閉造成的連線拒絕、不經 Wrap 的路由、已升級的 WebSocket 不在此範圍。

## 重現方式

1. 用 NewServerParticipant 建立參與者，Wrap 一個會記錄呼叫次數的 handler。確認正常請求可進入。
2. 呼叫 Quiesce，再送普通 GET 或含 WebSocket 升級標頭的握手請求，觀察 HTTP 狀態、回應 body 與呼叫次數。
3. 執行 `go test -count=1 ./transport/http -run '^TestServerParticipantLifecycle$'` 可重現普通 GET 的 500。WebSocket 握手結果源自下游回報，現有測試未建立實際連線。

## 期望行為

只有因停機關閉接收而被拒的請求回 503 Service Unavailable。提供可由呼叫端判斷的停機錯誤、穩定的 Problem Details 代碼及可重試語意。可選 Retry-After。保留底層錯誤供 errors.Is／As 辨識，避免靠文字比對分類。

## 驗收條件

- [ ] Quiesce 後普通 HTTP 與真實 WebSocket 握手均收到 503、`application/problem+json`，body.status 為 503，含穩定 code、traceId 與明確重試提示。未切換協定、下游 handler 未執行。
- [ ] 已進入的請求可正常完成。重複 Quiesce 不改變結果。與 Enter 併發時，請求只會被接收一次或在執行前被拒。
- [ ] nil handler、錯誤設定、一般內部錯誤及 context 逾時維持既有分類。不得把 `UOW_COMMIT_UNKNOWN` 視為可無條件重試。
- [ ] 更新既有 500 斷言及 HTTP 錯誤文件，明列只有尚未處理的請求適用此重試提示。

## 影響範圍

kernel/runtime 的拒收原因、transport/http 的 Wrap、Problem Details、生命週期測試，以及負載平衡器與客戶端的狀態碼處理。

## 相容性說明

Go 呼叫方式可維持。HTTP 觀察結果由 500 改為 503，既有測試、告警與重試政策可能依賴舊值，故列為對外行為變更。
