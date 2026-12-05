# 安全政策（Security Policy）

## 支援版本

安全修補原則上針對最新正式發布版本（目前為根目錄 [VERSION](VERSION) 對應分支）與現行開發軌道提供。

## 如何回報安全漏洞（Reporting a Vulnerability）

**請勿透過公開 GitHub Issue 揭露尚未修補的安全漏洞。**

如果你發現可能影響多租戶隔離、權限驗證、金鑰管理、SQL／RLS 邊界、SSRF 或其他安全性的問題，請透過以下管道私下回報：

1. 使用 GitHub 內建的 **[Private Vulnerability Reporting](https://github.com/pangolin-framework/pangolin/security/advisories/new)**（首選方式）。
2. 回報時請盡量附上：
   - 受影響的版本與套件路徑
   - 重現步驟或最小驗證範例（PoC）
   - 影響範圍評估（例如是否可跨租戶、繞過 UOW 或外洩憑證）

我們將於收到回報後盡快確認、評估風險等級並與回報者協調修補與揭露時程。
