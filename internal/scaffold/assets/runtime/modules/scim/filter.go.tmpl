package scim

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/persistence/database"
)

const (
	MaxFilterLength = 1024
	MaxFilterDepth  = 8
)

// FilterExpr is a validated RFC 7644 filter AST node.
type FilterExpr interface {
	filterNode()
}

type FilterAttrExpr struct {
	Attr  string
	Op    string // eq | ne | co | sw | ew | pr | gt | ge | lt | le
	Value any    // nil for pr
}

type FilterLogicalExpr struct {
	Op    string // and | or
	Left  FilterExpr
	Right FilterExpr
}

type FilterNotExpr struct {
	Inner FilterExpr
}

func (*FilterAttrExpr) filterNode()    {}
func (*FilterLogicalExpr) filterNode() {}
func (*FilterNotExpr) filterNode()     {}

// FilterColumn maps one allowlisted canonical SCIM attribute to a SQL column.
type FilterColumn struct {
	Column    string
	Nullable  bool
	Lowercase bool
}

var userAllowedAttrs = map[string]string{
	"username":     "userName",
	"externalid":   "externalId",
	"id":           "id",
	"active":       "active",
	"displayname":  "displayName",
	"emails.value": "emails.value",
}

var groupAllowedAttrs = map[string]string{
	"displayname": "displayName",
	"externalid":  "externalId",
	"id":          "id",
}

func canonicalAttr(resourceType, raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch strings.ToLower(resourceType) {
	case "user", "users":
		s = strings.TrimPrefix(s, strings.ToLower(SchemaUser)+":")
		c, ok := userAllowedAttrs[s]
		return c, ok
	case "group", "groups":
		s = strings.TrimPrefix(s, strings.ToLower(SchemaGroup)+":")
		c, ok := groupAllowedAttrs[s]
		return c, ok
	default:
		return "", false
	}
}

type fTokKind int

const (
	fEOF fTokKind = iota
	fLParen
	fRParen
	fIdent
	fString
	fNumber
	fBool
	fNull
)

type fTok struct {
	kind fTokKind
	raw  string
	val  any
}

func tokenizeFilter(src string) ([]fTok, error) {
	var toks []fTok
	i := 0
	for i < len(src) {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		switch c {
		case '(':
			toks = append(toks, fTok{kind: fLParen, raw: "("})
			i++
		case ')':
			toks = append(toks, fTok{kind: fRParen, raw: ")"})
			i++
		case '"':
			j := i + 1
			var sb strings.Builder
			closed := false
			for j < len(src) {
				ch := src[j]
				if ch == '\\' {
					if j+1 >= len(src) {
						return nil, fmt.Errorf("%w: unterminated escape", ErrInvalidFilter)
					}
					sb.WriteByte(src[j+1])
					j += 2
					continue
				}
				if ch == '"' {
					closed = true
					j++
					break
				}
				sb.WriteByte(ch)
				j++
			}
			if !closed {
				return nil, fmt.Errorf("%w: unterminated string", ErrInvalidFilter)
			}
			toks = append(toks, fTok{kind: fString, raw: sb.String(), val: sb.String()})
			i = j
		default:
			if c == '-' || (c >= '0' && c <= '9') {
				j := i + 1
				isFloat := false
				for j < len(src) && ((src[j] >= '0' && src[j] <= '9') || src[j] == '.') {
					if src[j] == '.' {
						isFloat = true
					}
					j++
				}
				raw := src[i:j]
				if isFloat {
					fv, err := strconv.ParseFloat(raw, 64)
					if err != nil {
						return nil, fmt.Errorf("%w: invalid number %q", ErrInvalidFilter, raw)
					}
					toks = append(toks, fTok{kind: fNumber, raw: raw, val: fv})
				} else {
					iv, err := strconv.ParseInt(raw, 10, 64)
					if err != nil {
						return nil, fmt.Errorf("%w: invalid integer %q", ErrInvalidFilter, raw)
					}
					toks = append(toks, fTok{kind: fNumber, raw: raw, val: iv})
				}
				i = j
				continue
			}
			if isFilterIdentChar(c) {
				j := i + 1
				for j < len(src) && isFilterIdentChar(src[j]) {
					j++
				}
				raw := src[i:j]
				low := strings.ToLower(raw)
				switch low {
				case "true":
					toks = append(toks, fTok{kind: fBool, raw: raw, val: true})
				case "false":
					toks = append(toks, fTok{kind: fBool, raw: raw, val: false})
				case "null":
					toks = append(toks, fTok{kind: fNull, raw: raw, val: nil})
				default:
					toks = append(toks, fTok{kind: fIdent, raw: raw, val: raw})
				}
				i = j
				continue
			}
			return nil, fmt.Errorf("%w: unexpected character %q", ErrInvalidFilter, c)
		}
	}
	return toks, nil
}

func isFilterIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' || c == ':'
}

type filterParser struct {
	resType string
	toks    []fTok
	pos     int
}

// ParseFilter parses an RFC 7644 filter expression with case-insensitive
// operators, bounded length/depth, and strict indexed attribute allowlisting.
func ParseFilter(resourceType, raw string) (FilterExpr, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	if len(s) > MaxFilterLength {
		return nil, fmt.Errorf("%w: filter exceeds max length %d", ErrInvalidFilter, MaxFilterLength)
	}
	toks, err := tokenizeFilter(s)
	if err != nil {
		return nil, err
	}
	if len(toks) == 0 {
		return nil, nil
	}
	p := &filterParser{resType: resourceType, toks: toks}
	expr, err := p.parseOr(1)
	if err != nil {
		return nil, err
	}
	if p.pos != len(p.toks) {
		return nil, fmt.Errorf("%w: unexpected trailing token %q", ErrInvalidFilter, p.toks[p.pos].raw)
	}
	return expr, nil
}

func (p *filterParser) peek() fTok {
	if p.pos >= len(p.toks) {
		return fTok{kind: fEOF}
	}
	return p.toks[p.pos]
}

func (p *filterParser) next() fTok {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *filterParser) parseOr(depth int) (FilterExpr, error) {
	if depth > MaxFilterDepth {
		return nil, fmt.Errorf("%w: filter nesting exceeds %d", ErrInvalidFilter, MaxFilterDepth)
	}
	left, err := p.parseAnd(depth)
	if err != nil {
		return nil, err
	}
	for p.peek().kind == fIdent && strings.ToLower(p.peek().raw) == "or" {
		p.next()
		right, err := p.parseAnd(depth + 1)
		if err != nil {
			return nil, err
		}
		left = &FilterLogicalExpr{Op: "or", Left: left, Right: right}
	}
	return left, nil
}

func (p *filterParser) parseAnd(depth int) (FilterExpr, error) {
	if depth > MaxFilterDepth {
		return nil, fmt.Errorf("%w: filter nesting exceeds %d", ErrInvalidFilter, MaxFilterDepth)
	}
	left, err := p.parseNot(depth)
	if err != nil {
		return nil, err
	}
	for p.peek().kind == fIdent && strings.ToLower(p.peek().raw) == "and" {
		p.next()
		right, err := p.parseNot(depth + 1)
		if err != nil {
			return nil, err
		}
		left = &FilterLogicalExpr{Op: "and", Left: left, Right: right}
	}
	return left, nil
}

func (p *filterParser) parseNot(depth int) (FilterExpr, error) {
	if depth > MaxFilterDepth {
		return nil, fmt.Errorf("%w: filter nesting exceeds %d", ErrInvalidFilter, MaxFilterDepth)
	}
	if p.peek().kind == fIdent && strings.ToLower(p.peek().raw) == "not" {
		p.next()
		inner, err := p.parsePrimary(depth + 1)
		if err != nil {
			return nil, err
		}
		return &FilterNotExpr{Inner: inner}, nil
	}
	return p.parsePrimary(depth)
}

