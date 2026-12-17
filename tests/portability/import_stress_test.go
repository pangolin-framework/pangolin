//go:build integration

package portability_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	imp "github.com/pangolin-framework/pangolin/modules/accountimport"
	akdb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	id "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	pkdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	poldb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type gatedAccounts struct {
	id.Store
	once    sync.Once
	barrier func() error
}

func (s *gatedAccounts) CreateAccount(c context.Context, a id.Account, unique string) error {
	var err error
	s.once.Do(func() { err = s.barrier() })
	if err != nil {
		return err
	}
	return s.Store.CreateAccount(c, a, unique)
}

// Withhold exactly one PostgreSQL CommandComplete(COMMIT) from pgx after
// the real server has committed. Framing at the pgx reader makes this
// independent of TCP segmentation, TLS and unrelated payload strings.
type lostCommitReply struct {
	src       *bufio.Reader
	remaining int
	dropped   *atomic.Bool
}

func (r *lostCommitReply) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if r.remaining == 0 {
		header, err := r.src.Peek(5)
		if err != nil {
			return 0, err
		}
		r.remaining = 1 + int(binary.BigEndian.Uint32(header[1:]))
		if header[0] == 'C' && r.remaining == 12 {
			msg, err := r.src.Peek(12)
			if err != nil {
				return 0, err
			}
			if bytes.Equal(msg[5:], []byte("COMMIT\x00")) && r.dropped.CompareAndSwap(false, true) {
				return 0, io.ErrUnexpectedEOF
			}
		}
	}
	n, err := r.src.Read(b[:min(len(b), r.remaining)])
	r.remaining -= n
	return n, err
}

func importFixture(t *testing.T, engine, dsn string, drop *atomic.Bool) (imp.Config, context.Context, *sql.DB) {
	t.Helper()
	ctx := t.Context()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	var r database.Resource
	var db *sql.DB
	switch engine {
	case "postgres":
		cfg, err := pgxpool.ParseConfig(dsn)
		check(err)
		if drop != nil {
			cfg.ConnConfig.BuildFrontend = func(src io.Reader, dst io.Writer) *pgproto3.Frontend {
				return pgproto3.NewFrontend(&lostCommitReply{src: bufio.NewReader(src), dropped: drop}, dst)
			}
		}
		pool, e := pgxpool.NewWithConfig(ctx, cfg)
		check(e)
		t.Cleanup(pool.Close)
		db = stdlib.OpenDBFromPool(pool)
		r = &postgres.Resource{Pool: pool}
	case "mysql":
		res, e := mysql.Open(mysql.Config{DSN: dsn, MaxOpen: 5})
		check(e)
		db = res.Pool()
		r = res
	case "sqlite":
		res, e := sqlite.Open(sqlite.Config{Path: dsn + "?_pragma=journal_mode(WAL)", MaxOpen: 5})
		check(e)
		db = res.Pool()
		r = res
	default:
		t.Fatal("unknown engine")
	}
	t.Cleanup(func() { db.Close() })
	d := r.Dialect()
	iso := uow.ReadCommitted
	if !r.Capabilities().Supports(iso) {
		iso = uow.Serializable
	}
	m, e := uow.NewManager(r, uow.DefaultOptions{DefaultTimeout: 15 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 3, DefaultIsolation: iso})
	check(e)
	accounts, e := iddb.NewStore(db, d)
	check(e)
	roles, e := poldb.NewStore(db, d)
	check(e)
	keys, e := akdb.NewStore(db, d)
	check(e)
	devices, e := pkdb.NewStore(db, d)
	check(e)
	reg, e := policy.NewRegistry(policy.DefinitionProviderFunc(imp.RegisterPermissions))
	check(e)
	c, e := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "operator"}, "t-port", true
	}).Bind(ctx, scope.ScopeRef{TenantID: "t-port", Kind: "tenant", ID: "t-port"})
	check(e)
	return imp.Config{Manager: m, Authorizer: allowImport(true), Registry: reg, Roles: roles, Accounts: accounts, Keys: keys, Devices: devices, Uniqueness: id.UniquenessPerTenant, AllowOptionalEmail: true}, c, db
}

func runImportPeer(t *testing.T, cfg imp.Config, c context.Context, who string, barrier func() error) imp.Status {
	t.Helper()
	cfg.Accounts = &gatedAccounts{Store: cfg.Accounts, barrier: barrier}
	svc, err := imp.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := id.HashPassword("probe-password", id.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1})
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.Run(c, imp.Batch{Accounts: []imp.Account{{ID: who, Username: "same-handle", PasswordPHC: hash}, {ID: who + "-next", Username: who + "-next", PasswordPHC: hash}}}, false)
	if err != nil || len(result) != 2 || result[1].Status != imp.Imported {
		t.Fatalf("%s partial report=%+v cause=%v", who, result, errors.Unwrap(err))
	}
	return result[0].Status
}

