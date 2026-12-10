package archguard

import (
	"fmt"
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

// packageTypeEnv tracks package-level struct fields and type aliases resolved
// to whether they represent a concrete DB handle/pool type.
type packageTypeEnv struct {
	structFields map[string]map[string]typeKind // structName -> fieldName -> kind
	pkgVars      map[string]typeKind            // pkgVarName -> kind
}

type typeKind uint8

const (
	typeUnknown typeKind = iota
	typeNonDB
	typeDBHandle // *sql.DB, *sql.Conn, *pgxpool.Pool, *pgx.Conn, *database.SQLResource, *postgres.Resource, etc.
)

func isDBPackage(impPath, modulePath string) bool {
	if impPath == "database/sql" {
		return true
	}
	if strings.HasPrefix(impPath, "github.com/jackc/pgx") {
		return true
	}
	if modulePath != "" && strings.HasPrefix(impPath, modulePath+"/") {
		sub := strings.TrimPrefix(impPath, modulePath+"/")
		for _, p := range []string{"persistence/database", "persistence/postgres", "persistence/mysql", "persistence/sqlite"} {
			if sub == p {
				return true
			}
		}
	}
	return false
}

func isRawDBOpenTarget(impPath, selName string) bool {
	if impPath == "database/sql" && (selName == "Open" || selName == "OpenDB") {
		return true
	}
	if strings.HasPrefix(impPath, "github.com/jackc/pgx") {
		if strings.HasSuffix(impPath, "/pgxpool") && (selName == "New" || selName == "NewWithConfig") {
			return true
		}
		if !strings.HasSuffix(impPath, "/pgxpool") && (selName == "Connect" || selName == "ConnectConfig") {
			return true
		}
	}
	return false
}

func classifyTypeExpr(expr ast.Expr, imports map[string]string, modulePath string) typeKind {
	if expr == nil {
		return typeUnknown
	}
	switch t := expr.(type) {
	case *ast.StarExpr:
		return classifyTypeExpr(t.X, imports, modulePath)
	case *ast.SelectorExpr:
		if pkgIdent, ok := t.X.(*ast.Ident); ok {
			if impPath, exists := imports[pkgIdent.Name]; exists {
				if isDBPackage(impPath, modulePath) {
					return typeDBHandle
				}
				return typeNonDB
			}
		}
		return typeUnknown
	case *ast.Ident:
		// Built-in or local package named type (resolved further if struct).
		return typeNonDB
	case *ast.InterfaceType:
		if t.Methods != nil {
			for _, m := range t.Methods.List {
				for _, n := range m.Names {
					if n.Name == "BeginTx" {
						// Check whether signature looks like database/sql or pgx BeginTx (2 args: context + tx options).
						if ft, ok := m.Type.(*ast.FuncType); ok && ft.Params != nil && len(ft.Params.List) >= 2 {
							return typeDBHandle
						}
					}
				}
			}
		}
		return typeNonDB
	default:
		return typeNonDB
	}
}

func collectPackageTypeEnv(files []parsedFile, modulePath string) packageTypeEnv {
	env := packageTypeEnv{
		structFields: map[string]map[string]typeKind{},
		pkgVars:      map[string]typeKind{},
	}
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gen.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					st, ok := s.Type.(*ast.StructType)
					if !ok || st.Fields == nil {
						continue
					}
					fields := env.structFields[s.Name.Name]
					if fields == nil {
						fields = map[string]typeKind{}
						env.structFields[s.Name.Name] = fields
					}
					for _, f := range st.Fields.List {
						tk := classifyTypeExpr(f.Type, pf.imports, modulePath)
						if len(f.Names) == 0 {
							// Embedded field.
							if name := embeddedFieldName(f.Type); name != "" {
								fields[name] = tk
							}
							continue
						}
						for _, n := range f.Names {
							fields[n.Name] = tk
						}
					}
				case *ast.ValueSpec:
					if s.Type != nil {
						tk := classifyTypeExpr(s.Type, pf.imports, modulePath)
						for _, n := range s.Names {
							env.pkgVars[n.Name] = tk
						}
					}
				}
			}
		}
	}
	return env
}

func embeddedFieldName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return embeddedFieldName(t.X)
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}

func receiverTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}

