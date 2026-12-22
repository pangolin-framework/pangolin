package archguard

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// RuleMiddlewareRateLimitBeforeClient warns when a ratelimit.Middleware backed
	// by a statically known DimensionIP rule executes before transport/http.ClientMiddleware.
	RuleMiddlewareRateLimitBeforeClient = "MW_ORDER_RATELIMIT_BEFORE_CLIENT"
	// RuleMiddlewareFeatureBeforePropagation warns when features.RequireFeatureMiddleware
	// with a provably non-nil evaluator executes before a required-header propagation.Middleware
	// in a closed, statically traceable chain.
	RuleMiddlewareFeatureBeforePropagation = "MW_ORDER_FEATURE_BEFORE_PROPAGATION"
)

// MiddlewareWarning describes a statically proven middleware ordering conflict.
// Ordering warnings are advisory diagnostics and never alter AST, execution order,
// or archguard.Check violation results.
type MiddlewareWarning struct {
	Rule         string
	ConsumerFile string
	ConsumerLine int
	ProducerFile string
	ProducerLine int
	Chain        string
	MissingData  string
	Impact       string
}

func (w MiddlewareWarning) String() string {
	return fmt.Sprintf("[%s] %s:%d before %s:%d (chain=%s, missing=%s): %s",
		w.Rule, w.ConsumerFile, w.ConsumerLine, w.ProducerFile, w.ProducerLine, w.Chain, w.MissingData, w.Impact)
}

// UnanalyzedPackage records a package that could not be parsed or type-checked
// during middleware ordering analysis. Unanalyzed packages are neither warnings
// nor proofs of safety.
type UnanalyzedPackage struct {
	Package string
	Dir     string
	Reason  string
}

// MiddlewareOrderConfig configures the standalone static middleware ordering analyzer.
type MiddlewareOrderConfig struct {
	RootDir    string
	ModulePath string
	Exports    string
	SkipDirs   []string
}

// MiddlewareOrderReport separates advisory ordering warnings from unanalyzed packages.
type MiddlewareOrderReport struct {
	Warnings   []MiddlewareWarning
	Unanalyzed []UnanalyzedPackage
}

