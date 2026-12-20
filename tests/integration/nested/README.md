# tests/integration/nested

go test -race -count=1 ./tests/integration/nested 預設使用暫存 SQLite。三庫驗收只可使用拋棄式隔離環境。NESTED_ENGINES=sqlite,postgres,mysql、NESTED_SECRET 為 32 位隨機十六進位字串、NESTED_PG=5432、NESTED_MY=3306、NESTED_JS=1。兩組 PostgreSQL 和 MySQL 分別監聽 5432/5433 與 3306/3307，MySQL 使用 probe 資料庫。JetStream 使用 4222。案例會建立角色、資料表及測試資料。
