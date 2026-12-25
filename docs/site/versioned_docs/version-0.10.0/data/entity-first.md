---
title: Entity-First 與設定驅動跨資料庫設計
sidebar_label: Entity-First 設計
description: 理解 panGOlin v0.10.0 的核心資料設計原則：以零依賴 domain 能力介面、EntityMeta[T] 與 DialectFromConfig 打造一套程式碼跨 PostgreSQL、MySQL 與 SQLite 的企業應用。
---

:::tip[New in v0.2.0]
本頁介紹 **v0.2.0** 核心設計原則與新能力（不包含於 `v0.1.0`）。
:::

企業應用最常見的維護痛點之一，是把資料庫方言（PostgreSQL 的 `$1` 與 `ON CONFLICT`、MySQL 的 `` `...` `` 與 `INSERT IGNORE`、SQLite 的 `INSERT OR IGNORE`）散落寫死在業務 Service、Repository 或 Seed SQL 腳本裡——只要遇到新客戶指定另一套資料庫引擎，就得四處改程式、重寫查詢、甚至出現軟刪除或樂觀鎖漏洞。

`v0.2.0` 在中立資料存取層之上確立了 **Entity-First、設定驅動跨資料庫部署（Configuration-Driven Database Portability）** 原則：

> **業務程式碼、Repository 與 Seeder 一律面向強型別 Domain Entity 與能力介面，完全不硬編碼資料庫方言 SQL；企業應用在不動一行程式碼的前提下，僅靠啟動組態（例如 `database.driver = postgres | mysql | sqlite`）即可靈活切換部署資料庫引擎。**

---

## 1. 整體分層與協作模型

```text
Domain 層（零外部依賴）
  └─ struct 嵌入 domain.Audited / domain.SoftDeletable / domain.Versioned
     ＋ 實作 domain.Validatable（選用）
         │  自動滿足 AuditedEntity / SoftDeleteEntity / VersionedEntity 能力介面
         ▼
Metadata 橋接層（啟動期一次檢查，零每筆反射）
  └─ database.MustEntityMeta[*Book](...)
     ＋ database.DialectFromConfig(cfg, "database.driver")
         │  自動決定佔位符、識別字引號、INSERT IGNORE 語法與軟刪除／版本保護
         ▼
下游設施自動連動（不重複寫 boilerplate）
  ├─ persistence/datafilter  → 泛型型別鍵（SoftDeleteEntity / 自訂介面）
  ├─ persistence/database    → Select / BuildCount / BuildInsert / BuildOptimisticUpdate / BuildSoftDelete
  ├─ persistence/seed        → seed.EnsureEntities[T, K]（自動驗不變條件與軟刪除查重）
  ├─ persistence/bob         → 可選 QueryMod 橋接（ContextualSoftDeleteMod 等）
  └─ tools/archguard         → 靜態護欄（SEED_NO_DIALECT_SQL、DATAFILTER_SOFT_DELETE_ESCAPE）
```

---

## 2. `domain` 零依賴 Mixin 與 Entity 能力介面

`domain` 套件只依賴 Go 標準函式庫。只要在 Domain Entity 嵌入標準 Mixin，Go 的結構嵌入會讓它**自動實作對應的 Entity 能力介面**，下游套件便能在編譯期與型別層自動辨識並啟用保護：

| 嵌入 Mixin | 自動滿足的能力介面 | 內建行為與不變條件 | 下游自動連動 |
|---|---|---|---|
| `domain.Audited` | `domain.AuditedEntity` | `CreatedAt`／`CreatedBy`／`UpdatedAt`／`UpdatedBy`；強制 UTC 正規化並拒絕零值時間 | `domain.StampCreated`／`StampUpdated` |
| `domain.SoftDeletable` | `domain.SoftDeleteEntity` | `DeletedAt`／`DeletedBy`（`IsDeleted`、`StampDeleted`、`StampRestored`） | `EntityMeta[T]` 查詢自動加 `deleted_at IS NULL`；`datafilter.Disable[domain.SoftDeleteEntity]` 可受控關閉；`seed.EnsureEntities` 查重時自動繞過軟刪除濾鏡避免誤復活 |
| `domain.Versioned` | `domain.VersionedEntity` | `Version int64` 從 `InitialVersion = 1` 起算，拒絕 `expected <= 0`（`ErrInvalidVersion`） | `EntityMeta[T].BuildOptimisticUpdate` 強制檢查版本並遞增；`seed.EnsureEntities` 拒絕 `Version <= 0` 的未初始化實體 |
| *(自訂方法)* | `domain.Validatable` | 實作 `Validate() error` | `seed.EnsureEntities` 與應用層寫入前自動驗證業務不變條件 |

