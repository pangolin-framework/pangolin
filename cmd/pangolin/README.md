# pangolin CLI

從倉庫根目錄 `go build -o .cache/bin/pangolin.exe ./cmd/pangolin`，使用 `pangolin --help`。入口建立可取消 context，將參數及工作目錄交給 internal/scaffold；錯誤非零退出。所有資源由命令實作回收；Ctrl+C 取消外部工具及資料庫操作。

目前提供 modular-monolith 的 tenant-only／organization-enabled／`--realtime` 範本、`module add`、`migrate create/status`、`secrets`（`set`/`get`/`remove`/`list`/`clear`，支援 `--store user-secrets|oskeyring`，禁止 argv 傳明文密鑰）、`seed`、`doctor`、`generate openapi` 與三路安全 `upgrade`。產品版本對齊根目錄 [VERSION](../../VERSION)。Windows／Linux 使用相同參數。

## 即時通訊選項

`pangolin new NAME --template modular-monolith --realtime` 為生成專案增加 SignalR 入口。可與 `--with organization` 合用。設定與發布路由見生成專案的 `REALTIME.md`。