// CheckMiddlewareOrder scans Go packages under cfg.RootDir for statically proven
// official middleware ordering conflicts. It uses go/ast and go/types export data
// without depending on import aliases or text matching, and intentionally skips
// any case that cannot be proven unambiguously.
func CheckMiddlewareOrder(cfg MiddlewareOrderConfig) (MiddlewareOrderReport, error) {
	if strings.TrimSpace(cfg.RootDir) == "" {
		return MiddlewareOrderReport{}, fmt.Errorf("archguard: RootDir is required")
	}
	rootAbs, err := filepath.Abs(cfg.RootDir)
	if err != nil {
		return MiddlewareOrderReport{}, err
	}
	modulePath := strings.TrimSpace(cfg.ModulePath)
	if modulePath == "" {
		modulePath = readModulePathFromGoMod(rootAbs)
	}
	skipDirSet := map[string]struct{}{
		".git":         {},
		"vendor":       {},
		"node_modules": {},
		".cache":       {},
		"artifacts":    {},
		"testdata":     {},
	}
	for _, d := range cfg.SkipDirs {
		skipDirSet[d] = struct{}{}
	}

	dirFiles := map[string][]string{}
	var dirOrder []string
	err = filepath.WalkDir(rootAbs, func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if _, skip := skipDirSet[d.Name()]; skip {
				return filepath.SkipDir
			}
			if filePath != rootAbs {
				if _, err := os.Stat(filepath.Join(filePath, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		dir := filepath.Dir(filePath)
		if _, ok := dirFiles[dir]; !ok {
			dirOrder = append(dirOrder, dir)
		}
		dirFiles[dir] = append(dirFiles[dir], filePath)
		return nil
	})
	if err != nil {
		return MiddlewareOrderReport{}, err
	}

	var report MiddlewareOrderReport
	seen := map[string]struct{}{}
	for _, dir := range dirOrder {
		relDir, _ := filepath.Rel(rootAbs, dir)
		relSlash := filepath.ToSlash(relDir)
		pkgPath := modulePath
		if relSlash != "." && modulePath != "" {
			pkgPath = path.Join(modulePath, relSlash)
		} else if relSlash != "." {
			pkgPath = relSlash
		}

		fset := token.NewFileSet()
		var parsed []parsedFile
		var astFiles []*ast.File
		var parseErr error
		relevant := false
		for _, fp := range dirFiles[dir] {
			f, pErr := parser.ParseFile(fset, fp, nil, parser.ParseComments)
			if pErr != nil {
				parseErr = pErr
				break
			}
			relFile, _ := filepath.Rel(rootAbs, fp)
			parsed = append(parsed, parsedFile{
				relSlash: filepath.ToSlash(relFile),
				dir:      relSlash,
				file:     f,
			})
			astFiles = append(astFiles, f)
			if fileMayUseMiddleware(f, modulePath) {
				relevant = true
			}
		}
		if parseErr != nil {
			report.Unanalyzed = append(report.Unanalyzed, UnanalyzedPackage{
				Package: pkgPath,
				Dir:     relSlash,
				Reason:  parseErr.Error(),
			})
			continue
		}
		if !relevant {
			continue
		}

		info, typeErr := typeCheckPackage(fset, dir, pkgPath, astFiles, cfg.Exports)
		if typeErr != nil {
			report.Unanalyzed = append(report.Unanalyzed, UnanalyzedPackage{
				Package: pkgPath,
				Dir:     relSlash,
				Reason:  typeErr.Error(),
			})
			continue
		}

		analyzer := &mwAnalyzer{
			fset:       fset,
			info:       info,
			modulePath: strings.TrimSuffix(modulePath, "/"),
		}
		for _, pf := range parsed {
			for _, decl := range pf.file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				analyzer.analyzeFunc(pf.relSlash, fn.Name.Name, fn.Body, fn.Type.Params)
			}
			ast.Inspect(pf.file, func(n ast.Node) bool {
				if lit, ok := n.(*ast.FuncLit); ok && lit.Body != nil {
					analyzer.analyzeFunc(pf.relSlash, "<func>", lit.Body, lit.Type.Params)
				}
				return true
			})
		}
		for _, w := range analyzer.warnings {
			key := fmt.Sprintf("%s|%s:%d|%s:%d", w.Rule, w.ConsumerFile, w.ConsumerLine, w.ProducerFile, w.ProducerLine)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			report.Warnings = append(report.Warnings, w)
		}
	}

	sort.Slice(report.Warnings, func(i, j int) bool {
		a, b := report.Warnings[i], report.Warnings[j]
		if a.ConsumerFile != b.ConsumerFile {
			return a.ConsumerFile < b.ConsumerFile
		}
		if a.ConsumerLine != b.ConsumerLine {
			return a.ConsumerLine < b.ConsumerLine
		}
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		if a.ProducerFile != b.ProducerFile {
			return a.ProducerFile < b.ProducerFile
		}
		return a.ProducerLine < b.ProducerLine
	})
	sort.Slice(report.Unanalyzed, func(i, j int) bool {
		return report.Unanalyzed[i].Dir < report.Unanalyzed[j].Dir
	})
	return report, nil
}

func fileMayUseMiddleware(f *ast.File, modulePath string) bool {
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		if matchOfficialSuffix(p, modulePath, "transport/http") ||
			matchOfficialSuffix(p, modulePath, "transport/http/propagation") ||
			matchOfficialSuffix(p, modulePath, "platform/ratelimit") ||
			matchOfficialSuffix(p, modulePath, "platform/features") {
			return true
		}
	}
	return false
}

func matchOfficialSuffix(pkgPath, modulePath, suffix string) bool {
	pkgPath = strings.TrimSuffix(pkgPath, "/")
	if pkgPath == "github.com/pangolin-framework/pangolin/"+suffix {
		return true
	}
	mod := strings.TrimSuffix(modulePath, "/")
	if mod != "" {
		if pkgPath == mod+"/"+suffix || pkgPath == mod+"/framework/"+suffix {
			return true
		}
	}
	return false
}

func typeCheckPackage(fset *token.FileSet, dir, pkgPath string, files []*ast.File, exports string) (*types.Info, error) {
	var raw []byte
	var err error
	if exports == "" {
		cmd := exec.Command("go", "list", "-e", "-deps", "-export", "-f", "{{.ImportPath}} {{.Export}}", ".")
		cmd.Dir = dir
		raw, err = cmd.Output()
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
				return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
			}
			return nil, err
		}
	} else {
		raw, err = os.ReadFile(exports)
		if err != nil {
			return nil, err
		}
	}
	deps := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(line, " ")
		if ok {
			if p := strings.TrimSpace(v); p != "" {
				deps[strings.TrimSpace(k)] = p
			}
		}
	}
	imp := importer.ForCompiler(fset, "gc", func(importPath string) (io.ReadCloser, error) {
		p, ok := deps[importPath]
		if !ok || p == "" {
			return nil, fmt.Errorf("missing export data for %s", importPath)
		}
		return os.Open(p)
	})
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	cfg := types.Config{Importer: imp}
	if _, err := cfg.Check(pkgPath, fset, files, info); err != nil {
		return nil, err
	}
	return info, nil
}

type mwKind uint8

const (
	mwNone mwKind = iota
	mwRateLimitIP
	mwClient
	mwFeature
	mwPropagationRequired
)

