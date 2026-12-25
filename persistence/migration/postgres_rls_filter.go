package migration

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

type policyRef struct {
	Name  string
	Table string
}

type parsedPostgresRLS struct {
	FilteredSQL    []byte
	RLSStatements  []string
	RLSTables      []string
	ForceRLSTables []string
	PolicyRefs     []policyRef
}

var (
	reGooseDirective  = regexp.MustCompile(`(?im)^[ \t]*--[ \t]*\+goose[ \t]+([A-Za-z]+)`)
	reAlterTableRLS   = regexp.MustCompile(`(?is)^ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?([A-Za-z_][A-Za-z0-9_."]*)\s+(ENABLE|DISABLE|FORCE|NO\s+FORCE)\s+ROW\s+LEVEL\s+SECURITY\b`)
	rePolicyStmt      = regexp.MustCompile(`(?is)^(CREATE|ALTER|DROP)\s+POLICY\b`)
	reCreatePolicyRef = regexp.MustCompile(`(?is)\bCREATE\s+POLICY\s+([A-Za-z_][A-Za-z0-9_"]*)\s+ON\s+([A-Za-z_][A-Za-z0-9_."%]*)`)
	rePolicyOnTable   = regexp.MustCompile(`(?is)\bPOLICY\s+(?:IF\s+EXISTS\s+)?([A-Za-z_][A-Za-z0-9_"]*)\s+ON\s+([A-Za-z_][A-Za-z0-9_."]*)`)
	reGrantRevoke     = regexp.MustCompile(`(?is)^(?:GRANT|REVOKE)\b`)
	reCreateRole      = regexp.MustCompile(`(?is)^CREATE\s+ROLE\s+pangolin_(?:app|worker|scope_authority|host)\b`)
	rePangolinRole    = regexp.MustCompile(`(?i)\b(?:pangolin_app|pangolin_worker|pangolin_scope_authority|pangolin_host)\b`)
	reDoBlock         = regexp.MustCompile(`(?is)^DO\b`)
	reRLSSignal       = regexp.MustCompile(`(?is)\b(?:ROW\s+LEVEL\s+SECURITY|CREATE\s+POLICY|DROP\s+POLICY|ALTER\s+POLICY|CREATE\s+ROLE\s+pangolin_[A-Za-z0-9_]*)\b`)
	reGrantRoleSignal = regexp.MustCompile(`(?is)\b(?:GRANT|REVOKE)\b[^;]*\b(?:pangolin_app|pangolin_worker|pangolin_scope_authority|pangolin_host)\b`)
	reNonRLSDDL       = regexp.MustCompile(`(?is)\b(?:CREATE\s+(?:TABLE|INDEX|UNIQUE\s+INDEX|SCHEMA|VIEW|TRIGGER|PROCEDURE|(?:OR\s+REPLACE\s+)?FUNCTION)|ALTER\s+TABLE\s+[^\n;']+\s+(?:ADD|DROP|ALTER|RENAME)\s+(?:COLUMN|CONSTRAINT)|INSERT\s+INTO|DELETE\s+FROM)\b`)
	reForeachArray    = regexp.MustCompile(`(?is)ARRAY\s*\[([^\]]+)\]`)
	reQuotedItem      = regexp.MustCompile(`'([^']+)'`)
	reSchemaFormat    = regexp.MustCompile(`(?is)([A-Za-z_][A-Za-z0-9_]*)\.%I\b`)
	reAlterFormatRLS  = regexp.MustCompile(`(?is)ALTER\s+TABLE\s+([A-Za-z_][A-Za-z0-9_]*)\.%I\s+FORCE\s+ROW\s+LEVEL\s+SECURITY`)
	reDropPolicyRef   = regexp.MustCompile(`(?is)DROP\s+POLICY\s+(?:IF\s+EXISTS\s+)?([A-Za-z_][A-Za-z0-9_"]*)\s+ON\s+([A-Za-z_][A-Za-z0-9_."]*)`)
)