func checkRawDBAndSQL(
	fset *token.FileSet,
	pf parsedFile,
	pkgEnv packageTypeEnv,
	modulePath string,
	softTables []string,
	softCol string,
	out *[]Violation,
) {
	file := pf.file
	relSlash := pf.relSlash
	imports := pf.imports
	reportedOpenPos := map[token.Pos]bool{}
	reportedBypassPos := map[token.Pos]bool{}

	// Inspect each function body with its own local variable/receiver type table.
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		localTypes := map[string]typeKind{}
		localStructType := map[string]string{}
		for k, v := range pkgEnv.pkgVars {
			localTypes[k] = v
		}
		recordFieldList := func(fl *ast.FieldList) {
			if fl == nil {
				return
			}
			for _, f := range fl.List {
				tk := classifyTypeExpr(f.Type, imports, modulePath)
				stName := receiverTypeName(f.Type)
				for _, n := range f.Names {
					localTypes[n.Name] = tk
					if stName != "" {
						localStructType[n.Name] = stName
					}
				}
			}
		}
		recordFieldList(fn.Recv)
		if fn.Type != nil {
			recordFieldList(fn.Type.Params)
			recordFieldList(fn.Type.Results)
		}

		inspectStmtBlock(fset, pf, fn.Body, pkgEnv, localTypes, localStructType, modulePath, softTables, softCol, reportedOpenPos, reportedBypassPos, out)
	}

	// Also inspect package-level var initializers (e.g. var openDB = dbsql.Open).
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, val := range vs.Values {
				ast.Inspect(val, func(n ast.Node) bool {
					sel, ok := n.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					if ident, isIdent := sel.X.(*ast.Ident); isIdent {
						if impPath, imported := imports[ident.Name]; imported && isRawDBOpenTarget(impPath, sel.Sel.Name) {
							if !reportedOpenPos[sel.Pos()] {
								reportedOpenPos[sel.Pos()] = true
								line := fset.Position(sel.Pos()).Line
								if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-raw-sql") {
									*out = append(*out, Violation{
										Rule:        "UOW_NO_RAW_DB_OPEN",
										File:        relSlash,
										Line:        line,
										Message:     fmt.Sprintf("direct %s.%s reference (%s) bypasses panGOlin resource lifecycle and UOW", ident.Name, sel.Sel.Name, impPath),
										Remediation: "inject persistence/database.Resource via DI and obtain executors with database.Current(ctx) inside uow.Within",
									})
								}
							}
						}
					}
					return true
				})
			}
		}
	}
}

func resolveExprKind(
	expr ast.Expr,
	imports map[string]string,
	pkgEnv packageTypeEnv,
	localTypes map[string]typeKind,
	localStructType map[string]string,
	modulePath string,
) typeKind {
	switch e := expr.(type) {
	case *ast.Ident:
		if tk, ok := localTypes[e.Name]; ok {
			return tk
		}
		return typeUnknown
	case *ast.SelectorExpr:
		// Struct field access like s.db or s.resource.
		if baseIdent, ok := e.X.(*ast.Ident); ok {
			if stName, ok := localStructType[baseIdent.Name]; ok {
				if fields, ok := pkgEnv.structFields[stName]; ok {
					if tk, ok := fields[e.Sel.Name]; ok {
						return tk
					}
				}
			}
		}
		return typeUnknown
	case *ast.CallExpr:
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
			if ident, ok := sel.X.(*ast.Ident); ok {
				if impPath, ok := imports[ident.Name]; ok && isDBPackage(impPath, modulePath) {
					return typeDBHandle
				}
			}
			if sel.Sel.Name == "Pool" || sel.Sel.Name == "Conn" || sel.Sel.Name == "Acquire" {
				if resolveExprKind(sel.X, imports, pkgEnv, localTypes, localStructType, modulePath) == typeDBHandle {
					return typeDBHandle
				}
			}
		}
		return typeUnknown
	default:
		return typeUnknown
	}
}

