package archguard

import (
	"fmt"
	"go/ast"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

func isModulePackageImport(impPath string) bool {
	return impPath == "github.com/pangolin-framework/pangolin/kernel/module" ||
		strings.HasSuffix(impPath, "/kernel/module")
}

func isDIPackageImport(impPath string) bool {
	return impPath == "github.com/pangolin-framework/pangolin/kernel/di" ||
		strings.HasSuffix(impPath, "/kernel/di")
}

type discoveredModule struct {
	root              string // e.g. "modules"
	name              string // e.g. "orders"
	relDir            string // e.g. "modules/orders"
	sampleFile        string
	hasMeta           bool
	metaFile          string
	metaLine          int
	metaType          string          // primary module type name (e.g. "Module")
	metaTypes         map[string]bool // all types implementing ModuleMetadata / embedding module.Base
	constructors      map[string]bool // exported constructor functions returning a metaType
	allowUnregistered bool            // //archguard:allow-unregistered-module reason=...
}

type moduleMetaMatch struct {
	line              int
	typeName          string
	allowUnregistered bool
}

func checkModuleContracts(
	fset *token.FileSet,
	byDir map[string][]parsedFile,
	dirOrder []string,
	modulePath string,
	modRoots []string,
	out *[]Violation,
) {
	cleanRoots := make([]string, 0, len(modRoots))
	for _, r := range modRoots {
		trimmed := strings.Trim(filepath.ToSlash(strings.TrimSpace(r)), "/")
		if trimmed != "" {
			cleanRoots = append(cleanRoots, trimmed)
		}
	}
	if len(cleanRoots) == 0 {
		return
	}

	modOrder := make([]string, 0)
	mods := map[string]*discoveredModule{}

	// Pass 1: discover all modules, collect metaTypes, constructors, and check private port exports across ALL module directories.
	for _, dirKey := range dirOrder {
		root, name, ok := matchModuleDir(dirKey, cleanRoots)
		if !ok {
			continue
		}
		relDir := root + "/" + name
		dm, exists := mods[relDir]
		if !exists {
			sample := relDir
			if len(byDir[dirKey]) > 0 {
				sample = byDir[dirKey][0].relSlash
			}
			dm = &discoveredModule{
				root:         root,
				name:         name,
				relDir:       relDir,
				sampleFile:   sample,
				metaTypes:    map[string]bool{},
				constructors: map[string]bool{},
			}
			mods[relDir] = dm
			modOrder = append(modOrder, relDir)
		}
		if dirKey == relDir {
			for _, pf := range byDir[dirKey] {
				for _, m := range findModuleMetadataEntries(fset, pf) {
					if !dm.hasMeta {
						dm.hasMeta = true
						dm.metaFile = pf.relSlash
						dm.metaLine = m.line
						dm.metaType = m.typeName
					}
					dm.metaTypes[m.typeName] = true
					if m.allowUnregistered {
						dm.allowUnregistered = true
					}
				}
			}
			collectModuleConstructors(byDir[dirKey], dm)
		}
		pkgTokenVars := collectPackageExportTokenVars(byDir[dirKey])
		pkgExportRecvs := collectPackageExportRecvs(byDir[dirKey])
		for _, pf := range byDir[dirKey] {
			checkModulePrivatePortExports(fset, pf, name, relDir, modulePath, pkgTokenVars, pkgExportRecvs, out)
		}
	}

	// Pass 2: build reachability graph from non-module entrypoints (main, cmd/, registry, etc.)
	// and enforce MODULE_PRIVATE_IMPORT across module boundaries.
	entryRoots := map[string]bool{}
	modEdges := map[string]map[string]bool{}
	for _, dirKey := range dirOrder {
		for _, pf := range byDir[dirKey] {
			srcRoot, srcMod, srcInMod := matchModuleDir(dirKey, cleanRoots)
			srcRelDir := ""
			if srcInMod {
				srcRelDir = srcRoot + "/" + srcMod
			}

			// 1. Detect module.Of[alias.Type]() / root instantiation / constructors referencing another module.
			wired := collectWiredModules(pf, srcRelDir, modulePath, mods)
			for tgt := range wired {
				if !srcInMod {
					entryRoots[tgt] = true
				} else if srcRelDir != tgt {
					if modEdges[srcRelDir] == nil {
						modEdges[srcRelDir] = map[string]bool{}
					}
					modEdges[srcRelDir][tgt] = true
				}
			}

			// 2. Enforce MODULE_PRIVATE_IMPORT across module boundaries.
			for _, spec := range pf.file.Imports {
				imp, err := strconv.Unquote(spec.Path.Value)
				if err != nil || imp == "" {
					continue
				}
				tgtRelDir, subpkg, ok := resolveImportedModule(imp, modulePath, cleanRoots)
				if !ok || subpkg == "" {
					continue
				}
				// Importing own subpackages inside the same module is allowed.
				if srcRelDir == tgtRelDir {
					continue
				}
				// Public contracts subpackage is explicitly allowed for cross-module use.
				if subpkg == "contracts" || strings.HasPrefix(subpkg, "contracts/") {
					continue
				}
				line := fset.Position(spec.Pos()).Line
				// Sibling modules may never import another module's internal/domain/application/infrastructure packages.
				if srcInMod {
					*out = append(*out, Violation{
						Rule:        "MODULE_PRIVATE_IMPORT",
						File:        pf.relSlash,
						Line:        line,
						Message:     fmt.Sprintf("module %q imports private subpackage %q of module %q", srcRelDir, imp, tgtRelDir),
						Remediation: fmt.Sprintf("depend on %q via DependsOn() + module.Of[...] and import only %q/contracts or exported service interfaces", tgtRelDir, tgtRelDir),
					})
					continue
				}
				// Even outside modules/ (e.g. internal/app or cmd), never directly import a module's persistence/infrastructure adapter.
				firstSub := strings.SplitN(subpkg, "/", 2)[0]
				if firstSub == "infrastructure" || firstSub == "database" || firstSub == "internal" {
					*out = append(*out, Violation{
						Rule:        "MODULE_PRIVATE_IMPORT",
						File:        pf.relSlash,
						Line:        line,
						Message:     fmt.Sprintf("external package imports private persistence/internal subpackage %q of module %q", imp, tgtRelDir),
						Remediation: fmt.Sprintf("wire adapters inside %s/module.go (Configure) and resolve only exported services through DI", tgtRelDir),
					})
				}
			}
		}
	}

	// Compute reachability via BFS from non-module entrypoints (and explicitly optional allow-unregistered roots).
	// Dead cycles between modules (deadA <-> deadB) with no entrypoint root remain unreachable!
	registered := map[string]bool{}
	queue := make([]string, 0, len(entryRoots))
	for relDir := range entryRoots {
		if !registered[relDir] {
			registered[relDir] = true
			queue = append(queue, relDir)
		}
	}
	for _, relDir := range modOrder {
		if mods[relDir].allowUnregistered && !registered[relDir] {
			registered[relDir] = true
			queue = append(queue, relDir)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for next := range modEdges[cur] {
			if !registered[next] {
				registered[next] = true
				queue = append(queue, next)
			}
		}
	}

	// Emit MODULE_CONTRACT_MISSING or MODULE_UNREGISTERED in deterministic order.
	for _, relDir := range modOrder {
		dm := mods[relDir]
		if !dm.hasMeta {
			*out = append(*out, Violation{
				Rule:        "MODULE_CONTRACT_MISSING",
				File:        dm.sampleFile,
				Line:        1,
				Message:     fmt.Sprintf("directory %q contains Go code but defines no type implementing ModuleMetadata() module.Metadata or embedding module.Base", dm.relDir),
				Remediation: fmt.Sprintf("run 'pangolin module add %s --preset service' or define type Module struct{ module.Base } in %s/module.go implementing DependsOn() []module.Ref and Configure(b module.RootBuilder) error", dm.name, dm.relDir),
			})
			continue
		}
		if !registered[relDir] && !dm.allowUnregistered {
			*out = append(*out, Violation{
				Rule:        "MODULE_UNREGISTERED",
				File:        dm.metaFile,
				Line:        dm.metaLine,
				Message:     fmt.Sprintf("module %q defines ModuleMetadata() but is not reachable via module.Of[...] or root instantiation (&%s.%s{}) from any non-module entrypoint", dm.relDir, dm.name, dm.metaType),
				Remediation: fmt.Sprintf("add module.Of[%s.%s]() to modules/registry.go (UserRoot.DependsOn) or a root module DependsOn(); for intentionally optional/conditional modules annotate ModuleMetadata/struct with //archguard:allow-unregistered-module reason=...", dm.name, dm.metaType),
			})
		}
	}
}

func matchModuleDir(dirKey string, cleanRoots []string) (root, name string, ok bool) {
	for _, r := range cleanRoots {
		prefix := r + "/"
		if !strings.HasPrefix(dirKey, prefix) {
			continue
		}
		rest := strings.TrimPrefix(dirKey, prefix)
		if rest == "" {
			continue
		}
		seg := strings.SplitN(rest, "/", 2)[0]
		if seg == "" || seg == "." {
			continue
		}
		return r, seg, true
	}
	return "", "", false
}

func resolveImportedModule(imp, modulePath string, cleanRoots []string) (relDir, subpkg string, ok bool) {
	trimmed := imp
	if modulePath != "" {
		if !strings.HasPrefix(imp, modulePath+"/") {
			return "", "", false
		}
		trimmed = strings.TrimPrefix(imp, modulePath+"/")
	}
	for _, r := range cleanRoots {
		prefix := r + "/"
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		rest := strings.TrimPrefix(trimmed, prefix)
		parts := strings.SplitN(rest, "/", 2)
		if parts[0] == "" {
			continue
		}
		sub := ""
		if len(parts) == 2 {
			sub = parts[1]
		}
		return r + "/" + parts[0], sub, true
	}
	return "", "", false
}

func findModuleMetadataEntries(fset *token.FileSet, pf parsedFile) []moduleMetaMatch {
	var matches []moduleMetaMatch
	for _, decl := range pf.file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil || len(d.Recv.List) == 0 || d.Name == nil || d.Name.Name != "ModuleMetadata" {
				continue
			}
			if d.Type == nil || d.Type.Results == nil || len(d.Type.Results.List) != 1 {
				continue
			}
			if d.Type.Params != nil && len(d.Type.Params.List) != 0 {
				continue
			}
			matched := false
			switch rt := d.Type.Results.List[0].Type.(type) {
			case *ast.SelectorExpr:
				matched = rt.Sel != nil && rt.Sel.Name == "Metadata"
			case *ast.Ident:
				matched = rt.Name == "Metadata"
			}
			if !matched {
				continue
			}
			recv := d.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			typeName := "Module"
			if ident, ok := recv.(*ast.Ident); ok {
				typeName = ident.Name
			}
			line := fset.Position(d.Pos()).Line
			matches = append(matches, moduleMetaMatch{
				line:              line,
				typeName:          typeName,
				allowUnregistered: hasDirectiveNearLine(fset, pf.file.Comments, line, "archguard:allow-unregistered-module"),
			})

		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Name == nil {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok || st.Fields == nil {
					continue
				}
				for _, field := range st.Fields.List {
					if len(field.Names) != 0 {
						continue // only embedded (anonymous) fields promote ModuleMetadata()
					}
					ft := field.Type
					if star, ok := ft.(*ast.StarExpr); ok {
						ft = star.X
					}
					sel, ok := ft.(*ast.SelectorExpr)
					if !ok || sel.Sel == nil || sel.Sel.Name != "Base" {
						continue
					}
					pkgIdent, ok := sel.X.(*ast.Ident)
					if !ok || !isModulePackageImport(pf.imports[pkgIdent.Name]) {
						continue
					}
					tsLine := fset.Position(ts.Pos()).Line
					fieldLine := fset.Position(field.Pos()).Line
					matches = append(matches, moduleMetaMatch{
						line:     tsLine,
						typeName: ts.Name.Name,
						allowUnregistered: hasDirectiveNearLine(fset, pf.file.Comments, tsLine, "archguard:allow-unregistered-module") ||
							hasDirectiveNearLine(fset, pf.file.Comments, fieldLine, "archguard:allow-unregistered-module"),
					})
					break
				}
			}
		}
	}
	return matches
}

