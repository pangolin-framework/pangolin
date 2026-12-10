package clock_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

func TestSystemClockAndHelpers(t *testing.T) {
	sys := clock.System()
	now := sys.Now()
	if now.Location() != time.UTC {
		t.Fatalf("expected UTC location, got %v", now.Location())
	}
	if clock.Effective(nil) == nil {
		t.Fatal("Effective(nil) returned nil")
	}
	var typedNil *clock.Fake
	if clock.Effective(typedNil).Now().Location() != time.UTC {
		t.Fatal("Effective(typedNil) must fall back to system UTC")
	}
	var nilFunc clock.Func
	if clock.Effective(nilFunc).Now().Location() != time.UTC {
		t.Fatal("Effective(nil Func) must fall back to system UTC")
	}
	if nilFunc.Now().Location() != time.UTC {
		t.Fatal("nil Func.Now() must fall back to system UTC")
	}

	fixed := time.Date(2042, 3, 4, 5, 6, 7, 0, time.FixedZone("UTC+8", 8*3600))
	fnClk := clock.Func(func() time.Time { return fixed })
	if got := fnClk.Now(); !got.Equal(fixed) || got.Location() != time.UTC {
		t.Fatalf("Func.Now() = %v (%v), want UTC %v", got, got.Location(), fixed.UTC())
	}
	if got := clock.Effective(fnClk).Now(); !got.Equal(fixed) {
		t.Fatalf("Effective(fnClk) mismatch: %v", got)
	}
	if got := clock.NowFunc(fnClk)(); !got.Equal(fixed) || got.Location() != time.UTC {
		t.Fatalf("NowFunc mismatch: %v", got)
	}
	if got := clock.Since(fnClk, fixed.Add(-10*time.Second)); got != 10*time.Second {
		t.Fatalf("Since = %v, want 10s", got)
	}
	if got := clock.Until(fnClk, fixed.Add(15*time.Second)); got != 15*time.Second {
		t.Fatalf("Until = %v, want 15s", got)
	}

	// EffectiveTimer wraps Clock-only implementations cleanly.
	hybrid := clock.EffectiveTimer(fnClk)
	if !hybrid.Now().Equal(fixed) {
		t.Fatalf("hybrid.Now() = %v", hybrid.Now())
	}
	if clock.EffectiveTimer(nil) == nil {
		t.Fatal("EffectiveTimer(nil) returned nil")
	}
	fake := clock.NewSentinelFake()
	if clock.EffectiveTimer(fake) != fake {
		t.Fatal("EffectiveTimer(fake) must preserve *Fake")
	}

	// System timer/ticker/AfterFunc/Sleep immediate & cancellation paths (no wall-clock waits).
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := sys.Sleep(cancelled, time.Hour); err == nil {
		t.Fatal("expected canceled error from system Sleep")
	}
	if err := sys.Sleep(t.Context(), 0); err != nil {
		t.Fatalf("zero system Sleep failed: %v", err)
	}
	if err := sys.Sleep(nil, 0); err != nil {
		t.Fatalf("nil-ctx zero system Sleep failed: %v", err)
	}
	st := sys.NewTimer(time.Hour)
	if st.C() == nil {
		t.Fatal("sysTimer.C() nil")
	}
	st.Reset(2 * time.Hour)
	if !st.Stop() {
		t.Fatal("expected sysTimer.Stop() == true")
	}
	stk := sys.NewTicker(time.Hour)
	if stk.C() == nil {
		t.Fatal("sysTicker.C() nil")
	}
	stk.Reset(2 * time.Hour)
	stk.Stop()
	af := sys.AfterFunc(time.Hour, nil)
	if af.C() != nil {
		t.Fatal("sysAfterFunc.C() must be nil")
	}
	af.Reset(2 * time.Hour)
	if !af.Stop() {
		t.Fatal("expected sysAfterFunc.Stop() == true")
	}

	// Hybrid timer forwarding.
	ht := hybrid.NewTimer(time.Hour)
	ht.Stop()
	htk := hybrid.NewTicker(time.Hour)
	htk.Stop()
	haf := hybrid.AfterFunc(time.Hour, func() {})
	haf.Stop()
	if err := hybrid.Sleep(cancelled, time.Hour); err == nil {
		t.Fatal("expected canceled error from hybrid Sleep")
	}
	if err := sys.Sleep(t.Context(), time.Nanosecond); err != nil {
		t.Fatalf("1ns system sleep failed: %v", err)
	}
	if err := sys.Sleep(nil, time.Nanosecond); err != nil {
		t.Fatalf("1ns nil-ctx system sleep failed: %v", err)
	}
}