type mwEntry struct {
	kind mwKind
	file string
	line int
}

type mwRoute struct {
	pattern string
	group   *appNode
	local   []mwEntry
}

type appNode struct {
	id      int
	root    *appNode
	parent  *appNode
	label   string
	uses    []mwEntry
	escaped bool
	routes  []mwRoute
	built   bool
}

type singleAssign struct {
	expr    ast.Expr
	count   int
	mutated bool
}

type mwAnalyzer struct {
	fset       *token.FileSet
	info       *types.Info
	modulePath string
	warnings   []MiddlewareWarning
}

func (a *mwAnalyzer) analyzeFunc(file, funcName string, body *ast.BlockStmt, params *ast.FieldList) {
	assigns := map[*types.Var]*singleAssign{}
	nonNilVars := map[*types.Var]bool{}
	apps := map[*types.Var]*appNode{}
	handlerToApp := map[*types.Var]*appNode{}
	handlerOuter := map[*types.Var][]mwEntry{}
	handlerUnknown := map[*types.Var]bool{}
	nextID := 0

	// First pass: record local single assignments, mutations, and early-return nil checks.
	recordAssign := func(lhs, rhs ast.Expr) {
		v := a.varOf(lhs)
		if v == nil {
			a.markContainerMutated(lhs, assigns)
			return
		}
		sa, ok := assigns[v]
		if !ok {
			assigns[v] = &singleAssign{expr: rhs, count: 1}
			return
		}
		sa.count++
		sa.mutated = true
	}

	var scanStmt func(s ast.Stmt, inBranch bool)
	scanStmt = func(s ast.Stmt, inBranch bool) {
		if s == nil {
			return
		}
		switch x := s.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i := range x.Lhs {
					if inBranch {
						if v := a.varOf(x.Lhs[i]); v != nil {
							if sa, ok := assigns[v]; ok {
								sa.mutated = true
								sa.count++
							} else {
								assigns[v] = &singleAssign{count: 2, mutated: true}
							}
						}
					} else {
						recordAssign(x.Lhs[i], x.Rhs[i])
					}
					a.markSliceAppendMutation(x.Lhs[i], x.Rhs[i], assigns)
				}
			} else if len(x.Rhs) == 1 {
				for _, lhs := range x.Lhs {
					if v := a.varOf(lhs); v != nil {
						if inBranch {
							assigns[v] = &singleAssign{count: 2, mutated: true}
						} else {
							recordAssign(lhs, x.Rhs[0])
						}
					}
				}
			}
			// Any existing Application variable passed into an unknown call may escape.
		case *ast.DeclStmt:
			gd, ok := x.Decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				return
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					var rhs ast.Expr
					if i < len(vs.Values) {
						rhs = vs.Values[i]
					}
					if v, ok := a.info.Defs[name].(*types.Var); ok {
						if inBranch {
							assigns[v] = &singleAssign{count: 2, mutated: true}
						} else if rhs != nil {
							assigns[v] = &singleAssign{expr: rhs, count: 1}
						}
					}
				}
			}
		case *ast.IfStmt:
			if x.Init != nil {
				scanStmt(x.Init, inBranch)
			}
			if isEarlyReturnBranch(x) {
				if v := a.nilCheckEarlyReturnVar(x); v != nil {
					nonNilVars[v] = true
				}
				return
			}
			if x.Body != nil {
				for _, st := range x.Body.List {
					scanStmt(st, true)
				}
			}
			if x.Else != nil {
				scanStmt(x.Else, true)
			}
		case *ast.ExprStmt:
			a.markContainerMutated(x.X, assigns)
		case *ast.ReturnStmt:
		case *ast.BlockStmt:
			for _, st := range x.List {
				scanStmt(st, inBranch)
			}
		case *ast.ForStmt:
			if x.Body != nil {
				for _, st := range x.Body.List {
					scanStmt(st, true)
				}
			}
		case *ast.RangeStmt:
			if x.Body != nil {
				for _, st := range x.Body.List {
					scanStmt(st, true)
				}
			}
		case *ast.SwitchStmt:
			if x.Body != nil {
				for _, st := range x.Body.List {
					scanStmt(st, true)
				}
			}
		case *ast.TypeSwitchStmt:
			if x.Body != nil {
				for _, st := range x.Body.List {
					scanStmt(st, true)
				}
			}
		case *ast.SelectStmt:
			if x.Body != nil {
				for _, st := range x.Body.List {
					scanStmt(st, true)
				}
			}
		}
	}

	for _, st := range body.List {
		scanStmt(st, false)
	}

	// Second pass: trace straight-line Application construction, Use, Group, Handle, Build, and outer wrappers.
	processStmt := func(st ast.Stmt) {
		switch x := st.(type) {
		case *ast.AssignStmt:
			a.processAssign(file, x, assigns, nonNilVars, apps, handlerToApp, handlerOuter, handlerUnknown, &nextID)
		case *ast.DeclStmt:
			a.processDecl(file, x, assigns, nonNilVars, apps, handlerToApp, handlerOuter, handlerUnknown, &nextID)
		case *ast.IfStmt:
			if x.Init != nil {
				switch init := x.Init.(type) {
				case *ast.AssignStmt:
					a.processAssign(file, init, assigns, nonNilVars, apps, handlerToApp, handlerOuter, handlerUnknown, &nextID)
				case *ast.ExprStmt:
					a.processCall(file, init.X, assigns, nonNilVars, apps)
				}
			}
			if !isEarlyReturnBranch(x) {
				// Any Application mutated inside a non-early-return branch becomes uncertain.
				a.markEscapedInStmt(x.Body, apps)
				a.markEscapedInStmt(x.Else, apps)
			}
		case *ast.ExprStmt:
			a.processCall(file, x.X, assigns, nonNilVars, apps)
		case *ast.ReturnStmt:
			for _, res := range x.Results {
				if v := a.varOf(res); v != nil {
					if node, ok := apps[v]; ok {
						node.root.escaped = true
						continue
					}
				}
				if call, ok := res.(*ast.CallExpr); ok {
					if a.methodReceiver(call, "transport/http", "Application", "Build") != nil ||
						a.methodReceiver(call, "transport/http", "Application", "BuildAround") != nil {
						a.processCall(file, call, assigns, nonNilVars, apps)
						continue
					}
					if len(call.Args) >= 1 {
						if innerVar := a.varOf(call.Args[len(call.Args)-1]); innerVar != nil {
							if _, isBuilt := handlerToApp[innerVar]; isBuilt {
								if innerCall, ok := call.Fun.(*ast.CallExpr); ok {
									entry := a.classifyMiddleware(file, innerCall, assigns, nonNilVars)
									if entry.kind == mwClient || entry.kind == mwPropagationRequired {
										handlerOuter[innerVar] = append([]mwEntry{entry}, handlerOuter[innerVar]...)
									} else {
										handlerUnknown[innerVar] = true
									}
								} else {
									handlerUnknown[innerVar] = true
								}
							}
						}
					}
				}
				a.checkEscapeInExpr(res, apps)
			}
		case *ast.ForStmt:
			a.markEscapedInStmt(x.Body, apps)
		case *ast.RangeStmt:
			a.markEscapedInStmt(x.Body, apps)
		case *ast.SwitchStmt:
			a.markEscapedInStmt(x.Body, apps)
		case *ast.TypeSwitchStmt:
			a.markEscapedInStmt(x.Body, apps)
		case *ast.SelectStmt:
			a.markEscapedInStmt(x.Body, apps)
		}
	}
	for _, st := range body.List {
		processStmt(st)
	}

	// Mark Application parameters passed from callers as escaped (caller context unknown).
	if params != nil {
		for _, field := range params.List {
			for _, name := range field.Names {
				if v, ok := a.info.Defs[name].(*types.Var); ok {
					if node, ok := apps[v]; ok {
						node.root.escaped = true
					}
				}
			}
		}
	}

	// Build unique set of roots to check.
	checkedRoots := map[*appNode]bool{}
	for hv, node := range handlerToApp {
		if node.root.escaped || handlerUnknown[hv] {
			checkedRoots[node.root] = true
			continue
		}
		if checkedRoots[node.root] {
			continue
		}
		checkedRoots[node.root] = true
		outer := handlerOuter[hv]
		a.checkAppRoot(file, funcName, node.root, outer)
	}
	for _, node := range apps {
		if node.root.escaped || !node.root.built || checkedRoots[node.root] {
			continue
		}
		checkedRoots[node.root] = true
		a.checkAppRoot(file, funcName, node.root, nil)
	}
}

