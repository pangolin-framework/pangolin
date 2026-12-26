package uow

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/pangolin-framework/pangolin/internal/savepoint"
	"log/slog"
	"reflect"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/observability"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func init() {
	identity.RegisterContextCleaner(Detach)
}

// Transaction is owned exclusively by Manager, never exposed to application code.
type Transaction interface {
	Commit(context.Context) error
	Rollback(context.Context) error
}

// Resource installs its private executor in the callback context. Optional
// DatabaseKey and RequiresTransaction methods declare resource capabilities.
type Resource interface {
	Begin(context.Context, EffectiveOptions) (context.Context, Transaction, error)
}

// ResourceResolver dynamically resolves the single Resource for a new root UOW
// based on the admitted context (for example, per-tenant dedicated database
// routing via persistence/tenantdb). Each root UOW still binds strictly to one
// DatabaseKey; cross-database atomicity is never promised.
type ResourceResolver interface {
	Resolve(context.Context) (Resource, error)
}

type manager struct {
	pending             []func(context.Context) error
	maxNested, maxCount int
	bindings            []func(context.Context) context.Context
	resource            Resource
	resolver            ResourceResolver
	defaults            DefaultOptions
	key                 string
	rls                 bool
}

var (
	scopeVar      = ambient.New[*view]()
	completingVar = ambient.New[*operation]()
	slotsVar      = ambient.New[[]ambient.Slot]()
)

type operation struct {
	controlSQL         func(context.Context, string) error
	duplicate          func(error) bool
	leaf               *view
	sealed, uncertain  bool
	joined             int
	bindingPhase       bool
	top                *branch
	seq                int
	parts              []factory
	mu                 sync.Mutex
	id                 string
	owner              *manager
	options            EffectiveOptions
	binding            scope.ScopeBinding
	active, completing bool
	depth              int
	rollback           error
	flush              func(context.Context) error
	hooks              [3][]func(context.Context, Completion) error
}
type view struct {
	parent     *view
	completion bool
	frame      *branch
	control    bool
	root       *operation
	options    EffectiveOptions
	active     bool
}

// AttachSlot registers a UOW-scoped ambient variable (such as a database
// executor or transaction-bound event queue) on ctx so Detach and RequiresNew
// clear it automatically without mutating any enclosing context.
func AttachSlot(ctx context.Context, slot ambient.Slot) context.Context {
	if ctx == nil || slot == nil {
		return ctx
	}
	prev, _ := slotsVar.Current(ctx)
	for _, existing := range prev {
		if existing == slot {
			return ctx
		}
	}
	next := make([]ambient.Slot, len(prev)+1)
	copy(next, prev)
	next[len(prev)] = slot
	return slotsVar.With(ctx, next)
}

func clearSlots(ctx context.Context) context.Context {
	if slots, ok := slotsVar.Current(ctx); ok {
		for _, slot := range slots {
			ctx = slot.Clear(ctx)
		}
		ctx = slotsVar.Clear(ctx)
	}
	return ctx
}

// Detach returns a derived context with the current unit-of-work view,
// completion marker, and all UOW-scoped resource slots (database/postgres
// executors, local/outbox event queues) cleared via ambient.Var.Clear.
// Verified identity, tenant, ScopeBinding, observability metadata, and
// deadlines are preserved so a goroutine can safely start a fresh top-level
// Within operation (which re-runs scope.Admit) without leaking parent UOW
// state.
func Detach(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	ctx = clearSlots(ctx)
	ctx = kcache.ClearRequestMemo(ctx)
	ctx = completingVar.Clear(ctx)
	ctx = scopeVar.Clear(ctx)
	return ctx
}

func isCompleting(ctx context.Context, r *operation) bool {
	cur, ok := completingVar.Current(ctx)
	return ok && cur == r
}