func collectModuleConstructors(files []parsedFile, dm *discoveredModule) {
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name == nil || !ast.IsExported(fn.Name.Name) {
				continue
			}
			if fn.Type == nil || fn.Type.Results == nil || len(fn.Type.Results.List) == 0 {
				continue
			}
			ret := fn.Type.Results.List[0].Type
			if star, ok := ret.(*ast.StarExpr); ok {
				ret = star.X
			}
			switch rt := ret.(type) {
			case *ast.Ident:
				if dm.metaTypes[rt.Name] {
					dm.constructors[fn.Name.Name] = true
				} else if rt.Name == "any" && (fn.Name.Name == "New" || dm.metaTypes[strings.TrimPrefix(fn.Name.Name, "New")]) {
					dm.constructors[fn.Name.Name] = true
				}
			case *ast.SelectorExpr:
				if pkgIdent, ok := rt.X.(*ast.Ident); ok && isModulePackageImport(pf.imports[pkgIdent.Name]) {
					if rt.Sel != nil && (rt.Sel.Name == "Module" || rt.Sel.Name == "MetadataProvider") {
						dm.constructors[fn.Name.Name] = true
					}
				}
			}
		}
	}
}

func exprModuleRef(expr ast.Expr, aliasToMod map[string]string, mods map[string]*discoveredModule, varToMod map[string]string) string {
	if expr == nil {
		return ""
	}
	switch e := expr.(type) {
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return exprModuleRef(e.X, aliasToMod, mods, varToMod)
		}
	case *ast.ParenExpr:
		return exprModuleRef(e.X, aliasToMod, mods, varToMod)
	case *ast.Ident:
		return varToMod[e.Name]
	case *ast.CompositeLit:
		if s, ok := e.Type.(*ast.SelectorExpr); ok {
			if ident, ok := s.X.(*ast.Ident); ok {
				if relDir, found := aliasToMod[ident.Name]; found && mods[relDir].metaTypes[s.Sel.Name] {
					return relDir
				}
			}
		}
	case *ast.SelectorExpr:
		if ident, ok := e.X.(*ast.Ident); ok {
			if relDir, found := aliasToMod[ident.Name]; found && mods[relDir].constructors[e.Sel.Name] {
				return relDir
			}
		}
	case *ast.CallExpr:
		if ident, ok := e.Fun.(*ast.Ident); ok {
			if ident.Name == "new" && len(e.Args) == 1 {
				if s, ok := e.Args[0].(*ast.SelectorExpr); ok {
					if pkgIdent, ok := s.X.(*ast.Ident); ok {
						if relDir, found := aliasToMod[pkgIdent.Name]; found && mods[relDir].metaTypes[s.Sel.Name] {
							return relDir
						}
					}
				}
			}
			if relDir, ok := varToMod[ident.Name]; ok {
				return relDir
			}
		}
		if s, ok := e.Fun.(*ast.SelectorExpr); ok {
			if pkgIdent, ok := s.X.(*ast.Ident); ok {
				if relDir, found := aliasToMod[pkgIdent.Name]; found && mods[relDir].constructors[s.Sel.Name] {
					return relDir
				}
			}
		}
	}
	return ""
}

