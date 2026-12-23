package uow

import (
	"context"
	"errors"
	"fmt"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

// Each operation owns its participant factories.
// Only the generic binding helper constructs context values.
type participant interface {
	prepare() error
	install()
	dispose() error
}
type factory func(context.Context) (context.Context, participant, error)

func bindParticipant[T any](c context.Context, slot *ambient.Var[T], val T, fork func(T) (T, participant, error)) context.Context {
	c = AttachSlot(slot.With(c, val), slot)
	v := currentView(c)
	if v == nil {
		return c
	}
	r := v.root
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active || !v.active || r.completing || r.top != nil {
		r.rollback = errors.Join(r.rollback, ErrBusy)
		return c
	}
	r.parts = append(r.parts, func(ctx context.Context) (context.Context, participant, error) {
		parent, ok := slot.Current(ctx)
		if !ok {
			return ctx, nil, ErrResourceMismatch
		}
		child, p, e := fork(parent)
		if e != nil {
			return ctx, nil, e
		}
		return slot.With(ctx, child), p, nil
	})
	return c
}

type branch struct {
	outer  *branch
	joined int
	depth  int
	id     string
	local  error
	sealed bool
	dupe   func(error) bool
	hooks  [3][]func(context.Context, Completion) error
}
type RootRollbackOnlyError struct {
	OperationID string
	Cause       error
}

func (e *RootRollbackOnlyError) Error() string        { return "UOW_ROLLBACK_ONLY (root): " + e.OperationID }
func (e *RootRollbackOnlyError) Unwrap() error        { return e.Cause }
func (e *RootRollbackOnlyError) Is(target error) bool { return target == ErrRollbackOnly }

type NestedRollbackError struct {
	OperationID, ScopeID string
	Cause                error
}

func (e *NestedRollbackError) Error() string        { return "NESTED_ROLLED_BACK: " + e.ScopeID }
func (e *NestedRollbackError) Is(target error) bool { return target == ErrNestedRolledBack }
func (e *NestedRollbackError) Unwrap() error        { return e.Cause }
func RollbackStatus(c context.Context) error {
	v := currentView(c)
	if v == nil {
		return ErrRequired
	}
	r := v.root
	r.mu.Lock()
	defer r.mu.Unlock()
	if !v.live() {
		return ErrClosed
	}
	if r.rollback != nil {
		return &RootRollbackOnlyError{r.id, r.rollback}
	}
	if v.frame != nil {
		if v.frame.local != nil {
			return &LocalRollbackOnlyError{r.id, v.frame.id, v.frame.local}
		}
	}
	return nil
}
func ForceRootRollback(c context.Context, cause error) error {
	v := currentView(c)
	if v == nil {
		return ErrRequired
	}
	r := v.root
	r.mu.Lock()
	defer r.mu.Unlock()
	if !v.live() {
		return ErrClosed
	}
	if r.completing {
		return ErrBusy
	}
	if cause == nil {
		cause = ErrRollbackOnly
	}
	r.rollback = errors.Join(r.rollback, cause)
	return nil

}
func (v *view) hooksForBranch() *[3][]func(context.Context, Completion) error {
	if v.frame != nil {
		return &v.frame.hooks
	}
	return &v.root.hooks
}
func (v *view) guardLocked() error {
	r := v.root
	if r.sealed || !v.live() {
		return ErrClosed
	}
	if !v.control && r.leaf != v {
		r.rollback = errors.Join(r.rollback, ErrBusy)
		return ErrBusy
	}

	if v.frame != nil && v.frame.sealed && !v.control {
		return ErrClosed
	}
	if r.rollback != nil {
		return &RootRollbackOnlyError{r.id, r.rollback}
	}
	if r.top != v.frame {
		r.rollback = errors.Join(r.rollback, ErrBusy)
		return ErrBusy
	}
	if v.frame != nil && !v.control && v.frame.local != nil {
		return &LocalRollbackOnlyError{r.id, v.frame.id, v.frame.local}
	}
	return nil
}
func (v *view) markNearest(cause error) {
	if v.frame != nil && !v.frame.sealed {
		v.frame.local = errors.Join(v.frame.local, cause)
		return
	}
	v.root.rollback = errors.Join(v.root.rollback, cause)
}
func runDispose(p participant) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("dispose panic")
		}
	}()
	return p.dispose()
}

