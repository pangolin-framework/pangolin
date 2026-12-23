# modules/oidcserver/upstreamoidc

本套件將選配的外部 SSO 用戶端（`modules/identity/oidc`）轉接為 `modules/oidcserver` 的外部登入方式與多節點加密 `StateStore`。

## 主要元件

- **`Method(service, tenant, id, label)`**：回傳 `oidcserver.ExternalMethod`，綁定指定租戶與受信任的上游 Provider ID；`Complete` 僅接受已明確綁定且租戶一致的本地帳號，未綁定身分必須先走宿主的明示綁定流程。
- **`NewStateStore(tenant, manager, db)`**：以同租戶的 `oidcserver.Store` 與 `uow.UnitOfWorkManager` 實作 `modules/identity/oidc.StateStore`，讓多個 OP 節點可共用待處理的上游登入狀態與連結票證。

## 錯誤與清理行為

- `NewStateStore` 的所有讀寫皆要求呼叫端位於交易之外，且具備匹配的租戶與 `service/oidcserver` Principal binding，否則回傳 `scope.ErrDenied`。
- 取用 state（`take=true`）會先加鎖、反序列化再依版本條件刪除，防止重放。
- 本套件不持有連線池或背景 goroutine。

## 測試方式

```sh
go -C modules/oidcserver test -count=1 ./...
```