// ExtractPostgresRLS parses a Goose PostgreSQL migration into:
//   - filteredSQL: equivalent migration with RLS/policy/pangolin_* role grants
//     stripped from `-- +goose Up` (emitting `SELECT 1;` if Up becomes empty),
//     leaving `-- +goose Down` intact.
//   - rlsStatements: extracted Up statements to replay during reconcile-rls --mode=enforced.
//   - rlsTables: unique schema-qualified table names affected by RLS or policies.
func ExtractPostgresRLS(raw []byte) (filteredSQL []byte, rlsStatements []string, rlsTables []string, err error) {
	parsed, err := parsePostgresRLS(raw)
	if err != nil {
		return nil, nil, nil, err
	}
	return parsed.FilteredSQL, parsed.RLSStatements, parsed.RLSTables, nil
}

func filterBundleForAppOnly(files *bundleFS) (*bundleFS, error) {
	out := &bundleFS{files: make(map[string][]byte, len(files.files))}
	for name, raw := range files.files {
		parsed, err := parsePostgresRLS(raw)
		if err != nil {
			return nil, fmt.Errorf("filter postgres RLS in %s: %w", name, err)
		}
		out.files[name] = parsed.FilteredSQL
	}
	return out, nil
}

func parsePostgresRLS(raw []byte) (parsedPostgresRLS, error) {
	normalized := strings.ReplaceAll(string(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))), "\r", "\n")
	upBody, downBody, hasUp, hasDown := splitGooseUpDown(normalized)
	if !hasUp {
		upBody = normalized
	}
	stmts, err := splitGooseStatements(upBody)
	if err != nil {
		return parsedPostgresRLS{}, err
	}

	var kept []string
	var rlsStmts []string
	rlsTableSet := map[string]struct{}{}
	forceTableSet := map[string]struct{}{}
	policySet := map[policyRef]struct{}{}

	addTable := func(t string) {
		t = normalizeTableIdent(t)
		if t != "" && !strings.Contains(t, "%") && !strings.HasSuffix(t, ".") {
			rlsTableSet[t] = struct{}{}
		}
	}
	addForceTable := func(t string) {
		t = normalizeTableIdent(t)
		if t != "" && !strings.Contains(t, "%") && !strings.HasSuffix(t, ".") {
			rlsTableSet[t] = struct{}{}
			forceTableSet[t] = struct{}{}
		}
	}
	addPolicy := func(name, table string) {
		name = strings.TrimSpace(strings.Trim(name, `"`))
		table = normalizeTableIdent(table)
		if name != "" && table != "" && !strings.Contains(table, "%") && !strings.HasSuffix(table, ".") {
			policySet[policyRef{Name: name, Table: table}] = struct{}{}
			rlsTableSet[table] = struct{}{}
		}
	}

	for _, st := range stmts {
		stripped := strings.TrimSpace(stripSQLComments(st.sql))
		if stripped == "" {
			continue
		}
		if isPostgresRLSOrRoleStatement(stripped) {
			rlsStmts = append(rlsStmts, st.raw)
			collectRLSMetadata(stripped, addTable, addForceTable, addPolicy)
			continue
		}
		kept = append(kept, st.raw)
	}

	var buf strings.Builder
	buf.WriteString("-- +goose Up\n")
	if len(kept) == 0 {
		buf.WriteString("SELECT 1;\n")
	} else {
		for _, k := range kept {
			trimmed := strings.TrimSpace(k)
			if trimmed == "" {
				continue
			}
			buf.WriteString(trimmed)
			buf.WriteByte('\n')
		}
	}
	if hasDown {
		buf.WriteString("-- +goose Down\n")
		buf.WriteString(strings.TrimLeft(downBody, "\n"))
		if !strings.HasSuffix(downBody, "\n") {
			buf.WriteByte('\n')
		}
	}

	policies := make([]policyRef, 0, len(policySet))
	for p := range policySet {
		policies = append(policies, p)
	}
	sort.Slice(policies, func(i, j int) bool {
		if policies[i].Table != policies[j].Table {
			return policies[i].Table < policies[j].Table
		}
		return policies[i].Name < policies[j].Name
	})

	return parsedPostgresRLS{
		FilteredSQL:    []byte(buf.String()),
		RLSStatements:  rlsStmts,
		RLSTables:      sortedKeys(rlsTableSet),
		ForceRLSTables: sortedKeys(forceTableSet),
		PolicyRefs:     policies,
	}, nil
}