func TestFakeClockTimersTickersAfterFuncAndSleep(t *testing.T) {
	f := clock.NewFake(time.Time{})
	if !f.Now().Equal(clock.SentinelTime) {
		t.Fatalf("zero start should default to SentinelTime, got %v", f.Now())
	}
	if got := f.Advance(0); !got.Equal(clock.SentinelTime) {
		t.Fatalf("Advance(0) moved clock to %v", got)
	}

	// Single-shot timer fires at exact deadline.
	t1 := f.NewTimer(5 * time.Second)
	t2 := f.NewTimer(10 * time.Second)
	if f.PendingWaiters() != 2 {
		t.Fatalf("PendingWaiters = %d, want 2", f.PendingWaiters())
	}
	if len(f.Snapshots()) != 2 {
		t.Fatalf("Snapshots = %v, want 2", f.Snapshots())
	}
	f.Advance(4 * time.Second)
	select {
	case got := <-t1.C():
		t.Fatalf("timer fired early at %v", got)
	default:
	}
	f.Advance(1 * time.Second)
	select {
	case got := <-t1.C():
		if !got.Equal(clock.SentinelTime.Add(5 * time.Second)) {
			t.Fatalf("timer fired at %v", got)
		}
	default:
		t.Fatal("timer did not fire at 5s")
	}

	// Stop and Reset semantics.
	if !t2.Stop() {
		t.Fatal("expected t2.Stop() == true")
	}
	if t2.Stop() {
		t.Fatal("expected second t2.Stop() == false")
	}
	if t2.Reset(3 * time.Second) {
		t.Fatal("expected Reset on stopped timer to return false")
	}
	if !t2.Reset(2 * time.Second) {
		t.Fatal("expected Reset on active timer to return true")
	}
	f.Advance(2 * time.Second)
	select {
	case <-t2.C():
	default:
		t.Fatal("reset timer did not fire")
	}

	// Immediate <=0 timer and Reset(0).
	imm := f.NewTimer(0)
	<-imm.C()
	imm.Reset(0)
	<-imm.C()

	// Ticker with O(1) fast-forward on huge Advance + Reset + Stop.
	tk := f.NewTicker(10 * time.Millisecond)
	f.Advance(24 * time.Hour)
	select {
	case got := <-tk.C():
		if got.Before(clock.SentinelTime) {
			t.Fatalf("unexpected ticker time %v", got)
		}
	default:
		t.Fatal("ticker did not deliver on huge Advance")
	}
	tk.Reset(5 * time.Second)
	f.Advance(5 * time.Second)
	select {
	case <-tk.C():
	default:
		t.Fatal("reset ticker did not fire")
	}
	tk.Stop()

	// AfterFunc chronological execution & re-entrancy (calling Now/NewTimer inside callback).
	var order []int
	var af1Time time.Time
	f.AfterFunc(10*time.Second, func() {
		order = append(order, 2)
	})
	af1 := f.AfterFunc(5*time.Second, func() {
		af1Time = f.Now()
		order = append(order, 1)
		f.AfterFunc(2*time.Second, func() {
			order = append(order, 15)
		})
	})
	_ = af1
	base := f.Now()
	f.Advance(12 * time.Second)
	if !af1Time.Equal(base.Add(5 * time.Second)) {
		t.Fatalf("AfterFunc saw %v, want %v", af1Time, base.Add(5*time.Second))
	}
	if len(order) != 3 || order[0] != 1 || order[1] != 15 || order[2] != 2 {
		t.Fatalf("AfterFunc chronological order wrong: %v", order)
	}

	// AfterFunc with d <= 0 and Reset(0) runs async safely.
	var fired atomic.Int32
	done := make(chan struct{})
	f.AfterFunc(0, func() {
		fired.Add(1)
		close(done)
	})
	<-done
	if fired.Load() != 1 {
		t.Fatalf("expected immediate AfterFunc to fire")
	}
	done2 := make(chan struct{})
	af3 := f.AfterFunc(time.Hour, func() { close(done2) })
	af3.Reset(0)
	<-done2
	f.AfterFunc(time.Second, nil)
	f.Advance(time.Second)

	// Set backward does not fire timers; Set forward fires them.
	before := f.Now()
	f.Set(before.Add(-time.Hour))
	if !f.Now().Equal(before.Add(-time.Hour)) {
		t.Fatalf("Set backward failed: %v", f.Now())
	}
	var setFired atomic.Bool
	f.AfterFunc(30*time.Minute, func() { setFired.Store(true) })
	f.Set(before)
	if !setFired.Load() {
		t.Fatal("Set forward did not fire scheduled AfterFunc")
	}
}