// NewManager validates mandatory limits before any operation can start.
func NewManager(resource Resource, defaults DefaultOptions) (UnitOfWorkManager, error) {
	if resource == nil || defaults.DefaultTimeout <= 0 || defaults.CleanupTimeout <= 0 || defaults.HookTimeout <= 0 || defaults.MaxNestedDepth < 0 || defaults.MaxNestedCount < 0 || defaults.MaxRequiresNewDepth <= 0 || defaults.DefaultIsolation > Serializable {
		return nil, fail(ErrOptionsInvalid, "", NotStarted, nil)
	}
	m := &manager{maxNested: limit(defaults.MaxNestedDepth, 8), maxCount: limit(defaults.MaxNestedCount, 128), resource: resource, defaults: defaults, key: "resource:" + rand.Text(), rls: true}
	if rr, ok := resource.(ResourceResolver); ok {
		m.resolver = rr
	}
	if p, ok := resource.(interface{ DatabaseKey() string }); ok {
		m.key = p.DatabaseKey()
		if m.key == "" {
			return nil, fail(ErrOptionsInvalid, "", NotStarted, nil)
		}
	}
	if p, ok := resource.(interface{ RequiresTransaction() bool }); ok {
		m.rls = p.RequiresTransaction()
	}
	return m, nil
}

// NewRoutingManager constructs a UnitOfWorkManager that resolves one Resource
// per root UOW via resolver (such as persistence/tenantdb.TenantResourceRouter).
func NewRoutingManager(resolver ResourceResolver, defaults DefaultOptions) (UnitOfWorkManager, error) {
	if resolver == nil || defaults.DefaultTimeout <= 0 || defaults.CleanupTimeout <= 0 || defaults.HookTimeout <= 0 || defaults.MaxNestedDepth < 0 || defaults.MaxNestedCount < 0 || defaults.MaxRequiresNewDepth <= 0 || defaults.DefaultIsolation > Serializable {
		return nil, fail(ErrOptionsInvalid, "", NotStarted, nil)
	}
	return &manager{maxNested: limit(defaults.MaxNestedDepth, 8), maxCount: limit(defaults.MaxNestedCount, 128), resolver: resolver, defaults: defaults, key: "routing:" + rand.Text(), rls: true}, nil
}
func currentView(ctx context.Context) *view {
	v, _ := scopeVar.Current(ctx)
	return v
}

// Current returns the active unit-of-work scope view carried by ctx, if any.
func Current(ctx context.Context) (Scope, bool) {
	v := currentView(ctx)
	if v == nil {
		return nil, false
	}
	v.root.mu.Lock()
	defer v.root.mu.Unlock()
	if !v.live() || (v.root.completing && !isCompleting(ctx, v.root)) {
		return nil, false
	}
	return v, true
}
func (m *manager) Current(ctx context.Context) (Scope, bool) { return Current(ctx) }
func bindingError(b, want scope.ScopeBinding) error {
	if b.Ref.TenantID != want.Ref.TenantID {
		return ErrTenantMismatch
	}
	if b.Principal != want.Principal {
		return ErrIdentityMismatch
	}
	if b.Ref != want.Ref || b.AuthorityRevision != want.AuthorityRevision {
		return ErrScopeMismatch
	}
	return nil
}