func isPostgresRLSOrRoleStatement(stripped string) bool {
	if reAlterTableRLS.MatchString(stripped) {
		return true
	}
	if rePolicyStmt.MatchString(stripped) {
		return true
	}
	if reCreateRole.MatchString(stripped) {
		return true
	}
	if reGrantRevoke.MatchString(stripped) && rePangolinRole.MatchString(stripped) {
		return true
	}
	if reDoBlock.MatchString(stripped) {
		if reNonRLSDDL.MatchString(stripped) {
			return false
		}
		if reRLSSignal.MatchString(stripped) || reGrantRoleSignal.MatchString(stripped) {
			return true
		}
	}
	return false
}

func collectRLSMetadata(
	stripped string,
	addTable func(string),
	addForceTable func(string),
	addPolicy func(name, table string),
) {
	if m := reAlterTableRLS.FindStringSubmatch(stripped); len(m) == 3 {
		action := strings.ToUpper(strings.Join(strings.Fields(m[2]), " "))
		if action == "FORCE" {
			addForceTable(m[1])
		} else {
			addTable(m[1])
		}
	}
	for _, m := range rePolicyOnTable.FindAllStringSubmatch(stripped, -1) {
		addPolicy(m[1], m[2])
	}
	for _, m := range reCreatePolicyRef.FindAllStringSubmatch(stripped, -1) {
		if !strings.Contains(m[2], "%") {
			addPolicy(m[1], m[2])
		}
	}
	for _, m := range reDropPolicyRef.FindAllStringSubmatch(stripped, -1) {
		if !strings.Contains(m[2], "%") {
			addPolicy(m[1], m[2])
		}
	}
	if reForeachArray.MatchString(stripped) {
		arrMatches := reForeachArray.FindAllStringSubmatch(stripped, -1)
		schemas := reSchemaFormat.FindAllStringSubmatch(stripped, -1)
		forceSchemas := map[string]bool{}
		for _, fm := range reAlterFormatRLS.FindAllStringSubmatch(stripped, -1) {
			forceSchemas[strings.ToLower(fm[1])] = true
		}
		seenSchema := map[string]string{}
		for _, sm := range schemas {
			seenSchema[strings.ToLower(sm[1])] = sm[1]
		}
		for _, am := range arrMatches {
			for _, qm := range reQuotedItem.FindAllStringSubmatch(am[1], -1) {
				tbl := strings.TrimSpace(qm[1])
				if tbl == "" {
					continue
				}
				for lower, schema := range seenSchema {
					qualified := schema + "." + tbl
					if forceSchemas[lower] {
						addForceTable(qualified)
					} else {
						addTable(qualified)
					}
					for _, pm := range reCreatePolicyRef.FindAllStringSubmatch(stripped, -1) {
						if strings.EqualFold(pm[2], schema+".%I") {
							addPolicy(pm[1], qualified)
						}
					}
				}
			}
		}
	}
}