func inspectStmtBlock(
	fset *token.FileSet,
	pf parsedFile,
	node ast.Node,
	pkgEnv packageTypeEnv,
	localTypes map[string]typeKind,
	localStructType map[string]string,
	modulePath string,
	softTables []string,
	softCol string,
	reportedOpenPos map[token.Pos]bool,
	reportedBypassPos map[token.Pos]bool,
	out *[]Violation,
) {
	file := pf.file
	relSlash := pf.relSlash
	imports := pf.imports

	// First pass: capture local variable declarations and short assignments inside the function.
	ast.Inspect(node, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.ValueSpec:
			if stmt.Type != nil {
				tk := classifyTypeExpr(stmt.Type, imports, modulePath)
				stName := receiverTypeName(stmt.Type)
				for _, ident := range stmt.Names {
					localTypes[ident.Name] = tk
					if stName != "" {
						localStructType[ident.Name] = stName
					}
				}
			}
		case *ast.AssignStmt:
			if len(stmt.Lhs) == len(stmt.Rhs) {
				for i, lhs := range stmt.Lhs {
					ident, ok := lhs.(*ast.Ident)
					if !ok || ident.Name == "_" {
						continue
					}
					tk := resolveExprKind(stmt.Rhs[i], imports, pkgEnv, localTypes, localStructType, modulePath)
					if tk != typeUnknown {
						localTypes[ident.Name] = tk
					}
				}
			} else if len(stmt.Rhs) == 1 {
				tk := resolveExprKind(stmt.Rhs[0], imports, pkgEnv, localTypes, localStructType, modulePath)
				if tk != typeUnknown && len(stmt.Lhs) > 0 {
					if ident, ok := stmt.Lhs[0].(*ast.Ident); ok && ident.Name != "_" {
						localTypes[ident.Name] = tk
					}
				}
			}
		}
		return true
	})

	// Second pass: inspect selector expressions (catches both direct calls and function/method values) and calls.
	ast.Inspect(node, func(n ast.Node) bool {
		switch expr := n.(type) {
		case *ast.SelectorExpr:
			line := fset.Position(expr.Pos()).Line
			method := expr.Sel.Name

			// 1. Direct or function-value reference to sql.Open / sql.OpenDB / pgxpool.New (including aliased imports).
			if ident, isIdent := expr.X.(*ast.Ident); isIdent {
				if impPath, imported := imports[ident.Name]; imported && isRawDBOpenTarget(impPath, method) {
					if !reportedOpenPos[expr.Pos()] {
						reportedOpenPos[expr.Pos()] = true
						if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-raw-sql") {
							*out = append(*out, Violation{
								Rule:        "UOW_NO_RAW_DB_OPEN",
								File:        relSlash,
								Line:        line,
								Message:     fmt.Sprintf("direct %s.%s reference (%s) bypasses panGOlin resource lifecycle and UOW", ident.Name, method, impPath),
								Remediation: "inject persistence/database.Resource via DI and obtain executors with database.Current(ctx) inside uow.Within",
							})
						}
					}
					return true
				}
			}

			// 2. Receiver-typed .Begin / .BeginTx / .Pool bypass check (ignores unrelated business types).
			if method == "Begin" || method == "BeginTx" || method == "Pool" {
				if _, isPkgIdent := expr.X.(*ast.Ident); isPkgIdent {
					if _, imported := imports[expr.X.(*ast.Ident).Name]; imported {
						return true // package selector like pgxpool.Pool (type name), not a method call
					}
				}
				recvKind := resolveExprKind(expr.X, imports, pkgEnv, localTypes, localStructType, modulePath)
				if recvKind == typeDBHandle && !reportedBypassPos[expr.Pos()] {
					reportedBypassPos[expr.Pos()] = true
					if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-raw-sql") {
						*out = append(*out, Violation{
							Rule:        "UOW_NO_BYPASS",
							File:        relSlash,
							Line:        line,
							Message:     fmt.Sprintf("direct .%s() on DB handle bypasses UnitOfWorkManager transaction and RLS guards", method),
							Remediation: "use UnitOfWorkManager.Within(ctx, opts, fn) and database.Current(ctx); if truly infrastructure-only, annotate with //archguard:allow-raw-sql reason=...",
						})
					}
				}
			}

		case *ast.CallExpr:
			sel, ok := expr.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			line := fset.Position(expr.Pos()).Line
			method := sel.Sel.Name

			// 3. Seed files must stay dialect-neutral and entity-first.
			if strings.Contains(strings.ToLower(relSlash), "seed") && isQueryMethod(method) {
				for _, arg := range expr.Args {
					lit, ok := arg.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					sqlText, err := strconv.Unquote(lit.Value)
					if err != nil {
						continue
					}
					lower := strings.ToLower(stripSQLComments(sqlText))
					if strings.Contains(lower, "on conflict") ||
						strings.Contains(lower, "insert ignore") ||
						strings.Contains(lower, "insert or ignore") ||
						(strings.Contains(lower, "insert into") && strings.Contains(lower, "$1")) {
						if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-dialect-sql") {
							*out = append(*out, Violation{
								Rule:        "SEED_NO_DIALECT_SQL",
								File:        relSlash,
								Line:        line,
								Message:     "seeder contains hardcoded dialect-specific SQL",
								Remediation: "use seed.EnsureEntities[T, K] with a typed Repository Port (or database.EntityMeta[T]) so seeding stays entity-safe and portable across PostgreSQL, MySQL, and SQLite",
							})
						}
					}
				}
			}

			// 4. Raw SQL targeting soft-deletable tables must contain an actual WHERE/ON predicate on softCol.
			if len(softTables) > 0 && isQueryMethod(method) {
				for _, arg := range expr.Args {
					lit, ok := arg.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					sqlText, err := strconv.Unquote(lit.Value)
					if err != nil {
						continue
					}
					cleaned := normalizeSQL(stripSQLComments(sqlText))
					if !(containsWord(cleaned, "select") || containsWord(cleaned, "update")) {
						continue
					}
					for _, tbl := range softTables {
						if sqlReferencesTable(cleaned, tbl) && !sqlHasSoftDeletePredicateForTable(cleaned, tbl, softCol) {
							if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-soft-delete-escape") {
								*out = append(*out, Violation{
									Rule:        "DATAFILTER_SOFT_DELETE_ESCAPE",
									File:        relSlash,
									Line:        line,
									Message:     fmt.Sprintf("raw SQL against soft-deletable table %q lacks a WHERE/ON predicate on %q", tbl, softCol),
									Remediation: "use database.QuerySpec or persistence/bob ContextualSoftDeleteMod, or add an explicit //archguard:allow-soft-delete-escape reason=... comment",
								})
							}
						}
					}
				}
			}
		}
		return true
	})
}