func (a *mwAnalyzer) processAssign(
	file string,
	stmt *ast.AssignStmt,
	assigns map[*types.Var]*singleAssign,
	nonNilVars map[*types.Var]bool,
	apps map[*types.Var]*appNode,
	handlerToApp map[*types.Var]*appNode,
	handlerOuter map[*types.Var][]mwEntry,
	handlerUnknown map[*types.Var]bool,
	nextID *int,
) {
	if len(stmt.Rhs) == 1 {
		rhs := stmt.Rhs[0]
		if call, ok := rhs.(*ast.CallExpr); ok {
			if a.isOfficialFunc(call.Fun, "transport/http", "NewApplication") ||
				a.isOfficialFunc(call.Fun, "transport/http", "NewApplicationWithRuntime") {
				if v := a.varOf(stmt.Lhs[0]); v != nil {
					*nextID++
					node := &appNode{id: *nextID, label: v.Name()}
					node.root = node
					apps[v] = node
				}
				return
			}
			if recv := a.methodReceiver(call, "transport/http", "Application", "Group"); recv != nil {
				if parent := apps[a.varOf(recv)]; parent != nil {
					if v := a.varOf(stmt.Lhs[0]); v != nil {
						*nextID++
						child := &appNode{id: *nextID, root: parent.root, parent: parent, label: v.Name()}
						apps[v] = child
					}
				}
				return
			}
			if recv := a.methodReceiver(call, "transport/http", "Application", "Build"); recv != nil {
				if node := apps[a.varOf(recv)]; node != nil {
					node.root.built = true
					if hv := a.varOf(stmt.Lhs[0]); hv != nil {
						handlerToApp[hv] = node
					}
				}
				return
			}
			if recv := a.methodReceiver(call, "transport/http", "Application", "BuildAround"); recv != nil {
				if node := apps[a.varOf(recv)]; node != nil {
					node.root.built = true
					if hv := a.varOf(stmt.Lhs[0]); hv != nil {
						handlerToApp[hv] = node
					}
				}
				return
			}
			// Check if an already-built handler is wrapped by a known producer or unknown wrapper.
			if len(call.Args) >= 1 {
				if innerVar := a.varOf(call.Args[len(call.Args)-1]); innerVar != nil {
					if _, isBuilt := handlerToApp[innerVar]; isBuilt {
						if innerCall, ok := call.Fun.(*ast.CallExpr); ok {
							entry := a.classifyMiddleware(file, innerCall, assigns, nonNilVars)
							if outVar := a.varOf(stmt.Lhs[0]); outVar != nil {
								if entry.kind == mwClient || entry.kind == mwPropagationRequired {
									handlerToApp[outVar] = handlerToApp[innerVar]
									handlerOuter[outVar] = append([]mwEntry{entry}, handlerOuter[innerVar]...)
								} else {
									handlerUnknown[innerVar] = true
									handlerUnknown[outVar] = true
								}
							}
						} else {
							handlerUnknown[innerVar] = true
						}
					}
				}
			}
			a.processCall(file, call, assigns, nonNilVars, apps)
		} else {
			a.checkEscapeInExpr(rhs, apps)
		}
		return
	}
	for i := 0; i < len(stmt.Lhs) && i < len(stmt.Rhs); i++ {
		if call, ok := stmt.Rhs[i].(*ast.CallExpr); ok {
			if a.isOfficialFunc(call.Fun, "transport/http", "NewApplication") ||
				a.isOfficialFunc(call.Fun, "transport/http", "NewApplicationWithRuntime") {
				if v := a.varOf(stmt.Lhs[i]); v != nil {
					*nextID++
					node := &appNode{id: *nextID, label: v.Name()}
					node.root = node
					apps[v] = node
				}
				continue
			}
			a.processCall(file, call, assigns, nonNilVars, apps)
		}
	}
}