func TestFakeSleepWaitForWaitersAndDST(t *testing.T) {
	f := clock.NewSentinelFake()
	if err := f.Sleep(t.Context(), 0); err != nil {
		t.Fatalf("Sleep(0) failed: %v", err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.Sleep(cancelled, time.Second); err == nil {
		t.Fatal("expected canceled Sleep error")
	}
	if err := f.WaitForWaiters(cancelled, 1); err == nil {
		t.Fatal("expected canceled WaitForWaiters error")
	}

	// Concurrent Sleep + WaitForWaiters synchronization with zero wall-clock sleep.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errs <- f.Sleep(t.Context(), 5*time.Second)
	}()
	go func() {
		defer wg.Done()
		errs <- f.Sleep(nil, 5*time.Second)
	}()
	if err := f.WaitForWaiters(t.Context(), 2); err != nil {
		t.Fatalf("WaitForWaiters failed: %v", err)
	}
	f.Advance(5 * time.Second)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Sleep error: %v", err)
		}
	}

	// Sleep canceled while waiting.
	sleepCtx, cancelSleep := context.WithCancel(t.Context())
	sleepErr := make(chan error, 1)
	go func() {
		sleepErr <- f.Sleep(sleepCtx, time.Hour)
	}()
	if err := f.WaitForWaiters(t.Context(), 1); err != nil {
		t.Fatalf("WaitForWaiters failed: %v", err)
	}
	cancelSleep()
	if err := <-sleepErr; err == nil {
		t.Fatal("expected canceled error from blocked Sleep")
	}

	// WaitForWaiters with nil ctx unblocks when waiter arrives.
	go func() {
		_ = f.NewTimer(time.Second)
	}()
	if err := f.WaitForWaiters(nil, 1); err != nil {
		t.Fatalf("WaitForWaiters(nil) failed: %v", err)
	}

	// DST helpers.
	ny, err := time.LoadLocation("America/New_York")
	if err == nil {
		fwd := f.JumpToDSTForward(ny, 2026)
		_, offBefore := fwd.In(ny).Zone()
		_, offAfter := fwd.Add(2 * time.Minute).In(ny).Zone()
		if offAfter <= offBefore {
			t.Fatalf("JumpToDSTForward did not land before spring-forward: %v (%d -> %d)", fwd, offBefore, offAfter)
		}
		bwd := f.JumpToDSTBackward(ny, 2026)
		_, bBefore := bwd.In(ny).Zone()
		_, bAfter := bwd.Add(2 * time.Minute).In(ny).Zone()
		if bAfter >= bBefore {
			t.Fatalf("JumpToDSTBackward did not land before fall-back: %v (%d -> %d)", bwd, bBefore, bAfter)
		}
	}
	utcFallback := f.JumpToDSTForward(nil, 2026)
	if utcFallback.Year() != 2026 {
		t.Fatalf("UTC DST fallback year = %d", utcFallback.Year())
	}
}

func TestFakeTickerPanicsOnNonPositiveInterval(t *testing.T) {
	f := clock.NewSentinelFake()
	assertPanics := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s: expected panic", name)
			}
		}()
		fn()
	}
	assertPanics("NewTicker(0)", func() { f.NewTicker(0) })
	tk := f.NewTicker(time.Second)
	defer tk.Stop()
	assertPanics("Ticker.Reset(0)", func() { tk.Reset(0) })
}