func isQueryMethod(name string) bool {
	switch name {
	case "Query", "QueryRow", "QueryWrite", "QueryRowWrite", "Exec", "QueryContext", "QueryRowContext", "ExecContext":
		return true
	default:
		return false
	}
}

// stripSQLComments removes /* ... */ block comments and -- ... line comments
// outside single-quoted string literals so comments cannot satisfy soft-delete checks.
func stripSQLComments(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	inSingle := false
	for i := 0; i < len(sql); i++ {
		if inSingle {
			b.WriteByte(sql[i])
			if sql[i] == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					i++
					b.WriteByte(sql[i])
				} else {
					inSingle = false
				}
			}
			continue
		}
		if sql[i] == '\'' {
			inSingle = true
			b.WriteByte(sql[i])
			continue
		}
		if sql[i] == '-' && i+1 < len(sql) && sql[i+1] == '-' {
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
			continue
		}
		if sql[i] == '/' && i+1 < len(sql) && sql[i+1] == '*' {
			i += 2
			for i+1 < len(sql) && !(sql[i] == '*' && sql[i+1] == '/') {
				i++
			}
			i++ // skip closing '/'
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(sql[i])
	}
	return b.String()
}

var multiSpaceRE = regexp.MustCompile(`\s+`)

func normalizeSQL(s string) string {
	return strings.ToLower(strings.TrimSpace(multiSpaceRE.ReplaceAllString(s, " ")))
}

func containsWord(lowerSQL, word string) bool {
	re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(word) + `\b`)
	return re.FindStringIndex(lowerSQL) != nil
}

// sqlReferencesTable matches FROM/JOIN/UPDATE references to table, including
// optional quoting ("tbl", `tbl`) and optional schema qualification (app.tbl,
// "app"."tbl", `app`.`tbl`).
func sqlReferencesTable(cleanedLowerSQL, table string) bool {
	q := regexp.QuoteMeta(table)
	// Optional schema prefix: (?:(?:["`]?[a-z0-9_]+["`]?)\.)?
	pattern := `\b(?:from|join|update)\s+(?:(?:["` + "`" + `]?[a-z0-9_]+["` + "`" + `]?)\s*\.\s*)?["` + "`" + `]?` + q + `["` + "`" + `]?(?:\b|["` + "`" + `])`
	re := regexp.MustCompile(pattern)
	return re.FindStringIndex(cleanedLowerSQL) != nil
}

// sqlHasSoftDeletePredicateForTable verifies that every top-level UNION branch
// referencing table applies a conjunctive WHERE or JOIN ON predicate on softCol
// (rejecting top-level OR tautologies such as `WHERE deleted_at IS NULL OR 1=1`
// and unfiltered UNION branches). ArchGuard is defense-in-depth static analysis,
// not a runtime security boundary.
func sqlHasSoftDeletePredicateForTable(cleanedLowerSQL, table, softCol string) bool {
	branches := splitTopLevelKeyword(cleanedLowerSQL, "union")
	matchedAny := false
	for _, br := range branches {
		br = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(br), "all"))
		if !sqlReferencesTable(br, table) {
			continue
		}
		matchedAny = true
		if !sqlHasSoftDeletePredicate(br, softCol) {
			return false
		}
	}
	return matchedAny
}

