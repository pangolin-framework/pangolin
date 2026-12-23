//go:build integration

package ent

import (
	"crypto/rand"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"

	sqlmysql "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
)

func TestPostgres(t *testing.T) {
	u, e := url.Parse(os.Getenv("PANGOLIN_M1_ADMIN_DSN"))
	must(t, e)
	if u.Host == "" {
		t.Fatal("missing isolated admin DSN")
	}
	admin, e := pgxpool.New(t.Context(), u.String())
	must(t, e)
	defer admin.Close()
	name := "ent_" + strings.ToLower(rand.Text())
	_, e = admin.Exec(t.Context(), "CREATE DATABASE "+name)
	must(t, e)
	defer func() { _, e := admin.Exec(t.Context(), "DROP DATABASE "+name); must(t, e) }()
	u.Path = "/" + name
	pool, e := pgxpool.New(t.Context(), u.String())
	must(t, e)
	defer pool.Close()
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	exercise(t, &postgres.Resource{Pool: pool}, db, "BIGSERIAL PRIMARY KEY")
}

func TestMySQL(t *testing.T) {
	raw := os.Getenv("PANGOLIN_TEST_MYSQL_DSN")
	if raw == "" {
		t.Fatal("missing isolated admin DSN")
	}
	cfg, e := sqlmysql.ParseDSN(raw)
	must(t, e)
	admin, e := sql.Open("mysql", raw)
	must(t, e)
	defer admin.Close()
	name := "ent_" + strings.ToLower(rand.Text())
	_, e = admin.Exec("CREATE DATABASE " + name)
	must(t, e)
	defer func() { _, e := admin.Exec("DROP DATABASE " + name); must(t, e) }()
	cfg.DBName = name
	r, e := mysql.Open(mysql.Config{DSNConfig: cfg})
	must(t, e)
	defer r.Pool().Close()
	exercise(t, r, r.Pool(), "BIGINT PRIMARY KEY AUTO_INCREMENT")
}
