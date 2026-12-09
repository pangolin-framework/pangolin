package archguard

import (
	"fmt"
	"go/ast"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// DefaultAllowSystemClockDirs returns composition-root path prefixes permitted
// to reference clock.System() directly when wiring DI.
func DefaultAllowSystemClockDirs() []string {
	return []string{
		"cmd",
		"kernel/clock",
		"kernel/runtime",
		"kernel/app",
		"internal/scaffold",
		"examples",
	}
}

// DiscoverNestedGoModules dynamically discovers all nested Go sub-module
// directories (directories below rootDir containing a go.mod file), respecting
// skipDirs. Results are slash-separated paths relative to rootDir in sorted order.
func DiscoverNestedGoModules(rootDir string, skipDirs ...string) ([]string, error) {
	skip := map[string]struct{}{
		".git":         {},
		"vendor":       {},
		"node_modules": {},
		".cache":       {},
		"artifacts":    {},
		"testdata":     {},
		"docs":         {},
	}
	for _, d := range skipDirs {
		skip[d] = struct{}{}
	}
	var out []string
	err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			return nil
		}
		if p != rootDir {
			if _, ok := skip[d.Name()]; ok {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				rel, relErr := filepath.Rel(rootDir, p)
				if relErr != nil {
					return relErr
				}
				out = append(out, filepath.ToSlash(rel))
				return filepath.SkipDir
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

var (
	sqlDMLIndicatorRE = regexp.MustCompile(`(?i)\b(?:select\b[\s\S]*\bfrom\b|insert\s+(?:ignore\s+|or\s+ignore\s+)?into\b|update\b[\s\S]*\bset\b|delete\s+from\b)`)
	sqlWallClockRE    = regexp.MustCompile(`(?i)(?:\bnow\s*\(\s*\)|\bcurrent_timestamp(?:\s*\(\s*\d*\s*\))?\b|\bcurrent_date\b|\bcurrent_time(?:\s*\(\s*\d*\s*\))?\b|\blocaltimestamp(?:\s*\(\s*\d*\s*\))?\b|\btransaction_timestamp\s*\(\s*\)|\bclock_timestamp\s*\(\s*\)|\butc_timestamp(?:\s*\(\s*\d*\s*\))?\b|\bunix_timestamp\s*\(\s*\)|\bsysdate\s*\(\s*\)|\b(?:datetime|date|time|julianday)\s*\(\s*'now'|\bstrftime\s*\([^)]*,\s*'now')`)
)

func isClockImportPath(impPath, modulePath string) bool {
	if impPath == "github.com/pangolin-framework/pangolin/kernel/clock" {
		return true
	}
	prefix := strings.TrimSuffix(modulePath, "/")
	return prefix != "" && impPath == prefix+"/kernel/clock"
}

func isDirectWallClockIdent(name string) bool {
	switch name {
	case "Now", "Since", "Until":
		return true
	default:
		return false
	}
}

func isDirectSleepOrTimerIdent(name string) bool {
	switch name {
	case "Sleep", "After", "AfterFunc", "NewTimer", "NewTicker", "Tick":
		return true
	default:
		return false
	}
}

func isEffectiveHelperName(name string) bool {
	switch name {
	case "Effective", "EffectiveTimer", "Since", "Until", "NowFunc", "Func":
		return true
	default:
		return false
	}
}

func isNilClockArgExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name == "nil"
	case *ast.ParenExpr:
		return isNilClockArgExpr(e.X)
	case *ast.CallExpr:
		// Catch typed-nil conversions such as (*clock.Fake)(nil) or clock.Clock(nil).
		if len(e.Args) == 1 && isNilClockArgExpr(e.Args[0]) {
			return true
		}
	}
	return false
}

func fileDotImports(file *ast.File, modulePath string) (dotTime bool, dotClock bool) {
	for _, spec := range file.Imports {
		if spec.Name == nil || spec.Name.Name != "." {
			continue
		}
		imp, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		if imp == "time" {
			dotTime = true
		}
		if isClockImportPath(imp, modulePath) {
			dotClock = true
		}
	}
	return dotTime, dotClock
}

func checkClockDiscipline(
	fset *token.FileSet,
	pf parsedFile,
	modulePath string,
	allowWallDirs []string,
	allowSysDirs []string,
	out *[]Violation,
) {
	relSlash := pf.relSlash
	file := pf.file
	imports := pf.imports

	isKernelClock := relSlash == "kernel/clock" || strings.HasPrefix(relSlash, "kernel/clock/")
	wallExempt := isKernelClock || isUnderAnyPrefix(relSlash, allowWallDirs)
	sysAllowed := isKernelClock || isUnderAnyPrefix(relSlash, allowSysDirs)
	dotTime, dotClock := fileDotImports(file, modulePath)

	reportedPos := map[token.Pos]bool{}
	report := func(pos token.Pos, rule, directive, msg, rem string) {
		if reportedPos[pos] {
			return
		}
		line := fset.Position(pos).Line
		if hasDirectiveNearLine(fset, file.Comments, line, directive) {
			reportedPos[pos] = true
			return
		}
		reportedPos[pos] = true
		*out = append(*out, Violation{
			Rule:        rule,
			File:        relSlash,
			Line:        line,
			Message:     msg,
			Remediation: rem,
		})
	}

	// Track parent nodes so bare identifiers inside SelectorExpr.Sel or
	// KeyValueExpr.Key or struct field names aren't misclassified under dot-import.
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			return false
		}
		parent := ast.Node(nil)
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		stack = append(stack, n)

		switch expr := n.(type) {
		case *ast.SelectorExpr:
			ident, isIdent := expr.X.(*ast.Ident)
			if !isIdent {
				return true
			}
			impPath, ok := imports[ident.Name]
			if !ok {
				return true
			}
			name := expr.Sel.Name
			if impPath == "time" && !wallExempt {
				if isDirectWallClockIdent(name) {
					report(
						expr.Pos(),
						"CLOCK_NO_DIRECT_WALL_CLOCK",
						"archguard:allow-wall-clock",
						fmt.Sprintf("direct %s.%s reference bypasses injectable kernel/clock.Clock", ident.Name, name),
						"inject kernel/clock.Clock via DI or constructor and call clk.Now() / clock.Since(clk, t) / clock.Until(clk, t)",
					)
				} else if isDirectSleepOrTimerIdent(name) {
					report(
						expr.Pos(),
						"CLOCK_NO_DIRECT_SLEEP_OR_TIMER",
						"archguard:allow-wall-clock",
						fmt.Sprintf("direct %s.%s reference bypasses injectable kernel/clock.TimerClock", ident.Name, name),
						"inject kernel/clock.TimerClock (via clock.EffectiveTimer) and use Sleep(ctx, d) / NewTimer / NewTicker / AfterFunc",
					)
				}
			}
			if isClockImportPath(impPath, modulePath) && !sysAllowed && name == "System" {
				report(
					expr.Pos(),
					"CLOCK_NO_INLINE_SYSTEM_CLOCK",
					"archguard:allow-wall-clock",
					fmt.Sprintf("inline %s.System reference outside composition root bypasses injected clock", ident.Name),
					"accept clock.Clock via DI or constructor/config and normalize nil with clock.Effective(clk)",
				)
			}

		case *ast.CallExpr:
			// Catch clock.Effective(nil) / clock.EffectiveTimer(nil) / clock.Since(nil, ...) bypasses.
			if !sysAllowed && len(expr.Args) > 0 && isNilClockArgExpr(expr.Args[0]) {
				switch fn := expr.Fun.(type) {
				case *ast.SelectorExpr:
					if ident, ok := fn.X.(*ast.Ident); ok {
						if impPath, ok := imports[ident.Name]; ok && isClockImportPath(impPath, modulePath) && isEffectiveHelperName(fn.Sel.Name) {
							report(
								expr.Pos(),
								"CLOCK_NO_INLINE_SYSTEM_CLOCK",
								"archguard:allow-wall-clock",
								fmt.Sprintf("%s.%s(nil) with literal nil bypasses injected clock", ident.Name, fn.Sel.Name),
								"pass an injected clock.Clock field/parameter instead of literal nil",
							)
						}
					}
				case *ast.Ident:
					if dotClock && isEffectiveHelperName(fn.Name) {
						report(
							expr.Pos(),
							"CLOCK_NO_INLINE_SYSTEM_CLOCK",
							"archguard:allow-wall-clock",
							fmt.Sprintf("%s(nil) with literal nil bypasses injected clock", fn.Name),
							"pass an injected clock.Clock field/parameter instead of literal nil",
						)
					}
				}
			}

		case *ast.Ident:
			// Catch dot-imported time.Now/Since/Until/Sleep/NewTimer/... and dot-imported clock.System.
			if !dotTime && !dotClock {
				return true
			}
			// Ignore selector field names, key-value field names, declarations, and type fields.
			switch p := parent.(type) {
			case *ast.SelectorExpr:
				if p.Sel == expr {
					return true
				}
			case *ast.KeyValueExpr:
				if p.Key == expr {
					return true
				}
			case *ast.Field, *ast.FuncDecl, *ast.TypeSpec, *ast.ValueSpec, *ast.LabeledStmt:
				return true
			}
			if dotTime && !wallExempt {
				if isDirectWallClockIdent(expr.Name) {
					report(
						expr.Pos(),
						"CLOCK_NO_DIRECT_WALL_CLOCK",
						"archguard:allow-wall-clock",
						fmt.Sprintf("dot-imported time.%s reference bypasses injectable kernel/clock.Clock", expr.Name),
						"remove dot import of time and inject kernel/clock.Clock via DI or constructor",
					)
				} else if isDirectSleepOrTimerIdent(expr.Name) {
					report(
						expr.Pos(),
						"CLOCK_NO_DIRECT_SLEEP_OR_TIMER",
						"archguard:allow-wall-clock",
						fmt.Sprintf("dot-imported time.%s reference bypasses injectable kernel/clock.TimerClock", expr.Name),
						"remove dot import of time and inject kernel/clock.TimerClock",
					)
				}
			}
			if dotClock && !sysAllowed && expr.Name == "System" {
				report(
					expr.Pos(),
					"CLOCK_NO_INLINE_SYSTEM_CLOCK",
					"archguard:allow-wall-clock",
					"dot-imported clock.System reference outside composition root bypasses injected clock",
					"accept clock.Clock via DI or constructor/config and normalize nil with clock.Effective(clk)",
				)
			}

		case *ast.BasicLit:
			if expr.Kind != token.STRING || wallExempt {
				return true
			}
			raw, err := strconv.Unquote(expr.Value)
			if err != nil || len(raw) < 12 {
				return true
			}
			cleaned := stripSQLComments(raw)
			if !sqlDMLIndicatorRE.MatchString(cleaned) {
				return true
			}
			if match := sqlWallClockRE.FindString(cleaned); match != "" {
				report(
					expr.Pos(),
					"CLOCK_NO_SQL_WALL_CLOCK",
					"archguard:allow-sql-wall-clock",
					fmt.Sprintf("SQL DML literal embeds database wall-clock expression %q instead of parameterized clock.Clock timestamp", strings.TrimSpace(match)),
					"compute UTC timestamp from injected kernel/clock.Clock and pass via database.TimestampParam(dialect, clk.Now().UTC())",
				)
			}
		}
		return true
	})
}