func normalizeTableIdent(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	parts := strings.Split(s, ".")
	for i := range parts {
		parts[i] = strings.TrimSpace(strings.Trim(parts[i], `"`))
	}
	return strings.Join(parts, ".")
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type gooseStmt struct {
	sql string // executable SQL (no StatementBegin/StatementEnd wrappers)
	raw string // original text including StatementBegin/StatementEnd if present
}

func splitGooseUpDown(src string) (up, down string, hasUp, hasDown bool) {
	lines := strings.SplitAfter(src, "\n")
	var upBuf, downBuf strings.Builder
	mode := "none"
	for _, line := range lines {
		if m := reGooseDirective.FindStringSubmatch(line); len(m) == 2 {
			switch strings.ToLower(m[1]) {
			case "up":
				hasUp = true
				mode = "up"
				continue
			case "down":
				hasDown = true
				mode = "down"
				continue
			}
		}
		switch mode {
		case "up":
			upBuf.WriteString(line)
		case "down":
			downBuf.WriteString(line)
		}
	}
	return upBuf.String(), downBuf.String(), hasUp, hasDown
}

func splitGooseStatements(upBody string) ([]gooseStmt, error) {
	lines := strings.SplitAfter(upBody, "\n")
	var out []gooseStmt
	var blockBuf strings.Builder
	var normalBuf strings.Builder
	inBlock := false

	flushNormal := func() error {
		if normalBuf.Len() == 0 {
			return nil
		}
		parts, err := splitSQLStatements(normalBuf.String())
		normalBuf.Reset()
		if err != nil {
			return err
		}
		for _, p := range parts {
			if strings.TrimSpace(stripSQLComments(p)) == "" {
				continue
			}
			out = append(out, gooseStmt{sql: p, raw: p})
		}
		return nil
	}

	for _, line := range lines {
		if m := reGooseDirective.FindStringSubmatch(line); len(m) == 2 {
			switch strings.ToLower(m[1]) {
			case "statementbegin":
				if inBlock {
					return nil, fmt.Errorf("nested -- +goose StatementBegin")
				}
				if err := flushNormal(); err != nil {
					return nil, err
				}
				inBlock = true
				blockBuf.Reset()
				continue
			case "statementend":
				if !inBlock {
					return nil, fmt.Errorf("unmatched -- +goose StatementEnd")
				}
				sqlText := strings.TrimSpace(blockBuf.String())
				blockBuf.Reset()
				inBlock = false
				if sqlText != "" {
					raw := "-- +goose StatementBegin\n" + sqlText + "\n-- +goose StatementEnd"
					out = append(out, gooseStmt{sql: sqlText, raw: raw})
				}
				continue
			}
		}
		if inBlock {
			blockBuf.WriteString(line)
		} else {
			normalBuf.WriteString(line)
		}
	}
	if inBlock {
		return nil, fmt.Errorf("unclosed -- +goose StatementBegin")
	}
	if err := flushNormal(); err != nil {
		return nil, err
	}
	return out, nil
}

// splitSQLStatements splits PostgreSQL SQL at top-level semicolons while
// respecting comments, quoted strings/identifiers, and $tag$...$tag$ blocks.
func splitSQLStatements(src string) ([]string, error) {
	var out []string
	start := 0
	n := len(src)
	for i := 0; i < n; {
		ch := src[i]
		// Line comment --
		if ch == '-' && i+1 < n && src[i+1] == '-' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		// Block comment /* ... */
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if src[i] == '/' && i+1 < n && src[i+1] == '*' {
					depth++
					i += 2
				} else if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					depth--
					i += 2
				} else {
					i++
				}
			}
			continue
		}
		// Single-quoted string literal '...'
		if ch == '\'' {
			i++
			for i < n {
				if src[i] == '\'' {
					if i+1 < n && src[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		// Double-quoted identifier "..."
		if ch == '"' {
			i++
			for i < n {
				if src[i] == '"' {
					if i+1 < n && src[i+1] == '"' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		// Dollar-quoted literal $tag$...$tag$
		if ch == '$' {
			if tag, ok := matchDollarTag(src[i:]); ok {
				end := strings.Index(src[i+len(tag):], tag)
				if end < 0 {
					return nil, fmt.Errorf("unterminated dollar-quoted block %s", tag)
				}
				i += len(tag) + end + len(tag)
				continue
			}
		}
		if ch == ';' {
			out = append(out, strings.TrimSpace(src[start:i+1]))
			start = i + 1
		}
		i++
	}
	if tail := strings.TrimSpace(src[start:]); tail != "" {
		out = append(out, tail)
	}
	return out, nil
}

func matchDollarTag(s string) (string, bool) {
	if len(s) < 2 || s[0] != '$' {
		return "", false
	}
	if s[1] == '$' {
		return "$$", true
	}
	if !isDollarStart(s[1]) {
		return "", false
	}
	for i := 2; i < len(s); i++ {
		if s[i] == '$' {
			return s[:i+1], true
		}
		if !isDollarPart(s[i]) {
			return "", false
		}
	}
	return "", false
}

func isDollarStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isDollarPart(b byte) bool {
	return isDollarStart(b) || (b >= '0' && b <= '9')
}

func stripSQLComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	n := len(src)
	for i := 0; i < n; {
		ch := src[i]
		if ch == '-' && i+1 < n && src[i+1] == '-' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if src[i] == '/' && i+1 < n && src[i+1] == '*' {
					depth++
					i += 2
				} else if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					depth--
					i += 2
				} else {
					i++
				}
			}
			b.WriteByte(' ')
			continue
		}
		if ch == '\'' {
			b.WriteByte(ch)
			i++
			for i < n {
				b.WriteByte(src[i])
				if src[i] == '\'' {
					if i+1 < n && src[i+1] == '\'' {
						b.WriteByte(src[i+1])
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return b.String()
}