func typeExprModuleRef(expr ast.Expr, aliasToMod map[string]string, mods map[string]*discoveredModule) string {
	for {
		star, ok := expr.(*ast.StarExpr)
		if !ok {
			break
		}
		expr = star.X
	}
	if s, ok := expr.(*ast.SelectorExpr); ok {
		if ident, ok := s.X.(*ast.Ident); ok {
			if relDir, found := aliasToMod[ident.Name]; found && mods[relDir].metaTypes[s.Sel.Name] {
				return relDir
			}
		}
	}
	return ""
}

func collectWiredModules(
	pf parsedFile,
	srcRelDir string,
	modulePath string,
	mods map[string]*discoveredModule,
) map[string]bool {
	aliasToMod := map[string]string{}
	for alias, imp := range pf.imports {
		for relDir := range mods {
			if relDir == srcRelDir {
				continue
			}
			want := relDir
			if modulePath != "" {
				want = modulePath + "/" + relDir
			}
			if imp == want || (modulePath == "" && strings.HasSuffix(imp, "/"+relDir)) {
				aliasToMod[alias] = relDir
			}
		}
	}
	if len(aliasToMod) == 0 {
		return nil
	}

	wired := map[string]bool{}
	pkgVars := map[string]string{}
	// First pass: capture package-level vars referencing module instances or constructors.
	for _, decl := range pf.file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			if vs.Type != nil {
				if relDir := typeExprModuleRef(vs.Type, aliasToMod, mods); relDir != "" {
					for _, n := range vs.Names {
						if n.Name != "_" {
							pkgVars[n.Name] = relDir
						}
					}
				}
			}
			for i, val := range vs.Values {
				if i < len(vs.Names) && vs.Names[i].Name != "_" {
					if relDir := exprModuleRef(val, aliasToMod, mods, pkgVars); relDir != "" {
						pkgVars[vs.Names[i].Name] = relDir
					}
				}
			}
		}
	}

	inspectNode := func(root ast.Node, varToMod map[string]string) {
		ast.Inspect(root, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.ValueSpec:
				if node.Type != nil {
					if relDir := typeExprModuleRef(node.Type, aliasToMod, mods); relDir != "" {
						for _, name := range node.Names {
							if name.Name != "_" {
								varToMod[name.Name] = relDir
							}
						}
					}
				}
				for i, val := range node.Values {
					if i < len(node.Names) && node.Names[i].Name != "_" {
						if relDir := exprModuleRef(val, aliasToMod, mods, varToMod); relDir != "" {
							varToMod[node.Names[i].Name] = relDir
						}
					}
				}
			case *ast.AssignStmt:
				for i, rhs := range node.Rhs {
					if i < len(node.Lhs) {
						if ident, ok := node.Lhs[i].(*ast.Ident); ok && ident.Name != "_" {
							if relDir := exprModuleRef(rhs, aliasToMod, mods, varToMod); relDir != "" {
								varToMod[ident.Name] = relDir
							}
						}
					}
				}
			case *ast.CompositeLit:
				// Root instantiation: &alias.Module{} / alias.Module{}.
				if s, ok := node.Type.(*ast.SelectorExpr); ok {
					if ident, ok := s.X.(*ast.Ident); ok {
						if relDir, found := aliasToMod[ident.Name]; found && mods[relDir].metaTypes[s.Sel.Name] {
							wired[relDir] = true
						}
					}
				}
			case *ast.SelectorExpr:
				// Module constructor reference (pkg.New() or function value ctor := pkg.New).
				if ident, ok := node.X.(*ast.Ident); ok {
					if relDir, found := aliasToMod[ident.Name]; found && mods[relDir].constructors[node.Sel.Name] {
						wired[relDir] = true
					}
				}
			case *ast.CallExpr:
				// module.Of[alias.MetaType]() typed dependency edge — must target kernel/module and a metaType.
				if idx, ok := node.Fun.(*ast.IndexExpr); ok {
					if sel, ok := idx.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Of" {
						if modIdent, ok := sel.X.(*ast.Ident); ok && isModulePackageImport(pf.imports[modIdent.Name]) {
							if argSel, ok := idx.Index.(*ast.SelectorExpr); ok {
								if pkgIdent, ok := argSel.X.(*ast.Ident); ok {
									if relDir, found := aliasToMod[pkgIdent.Name]; found && mods[relDir].metaTypes[argSel.Sel.Name] {
										wired[relDir] = true
									}
								}
							}
						}
					}
				}
				// new(alias.MetaType) instantiation.
				if ident, ok := node.Fun.(*ast.Ident); ok && ident.Name == "new" && len(node.Args) == 1 {
					if argSel, ok := node.Args[0].(*ast.SelectorExpr); ok {
						if pkgIdent, ok := argSel.X.(*ast.Ident); ok {
							if relDir, found := aliasToMod[pkgIdent.Name]; found && mods[relDir].metaTypes[argSel.Sel.Name] {
								wired[relDir] = true
							}
						}
					}
				}
				// runtime.StartRoot(ctx, host, roots...): inspect ONLY root arguments (index >= 2).
				if sel, ok := node.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "StartRoot" && len(node.Args) > 2 {
					for _, arg := range node.Args[2:] {
						ast.Inspect(arg, func(inner ast.Node) bool {
							switch x := inner.(type) {
							case *ast.Ident:
								if relDir, ok := varToMod[x.Name]; ok {
									wired[relDir] = true
								}
							case *ast.SelectorExpr:
								if pkgIdent, ok := x.X.(*ast.Ident); ok {
									if relDir, found := aliasToMod[pkgIdent.Name]; found {
										if mods[relDir].metaTypes[x.Sel.Name] || mods[relDir].constructors[x.Sel.Name] {
											wired[relDir] = true
										}
									}
								}
							}
							return true
						})
					}
				}
			}
			return true
		})
	}

	// Inspect package-level declarations (var initializers).
	for _, decl := range pf.file.Decls {
		if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.VAR {
			inspectNode(gen, pkgVars)
		}
	}
	// Inspect each function body with its own copy of pkgVars + parameter types.
	for _, decl := range pf.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		localVars := make(map[string]string, len(pkgVars))
		for k, v := range pkgVars {
			localVars[k] = v
		}
		if fn.Type != nil && fn.Type.Params != nil {
			for _, field := range fn.Type.Params.List {
				if relDir := typeExprModuleRef(field.Type, aliasToMod, mods); relDir != "" {
					for _, n := range field.Names {
						localVars[n.Name] = relDir
					}
				}
			}
		}
		inspectNode(fn.Body, localVars)
	}
	return wired
}