func checkTestClockDiscipline(
	fset *token.FileSet,
	pf parsedFile,
	modulePath string,
	out *[]Violation,
) {
	relSlash := pf.relSlash
	file := pf.file
	imports := pf.imports
	dotTime, _ := fileDotImports(file, modulePath)
	reportedPos := map[token.Pos]bool{}

	report := func(pos token.Pos, msg string) {
		if reportedPos[pos] {
			return
		}
		line := fset.Position(pos).Line
		if hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-test-wait") {
			reportedPos[pos] = true
			return
		}
		reportedPos[pos] = true
		*out = append(*out, Violation{
			Rule:        "TEST_NO_WALL_CLOCK_WAIT",
			File:        relSlash,
			Line:        line,
			Message:     msg,
			Remediation: "use kernel/clock.NewFake / Fake.Advance / Fake.WaitForWaiters or channel synchronization; for genuine OS-timeout or live-broker waits add //archguard:allow-test-wait reason=...",
		})
	}

	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			return false
		}
		parent := ast.Node(nil)
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		stack = append(stack, n)

		switch expr := n.(type) {
		case *ast.SelectorExpr:
			if ident, ok := expr.X.(*ast.Ident); ok {
				if impPath, ok := imports[ident.Name]; ok && impPath == "time" && expr.Sel.Name == "Sleep" {
					report(expr.Pos(), fmt.Sprintf("test calls %s.Sleep, introducing wall-clock flakiness", ident.Name))
				}
			}
		case *ast.Ident:
			if !dotTime || expr.Name != "Sleep" {
				return true
			}
			if sel, ok := parent.(*ast.SelectorExpr); ok && sel.Sel == expr {
				return true
			}
			report(expr.Pos(), "test calls dot-imported time.Sleep, introducing wall-clock flakiness")
		}
		return true
	})
}