func (a *mwAnalyzer) processDecl(
	file string,
	decl *ast.DeclStmt,
	assigns map[*types.Var]*singleAssign,
	nonNilVars map[*types.Var]bool,
	apps map[*types.Var]*appNode,
	handlerToApp map[*types.Var]*appNode,
	handlerOuter map[*types.Var][]mwEntry,
	handlerUnknown map[*types.Var]bool,
	nextID *int,
) {
	gd, ok := decl.Decl.(*ast.GenDecl)
	if !ok || gd.Tok != token.VAR {
		return
	}
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, rhs := range vs.Values {
			if i >= len(vs.Names) {
				break
			}
			lhs := ast.Expr(vs.Names[i])
			a.processAssign(file, &ast.AssignStmt{
				Lhs: []ast.Expr{lhs},
				Rhs: []ast.Expr{rhs},
			}, assigns, nonNilVars, apps, handlerToApp, handlerOuter, handlerUnknown, nextID)
		}
	}
}

func (a *mwAnalyzer) processCall(file string, expr ast.Expr, assigns map[*types.Var]*singleAssign, nonNilVars map[*types.Var]bool, apps map[*types.Var]*appNode) {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return
	}
	if recv := a.methodReceiver(call, "transport/http", "Application", "Use"); recv != nil {
		if node := apps[a.varOf(recv)]; node != nil && len(call.Args) == 1 {
			entry := a.classifyMiddleware(file, call.Args[0], assigns, nonNilVars)
			if entry.kind == mwNone {
				entry = mwEntry{kind: mwNone, file: file, line: a.fset.Position(call.Pos()).Line}
			}
			node.uses = append(node.uses, entry)
		}
		return
	}
	if recv := a.methodReceiver(call, "transport/http", "Application", "Handle"); recv != nil {
		if node := apps[a.varOf(recv)]; node != nil && len(call.Args) >= 2 {
			pattern := "<route>"
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				pattern = strings.Trim(lit.Value, `"`)
			}
			local := make([]mwEntry, 0, len(call.Args)-2)
			for _, arg := range call.Args[2:] {
				local = append(local, a.classifyMiddleware(file, arg, assigns, nonNilVars))
			}
			node.root.routes = append(node.root.routes, mwRoute{
				pattern: pattern,
				group:   node,
				local:   local,
			})
		}
		return
	}
	if recv := a.methodReceiver(call, "transport/http", "Application", "Build"); recv != nil {
		if node := apps[a.varOf(recv)]; node != nil {
			node.root.built = true
		}
		return
	}
	if recv := a.methodReceiver(call, "transport/http", "Application", "BuildAround"); recv != nil {
		if node := apps[a.varOf(recv)]; node != nil {
			node.root.built = true
		}
		return
	}
	a.checkEscapeInExpr(call, apps)
}