// Reserve a single child before starting SQL. The user's view closes before
// prepare. Only the private control view survives until release. Install is
// a non-failing swap under the root lock, after every candidate is ready.
func nested(c context.Context, exec func(context.Context, string) error, dupe func(error) bool, cb func(context.Context) error) (err error) {
	p := currentView(c)
	if p == nil {
		return ErrRequired
	}
	r := p.root

	if e := Check(c, true); e != nil {
		return e
	}
	r.mu.Lock()
	if r.completing || r.leaf != p || !p.active || !r.active || r.rollback != nil || r.top != p.frame {
		r.rollback = errors.Join(r.rollback, ErrBusy)
		r.mu.Unlock()
		return RollbackStatus(c)
	}
	if r.owner.maxNested > 0 && p.frame != nil && p.frame.depth >= r.owner.maxNested || r.owner.maxCount > 0 && r.seq >= r.owner.maxCount {
		r.mu.Unlock()
		return ErrDepthExceeded
	}
	r.seq++
	f := &branch{outer: p.frame, depth: 1, id: fmt.Sprintf("%s/%d", r.id, r.seq), dupe: dupe}
	if p.frame != nil {
		f.depth = p.frame.depth + 1
	}
	r.top = f
	v := &view{parent: p, root: r, options: p.options, active: true, frame: f}
	v.options.Deadline, _ = c.Deadline()
	r.leaf = v
	internal := &view{parent: p, root: r, options: p.options, active: true, frame: f, control: true}
	setup := append([]factory(nil), r.parts...)
	r.mu.Unlock()
	child, cancel := context.WithCancel(scopeVar.With(c, v))
	defer cancel()
	ctl := scopeVar.With(c, internal)
	name := fmt.Sprintf("sp_%d", f.depth)
	var parts []participant

	merged, rolled := false, false
	force := func(e error) error { markRollback(p, e); return RollbackStatus(c) }
	defer func() {
		pv := recover()
		if pv != nil {
			err = force(errors.New("nested panic"))
		}
		r.mu.Lock()
		v.active = false
		f.sealed = true
		r.mu.Unlock()
		for i := len(parts) - 1; i >= 0; i-- {
			if e := runDispose(parts[i]); e != nil {
				err = force(errors.Join(e, err))
			}
		}
		r.mu.Lock()
		if e := child.Err(); e != nil {
			r.rollback = errors.Join(r.rollback, e)
		}
		if r.leaf != v || !p.live() || r.top != f || r.completing {
			r.rollback = errors.Join(r.rollback, ErrBusy)
		}
		if r.leaf == v {
			r.leaf = p
		}
		if merged && r.rollback == nil {
			for _, x := range parts {
				x.install()
			}
		}
		if r.top != f {
			for b := r.top; b != nil && b != f; b = b.outer {
				if b.depth <= f.depth {
					break
				}
				b.sealed = true
				for i := 1; i <= 2; i++ {
					f.hooks[i] = append(f.hooks[i], b.hooks[i]...)
					b.hooks[i] = nil
				}
			}
		}
		dst := p.hooksForBranch()
		if rolled {
			result := Completion{ScopeID: f.id, OperationID: r.id, Outcome: RolledBack, Err: err}
			// Give every observer its own HookTimeout, including those owned by a discarded child.
			for i := 1; i <= 2; i++ {
				for _, fn := range f.hooks[i] {
					dst[2] = append(dst[2], func(ctx context.Context, _ Completion) error { return fn(ctx, result) })
				}
			}

		} else {
			for i := range dst {
				dst[i] = append(dst[i], f.hooks[i]...)
			}
		}
		internal.active = false
		if r.top == f || r.top != nil && r.top.depth > f.depth {
			r.top = p.frame
		}
		if r.rollback != nil {
			err = &RootRollbackOnlyError{r.id, r.rollback}
		}
		r.mu.Unlock()
		if pv != nil {
			panic(pv)
		}
	}()
	for _, bind := range setup {
		var part participant
		child, part, err = bind(child)
		if err != nil {
			return force(err)
		}
		parts = append(parts, part)
	}
	if e := exec(ctl, "SAVEPOINT "+name); e != nil {
		return force(e)
	}
	if e := Check(child, true); e != nil {
		return force(e)
	}
	err = cb(child)
	r.mu.Lock()
	v.active = false
	f.sealed = true
	if f.joined != 0 || r.top != f || r.leaf != v {
		r.rollback = errors.Join(r.rollback, ErrBusy)
	}
	localErr := f.local
	r.mu.Unlock()
	if child.Err() != nil {
		return force(errors.Join(child.Err(), err, localErr))
	}
	if e := RollbackStatus(c); e != nil {
		return e
	}
	err = errors.Join(err, localErr)
	if err == nil {
		for _, part := range parts {
			if err = part.prepare(); err != nil {
				break
			}
		}
	}
	if err != nil {
		if e := exec(ctl, "ROLLBACK TO SAVEPOINT "+name); e != nil {
			r.lost()
			return force(errors.Join(err, e))
		}
	}
	if e := exec(ctl, "RELEASE SAVEPOINT "+name); e != nil {
		r.lost()
		return force(errors.Join(err, e))
	}
	if err != nil {
		rolled = true
		return &NestedRollbackError{r.id, f.id, err}
	}
	merged = true
	return nil
}