func TestFakeAdvanceReentrantConcurrentSetAndPanic(t *testing.T) {
	// 1. Re-entrant Advance inside AfterFunc must never regress virtual time (R-10).
	f := clock.NewFake(clock.SentinelTime)
	var innerNow time.Time
	f.AfterFunc(time.Second, func() {
		innerNow = f.Advance(10 * time.Second)
	})
	outerNow := f.Advance(2 * time.Second)
	want := clock.SentinelTime.Add(11 * time.Second)
	if !innerNow.Equal(want) || !outerNow.Equal(want) || !f.Now().Equal(want) {
		t.Fatalf("re-entrant Advance regressed: inner=%v outer=%v now=%v want=%v", innerNow, outerNow, f.Now(), want)
	}

	// 2. Concurrent Advance from another goroutine while callback runs must not regress.
	f2 := clock.NewFake(clock.SentinelTime)
	inCB := make(chan struct{})
	releaseCB := make(chan struct{})
	f2.AfterFunc(time.Second, func() {
		close(inCB)
		<-releaseCB
	})
	var wg sync.WaitGroup
	wg.Add(1)
	var outer2 time.Time
	go func() {
		defer wg.Done()
		outer2 = f2.Advance(2 * time.Second)
	}()
	<-inCB
	concurrentNow := f2.Advance(20 * time.Second)
	close(releaseCB)
	wg.Wait()
	want2 := clock.SentinelTime.Add(21 * time.Second)
	if !concurrentNow.Equal(want2) || !outer2.Equal(want2) || !f2.Now().Equal(want2) {
		t.Fatalf("concurrent Advance regressed: conc=%v outer=%v now=%v want=%v", concurrentNow, outer2, f2.Now(), want2)
	}

	// 3. Explicit backward Set inside AfterFunc is preserved instead of clobbered by outer Advance.
	f3 := clock.NewFake(clock.SentinelTime)
	backTarget := clock.SentinelTime.Add(-time.Hour)
	f3.AfterFunc(time.Second, func() {
		f3.Set(backTarget)
	})
	got3 := f3.Advance(5 * time.Second)
	if !got3.Equal(backTarget) || !f3.Now().Equal(backTarget) {
		t.Fatalf("backward Set inside callback clobbered: got=%v now=%v want=%v", got3, f3.Now(), backTarget)
	}

	// 4. Panic inside AfterFunc leaves Fake unlocked and usable after recover.
	f4 := clock.NewFake(clock.SentinelTime)
	f4.AfterFunc(time.Second, func() {
		panic("boom")
	})
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic from AfterFunc")
			}
		}()
		f4.Advance(2 * time.Second)
	}()
	afterPanic := f4.Advance(5 * time.Second)
	if !afterPanic.Equal(clock.SentinelTime.Add(6 * time.Second)) {
		t.Fatalf("Fake clock unusable after callback panic: now=%v", afterPanic)
	}
}

func TestFakeTimerAndTickerDiscardStaleTickOnStopAndReset(t *testing.T) {
	// Timer Reset discards unread stale tick (R-11, Go 1.23+ semantics).
	f := clock.NewFake(clock.SentinelTime)
	tm := f.NewTimer(time.Second)
	f.Advance(time.Second) // fires unread
	if tm.Reset(10 * time.Second) {
		t.Fatal("expected Reset on already-fired timer to return false")
	}
	select {
	case stale := <-tm.C():
		t.Fatalf("received stale tick %v after Reset(10s)", stale)
	default:
	}
	f.Advance(9 * time.Second)
	select {
	case early := <-tm.C():
		t.Fatalf("timer fired early at %v", early)
	default:
	}
	f.Advance(time.Second)
	select {
	case got := <-tm.C():
		want := clock.SentinelTime.Add(11 * time.Second)
		if !got.Equal(want) {
			t.Fatalf("timer fired at %v, want %v", got, want)
		}
	default:
		t.Fatal("expected reset timer to fire at 11s")
	}

	// Timer Stop discards unread stale tick.
	tm2 := f.NewTimer(time.Second)
	f.Advance(time.Second) // fires unread
	if tm2.Stop() {
		t.Fatal("expected Stop on already-fired timer to return false")
	}
	select {
	case stale := <-tm2.C():
		t.Fatalf("received stale tick %v after Stop()", stale)
	default:
	}

	// Ticker Stop & Reset discard unread stale tick.
	tk := f.NewTicker(time.Second)
	f.Advance(time.Second) // fires unread
	tk.Reset(5 * time.Second)
	select {
	case stale := <-tk.C():
		t.Fatalf("received stale ticker tick %v after Reset(5s)", stale)
	default:
	}
	f.Advance(5 * time.Second)
	select {
	case <-tk.C():
	default:
		t.Fatal("expected reset ticker to fire")
	}
	f.Advance(5 * time.Second) // fires unread
	tk.Stop()
	select {
	case stale := <-tk.C():
		t.Fatalf("received stale ticker tick %v after Stop()", stale)
	default:
	}
}

func BenchmarkSystemNow(b *testing.B) {
	clk := clock.System()
	for b.Loop() {
		_ = clk.Now()
	}
}

func BenchmarkFakeNowAndAdvance(b *testing.B) {
	f := clock.NewSentinelFake()
	for b.Loop() {
		f.Advance(time.Millisecond)
		_ = f.Now()
	}
}