// privateAdapterSubpackages are module subpackages whose types are adapters
// and must never cross the module boundary through Export(...).
var privateAdapterSubpackages = map[string]bool{"infrastructure": true, "database": true, "internal": true}

type exportTokenRef struct {
	qualifier string
	typeName  string
	impPath   string
}

func extractModuleTokenCall(expr ast.Expr, imports map[string]string) (exportTokenRef, bool) {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return exportTokenRef{}, false
	}
	idx, ok := call.Fun.(*ast.IndexExpr)
	if !ok {
		return exportTokenRef{}, false
	}
	sel, ok := idx.X.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil {
		return exportTokenRef{}, false
	}
	pkgIdent, ok := sel.X.(*ast.Ident)
	if !ok {
		return exportTokenRef{}, false
	}
	imp := imports[pkgIdent.Name]
	isKnown := (isModulePackageImport(imp) && (sel.Sel.Name == "Service" || sel.Sel.Name == "Contract")) ||
		(isDIPackageImport(imp) && (sel.Sel.Name == "Type" || sel.Sel.Name == "Interface" || sel.Sel.Name == "Service" || sel.Sel.Name == "Contract"))
	if !isKnown {
		return exportTokenRef{}, false
	}
	q, name := extractTypeExprIdent(idx.Index)
	if name == "" {
		return exportTokenRef{}, false
	}
	return exportTokenRef{qualifier: q, typeName: name, impPath: imports[q]}, true
}