func (a *mwAnalyzer) checkAppRoot(file, funcName string, root *appNode, outer []mwEntry) {
	if len(root.routes) == 0 {
		chain := append([]mwEntry{}, outer...)
		chain = append(chain, root.uses...)
		a.checkChain(fmt.Sprintf("%s (%s)", funcName, root.label), chain)
		return
	}
	for _, r := range root.routes {
		var chain []mwEntry
		chain = append(chain, outer...)
		var groups []*appNode
		for g := r.group; g != nil; g = g.parent {
			groups = append(groups, g)
		}
		for i := len(groups) - 1; i >= 0; i-- {
			chain = append(chain, groups[i].uses...)
		}
		chain = append(chain, r.local...)
		a.checkChain(fmt.Sprintf("%s (%s)", funcName, r.pattern), chain)
	}
}

func (a *mwAnalyzer) checkChain(chainLabel string, chain []mwEntry) {
	checkPair := func(rule string, consumer, producer mwKind, missing, impact string) {
		firstProducer := -1
		for i, e := range chain {
			if e.kind == producer {
				firstProducer = i
				break
			}
		}
		if firstProducer < 0 {
			return
		}
		for i := 0; i < firstProducer; i++ {
			c := chain[i]
			if c.kind != consumer {
				continue
			}
			p := chain[firstProducer]
			a.warnings = append(a.warnings, MiddlewareWarning{
				Rule:         rule,
				ConsumerFile: c.file,
				ConsumerLine: c.line,
				ProducerFile: p.file,
				ProducerLine: p.line,
				Chain:        chainLabel,
				MissingData:  missing,
				Impact:       impact,
			})
		}
	}
	checkPair(
		RuleMiddlewareRateLimitBeforeClient,
		mwRateLimitIP,
		mwClient,
		"transport/http.ClientInfo",
		"限流讀取 ClientInfo 時尚無來源 IP，該 IP 規則會略過，其他有效規則仍可執行。",
	)
	checkPair(
		RuleMiddlewareFeatureBeforePropagation,
		mwFeature,
		mwPropagationRequired,
		"security/scope.Binding",
		"功能檢查在取得 Scope 前已拒絕，請確認內部入口的信任邊界與順序。這項建議不適用公開端點。",
	)
}

func (a *mwAnalyzer) classifyMiddleware(file string, origExpr ast.Expr, assigns map[*types.Var]*singleAssign, nonNilVars map[*types.Var]bool) mwEntry {
	line := a.fset.Position(origExpr.Pos()).Line
	expr := a.resolveSingleExpr(origExpr, assigns)
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return mwEntry{}
	}
	switch {
	case a.isOfficialFunc(call.Fun, "transport/http", "ClientMiddleware"):
		if len(call.Args) == 1 && !a.isNilExpr(call.Args[0]) {
			return mwEntry{kind: mwClient, file: file, line: line}
		}
	case a.isOfficialFunc(call.Fun, "platform/ratelimit", "Middleware"):
		if len(call.Args) >= 1 && a.engineHasStaticIPRule(call.Args[0], assigns) {
			return mwEntry{kind: mwRateLimitIP, file: file, line: line}
		}
	case a.isOfficialFunc(call.Fun, "platform/features", "RequireFeatureMiddleware"):
		if len(call.Args) >= 1 && a.isProvablyNonNilEvaluator(call.Args[0], assigns, nonNilVars) {
			return mwEntry{kind: mwFeature, file: file, line: line}
		}
	case a.isOfficialFunc(call.Fun, "transport/http/propagation", "Middleware"):
		if len(call.Args) == 1 && a.isRequiredPropagationConfig(call.Args[0], assigns) {
			return mwEntry{kind: mwPropagationRequired, file: file, line: line}
		}
	}
	return mwEntry{}
}

