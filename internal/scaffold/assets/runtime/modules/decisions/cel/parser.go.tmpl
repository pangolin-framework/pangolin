package cel

import (
	"fmt"
	"regexp"
)

type expr interface {
	span() (int, int, int)
	typ() Type
	setType(Type)
}

type baseExpr struct {
	line   int
	col    int
	endCol int
	t      Type
}

func (b *baseExpr) span() (int, int, int) { return b.line, b.col, b.endCol }
func (b *baseExpr) typ() Type             { return b.t }
func (b *baseExpr) setType(t Type)        { b.t = t }

type litExpr struct {
	baseExpr
	val any
}

type identExpr struct {
	baseExpr
	name string
}

type selectExpr struct {
	baseExpr
	target expr
	field  string
}

type indexExpr struct {
	baseExpr
	target expr
	index  expr
}

type callExpr struct {
	baseExpr
	receiver expr // nil for free functions
	name     string
	args     []expr
	compiled *regexp.Regexp // precompiled literal matches() regex
}

type listExpr struct {
	baseExpr
	elems []expr
}

type mapEntry struct {
	key expr
	val expr
}

type mapExpr struct {
	baseExpr
	entries []mapEntry
}

type unaryExpr struct {
	baseExpr
	op      tokenKind
	operand expr
}

type binaryExpr struct {
	baseExpr
	op    tokenKind
	left  expr
	right expr
}

type ternaryExpr struct {
	baseExpr
	cond expr
	yes  expr
	no   expr
}

type hasExpr struct {
	baseExpr
	target expr
	field  string
}

type compExpr struct {
	baseExpr
	macro  string // "all", "exists", "exists_one", "filter", "map"
	target expr
	varNam string
	body   expr
}

type parser struct {
	tokens []token
	pos    int
	depth  int
	limits CostLimits
}

func parse(src string, limits CostLimits) (expr, error) {
	if len(src) == 0 {
		return nil, diagErr("PARSE_EMPTY", "expression must not be empty", "", 1, 1, 1)
	}
	if len(src) > limits.MaxExpressionBytes {
		return nil, diagErr("PARSE_TOO_LARGE", fmt.Sprintf("expression exceeds %d bytes", limits.MaxExpressionBytes), "", 1, 1, 1)
	}
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: toks, limits: limits}
	e, err := p.parseTernary()
	if err != nil {
		return nil, err
	}
	if cur := p.peek(); cur.kind != tokEOF {
		return nil, diagErr("PARSE_TRAILING", fmt.Sprintf("unexpected token %q", cur.text), "", cur.line, cur.col, cur.endCol)
	}
	return e, nil
}

func (p *parser) peek() token {
	if p.pos >= len(p.tokens) {
		return token{kind: tokEOF}
	}
	return p.tokens[p.pos]
}

func (p *parser) next() token {
	t := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return t
}

func (p *parser) enter() error {
	p.depth++
	if p.depth > p.limits.MaxASTDepth {
		cur := p.peek()
		return diagErr("PARSE_DEPTH", fmt.Sprintf("expression nesting exceeds max depth %d", p.limits.MaxASTDepth), "", cur.line, cur.col, cur.endCol)
	}
	return nil
}

func (p *parser) leave() { p.depth-- }

func (p *parser) parseTernary() (expr, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	cond, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokQuestion {
		return cond, nil
	}
	q := p.next()
	yes, err := p.parseTernary()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokColon {
		cur := p.peek()
		return nil, diagErr("PARSE_EXPECTED", "expected ':' in ternary expression", "", cur.line, cur.col, cur.endCol)
	}
	p.next()
	no, err := p.parseTernary()
	if err != nil {
		return nil, err
	}
	return &ternaryExpr{
		baseExpr: baseExpr{line: q.line, col: q.col, endCol: noEnd(no)},
		cond:     cond,
		yes:      yes,
		no:       no,
	}, nil
}