// Check validates lifecycle, immutable identity, deadline and access restrictions.
func Check(ctx context.Context, write bool) error {
	v := currentView(ctx)
	if v == nil {
		return fail(ErrRequired, "", NotStarted, nil)
	}
	r := v.root
	r.mu.Lock()
	defer r.mu.Unlock()
	reject := func(code, cause error, poison bool) error {
		if poison {
			r.rollback = errors.Join(r.rollback, code, cause)
		}
		return fail(code, r.id, NotStarted, cause)
	}
	if !v.live() {
		return reject(ErrClosed, nil, false)
	}
	if e := v.guardLocked(); e != nil {
		return e
	}
	if r.completing && !isCompleting(ctx, r) {
		return reject(ErrBusy, nil, true)
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return reject(ErrScopeMismatch, nil, true)
	}
	if e := bindingError(b, r.binding); e != nil {
		return reject(e, nil, true)
	}
	if e := ctx.Err(); e != nil {
		return reject(e, e, true)
	}
	if write && v.options.Mode != ReadWrite {
		return reject(ErrReadOnly, nil, true)
	}
	if write && !v.options.Transactional {
		return reject(ErrTransactionRequired, nil, true)
	}
	return nil
}
func valid(o Options) bool {
	return o.Timeout >= 0 && o.Mode <= ReadWrite && o.Transaction <= NonTransactional && o.Propagation <= Nested && o.Isolation <= Serializable
}
func (m *manager) Within(ctx context.Context, o Options, callback func(context.Context) error) (err error) {
	if ctx != nil {
		var finish func(error)
		ctx, finish = observability.Start(ctx, "uow")
		defer func() { finish(err) }()
	}
	p := currentView(ctx)
	completionJoin := false
	if p != nil && isCompleting(ctx, p.root) {
		// A Resource completion hook (Local Event drain/flush) may call the
		// normal Application Command/Query boundary. This marker is private
		// to Manager and is only installed on its controlled completion path.
		completionJoin = true
	}
	reject := func(code, cause error) error {
		id := ""
		if p != nil {
			id = p.root.id
			if o.Propagation != RequiresNew {
				markRollback(p, errors.Join(code, cause))
			}
		}
		return fail(code, id, NotStarted, cause)
	}
	if ctx == nil || callback == nil || !valid(o) {
		return reject(ErrOptionsInvalid, nil)
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return reject(ErrRequired, nil)
	}
	if p != nil {
		p.root.mu.Lock()
		active := p.live()
		completing := p.root.completing
		blocked := p.root.rollback

		p.root.mu.Unlock()
		if !active {
			return reject(ErrClosed, nil)
		}
		if blocked != nil {
			return &RootRollbackOnlyError{p.root.id, blocked}
		}
		if completing && !(completionJoin && o.Propagation == Required) {
			return reject(ErrBusy, nil)
		}
		if e := bindingError(b, p.root.binding); e != nil {
			return reject(e, nil)
		}
		if o.Propagation != RequiresNew {
			return m.join(ctx, p, o, callback)
		}
		if p.root.depth >= p.root.owner.defaults.MaxRequiresNewDepth {
			return reject(ErrDepthExceeded, nil)
		}
	} else {
		if o.Propagation == Nested {
			return reject(ErrRequired, nil)
		}
		admitCtx := ctx
		if o.Mode == ReadWrite {
			admitCtx = scope.WithLiveAuthority(ctx)
		}
		admitted, admissionErr := scope.Admit(admitCtx)
		if admissionErr != nil {
			return reject(admissionErr, admissionErr)
		}
		if o.Mode == ReadWrite {
			admitted = scope.ClearLiveAuthority(admitted)
		}
		ctx = admitted
		b, _ = scope.Current(ctx)
	}
	activeRes := m.resource
	resKey := m.key
	resRLS := m.rls
	handedOff := false
	if m.resolver != nil {
		resolved, resErr := m.resolver.Resolve(ctx)
		if resErr != nil || resolved == nil {
			if resErr == nil {
				resErr = errors.New("nil resolved resource")
			}
			return reject(errors.New("UOW_RESOURCE_RESOLVE_FAILED"), resErr)
		}
		if rel, ok := resolved.(interface{ Release() }); ok {
			defer func() {
				if !handedOff {
					rel.Release()
				}
			}()
		}
		activeRes = resolved
		resKey = m.key
		if p, ok := resolved.(interface{ DatabaseKey() string }); ok && p.DatabaseKey() != "" {
			resKey = p.DatabaseKey()
		}
		resRLS = true
		if p, ok := resolved.(interface{ RequiresTransaction() bool }); ok {
			resRLS = p.RequiresTransaction()
		}
	}
	mode := o.Mode
	if mode == AccessDefault {
		mode = ReadOnly
	}
	if mode == ReadWrite && b.Principal.Kind == scope.PrincipalAnonymous {
		return reject(scope.ErrDenied, scope.ErrDenied)
	}
	transactional := o.Transaction == Transactional || o.Transaction == TransactionAuto && (mode == ReadWrite || resRLS)
	if !transactional && (mode == ReadWrite || resRLS || o.Isolation != IsolationDefault) {
		return reject(ErrOptionsInvalid, nil)
	}
	isolation := o.Isolation
	if transactional && isolation == IsolationDefault {
		isolation = m.defaults.DefaultIsolation
		if isolation == IsolationDefault {
			isolation = ReadCommitted
		}
	}
	timeout := o.Timeout
	if timeout == 0 {
		timeout = m.defaults.DefaultTimeout
	}
	work, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if p != nil {
		var stop context.CancelFunc
		work, stop = context.WithDeadline(work, p.options.Deadline)
		defer stop()
	}
	if e := work.Err(); e != nil {
		return reject(e, e)
	}
	id := rand.Text()
	effective := EffectiveOptions{Mode: mode, Transactional: transactional, Isolation: isolation, DatabaseKey: resKey, ResourceScopeKind: b.Ref.Kind, ResourceScopeID: b.Ref.ID}
	effective.Deadline, _ = work.Deadline()
	r := &operation{id: id, owner: m, options: effective, binding: b, active: true}
	if p != nil {
		r.depth = p.root.depth + 1
	}
	v := &view{root: r, options: effective, active: true}
	r.leaf = v
	// Isolate the new root from any parent resource slots (executors, event
	// queues) and completion markers before Begin installs its own slots.
	// Parent contexts are immutable and remain completely unaffected.
	work = clearSlots(work)
	work = completingVar.Clear(work)
	work = scopeVar.With(work, v)

	r.bindingPhase = true
	for _, attach := range m.bindings {
		work = attach(work)
	}
	work, tx, beginErr := activeRes.Begin(work, effective)
	r.mu.Lock()
	r.bindingPhase = false
	r.mu.Unlock()
	if beginErr != nil {
		if !isNilTransaction(tx) {
			cleanupAbandonedTx(ctx, tx, effective.Transactional, m.defaults.CleanupTimeout)
		}
		r.active = false
		v.active = false
		if errors.Is(beginErr, ErrSQLiteWriterConflict) {
			return fail(ErrSQLiteWriterConflict, id, NotStarted, beginErr)
		}
		return fail(errors.New("UOW_BEGIN_FAILED"), id, NotStarted, beginErr)
	}
	if work == nil || isNilTransaction(tx) {
		if !isNilTransaction(tx) {
			cleanupAbandonedTx(ctx, tx, effective.Transactional, m.defaults.CleanupTimeout)
		}
		r.active = false
		v.active = false
		return fail(ErrOptionsInvalid, id, NotStarted, errors.New("invalid resource result"))
	}
	if ctl := savepoint.From(work); ctl.Duplicate != nil && ctl.Execute != nil {
		r.controlSQL, r.duplicate = ctl.Execute, ctl.Duplicate
		work = savepoint.With(work, savepoint.Control{})
	}
	handedOff = true
	if flusher, ok := tx.(interface{ Flush(context.Context) error }); ok {
		r.flush = flusher.Flush
	}
	outcome := NotStarted
	commitAttempted := false
	defer func() {
		panicValue := recover()
		r.mu.Lock()
		r.completing = true
		r.mu.Unlock()
		if panicValue != nil {
			err = errors.Join(err, fmt.Errorf("UOW callback panic: %v", panicValue))
		}
		cleanup, done := context.WithTimeout(context.WithoutCancel(work), m.defaults.CleanupTimeout)
		if outcome != Committed && outcome != CompletedNonTransactional {
			var cleanupErr error
			if effective.Transactional {
				cleanupErr = tx.Rollback(cleanup)
			} else if c, ok := tx.(interface{ Release(context.Context) error }); ok {
				cleanupErr = c.Release(cleanup)
			}
			err = errors.Join(err, cleanupErr)
			if outcome != Unknown {
				if cleanupErr != nil && effective.Transactional {
					outcome = Unknown
				} else {
					outcome = RolledBack
				}
			}
		} else if c, ok := tx.(interface{ Release(context.Context) error }); ok {
			if e := c.Release(cleanup); e != nil {
				slog.Error("UOW resource release failed", "operation_id", id, "outcome", outcome)
			}
		}
		done()
		r.mu.Lock()
		r.active = false
		v.active = false
		if r.top != nil {
			// Collect already registered hooks for a child that outlived its root.
			var stack []*branch
			for b := r.top; b != nil; b = b.outer {
				stack = append(stack, b)
			}
			for j := len(stack) - 1; j >= 0; j-- {
				b := stack[j]
				for k := 1; k < 3; k++ {
					r.hooks[k] = append(r.hooks[k], b.hooks[k]...)
					b.hooks[k] = nil
				}
			}
		}
		if r.uncertain && outcome != Committed {
			outcome = Unknown
		}
		hooks := r.hooks
		clean := r.rollback == nil
		r.mu.Unlock()
		if err != nil {
			code := errorCode(err)
			if errors.Is(err, ErrRollbackOnly) {
				code = ErrRollbackOnly
			}

			if outcome == RolledBack {
				if !clean {
					code = ErrRollbackOnly
				} else if errors.Is(err, ErrCommitUnknown) || errors.Is(err, ErrRollbackOnly) {
					code = errors.New("UOW_ROLLED_BACK")
				}
			}
			if outcome == Unknown {
				if commitAttempted {
					code = ErrCommitUnknown
				} else {
					code = errors.New("UOW_CLEANUP_FAILED")
				}
			}
			err = fail(code, id, outcome, err)
		}
		completion := Completion{id, id, outcome, err}
		for i, fs := range hooks {
			success := outcome == Committed || outcome == CompletedNonTransactional
			if i == 0 && !success || i == 1 && success {
				continue
			}
			for _, f := range fs {
				m.observe(f, completion)
			}
		}
		if panicValue != nil {
			panic(panicValue)
		}
	}()
	if p != nil {
		p.root.mu.Lock()
		stopped := p.root.rollback
		open := p.active && p.root.active && !p.root.completing && p.live()
		p.root.mu.Unlock()
		if stopped != nil {
			return &RootRollbackOnlyError{p.root.id, stopped}
		}
		if !open {
			return ErrClosed
		}
	}
	if e := work.Err(); e != nil {
		return e
	}
	err = callback(work)
	r.mu.Lock()
	r.completing = true
	if r.top != nil || r.joined != 0 {
		r.rollback = errors.Join(r.rollback, ErrBusy)
	}
	if err != nil && r.rollback != nil {
		err = errors.Join(err, ErrRollbackOnly, r.rollback)
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	if err = work.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	rollback := r.rollback
	r.completing = true
	r.mu.Unlock()
	if rollback != nil {
		return fail(ErrRollbackOnly, id, NotStarted, rollback)
	}
	// Only this private completion context can use the executor while completing.
	completionContext := completingVar.With(work, r)
	if r.flush != nil || len(m.pending) > 0 {
		if err = m.flushWork(completionContext, r.flush); err != nil {
			return err
		}
	}
	if stages, ok := tx.(interface{ BeforeCommit(context.Context) error }); ok {
		if err = stages.BeforeCommit(completionContext); err != nil {
			return err
		}
	}
	// Local handlers may have staged new writes during BeforeCommit.
	if len(m.pending) > 0 && effective.Mode == ReadWrite {
		if err = m.flushWork(completionContext, nil); err != nil {
			return Fail(completionContext, err)
		}
	}
	if f, ok := tx.(interface{ Prepare(context.Context) error }); ok {
		if err = f.Prepare(completionContext); err != nil {
			return err
		}
	}
	r.mu.Lock()
	r.sealed = true
	if r.leaf != v || r.joined != 0 || r.top != nil {
		r.rollback = errors.Join(r.rollback, ErrBusy)
	}
	rollback = r.rollback
	r.mu.Unlock()
	if rollback != nil {
		return fail(ErrRollbackOnly, id, NotStarted, rollback)
	}
	if err = work.Err(); err != nil {
		return err
	}
	if !effective.Transactional {
		outcome = CompletedNonTransactional
		return nil
	}
	commitAttempted = true
	if err = tx.Commit(work); err != nil {
		outcome = Unknown
		if c, ok := tx.(interface{ CommitFailureOutcome(error) Outcome }); ok && c.CommitFailureOutcome(err) == RolledBack {
			outcome = RolledBack
		}
		return err
	}
	outcome = Committed
	return nil
}

// markRollback records failure while the root is active, including during
// controlled completion. SetRollbackOnly intentionally remains unavailable
// to application code once completion has started.
func markRollback(v *view, cause error) {
	if cause == nil {
		cause = ErrRollbackOnly
	}
	r := v.root
	r.mu.Lock()
	if v.active && r.active {
		r.rollback = errors.Join(r.rollback, cause)
	}
	r.mu.Unlock()
}
func (m *manager) join(ctx context.Context, p *view, o Options, callback func(context.Context) error) (err error) {
	conflict := func(code error) error { markRollback(p, code); return fail(code, p.root.id, NotStarted, nil) }
	if m.resolver != nil {
		if p.root.owner != m {
			return conflict(ErrResourceMismatch)
		}
	} else if m.key != p.options.DatabaseKey {
		return conflict(ErrResourceMismatch)
	}
	if !p.options.Transactional && o.Isolation != IsolationDefault {
		return conflict(ErrOptionsInvalid)
	}
	if e := Check(ctx, false); e != nil {
		return e
	}
	mode := o.Mode
	if mode == AccessDefault {
		mode = p.options.Mode
	}
	if mode == ReadWrite && p.options.Mode != ReadWrite || o.Transaction == Transactional && !p.options.Transactional || o.Transaction == NonTransactional && p.options.Transactional || o.Isolation != IsolationDefault && o.Isolation != p.options.Isolation {
		return conflict(ErrOptionsConflict)
	}
	child, cancel := context.WithDeadline(ctx, p.options.Deadline)
	defer cancel()
	if o.Timeout > 0 {
		var stop context.CancelFunc
		child, stop = context.WithTimeout(child, o.Timeout)
		defer stop()
	}
	if o.Propagation == Nested {
		if mode != ReadWrite || !p.options.Transactional {
			return conflict(ErrOptionsConflict)
		}
		if p.root.controlSQL == nil {
			return conflict(ErrNestedUnsupported)
		}
		return nested(child, p.root.controlSQL, p.root.duplicate, callback)
	}
	v := &view{parent: p, completion: isCompleting(ctx, p.root), root: p.root, frame: p.frame, options: p.options, active: true}
	v.options.Mode = mode
	v.options.Deadline, _ = child.Deadline()
	p.root.mu.Lock()
	if !p.active || !p.root.active || p.root.completing && !isCompleting(ctx, p.root) {
		p.root.mu.Unlock()
		return ErrClosed
	}
	if e := p.guardLocked(); e != nil {
		p.root.mu.Unlock()
		return e
	}
	p.root.leaf = v
	if v.frame == nil {
		p.root.joined++
	} else {
		v.frame.joined++
	}
	p.root.mu.Unlock()
	child = scopeVar.With(child, v)
	defer func() {
		pv := recover()
		p.root.mu.Lock()
		if p.root.leaf != v && p.root.active {
			p.root.rollback = errors.Join(p.root.rollback, ErrBusy)
			err = errors.Join(err, ErrBusy)
		}
		if p.root.leaf == v {
			p.root.leaf = p
		}
		if v.frame != nil {
			v.frame.joined--
		} else {
			p.root.joined--
		}
		v.active = false
		if pv != nil {
			p.root.rollback = errors.Join(p.root.rollback, errors.New("Required callback panic"))
		}
		if err != nil {
			if child.Err() != nil {
				p.root.rollback = errors.Join(p.root.rollback, err)
			} else {
				v.markNearest(err)
			}
		}
		p.root.mu.Unlock()
		if pv != nil {
			panic(pv)
		}
	}()
	if child.Err() != nil {
		return child.Err()
	}
	err = callback(child)
	if err == nil {
		err = child.Err()
	}
	return err
}
func (m *manager) observe(f func(context.Context, Completion) error, c Completion) {
	ctx, stop := context.WithTimeout(context.Background(), m.defaults.HookTimeout)
	defer stop()
	defer func() {
		if recover() != nil {
			slog.Error("UOW observer panicked", "operation_id", c.OperationID, "outcome", c.Outcome)
		}
	}()
	// Callbacks share ordered application state. A deadline requests cooperative
	// cancellation, it cannot safely authorize a concurrent successor.
	err := f(ctx, c)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		slog.Error("UOW observer failed", "operation_id", c.OperationID, "outcome", c.Outcome)
	}
}
func (v *view) ID() string                { return v.root.id }
func (v *view) Options() EffectiveOptions { return v.options }
func (v *view) SaveChanges(ctx context.Context) error {
	if currentView(ctx) != v {
		return fail(ErrClosed, v.root.id, NotStarted, nil)
	}
	if e := Check(ctx, false); e != nil {
		return e
	}
	v.root.mu.Lock()
	rollback, flush := v.root.rollback, v.root.flush
	v.root.mu.Unlock()
	if rollback != nil {
		return fail(ErrRollbackOnly, v.root.id, NotStarted, rollback)
	}
	return Fail(ctx, v.root.owner.flushWork(ctx, flush))
}
func (v *view) SetRollbackOnly(cause error) error {
	r := v.root
	r.mu.Lock()
	defer r.mu.Unlock()
	if !v.live() {
		return fail(ErrClosed, r.id, NotStarted, nil)
	}
	if r.completing && !(v.completion && !r.sealed) {
		return fail(ErrBusy, r.id, NotStarted, nil)
	}
	if r.leaf != v || !v.live() {
		return ErrClosed
	}
	if v.frame != nil {
		if cause == nil {
			cause = ErrNestedRollbackOnly
		}
		v.markNearest(errors.Join(ErrNestedRollbackOnly, cause))
		return nil
	}
	if cause == nil {
		cause = ErrRollbackOnly
	}
	if r.top != v.frame {
		r.rollback = errors.Join(r.rollback, ErrBusy)
		return ErrBusy
	}
	v.markNearest(cause)
	return nil
}
func (v *view) addHook(i int, f func(context.Context, Completion) error) error {
	r := v.root
	r.mu.Lock()
	defer r.mu.Unlock()
	if f == nil {
		return fail(ErrOptionsInvalid, r.id, NotStarted, nil)
	}
	if !v.live() {
		return fail(ErrClosed, r.id, NotStarted, nil)
	}
	if r.completing && !(v.completion && !r.sealed) {
		return fail(ErrBusy, r.id, NotStarted, nil)
	}
	if e := v.guardLocked(); e != nil {
		return e
	}
	if v.frame != nil {
		id, fn := v.frame.id, f
		f = func(c context.Context, h Completion) error { h.ScopeID = id; return fn(c, h) }
	}
	h := v.hooksForBranch()
	h[i] = append(h[i], f)
	return nil
}
func (v *view) OnCompleted(f func(context.Context, Completion) error) error { return v.addHook(0, f) }
func (v *view) OnFailed(f func(context.Context, Completion) error) error    { return v.addHook(1, f) }
func (v *view) OnDisposed(f func(context.Context, Completion) error) error  { return v.addHook(2, f) }

func isNilTransaction(tx Transaction) bool {
	if tx == nil {
		return true
	}
	v := reflect.ValueOf(tx)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func cleanupAbandonedTx(base context.Context, tx Transaction, transactional bool, timeout time.Duration) {
	if isNilTransaction(tx) {
		return
	}
	if base == nil {
		base = context.Background()
	}
	cleanup, done := context.WithTimeout(context.WithoutCancel(base), timeout)
	defer done()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("UOW abandoned Begin transaction cleanup panicked", "panic", r)
		}
	}()
	if transactional {
		if err := tx.Rollback(cleanup); err != nil {
			slog.Error("UOW abandoned Begin transaction rollback failed", "error", err)
		}
		return
	}
	if releaser, ok := tx.(interface{ Release(context.Context) error }); ok {
		if err := releaser.Release(cleanup); err != nil {
			slog.Error("UOW abandoned Begin resource release failed", "error", err)
		}
	}
}