func (a *mwAnalyzer) engineHasStaticIPRule(expr ast.Expr, assigns map[*types.Var]*singleAssign) bool {
	expr = a.resolveSingleExpr(expr, assigns)
	call, ok := expr.(*ast.CallExpr)
	if !ok || !a.isOfficialFunc(call.Fun, "platform/ratelimit", "NewEngine") || len(call.Args) < 2 {
		return false
	}
	rulesExpr := a.resolveSingleExpr(call.Args[1], assigns)
	comp, ok := rulesExpr.(*ast.CompositeLit)
	if !ok {
		return false
	}
	for _, elt := range comp.Elts {
		elt = a.resolveSingleExpr(elt, assigns)
		ruleLit, ok := elt.(*ast.CompositeLit)
		if !ok || !a.isOfficialType(a.info.TypeOf(ruleLit), "platform/ratelimit", "Rule") {
			continue
		}
		for _, field := range ruleLit.Elts {
			kv, ok := field.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok || key.Name != "Dimension" {
				continue
			}
			if a.isOfficialConstOrVar(kv.Value, "platform/ratelimit", "DimensionIP") {
				return true
			}
		}
	}
	return false
}

func (a *mwAnalyzer) isProvablyNonNilEvaluator(expr ast.Expr, assigns map[*types.Var]*singleAssign, nonNilVars map[*types.Var]bool) bool {
	if v := a.varOf(expr); v != nil && nonNilVars[v] {
		return true
	}
	resolved := a.resolveSingleExpr(expr, assigns)
	call, ok := resolved.(*ast.CallExpr)
	if !ok || !a.isOfficialFunc(call.Fun, "platform/features", "NewPlanEvaluator") || len(call.Args) < 2 {
		return false
	}
	return !a.isNilExpr(call.Args[0]) && !a.isNilExpr(call.Args[1])
}

func (a *mwAnalyzer) isRequiredPropagationConfig(expr ast.Expr, assigns map[*types.Var]*singleAssign) bool {
	resolved := a.resolveSingleExpr(expr, assigns)
	lit, ok := resolved.(*ast.CompositeLit)
	if !ok || !a.isOfficialType(a.info.TypeOf(lit), "transport/http/propagation", "MiddlewareConfig") {
		return false
	}
	hasSigner := false
	hasScope := false
	allowMissing := false
	requireHeader := false
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			return false
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			return false
		}
		switch key.Name {
		case "Signer":
			if !a.isNilExpr(kv.Value) {
				hasSigner = true
			}
		case "ScopeResolver":
			if !a.isNilExpr(kv.Value) {
				hasScope = true
			}
		case "AllowMissingHeader":
			b, ok := a.boolConst(kv.Value)
			if !ok {
				return false
			}
			allowMissing = b
		case "RequireHeader":
			b, ok := a.boolConst(kv.Value)
			if !ok {
				return false
			}
			requireHeader = b
		}
	}
	return hasSigner && hasScope && (!allowMissing || requireHeader)
}

func (a *mwAnalyzer) resolveSingleExpr(expr ast.Expr, assigns map[*types.Var]*singleAssign) ast.Expr {
	seen := map[*types.Var]bool{}
	cur := expr
	for {
		if p, ok := cur.(*ast.ParenExpr); ok {
			cur = p.X
			continue
		}
		v := a.varOf(cur)
		if v == nil || seen[v] {
			return cur
		}
		sa, ok := assigns[v]
		if !ok || sa.count != 1 || sa.mutated || sa.expr == nil {
			return cur
		}
		seen[v] = true
		cur = sa.expr
	}
}

func (a *mwAnalyzer) varOf(expr ast.Expr) *types.Var {
	id, ok := expr.(*ast.Ident)
	if !ok {
		return nil
	}
	if obj, ok := a.info.Uses[id].(*types.Var); ok {
		return obj
	}
	if obj, ok := a.info.Defs[id].(*types.Var); ok {
		return obj
	}
	return nil
}

func (a *mwAnalyzer) isNilExpr(expr ast.Expr) bool {
	tv, ok := a.info.Types[expr]
	return ok && tv.IsNil()
}

func (a *mwAnalyzer) boolConst(expr ast.Expr) (bool, bool) {
	tv, ok := a.info.Types[expr]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.Bool {
		return false, false
	}
	return constant.BoolVal(tv.Value), true
}

func (a *mwAnalyzer) isOfficialFunc(fun ast.Expr, suffix, name string) bool {
	switch f := fun.(type) {
	case *ast.SelectorExpr:
		obj, ok := a.info.Uses[f.Sel].(*types.Func)
		if !ok || obj.Pkg() == nil || obj.Name() != name {
			return false
		}
		return matchOfficialSuffix(obj.Pkg().Path(), a.modulePath, suffix)
	case *ast.Ident:
		obj, ok := a.info.Uses[f].(*types.Func)
		if !ok || obj.Pkg() == nil || obj.Name() != name {
			return false
		}
		return matchOfficialSuffix(obj.Pkg().Path(), a.modulePath, suffix)
	}
	return false
}

