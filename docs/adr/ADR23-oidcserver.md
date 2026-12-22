# ADR23 選配 OIDC Server

依[可行性驗證](../evidence/oidcserver-feasibility.md)，在獨立 Go 模組內以 go-oidc v0.25.0 轉接協定。框架負責可信租戶、身分、授權、交易、密鑰用途及路由。每個 issuer 使用固定公開來源。互動延續只取用當次交易重新載入的狀態。

管理 API 獨立選配。管理端由 Host 提供已驗證的管理 Session、CSRF 與資源授權檢查。OP 以 JSON 傳回互動步驟，負責 Cookie、CSRF、驗證、授權與協定轉址。宿主自行呈現，無須向 OP 註冊 UI。

拒絕將整個租戶快照當作正式儲存。授權碼與 Refresh 的索引只保留摘要，記錄依租戶與用途加密並由版本條件防止覆寫。提交結果不明時只允許授權後對帳。

取得 Session 與決定登入方式各由獨立 DI 契約負責。沿用宿主 Session 或透過外部 OIDC 登入都須回到本機 Identity 及授權政策。上游網路交換在 OP 交易之外執行。

MCP 與 DCR 皆納入本次實作並獨立選配。使用官方 MCP Go SDK 保護 HTTP 入口，DCR 僅開放受政策限制的公開 Client，與內部管理 API 分離。見[實作驗證](../evidence/oidcserver-implementation.md)。
