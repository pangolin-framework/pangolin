package nested

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// A seed is a bit mask of discarded frames, outermost first. A surviving
// prefix commits. Rejected subtrees notify their observers at disposal,
// with failures preceding disposal within each independently closed group.
func historyCases(f *fixture, run func(string, func(*testing.T))) {
	for seed := 0; seed < 8; seed++ {
		run(fmt.Sprintf("history_%03b", seed), func(t *testing.T) {
			var ids, complete, dispose []string
			for i := 1; i <= 4; {
				if i == 1 || seed&(1<<(i-2)) == 0 {
					ids = append(ids, fmt.Sprint(i))
					complete = append(complete, fmt.Sprintf("ok%d:C", i))
					dispose = append(dispose, fmt.Sprintf("end%d:C", i))
					i++
					continue
				}
				for i <= 4 {
					end := i + 1
					for end <= 4 && seed&(1<<(end-2)) == 0 {
						end++
					}
					for _, tag := range []string{"fail", "end"} {
						for j := i; j < end; j++ {
							dispose = append(dispose, fmt.Sprintf("%s%d:R", tag, j))
						}
					}
					i = end
				}
			}
			var visit func(C, int) error
			visit = func(c C, id int) error {
				f.add(c, id)
				if id < 4 {
					err := f.nested(c, func(ch C) error { return visit(ch, id+1) })
					if seed&(1<<(id-1)) != 0 {
						check(t, err, uow.ErrNestedRolledBack)
						check(t, err, expired)
					} else {
						must(err)
					}
					must(uow.RollbackStatus(c))
				}
				if id > 1 && seed&(1<<(id-2)) != 0 {
					return expired
				}
				return nil
			}
			must(f.m.Within(f.ctx, rw, func(c C) error { return visit(c, 1) }))
			rows := strings.Join(ids, " ")
			f.verify(rows, rows, rows, strings.Join(append(complete, dispose...), " "))
		})
	}
}

func account(t *testing.T, f *fixture) {
	for _, files := range []fs.FS{audit.MigrationsFor(f.d.Engine), idempotency.MigrationsFor(f.d.Engine)} {
		paths, e := fs.Glob(files, "*.sql")
		must(e)
		for _, p := range paths {
			b, e := fs.ReadFile(files, p)
			must(e)
			_, e = f.admin.Exec(strings.Split(string(b), "-- +goose Down")[0])
			must(e)
		}
	}
	rec := audit.NewRecorder(f.d)
	clone := func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
	allowed := true
	idem, e := idempotency.New(idempotency.Config{MaxKeyBytes: 128, MaxBodyBytes: 65536, RetryWindow: time.Second, Retention: time.Hour, Protect: clone, Unprotect: clone, Dialect: f.d}, func(C, string) error {
		if !allowed {
			return scope.ErrDenied
		}
		return nil
	})
	must(e)
	calls := 0
	apply := func(c C, id int, replay bool) error {
		key := fmt.Sprint(id)
		result, seen, e := idem.Execute(c, "item.create", key, []byte("{}"), func(work C) ([]byte, error) {
			calls++
			f.add(work, id)
			return []byte(key), rec.Record(work, audit.Record{Action: "item.create", Resource: "item-" + key, Result: "succeeded", Trace: "trace-" + key, Duration: time.Millisecond})
		})
		if e != nil {
			return e
		}
		eq(t, string(result), key)
		eq(t, seen, replay)
		return nil
	}
	must(f.m.Within(f.ctx, rw, func(c C) error {
		must(apply(c, 1, false))
		check(t, f.nested(c, func(ch C) error { must(apply(ch, 2, false)); return expired }), expired)
		return f.nested(c, func(ch C) error { return apply(ch, 3, false) })
	}))
	must(f.m.Within(f.ctx, rw, func(c C) error { return apply(c, 3, true) }))
	allowed = false
	check(t, f.m.Within(f.ctx, rw, func(c C) error { return apply(c, 3, true) }), scope.ErrDenied)
	eq(t, calls, 3)
	f.verify("1 3", "1 3", "1 3", "ok1:C ok3:C end1:C fail2:R end2:R end3:C")
	records := f.d.Table("pangolin_audit", "records")
	results := f.d.Table("pangolin_idempotency", "results")
	eq(t, one(t, f, "SELECT count(*) FROM "+records), 2)
	eq(t, one(t, f, "SELECT count(*) FROM "+results+" WHERE completed"), 2)
	eq(t, one(t, f, "SELECT count(*) FROM "+results), 2)
	if string(f.d.Engine) == "postgres" {
		resolver := scope.NewTenantResolver(func(C) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{ID: "tester", Kind: "user"}, "t2", true
		})
		other, e := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"})
		must(e)
		must(f.m.Within(other, rw, func(c C) error {
			for _, table := range []string{records, results} {
				eq(t, query(c, "SELECT count(*) FROM "+table), 0)
				eq(t, one(t, f, "SELECT count(*) FROM pg_class WHERE oid='"+table+"'::regclass AND relrowsecurity AND relforcerowsecurity"), 1)
			}
			return nil
		}))
	}
}