func isExportRecvType(expr ast.Expr, imports map[string]string) bool {
	if expr == nil {
		return false
	}
	for {
		star, ok := expr.(*ast.StarExpr)
		if !ok {
			break
		}
		expr = star.X
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil {
		return false
	}
	pkgIdent, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	imp := imports[pkgIdent.Name]
	if isModulePackageImport(imp) && (sel.Sel.Name == "Services" || sel.Sel.Name == "Registrar") {
		return true
	}
	if isDIPackageImport(imp) && (sel.Sel.Name == "Registry" || sel.Sel.Name == "Container") {
		return true
	}
	return false
}

func isModuleExportReceiver(expr ast.Expr, imports map[string]string, knownRecvs map[string]bool) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return isModuleExportReceiver(e.X, imports, knownRecvs)
	case *ast.Ident:
		return knownRecvs[e.Name]
	case *ast.CallExpr:
		sel, ok := e.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel == nil {
			return false
		}
		switch sel.Sel.Name {
		case "Services":
			return len(e.Args) == 0
		case "Register":
			if pkgIdent, ok := sel.X.(*ast.Ident); ok && isModulePackageImport(imports[pkgIdent.Name]) {
				return true
			}
		case "Singleton", "Transient", "Operation", "Export", "Bind", "Replace", "ReplaceContract", "ReplaceBinding":
			return isModuleExportReceiver(sel.X, imports, knownRecvs)
		}
	}
	return false
}

