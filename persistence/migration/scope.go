package migration

import (
	"embed"
	"io/fs"

	"github.com/pangolin-framework/pangolin/persistence/database"
)

//go:embed migrations/*.sql
var ScopeMigrations embed.FS

//go:embed migrations_mysql/*.sql
var scopeMigrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var scopeMigrationsSQLite embed.FS

// ScopeMigrationsFor returns the neutral resource_scopes catalog migrations
// rooted directly at the SQL files for the target engine.
func ScopeMigrationsFor(engine database.Engine) fs.FS {
	switch engine {
	case database.EngineMySQL:
		sub, _ := fs.Sub(scopeMigrationsMySQL, "migrations_mysql")
		return sub
	case database.EngineSQLite:
		sub, _ := fs.Sub(scopeMigrationsSQLite, "migrations_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(ScopeMigrations, "migrations")
		return sub
	}
}