func (p *filterParser) parsePrimary(depth int) (FilterExpr, error) {
	if depth > MaxFilterDepth {
		return nil, fmt.Errorf("%w: filter nesting exceeds %d", ErrInvalidFilter, MaxFilterDepth)
	}
	tok := p.peek()
	if tok.kind == fLParen {
		p.next()
		inner, err := p.parseOr(depth + 1)
		if err != nil {
			return nil, err
		}
		if p.next().kind != fRParen {
			return nil, fmt.Errorf("%w: missing closing parenthesis", ErrInvalidFilter)
		}
		return inner, nil
	}
	if tok.kind != fIdent {
		return nil, fmt.Errorf("%w: expected attribute name, got %q", ErrInvalidFilter, tok.raw)
	}
	attrTok := p.next()
	attr, ok := canonicalAttr(p.resType, attrTok.raw)
	if !ok {
		return nil, fmt.Errorf("%w: attribute %q is not allowlisted for filtering", ErrInvalidFilter, attrTok.raw)
	}
	opTok := p.next()
	if opTok.kind != fIdent {
		return nil, fmt.Errorf("%w: expected operator after %q", ErrInvalidFilter, attrTok.raw)
	}
	op := strings.ToLower(opTok.raw)
	switch op {
	case "pr":
		return &FilterAttrExpr{Attr: attr, Op: "pr"}, nil
	case "eq", "ne", "co", "sw", "ew", "gt", "ge", "lt", "le":
		valTok := p.next()
		switch valTok.kind {
		case fString, fNumber, fBool, fNull:
			if err := validateFilterOpValue(attr, op, valTok.val); err != nil {
				return nil, err
			}
			return &FilterAttrExpr{Attr: attr, Op: op, Value: valTok.val}, nil
		default:
			return nil, fmt.Errorf("%w: expected literal value after %q", ErrInvalidFilter, op)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported operator %q", ErrInvalidFilter, opTok.raw)
	}
}

func validateFilterOpValue(attr, op string, val any) error {
	if attr == "active" {
		if op != "eq" && op != "ne" {
			return fmt.Errorf("%w: operator %q not supported for boolean attribute active", ErrInvalidFilter, op)
		}
		if val == nil {
			return nil
		}
		if _, ok := val.(bool); !ok {
			return fmt.Errorf("%w: attribute active requires boolean or null value", ErrInvalidFilter)
		}
		return nil
	}
	switch op {
	case "eq", "ne":
		if val == nil {
			return nil
		}
		if _, ok := val.(string); !ok {
			return fmt.Errorf("%w: attribute %q requires string or null value", ErrInvalidFilter, attr)
		}
		return nil
	case "co", "sw", "ew", "gt", "ge", "lt", "le":
		if _, ok := val.(string); !ok {
			return fmt.Errorf("%w: operator %q on attribute %q requires string value", ErrInvalidFilter, op, attr)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported operator %q", ErrInvalidFilter, op)
	}
}

// EvalUserFilter evaluates expr against u in memory.
func EvalUserFilter(expr FilterExpr, u UserResource) bool {
	return evalFilter(expr, func(attr string) (any, bool) {
		switch attr {
		case "userName":
			return u.UserName, u.UserName != ""
		case "externalId":
			return u.ExternalID, u.ExternalID != ""
		case "id":
			return u.ID, u.ID != ""
		case "active":
			return u.IsActive(), true
		case "displayName":
			return u.DisplayName, u.DisplayName != ""
		case "emails.value":
			em := u.PrimaryEmail()
			return em, em != ""
		default:
			return nil, false
		}
	})
}

// EvalGroupFilter evaluates expr against g in memory.
func EvalGroupFilter(expr FilterExpr, g GroupResource) bool {
	return evalFilter(expr, func(attr string) (any, bool) {
		switch attr {
		case "displayName":
			return g.DisplayName, g.DisplayName != ""
		case "externalId":
			return g.ExternalID, g.ExternalID != ""
		case "id":
			return g.ID, g.ID != ""
		default:
			return nil, false
		}
	})
}

func evalFilter(expr FilterExpr, get func(string) (any, bool)) bool {
	switch n := expr.(type) {
	case nil:
		return true
	case *FilterNotExpr:
		return !evalFilter(n.Inner, get)
	case *FilterLogicalExpr:
		if n.Op == "and" {
			return evalFilter(n.Left, get) && evalFilter(n.Right, get)
		}
		return evalFilter(n.Left, get) || evalFilter(n.Right, get)
	case *FilterAttrExpr:
		val, present := get(n.Attr)
		if n.Op == "pr" {
			return present
		}
		if n.Value == nil {
			if n.Op == "eq" {
				return !present
			}
			if n.Op == "ne" {
				return present
			}
			return false
		}
		if !present {
			return n.Op == "ne"
		}
		switch v := val.(type) {
		case bool:
			wb, ok := n.Value.(bool)
			if !ok {
				return false
			}
			if n.Op == "eq" {
				return v == wb
			}
			if n.Op == "ne" {
				return v != wb
			}
			return false
		case string:
			ws, ok := n.Value.(string)
			if !ok {
				return false
			}
			vl, wl := strings.ToLower(v), strings.ToLower(ws)
			switch n.Op {
			case "eq":
				return vl == wl
			case "ne":
				return vl != wl
			case "co":
				return strings.Contains(vl, wl)
			case "sw":
				return strings.HasPrefix(vl, wl)
			case "ew":
				return strings.HasSuffix(vl, wl)
			case "gt":
				return vl > wl
			case "ge":
				return vl >= wl
			case "lt":
				return vl < wl
			case "le":
				return vl <= wl
			}
		}
		return false
	default:
		return false
	}
}

// CompileFilterSQL compiles expr into a parenthesized WhereBuilder closure
// restricted to allowlisted FilterColumns, preserving outer tenant_id AND isolation.
func CompileFilterSQL(expr FilterExpr, cols map[string]FilterColumn) (func(*database.WhereBuilder), error) {
	if expr == nil {
		return nil, nil
	}
	return compileFilterNode(expr, cols)
}

func compileFilterNode(expr FilterExpr, cols map[string]FilterColumn) (func(*database.WhereBuilder), error) {
	switch n := expr.(type) {
	case *FilterNotExpr:
		inner, err := compileFilterNode(n.Inner, cols)
		if err != nil {
			return nil, err
		}
		return func(w *database.WhereBuilder) { w.Not(inner) }, nil
	case *FilterLogicalExpr:
		l, err := compileFilterNode(n.Left, cols)
		if err != nil {
			return nil, err
		}
		r, err := compileFilterNode(n.Right, cols)
		if err != nil {
			return nil, err
		}
		if n.Op == "and" {
			return func(w *database.WhereBuilder) {
				w.And(func(sub *database.WhereBuilder) {
					l(sub)
					r(sub)
				})
			}, nil
		}
		return func(w *database.WhereBuilder) { w.Or(l, r) }, nil
	case *FilterAttrExpr:
		col, ok := cols[n.Attr]
		if !ok || strings.TrimSpace(col.Column) == "" {
			return nil, fmt.Errorf("%w: attribute %q has no mapped SQL column", ErrInvalidFilter, n.Attr)
		}
		if n.Op != "pr" {
			if err := validateFilterOpValue(n.Attr, n.Op, n.Value); err != nil {
				return nil, err
			}
		}
		normVal := func(v any) any {
			if col.Lowercase {
				if s, ok := v.(string); ok {
					return strings.ToLower(s)
				}
			}
			return v
		}
		switch n.Op {
		case "pr":
			return func(w *database.WhereBuilder) {
				w.And(func(b *database.WhereBuilder) {
					b.IsNotNull(col.Column)
					if n.Attr != "active" {
						b.Neq(col.Column, "")
					}
				})
			}, nil
		case "eq":
			if n.Value == nil {
				if n.Attr != "active" {
					if col.Nullable {
						return func(w *database.WhereBuilder) {
							w.Or(
								func(b *database.WhereBuilder) { b.IsNull(col.Column) },
								func(b *database.WhereBuilder) { b.Eq(col.Column, "") },
							)
						}, nil
					}
					return func(w *database.WhereBuilder) { w.Eq(col.Column, "") }, nil
				}
				return func(w *database.WhereBuilder) { w.IsNull(col.Column) }, nil
			}
			val := normVal(n.Value)
			return func(w *database.WhereBuilder) { w.Eq(col.Column, val) }, nil
		case "ne":
			if n.Value == nil {
				if n.Attr != "active" {
					if col.Nullable {
						return func(w *database.WhereBuilder) {
							w.And(func(b *database.WhereBuilder) {
								b.IsNotNull(col.Column)
								b.Neq(col.Column, "")
							})
						}, nil
					}
					return func(w *database.WhereBuilder) { w.Neq(col.Column, "") }, nil
				}
				return func(w *database.WhereBuilder) { w.IsNotNull(col.Column) }, nil
			}
			val := normVal(n.Value)
			if col.Nullable {
				return func(w *database.WhereBuilder) {
					w.Or(
						func(b *database.WhereBuilder) { b.IsNull(col.Column) },
						func(b *database.WhereBuilder) { b.Neq(col.Column, val) },
					)
				}, nil
			}
			return func(w *database.WhereBuilder) { w.Neq(col.Column, val) }, nil
		case "co", "sw", "ew":
			s, ok := n.Value.(string)
			if !ok {
				return nil, fmt.Errorf("%w: %s requires string value", ErrInvalidFilter, n.Op)
			}
			if col.Lowercase {
				s = strings.ToLower(s)
			}
			op := "contains"
			switch n.Op {
			case "sw":
				op = "startsWith"
			case "ew":
				op = "endsWith"
			}
			return func(w *database.WhereBuilder) { w.MatchLiteral(col.Column, op, s) }, nil
		case "gt":
			val := normVal(n.Value)
			return func(w *database.WhereBuilder) { w.Gt(col.Column, val) }, nil
		case "ge":
			val := normVal(n.Value)
			return func(w *database.WhereBuilder) { w.Gte(col.Column, val) }, nil
		case "lt":
			val := normVal(n.Value)
			return func(w *database.WhereBuilder) { w.Lt(col.Column, val) }, nil
		case "le":
			val := normVal(n.Value)
			return func(w *database.WhereBuilder) { w.Lte(col.Column, val) }, nil
		default:
			return nil, fmt.Errorf("%w: unsupported operator %q", ErrInvalidFilter, n.Op)
		}
	default:
		return nil, ErrInvalidFilter
	}
}