func collectPackageExportTokenVars(files []parsedFile) map[string]exportTokenRef {
	tokens := map[string]exportTokenRef{}
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, val := range vs.Values {
					if i < len(vs.Names) && vs.Names[i].Name != "_" {
						if ref, ok := extractModuleTokenCall(val, pf.imports); ok {
							tokens[vs.Names[i].Name] = ref
						}
					}
				}
			}
		}
	}
	return tokens
}

func collectPackageExportRecvs(files []parsedFile) map[string]bool {
	recvs := map[string]bool{}
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				if vs.Type != nil && isExportRecvType(vs.Type, pf.imports) {
					for _, n := range vs.Names {
						if n.Name != "_" {
							recvs[n.Name] = true
						}
					}
				}
			}
		}
	}
	return recvs
}

func checkModulePrivatePortExports(
	fset *token.FileSet,
	pf parsedFile,
	modName, modRelDir, modulePath string,
	pkgTokenVars map[string]exportTokenRef,
	pkgExportRecvs map[string]bool,
	out *[]Violation,
) {
	modImport := modRelDir
	if modulePath != "" {
		modImport = modulePath + "/" + modRelDir
	}

	reportIfPrivate := func(ref exportTokenRef, pos token.Pos) {
		if ref.typeName == "" {
			return
		}
		subpkg := ""
		if ref.qualifier != "" {
			imp := ref.impPath
			if imp == "" {
				imp = pf.imports[ref.qualifier]
			}
			switch {
			case strings.HasPrefix(imp, modImport+"/"):
				subpkg = strings.TrimPrefix(imp, modImport+"/")
			case modulePath == "" && strings.Contains(imp, "/"+modRelDir+"/"):
				subpkg = imp[strings.Index(imp, "/"+modRelDir+"/")+len(modRelDir)+2:]
			}
		} else if pf.dir != modRelDir && strings.HasPrefix(pf.dir, modRelDir+"/") {
			subpkg = strings.TrimPrefix(pf.dir, modRelDir+"/")
		}
		firstSub := strings.SplitN(subpkg, "/", 2)[0]
		if firstSub == "contracts" {
			// Public contract types (e.g. contracts.ObjectStore) are always exportable.
			return
		}
		reason := ""
		lower := strings.ToLower(ref.typeName)
		switch {
		case privateAdapterSubpackages[firstSub]:
			if ref.qualifier != "" {
				reason = fmt.Sprintf("adapter type %s.%s from private subpackage %q", ref.qualifier, ref.typeName, firstSub)
			} else {
				reason = fmt.Sprintf("adapter type %s from private subpackage %q", ref.typeName, firstSub)
			}
		case strings.HasSuffix(lower, "repository") || strings.HasSuffix(lower, "dao"):
			reason = fmt.Sprintf("persistence port %q", ref.typeName)
		}
		if reason == "" {
			return
		}
		*out = append(*out, Violation{
			Rule:        "MODULE_PRIVATE_PORT_EXPORT",
			File:        pf.relSlash,
			Line:        fset.Position(pos).Line,
			Message:     fmt.Sprintf("module %q exports %s", modName, reason),
			Remediation: "keep infrastructure/database adapters and *Repository/*DAO ports module-private; Export only application services, query ports, or types declared in the module's contracts/ package",
		})
	}

	inspectScope := func(root ast.Node, localTokens map[string]exportTokenRef, localRecvs map[string]bool) {
		ast.Inspect(root, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.ValueSpec:
				if node.Type != nil && isExportRecvType(node.Type, pf.imports) {
					for _, name := range node.Names {
						if name.Name != "_" {
							localRecvs[name.Name] = true
						}
					}
				}
				for i, val := range node.Values {
					if i >= len(node.Names) || node.Names[i].Name == "_" {
						continue
					}
					if ref, ok := extractModuleTokenCall(val, pf.imports); ok {
						localTokens[node.Names[i].Name] = ref
					} else if id, ok := val.(*ast.Ident); ok {
						if ref, ok := localTokens[id.Name]; ok {
							localTokens[node.Names[i].Name] = ref
						}
					}
					if isModuleExportReceiver(val, pf.imports, localRecvs) {
						localRecvs[node.Names[i].Name] = true
					}
				}
			case *ast.AssignStmt:
				for i, rhs := range node.Rhs {
					if i >= len(node.Lhs) {
						continue
					}
					ident, ok := node.Lhs[i].(*ast.Ident)
					if !ok || ident.Name == "_" {
						continue
					}
					if ref, ok := extractModuleTokenCall(rhs, pf.imports); ok {
						localTokens[ident.Name] = ref
					} else if rhsIdent, ok := rhs.(*ast.Ident); ok {
						if ref, ok := localTokens[rhsIdent.Name]; ok {
							localTokens[ident.Name] = ref
						}
					}
					if isModuleExportReceiver(rhs, pf.imports, localRecvs) {
						localRecvs[ident.Name] = true
					}
				}
			case *ast.CallExpr:
				// 1. module.AddAndExportSingleton[T] / AddAndExportTransient[T] / AddAndExportOperation[T].
				if idx, ok := node.Fun.(*ast.IndexExpr); ok {
					if sel, ok := idx.X.(*ast.SelectorExpr); ok && sel.Sel != nil {
						switch sel.Sel.Name {
						case "AddAndExportSingleton", "AddAndExportTransient", "AddAndExportOperation":
							if pkgIdent, ok := sel.X.(*ast.Ident); ok && isModulePackageImport(pf.imports[pkgIdent.Name]) {
								q, name := extractTypeExprIdent(idx.Index)
								reportIfPrivate(exportTokenRef{qualifier: q, typeName: name, impPath: pf.imports[q]}, idx.Index.Pos())
							}
						}
					}
					return true
				}
				// 2. <recv>.Export(args...).
				sel, ok := node.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel == nil || sel.Sel.Name != "Export" {
					return true
				}
				recvTrusted := isModuleExportReceiver(sel.X, pf.imports, localRecvs)
				for _, arg := range node.Args {
					var ref exportTokenRef
					var isToken bool
					if argIdent, ok := arg.(*ast.Ident); ok {
						ref, isToken = localTokens[argIdent.Name]
					} else if r, ok := extractModuleTokenCall(arg, pf.imports); ok {
						ref, isToken = r, true
					} else if recvTrusted {
						q, name := extractExportedType(arg)
						if name != "" {
							ref = exportTokenRef{qualifier: q, typeName: name, impPath: pf.imports[q]}
						}
					}
					if !recvTrusted && !isToken {
						continue
					}
					reportIfPrivate(ref, arg.Pos())
				}
			}
			return true
		})
	}

	// Inspect package-level initializers as well as every function declaration.
	for _, decl := range pf.file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok == token.VAR {
				localTokens := make(map[string]exportTokenRef, len(pkgTokenVars))
				for k, v := range pkgTokenVars {
					localTokens[k] = v
				}
				localRecvs := make(map[string]bool, len(pkgExportRecvs))
				for k, v := range pkgExportRecvs {
					localRecvs[k] = v
				}
				inspectScope(d, localTokens, localRecvs)
			}
		case *ast.FuncDecl:
			if d.Body == nil {
				continue
			}
			localTokens := make(map[string]exportTokenRef, len(pkgTokenVars))
			for k, v := range pkgTokenVars {
				localTokens[k] = v
			}
			localRecvs := make(map[string]bool, len(pkgExportRecvs))
			for k, v := range pkgExportRecvs {
				localRecvs[k] = v
			}
			if d.Type != nil && d.Type.Params != nil {
				for _, field := range d.Type.Params.List {
					if isExportRecvType(field.Type, pf.imports) {
						for _, n := range field.Names {
							localRecvs[n.Name] = true
						}
					}
				}
			}
			inspectScope(d.Body, localTokens, localRecvs)
		}
	}
}

func extractExportedType(expr ast.Expr) (qualifier, name string) {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return "", ""
	}
	idx, ok := call.Fun.(*ast.IndexExpr)
	if !ok {
		return "", ""
	}
	return extractTypeExprIdent(idx.Index)
}

func extractTypeExprIdent(t ast.Expr) (qualifier, name string) {
	for {
		switch u := t.(type) {
		case *ast.StarExpr:
			t = u.X
		case *ast.IndexExpr:
			t = u.X
		case *ast.IndexListExpr:
			t = u.X
		case *ast.ParenExpr:
			t = u.X
		default:
			goto done
		}
	}
done:
	switch v := t.(type) {
	case *ast.SelectorExpr:
		if ident, ok := v.X.(*ast.Ident); ok {
			return ident.Name, v.Sel.Name
		}
		return "", v.Sel.Name
	case *ast.Ident:
		return "", v.Name
	default:
		return "", ""
	}
}