// sqlHasSoftDeletePredicate verifies that softCol appears inside a WHERE or
// JOIN ON predicate clause paired with a comparison / NULL check operator,
// rather than merely in a SELECT column projection list, and that every
// top-level OR disjunct of the WHERE clause retains a soft-delete filter.
func sqlHasSoftDeletePredicate(cleanedLowerSQL, softCol string) bool {
	colQ := regexp.QuoteMeta(softCol)
	// Match optional alias/table prefix + optional quotes around softCol + active-row predicate.
	// Deliberately excludes `IS NOT NULL` (queries targeting deleted rows MUST use
	// an explicit //archguard:allow-soft-delete-escape reason=... annotation).
	predPattern := `(?:(?:["` + "`" + `]?[a-z0-9_]+["` + "`" + `]?)\s*\.\s*)?["` + "`" + `]?` + colQ + `["` + "`" + `]?\s+(?:is\s+null|=|!=|<>|<|>|<=|>=|\bin\b)`
	predRE := regexp.MustCompile(predPattern)

	// Extract everything from the first WHERE (or JOIN ... ON) onward so SELECT
	// projection columns before FROM/WHERE never satisfy the check.
	whereIdx := findKeywordIndex(cleanedLowerSQL, "where")
	onIdx := findKeywordIndex(cleanedLowerSQL, "on")
	start := -1
	if whereIdx >= 0 {
		start = whereIdx
	}
	if onIdx >= 0 && (start < 0 || onIdx < start) {
		start = onIdx
	}
	if start < 0 {
		return false
	}
	predicateRegion := cleanedLowerSQL[start:]
	// If WHERE exists, verify every top-level OR branch of the WHERE predicate
	// contains the soft-delete predicate so `WHERE deleted_at IS NULL OR 1=1` fails.
	if whereIdx >= 0 {
		whereClause := trimAfterWhereClause(cleanedLowerSQL[whereIdx+len("where"):])
		orBranches := splitTopLevelKeyword(whereClause, "or")
		if len(orBranches) > 1 {
			allFiltered := true
			for _, ob := range orBranches {
				if predRE.FindStringIndex(ob) == nil {
					allFiltered = false
					break
				}
			}
			if allFiltered {
				return true
			}
			// Fall back to checking if an ON clause before WHERE already filtered it
			// without a top-level OR bypass.
			if onIdx >= 0 && onIdx < whereIdx {
				onClause := cleanedLowerSQL[onIdx:whereIdx]
				onOr := splitTopLevelKeyword(onClause, "or")
				onOK := true
				for _, ob := range onOr {
					if predRE.FindStringIndex(ob) == nil {
						onOK = false
						break
					}
				}
				return onOK
			}
			return false
		}
	}
	return predRE.FindStringIndex(predicateRegion) != nil
}

func trimAfterWhereClause(s string) string {
	depth := 0
	inSingle := false
	for i := 0; i < len(s); i++ {
		if inSingle {
			if s[i] == '\'' {
				inSingle = false
			}
			continue
		}
		switch s[i] {
		case '\'':
			inSingle = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && (i == 0 || !isIdentByte(s[i-1])) {
				for _, stop := range []string{"group by", "order by", "limit", "having", "returning", "for update", "for share"} {
					if strings.HasPrefix(s[i:], stop) {
						end := i + len(stop)
						if end == len(s) || !isIdentByte(s[end]) {
							return s[:i]
						}
					}
				}
			}
		}
	}
	return s
}

func splitTopLevelKeyword(s, kw string) []string {
	var parts []string
	depth := 0
	inSingle := false
	start := 0
	kwLen := len(kw)
	for i := 0; i < len(s); i++ {
		if inSingle {
			if s[i] == '\'' {
				inSingle = false
			}
			continue
		}
		switch s[i] {
		case '\'':
			inSingle = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && i+kwLen <= len(s) && s[i:i+kwLen] == kw {
				prevOK := i == 0 || !isIdentByte(s[i-1])
				nextOK := i+kwLen == len(s) || !isIdentByte(s[i+kwLen])
				if prevOK && nextOK {
					parts = append(parts, s[start:i])
					start = i + kwLen
					i += kwLen - 1
				}
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

func findKeywordIndex(s, kw string) int {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(kw) + `\b`)
	loc := re.FindStringIndex(s)
	if loc == nil {
		return -1
	}
	return loc[0]
}
