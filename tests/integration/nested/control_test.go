package nested

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/internal/savepoint"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Instrument the real adapter at the SQL boundary, without exposing control SQL to business code.
type controlledResource struct {
	database.Resource
	intercept func(C, string, func(C, string) error) error
}

func (r controlledResource) Begin(c C, o uow.EffectiveOptions) (C, uow.Transaction, error) {
	work, tx, e := r.Resource.Begin(c, o)
	if e != nil {
		return work, tx, e
	}
	ctl := savepoint.From(work)
	execute := ctl.Execute
	ctl.Execute = func(ctx C, q string) error { return r.intercept(ctx, q, execute) }
	return savepoint.With(work, ctl), tx, nil
}

func controlCases(f *fixture, run func(string, func(*testing.T))) {
	run("pending_flush_is_scoped", func(t *testing.T) {
		registry := uow.NewRegistry()
		pending, e := uow.RegisterPending(registry, "items", func(c C, id int) error { return exec(c, fmt.Sprintf("INSERT INTO items(id) VALUES(%d)", id)) })
		must(e)
		install(f, registry, f.bus)
		must(f.m.Within(f.ctx, rw, func(c C) error {
			must(pending.Append(c, 1))
			check(t, f.nested(c, func(ch C) error {
				must(pending.Append(ch, 2))
				sc, _ := uow.Current(ch)
				must(sc.SaveChanges(ch))
				eq(t, query(ch, "SELECT count(*) FROM items WHERE id=2"), 1)
				eq(t, query(ch, "SELECT count(*) FROM items WHERE id=1"), 0)
				return expired
			}), expired)
			must(f.nested(c, func(ch C) error { return pending.Append(ch, 3) }))
			eq(t, query(c, "SELECT count(*) FROM items"), 0)
			return nil
		}))
		f.verify("1 3", "", "", "")
	})
	for _, stage := range []string{"force_during_savepoint", "cancel_after_release", "lost_rollback", "lost_release"} {
		run(stage, func(t *testing.T) {
			var cancel context.CancelFunc
			f.manager(controlledResource{f.res, func(c C, q string, next func(C, string) error) error {
				if stage == "lost_rollback" && strings.HasPrefix(q, "ROLLBACK TO ") || stage == "lost_release" && strings.HasPrefix(q, "RELEASE ") {
					// Remove the actual database savepoint, then observe the driver's failure.
					if e := next(c, "RELEASE SAVEPOINT sp_1"); e != nil {
						return e
					}
				}
				if e := next(c, q); e != nil {
					return e
				}
				if stage == "force_during_savepoint" && strings.HasPrefix(q, "SAVEPOINT ") {
					return uow.ForceRootRollback(c, expired)
				}
				if stage == "cancel_after_release" && strings.HasPrefix(q, "RELEASE ") {
					cancel()
				}
				return nil
			}})
			entered := false
			err := f.m.Within(f.ctx, rw, func(c C) error {
				eq(t, savepoint.From(c).Execute == nil, true)
				ctx, stop := context.WithCancel(c)
				cancel = stop
				defer stop()
				e := f.nested(ctx, func(ch C) error {
					entered = true
					f.add(ch, 1)
					if stage == "lost_rollback" {
						return expired
					}
					return nil
				})
				check(t, e, uow.ErrRollbackOnly)
				check(t, uow.RollbackStatus(c), uow.ErrRollbackOnly)
				if stage == "cancel_after_release" {
					check(t, e, context.Canceled)
				}
				if stage == "force_during_savepoint" || stage == "lost_rollback" {
					check(t, e, expired)
				}
				return nil
			})
			var result uow.Error
			eq(t, errors.As(err, &result), true)
			check(t, err, uow.ErrRollbackOnly)
			eq(t, entered, stage != "force_during_savepoint")
			if strings.HasPrefix(stage, "lost_") {
				eq(t, result.Outcome(), uow.Unknown)
				f.verify("", "", "", "fail1:U end1:U")
			} else if entered {
				f.verify("", "", "", "fail1:R end1:R")
			} else {
				f.verify("", "", "", "")
			}
		})
	}
}