func (p *parser) parseOr() (expr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		op := p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &binaryExpr{baseExpr: baseExpr{line: op.line, col: op.col, endCol: noEnd(right)}, op: tokOr, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (expr, error) {
	left, err := p.parseRelation()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		op := p.next()
		right, err := p.parseRelation()
		if err != nil {
			return nil, err
		}
		left = &binaryExpr{baseExpr: baseExpr{line: op.line, col: op.col, endCol: noEnd(right)}, op: tokAnd, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseRelation() (expr, error) {
	left, err := p.parseAdd()
	if err != nil {
		return nil, err
	}
	for {
		k := p.peek().kind
		if k != tokEq && k != tokNeq && k != tokLt && k != tokLte && k != tokGt && k != tokGte && k != tokIn {
			break
		}
		op := p.next()
		right, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		left = &binaryExpr{baseExpr: baseExpr{line: op.line, col: op.col, endCol: noEnd(right)}, op: op.kind, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseAdd() (expr, error) {
	left, err := p.parseMul()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokPlus || p.peek().kind == tokMinus {
		op := p.next()
		right, err := p.parseMul()
		if err != nil {
			return nil, err
		}
		left = &binaryExpr{baseExpr: baseExpr{line: op.line, col: op.col, endCol: noEnd(right)}, op: op.kind, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseMul() (expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokStar || p.peek().kind == tokSlash || p.peek().kind == tokPercent {
		op := p.next()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &binaryExpr{baseExpr: baseExpr{line: op.line, col: op.col, endCol: noEnd(right)}, op: op.kind, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseUnary() (expr, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	if p.peek().kind == tokNot || p.peek().kind == tokMinus {
		op := p.next()
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &unaryExpr{baseExpr: baseExpr{line: op.line, col: op.col, endCol: noEnd(inner)}, op: op.kind, operand: inner}, nil
	}
	return p.parsePostfix()
}

func (p *parser) parsePostfix() (expr, error) {
	cur, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		switch p.peek().kind {
		case tokDot:
			p.next()
			fld := p.next()
			if fld.kind != tokIdent {
				return nil, diagErr("PARSE_EXPECTED", "expected field or method name after '.'", "", fld.line, fld.col, fld.endCol)
			}
			if p.peek().kind == tokLParen {
				p.next()
				if isMacroName(fld.text) {
					comp, err := p.parseMacro(cur, fld)
					if err != nil {
						return nil, err
					}
					cur = comp
					continue
				}
				args, endTok, err := p.parseArgList()
				if err != nil {
					return nil, err
				}
				cur = &callExpr{
					baseExpr: baseExpr{line: fld.line, col: fld.col, endCol: endTok.endCol},
					receiver: cur,
					name:     fld.text,
					args:     args,
				}
			} else {
				cur = &selectExpr{
					baseExpr: baseExpr{line: fld.line, col: fld.col, endCol: fld.endCol},
					target:   cur,
					field:    fld.text,
				}
			}
		case tokLBracket:
			lb := p.next()
			idxExpr, err := p.parseTernary()
			if err != nil {
				return nil, err
			}
			if p.peek().kind != tokRBracket {
				t := p.peek()
				return nil, diagErr("PARSE_EXPECTED", "expected ']'", "", t.line, t.col, t.endCol)
			}
			rb := p.next()
			cur = &indexExpr{
				baseExpr: baseExpr{line: lb.line, col: lb.col, endCol: rb.endCol},
				target:   cur,
				index:    idxExpr,
			}
		default:
			return cur, nil
		}
	}
}

func isMacroName(name string) bool {
	switch name {
	case "all", "exists", "exists_one", "filter", "map":
		return true
	default:
		return false
	}
}

func (p *parser) parseMacro(target expr, nameTok token) (expr, error) {
	v := p.next()
	if v.kind != tokIdent {
		return nil, diagErr("PARSE_MACRO", "macro iteration variable must be an identifier", "", v.line, v.col, v.endCol)
	}
	if p.peek().kind != tokComma {
		t := p.peek()
		return nil, diagErr("PARSE_EXPECTED", "expected ',' after macro variable", "", t.line, t.col, t.endCol)
	}
	p.next()
	body, err := p.parseTernary()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokRParen {
		t := p.peek()
		return nil, diagErr("PARSE_EXPECTED", "expected ')' closing macro", "", t.line, t.col, t.endCol)
	}
	rp := p.next()
	return &compExpr{
		baseExpr: baseExpr{line: nameTok.line, col: nameTok.col, endCol: rp.endCol},
		macro:    nameTok.text,
		target:   target,
		varNam:   v.text,
		body:     body,
	}, nil
}

func (p *parser) parsePrimary() (expr, error) {
	t := p.next()
	switch t.kind {
	case tokTrue:
		return &litExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: t.endCol, t: TypeBool}, val: true}, nil
	case tokFalse:
		return &litExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: t.endCol, t: TypeBool}, val: false}, nil
	case tokNull:
		return &litExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: t.endCol, t: TypeNull}, val: nil}, nil
	case tokInt:
		return &litExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: t.endCol, t: TypeInt}, val: t.intVal}, nil
	case tokUint:
		return &litExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: t.endCol, t: TypeUint}, val: t.uVal}, nil
	case tokDouble:
		return &litExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: t.endCol, t: TypeDouble}, val: t.fVal}, nil
	case tokString:
		if len(t.text) > p.limits.MaxStringBytes {
			return nil, diagErr("PARSE_STRING_LIMIT", fmt.Sprintf("string literal exceeds %d bytes", p.limits.MaxStringBytes), "", t.line, t.col, t.endCol)
		}
		return &litExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: t.endCol, t: TypeString}, val: t.text}, nil
	case tokBytes:
		return &litExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: t.endCol, t: TypeBytes}, val: t.bVal}, nil
	case tokIdent:
		if p.peek().kind == tokLParen {
			p.next()
			if t.text == "has" {
				arg, err := p.parseTernary()
				if err != nil {
					return nil, err
				}
				if p.peek().kind != tokRParen {
					rt := p.peek()
					return nil, diagErr("PARSE_EXPECTED", "expected ')' closing has()", "", rt.line, rt.col, rt.endCol)
				}
				rp := p.next()
				sel, ok := arg.(*selectExpr)
				if !ok {
					return nil, diagErr("PARSE_HAS", "has() requires a field selection like has(a.b)", "", t.line, t.col, rp.endCol)
				}
				return &hasExpr{
					baseExpr: baseExpr{line: t.line, col: t.col, endCol: rp.endCol},
					target:   sel.target,
					field:    sel.field,
				}, nil
			}
			args, endTok, err := p.parseArgList()
			if err != nil {
				return nil, err
			}
			return &callExpr{
				baseExpr: baseExpr{line: t.line, col: t.col, endCol: endTok.endCol},
				name:     t.text,
				args:     args,
			}, nil
		}
		return &identExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: t.endCol}, name: t.text}, nil
	case tokLParen:
		inner, err := p.parseTernary()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokRParen {
			rt := p.peek()
			return nil, diagErr("PARSE_EXPECTED", "expected ')'", "", rt.line, rt.col, rt.endCol)
		}
		p.next()
		return inner, nil
	case tokLBracket:
		var elems []expr
		if p.peek().kind != tokRBracket {
			for {
				el, err := p.parseTernary()
				if err != nil {
					return nil, err
				}
				elems = append(elems, el)
				if len(elems) > p.limits.MaxListSize {
					return nil, diagErr("PARSE_LIST_LIMIT", fmt.Sprintf("list literal exceeds %d elements", p.limits.MaxListSize), "", t.line, t.col, noEnd(el))
				}
				if p.peek().kind != tokComma {
					break
				}
				p.next()
			}
		}
		if p.peek().kind != tokRBracket {
			rt := p.peek()
			return nil, diagErr("PARSE_EXPECTED", "expected ']'", "", rt.line, rt.col, rt.endCol)
		}
		rb := p.next()
		return &listExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: rb.endCol}, elems: elems}, nil
	case tokLBrace:
		var entries []mapEntry
		if p.peek().kind != tokRBrace {
			for {
				k, err := p.parseTernary()
				if err != nil {
					return nil, err
				}
				if p.peek().kind != tokColon {
					ct := p.peek()
					return nil, diagErr("PARSE_EXPECTED", "expected ':' in map literal", "", ct.line, ct.col, ct.endCol)
				}
				p.next()
				v, err := p.parseTernary()
				if err != nil {
					return nil, err
				}
				entries = append(entries, mapEntry{key: k, val: v})
				if len(entries) > p.limits.MaxListSize {
					return nil, diagErr("PARSE_MAP_LIMIT", fmt.Sprintf("map literal exceeds %d entries", p.limits.MaxListSize), "", t.line, t.col, noEnd(v))
				}
				if p.peek().kind != tokComma {
					break
				}
				p.next()
			}
		}
		if p.peek().kind != tokRBrace {
			rt := p.peek()
			return nil, diagErr("PARSE_EXPECTED", "expected '}'", "", rt.line, rt.col, rt.endCol)
		}
		rb := p.next()
		return &mapExpr{baseExpr: baseExpr{line: t.line, col: t.col, endCol: rb.endCol}, entries: entries}, nil
	default:
		return nil, diagErr("PARSE_UNEXPECTED", fmt.Sprintf("unexpected token %q", t.text), "", t.line, t.col, t.endCol)
	}
}

func (p *parser) parseArgList() ([]expr, token, error) {
	var args []expr
	if p.peek().kind != tokRParen {
		for {
			arg, err := p.parseTernary()
			if err != nil {
				return nil, token{}, err
			}
			args = append(args, arg)
			if p.peek().kind != tokComma {
				break
			}
			p.next()
		}
	}
	if p.peek().kind != tokRParen {
		t := p.peek()
		return nil, token{}, diagErr("PARSE_EXPECTED", "expected ')'", "", t.line, t.col, t.endCol)
	}
	return args, p.next(), nil
}

func noEnd(e expr) int {
	_, _, ec := e.span()
	return ec
}