```go
package catalog

import (
	"errors"

	"github.com/pangolin-framework/pangolin/domain"
)

type Book struct {
	ID     string
	Title  string
	Status string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

func (b *Book) Validate() error {
	if b.Title == "" {
		return errors.New("catalog: book title is required")
	}
	return nil
}
```

---

## 3. 宣告一次 `database.EntityMeta[T]`

在 Repository 套件層級宣告一次不可變的 `EntityMeta[T]`：

- 建構期僅透過 `reflect.TypeFor[T]()` 檢查一次 `T` 是否實作 `domain.SoftDeleteEntity` 與 `domain.VersionedEntity`。
- **執行期零反射讀寫欄位**：所有 SQL 生成都直接依型別快取與顯式欄位參數組裝，保有原生 Go 的效能與型別安全。

```go
package catalog

import "github.com/pangolin-framework/pangolin/persistence/database"

var bookMeta = database.MustEntityMeta[*Book](database.EntityConfig{
	Table:        "books",
	Alias:        "b",
	AllowedSorts: map[string]string{"title": "title", "created_at": "created_at"},
})
```

---

## 4. 設定驅動切換三大資料庫引擎

業務與 Repository 程式碼只持有中立的 `database.Dialect` 介面；在 Composition Root 或初始化階段透過 `database.DialectFromConfig(cfg, "database.driver")` 依設定自動取得對應方言：

| 設定值（`database.driver`） | 對應引擎 | 參數佔位符 | 識別字引號 | 冪等插入語法（`BuildInsertIgnore`） | 唯一鍵衝突偵測 |
|---|---|---|---|---|---|
| `postgres` / `postgresql` / `pgx` | PostgreSQL | `$1, $2` | `"col"` | `INSERT INTO ... ON CONFLICT DO NOTHING` | `database.IsUniqueViolation(err)`（SQLSTATE `23505`） |
| `mysql` / `mariadb` | MySQL | `?, ?` | `` `col` `` | `INSERT IGNORE INTO ...` | `database.IsUniqueViolation(err)`（Error `1062`） |
| `sqlite` / `sqlite3` | SQLite | `?, ?` | `` `col` `` | `INSERT OR IGNORE INTO ...` | `database.IsUniqueViolation(err)`（SQLite `2067`／`1555`） |

```go
package app

import (
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

func resolveDialect(cfg config.Reader) (database.Dialect, error) {
	// 僅修改設定檔或環境變數（例如 APP_DATABASE__DRIVER=mysql），
	// 即可在不重編、不動任何業務程式碼的情況下切換資料庫引擎。
	return database.DialectFromConfig(cfg, "database.driver")
}
```

> **真實資料庫整合驗證紀律**：在 panGOlin 框架內部，跨資料庫相關改動不得只靠 SQL 字串比對單元測試驗收，必須實際針對真實的 **PostgreSQL、MySQL 與 SQLite** 執行整合測試（參考 `tests/portability/platform_integration_test.go` 的 `TestRealThreeDatabasesFullPlatformPortability` 與 `persistence/seed/portability_integration_test.go` 的 `TestRealThreeDatabasesConfigDrivenPortability`）。

---

## 5. 全平台基礎設施三庫中立化對照

