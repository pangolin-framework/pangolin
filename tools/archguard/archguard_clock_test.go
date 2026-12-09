package archguard_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func TestArchguardClockDisciplineAdversarialBypasses(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	write("go.mod", "module example.com/app\n\ngo 1.27\n")

	// 1. Direct time.Now/Since/Until + Sleep/Timer/Ticker + aliased import + function value + pkg var + closure.
	write("modules/orders/bad_time.go", `package orders
import (
	clk "time"
	"github.com/pangolin-framework/pangolin/kernel/clock"
)

var leakedFn = clk.Now

type Svc struct {
	now func() clk.Time
	c   clock.Clock
}

func bad(t clk.Time) {
	_ = clk.Now()
	_ = clk.Since(t)
	_ = clk.Until(t)
	clk.Sleep(clk.Second)
	_ = clk.After(clk.Second)
	_ = clk.NewTimer(clk.Second)
	_ = clk.NewTicker(clk.Second)
	_ = clk.AfterFunc(clk.Second, func() {})
	_ = clk.Tick(clk.Second)
	_ = Svc{now: clk.Now}
	_ = clock.System().Now()
	_ = clock.Effective(nil).Now()
	_ = clock.EffectiveTimer((*clock.Fake)(nil))
	_ = clock.Since(nil, t)
}

func allowed(c clock.Clock, t clk.Time) {
	eff := clock.Effective(c)
	_ = eff.Now()
	_ = clock.Since(eff, t)
	//archguard:allow-wall-clock reason=explicit OS boundary
	_ = clk.Now()
	// Missing reason MUST still fail closed!
	//archguard:allow-wall-clock
	_ = clk.Now()
}
`)

	// 2. Dot-imported time and dot-imported clock bypasses.
	write("modules/orders/bad_dot.go", `package orders
import (
	. "time"
	. "github.com/pangolin-framework/pangolin/kernel/clock"
)

func badDot(t Time) {
	_ = Now()
	_ = Since(t)
	Sleep(Second)
	_ = System()
	_ = Effective(nil)
}
`)

	// 3. SQL DML wall-clock bypasses (PostgreSQL, MySQL, SQLite) vs allowed DDL/comments/escaped.
	write("modules/orders/bad_sql.go", `package orders
func badSQL() []string {
	q1 := "UPDATE jobs SET locked_until = now() WHERE id = $1"
	q2 := "INSERT INTO events(created_at) VALUES(CURRENT_TIMESTAMP)"
	q3 := "SELECT id FROM leases WHERE expires_at <= datetime('now')"
	q4 := "DELETE FROM items WHERE expired_at < UTC_TIMESTAMP()"
	q5 := "SELECT id FROM items WHERE created_at < strftime('%s', 'now')"
	// SQL comment mentioning now() is stripped and safe.
	qSafeComment := "SELECT id FROM items -- now() comment\n WHERE id = $1"
	//archguard:allow-sql-wall-clock reason=diagnostic server clock probe
	qAllowed := "SELECT now() FROM dual"
	return []string{q1, q2, q3, q4, q5, qSafeComment, qAllowed}
}
`)

	// 4. Composition roots (cmd/) MAY wire clock.System(), and kernel/clock itself is exempt.
	write("cmd/api/main.go", `package main
import "github.com/pangolin-framework/pangolin/kernel/clock"
func main() {
	_ = clock.System()
}
`)
	write("kernel/clock/impl.go", `package clock
import "time"
func now() time.Time { return time.Now().UTC() }
`)

	// 5. Test file time.Sleep detection & escape hatch.
	write("modules/orders/orders_test.go", `package orders
import (
	"testing"
	"time"
)
func TestFlaky(t *testing.T) {
	time.Sleep(10 * time.Millisecond)
	//archguard:allow-test-wait reason=live OS timeout verification
	time.Sleep(10 * time.Millisecond)
	// Missing reason must still fail closed.
	//archguard:allow-test-wait
	time.Sleep(10 * time.Millisecond)
}
`)

	// 6. Nested sub-module discovery check.
	write("submod/alpha/go.mod", "module example.com/app/submod/alpha\n\ngo 1.27\n")
	write("submod/alpha/a.go", "package alpha\n")

	mods, err := archguard.DiscoverNestedGoModules(root)
	if err != nil {
		t.Fatalf("DiscoverNestedGoModules: %v", err)
	}
	if len(mods) != 1 || mods[0] != "submod/alpha" {
		t.Fatalf("unexpected nested modules: %v", mods)
	}

	violations, err := archguard.Check(archguard.Config{
		RootDir:                    root,
		ModulePath:                 "example.com/app",
		EnforceClockDiscipline:     true,
		EnforceTestClockDiscipline: true,
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}

	counts := map[string]int{}
	for _, v := range violations {
		counts[v.Rule]++
		if v.File == "cmd/api/main.go" || v.File == "kernel/clock/impl.go" {
			t.Fatalf("unexpected violation in exempt file: %s", v)
		}
	}

	// Expected counts:
	// CLOCK_NO_DIRECT_WALL_CLOCK: leakedFn(1) + bad Now/Since/Until/Svc{now}(4) + allowed missing-reason Now(1) + badDot Now/Since(2) = 8
	if counts["CLOCK_NO_DIRECT_WALL_CLOCK"] != 8 {
		t.Fatalf("expected 8 CLOCK_NO_DIRECT_WALL_CLOCK, got %+v\nviolations=%v", counts, violations)
	}
	// CLOCK_NO_DIRECT_SLEEP_OR_TIMER: Sleep/After/NewTimer/NewTicker/AfterFunc/Tick(6) + badDot Sleep(1) = 7
	if counts["CLOCK_NO_DIRECT_SLEEP_OR_TIMER"] != 7 {
		t.Fatalf("expected 7 CLOCK_NO_DIRECT_SLEEP_OR_TIMER, got %+v\nviolations=%v", counts, violations)
	}
	// CLOCK_NO_INLINE_SYSTEM_CLOCK: System(1) + Effective(nil)(1) + EffectiveTimer(typed-nil)(1) + Since(nil)(1) + badDot System/Effective(nil)(2) = 6
	if counts["CLOCK_NO_INLINE_SYSTEM_CLOCK"] != 6 {
		t.Fatalf("expected 6 CLOCK_NO_INLINE_SYSTEM_CLOCK, got %+v\nviolations=%v", counts, violations)
	}
	// CLOCK_NO_SQL_WALL_CLOCK: q1..q5 = 5 (qSafeComment & qAllowed excluded)
	if counts["CLOCK_NO_SQL_WALL_CLOCK"] != 5 {
		t.Fatalf("expected 5 CLOCK_NO_SQL_WALL_CLOCK, got %+v\nviolations=%v", counts, violations)
	}
	// TEST_NO_WALL_CLOCK_WAIT: 2 (first unannotated + third missing reason)
	if counts["TEST_NO_WALL_CLOCK_WAIT"] != 2 {
		t.Fatalf("expected 2 TEST_NO_WALL_CLOCK_WAIT, got %+v\nviolations=%v", counts, violations)
	}
}