func (a *mwAnalyzer) isOfficialConstOrVar(expr ast.Expr, suffix, name string) bool {
	switch x := expr.(type) {
	case *ast.SelectorExpr:
		obj := a.info.Uses[x.Sel]
		if obj == nil || obj.Pkg() == nil || obj.Name() != name {
			return false
		}
		return matchOfficialSuffix(obj.Pkg().Path(), a.modulePath, suffix)
	case *ast.Ident:
		obj := a.info.Uses[x]
		if obj == nil || obj.Pkg() == nil || obj.Name() != name {
			return false
		}
		return matchOfficialSuffix(obj.Pkg().Path(), a.modulePath, suffix)
	}
	return false
}

func (a *mwAnalyzer) isOfficialType(t types.Type, suffix, name string) bool {
	if t == nil {
		return false
	}
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Pkg() == nil || named.Obj().Name() != name {
		return false
	}
	return matchOfficialSuffix(named.Obj().Pkg().Path(), a.modulePath, suffix)
}

func (a *mwAnalyzer) methodReceiver(call *ast.CallExpr, suffix, typeName, methodName string) ast.Expr {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != methodName {
		return nil
	}
	selection := a.info.Selections[sel]
	if selection == nil || selection.Kind() != types.MethodVal {
		return nil
	}
	if !a.isOfficialType(selection.Recv(), suffix, typeName) {
		return nil
	}
	return sel.X
}

func (a *mwAnalyzer) checkEscapeInExpr(expr ast.Expr, apps map[*types.Var]*appNode) {
	if expr == nil || len(apps) == 0 {
		return
	}
	ast.Inspect(expr, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			// Calling a method directly on an Application does not escape the receiver.
			for _, arg := range x.Args {
				if v := a.varOf(arg); v != nil {
					if node, ok := apps[v]; ok {
						node.root.escaped = true
					}
				}
			}
		case *ast.CompositeLit:
			for _, elt := range x.Elts {
				if kv, ok := elt.(*ast.KeyValueExpr); ok {
					elt = kv.Value
				}
				if v := a.varOf(elt); v != nil {
					if node, ok := apps[v]; ok {
						node.root.escaped = true
					}
				}
			}
		}
		return true
	})
}

func (a *mwAnalyzer) markEscapedInStmt(s ast.Stmt, apps map[*types.Var]*appNode) {
	if s == nil || len(apps) == 0 {
		return
	}
	ast.Inspect(s, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			if v, ok := a.info.Uses[id].(*types.Var); ok {
				if node, ok := apps[v]; ok {
					node.root.escaped = true
				}
			}
		}
		return true
	})
}

func (a *mwAnalyzer) markContainerMutated(expr ast.Expr, assigns map[*types.Var]*singleAssign) {
	switch x := expr.(type) {
	case *ast.IndexExpr:
		if v := a.varOf(x.X); v != nil {
			if sa, ok := assigns[v]; ok {
				sa.mutated = true
			}
		}
	case *ast.SelectorExpr:
		if v := a.varOf(x.X); v != nil {
			if sa, ok := assigns[v]; ok {
				sa.mutated = true
			}
		}
	}
}

func (a *mwAnalyzer) markSliceAppendMutation(lhs, rhs ast.Expr, assigns map[*types.Var]*singleAssign) {
	call, ok := rhs.(*ast.CallExpr)
	if !ok {
		return
	}
	id, ok := call.Fun.(*ast.Ident)
	if !ok || id.Name != "append" || len(call.Args) == 0 {
		return
	}
	if v := a.varOf(call.Args[0]); v != nil {
		if sa, ok := assigns[v]; ok {
			sa.mutated = true
		}
	}
	if lv := a.varOf(lhs); lv != nil {
		if sa, ok := assigns[lv]; ok {
			sa.mutated = true
		}
	}
}

func isEarlyReturnBranch(stmt *ast.IfStmt) bool {
	if stmt.Else != nil || stmt.Body == nil || len(stmt.Body.List) == 0 {
		return false
	}
	_, ok := stmt.Body.List[len(stmt.Body.List)-1].(*ast.ReturnStmt)
	return ok
}

func (a *mwAnalyzer) nilCheckEarlyReturnVar(stmt *ast.IfStmt) *types.Var {
	bin, ok := stmt.Cond.(*ast.BinaryExpr)
	if !ok || bin.Op != token.EQL {
		return nil
	}
	if a.isNilExpr(bin.Y) {
		return a.varOf(bin.X)
	}
	if a.isNilExpr(bin.X) {
		return a.varOf(bin.Y)
	}
	return nil
}