// Invoked only as a child of stressImport with the parent's isolated fixture.
func importPeerProcess(t *testing.T) {
	engine := os.Getenv("PANGOLIN_IMPORT_PEER")
	cfg, c, _ := importFixture(t, engine, os.Getenv("PANGOLIN_IMPORT_FIXTURE"), nil)
	status := runImportPeer(t, cfg, c, "child", func() error {
		fmt.Println("prechecked")
		var b [1]byte
		_, err := io.ReadFull(os.Stdin, b[:])
		return err
	})
	fmt.Println("result", status)
}

func stressImport(t *testing.T, engine, dsn string) {
	cfg, c, db := importFixture(t, engine, dsn, nil)
	svc, e := imp.New(cfg)
	if e != nil {
		t.Fatal(e)
	}
	hash, e := id.HashPassword("bulk-password", id.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1})
	if e != nil {
		t.Fatal(e)
	}
	t.Run("TwoProcesses", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(c, 40*time.Second)
		defer cancel()
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRealThreeDatabasesFullPlatformPortability$", "-test.timeout=35s")
		cmd.Env = append(os.Environ(), "PANGOLIN_IMPORT_PEER="+engine, "PANGOLIN_IMPORT_FIXTURE="+dsn)
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if cmd.ProcessState == nil {
				cancel()
				_ = cmd.Wait()
			}
		}()
		reader := bufio.NewReader(out)
		ln, err := reader.ReadString('\n')
		if err != nil || strings.TrimSpace(ln) != "prechecked" {
			t.Fatalf("peer handshake: %s %v", ln, err)
		}
		got := runImportPeer(t, cfg, ctx, "parent", func() error { _, err := in.Write([]byte{1}); return err })
		rest, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Wait(); err != nil {
			t.Fatalf("%s %v %s", rest, err, stderr.String())
		}
		want := imp.Conflict
		if got == imp.Conflict {
			want = imp.Imported
		} else if got != imp.Imported {
			t.Fatal(got)
		}
		if !strings.Contains(string(rest), "result "+string(want)) {
			t.Fatal(got, string(rest))
		}
		for _, who := range []string{"parent", "child"} {
			_, err = cfg.Accounts.GetAccount(c, "t-port", who+"-next")
			if err != nil {
				t.Fatal(err)
			}
		}
		a, err := cfg.Accounts.FindAccountByIdentifier(c, "t-port", "same-handle")
		if err != nil || (a.ID == "parent") != (got == imp.Imported) {
			t.Fatal(a.ID, err)
		}
	})
	t.Run("Bulk", func(t *testing.T) {
		const count = 1000
		batch := imp.Batch{}
		for i := range count {
			name := fmt.Sprintf("bulkprobe%04d", i)
			batch.Accounts = append(batch.Accounts, imp.Account{ID: name, Username: name, PasswordPHC: hash})
		}
		for _, dry := range []bool{true, false} {
			started := time.Now()
			rows, err := svc.Run(c, batch, dry)
			if err != nil || len(rows) != count {
				t.Fatal(len(rows), err)
			}
			expected := imp.Imported
			if dry {
				expected = imp.Ready
			}
			for i, row := range rows {
				if row.Status != expected || row.Row != i+1 {
					t.Fatal(row)
				}
			}
			t.Logf("dry=%t rows=%d elapsed=%s", dry, count, time.Since(started))
			var n int
			table := map[string]string{"postgres": "pangolin_identity.accounts", "mysql": "pangolin_identity_accounts", "sqlite": "pangolin_identity_accounts"}[engine]
			if err = db.QueryRow("SELECT COUNT(*) FROM " + table + " WHERE tenant_id='t-port' AND id LIKE 'bulkprobe%'").Scan(&n); err != nil || dry && n != 0 || !dry && n != count {
				t.Fatal(n, err)
			}
		}
	})
	if engine == "postgres" {
		t.Run("LostCommitAcknowledgment", func(t *testing.T) {
			var dropped atomic.Bool
			isolated, bound, _ := importFixture(t, engine, dsn, &dropped)
			s, err := imp.New(isolated)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := s.Run(bound, imp.Batch{Accounts: []imp.Account{{ID: "lostcommit", Username: "lostcommit", PasswordPHC: hash}, {ID: "unattempted", Username: "unattempted", PasswordPHC: hash}}}, false)
			if !dropped.Load() || !errors.Is(err, uow.ErrCommitUnknown) || len(rows) != 1 || rows[0].Status != imp.Unknown || rows[0].OperationID == "" {
				t.Fatalf("dropped=%v rows=%v err=%v", dropped.Load(), rows, err)
			}
			if _, err = cfg.Accounts.GetAccount(c, "t-port", "lostcommit"); err != nil {
				t.Fatal("missing committed row", err)
			}
			if _, err = cfg.Accounts.GetAccount(c, "t-port", "unattempted"); !errors.Is(err, id.ErrNotFound) {
				t.Fatal("batch continued", err)
			}
		})
	}
}