除了業務層 `EntityMeta[T]`、`persistence/datafilter` 與 `persistence/seed` 之外，`v0.2.0` 已將 panGOlin 全部平台基礎設施模組中立化，統一透過 `database.Dialect`、`Dialect.Table(schema, table)` 與各套件的 `MigrationsFor(engine)` 支援 **PostgreSQL、MySQL 與 SQLite**（並全數通過真實三庫整合測試）：

| 平台模組 | 跨三庫中立入口 | 對應多引擎遷移 | PostgreSQL 專用高階版（保留相容） |
|---|---|---|---|
| **資料庫遷移** | `migration.New(db, dialect, ...)` | `migration.ScopeMigrationsFor(engine)` | `migration.NewPostgres` |
| **租戶資格權威** | `tenancy/database.Authority` | `tenancy/database.MigrationsFor(engine)` | `tenancy/postgres.Authority` |
| **交易必要稽核** | `audit.NewRecorder(dialect)` | `audit.MigrationsFor(engine)` | `audit.Recorder{}`（預設 PG） |
| **指令冪等** | `idempotency.New(Config{Dialect: dialect}, ...)` | `idempotency.MigrationsFor(engine)` | `Config{}`（預設 PG） |
| **可靠事件 Outbox／Inbox** | `events/database.NewStore` + `events/database.Resource` | `events/database.MigrationsFor(engine)` | `events/postgres.NewBoundedStore`（含 PG GUC permit slots） |
| **持久化背景工作** | `platform/jobs/database.NewStore` | `platform/jobs/database.MigrationsFor(engine)` | `platform/jobs/postgres.NewStore`（含 PG GUC permit slots） |
| **組織治理（可選）** | `organization.StoreOptions{AuthorityDB, Dialect}` | `organization.MigrationsFor(engine)` | `StoreOptions{AuthorityPool}`（含 PG FORCE RLS 與 Trigger） |

> **Schema 與能力誠實原則**：
> - PostgreSQL 保留既有多 schema 命名（例如 `"pangolin_events"."outbox"`）與 `FORCE RLS`；MySQL 與 SQLite 透過 `Dialect.Table` 自動映射為單庫扁平表名（例如 `` `pangolin_events_outbox` ``），無需額外 `CREATE DATABASE` 或 `ATTACH` 權限。
> - 引擎層能力差異（如 MySQL／SQLite 無原生 `FORCE RLS`、SQLite 無交易級 ReadOnly）始終透過 `database.Admit` 在啟動期誠實檢核，絕不靜默降級。

---

## 6. 各下游模組如何銜接

確立 Entity-First 模型之後，各專門章節專注在各自的運作細節與 API：

- **[型別安全 DataFilter 與查詢建構](data-filtering-and-queries.md)**：泛型 `persistence/datafilter`（自訂濾鏡與安全邊界防護）以及 `EntityMeta[T]` 的 `Select`、`WhereBuilder`、`BuildOptimisticUpdate` 與 `BuildSoftDelete`。
- **[資料種子（Data Seeding）與 `pangolin seed`](seeding.md)**：以 `seed.EnsureEntities[T, K]` 與 `seed.Runner` 依 Module DAG 順序執行跨引擎冪等資料種子。
- **[可選 `persistence/bob` Adapter](bob-adapter.md)**：單一資料庫專案選用 `stephenafamo/bob` 組合 `QueryMod` 時，如何透過 `ContextualMods` 保持相同的 Owner 與 `datafilter` 保護。
- **[架構護欄（`archguard`）與反模式指南](../reference/archguard-and-anti-patterns.md)**：透過 `SEED_NO_DIALECT_SQL` 與 `DATAFILTER_SOFT_DELETE_ESCAPE` 在 `go test` 自動攔截退回手寫方言 SQL 或漏掉軟刪除的行為。

:::tip[New in v0.9.0]

為事件建立快照時，逐欄核對 ID、版本、租戶、Scope 及業務欄位。建立新 Entity 的建構函式可能重設版本。請看[用 Value Object 保存下單時的價格](value-objects.md)。 若要觀察回滾對記憶體資料的影響，請執行 [Bookstore 快照範例](../domain/snapshots.md)。

:::
