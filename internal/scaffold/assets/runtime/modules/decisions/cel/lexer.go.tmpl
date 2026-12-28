package cel

import (
	"fmt"
	"strconv"
	"strings"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokIdent
	tokInt
	tokUint
	tokDouble
	tokString
	tokBytes
	tokTrue
	tokFalse
	tokNull
	tokIn

	tokPlus
	tokMinus
	tokStar
	tokSlash
	tokPercent
	tokEq
	tokNeq
	tokLt
	tokLte
	tokGt
	tokGte
	tokAnd
	tokOr
	tokNot
	tokQuestion
	tokColon
	tokDot
	tokComma
	tokLParen
	tokRParen
	tokLBracket
	tokRBracket
	tokLBrace
	tokRBrace
)

type token struct {
	kind   tokenKind
	text   string
	intVal int64
	uVal   uint64
	fVal   float64
	bVal   []byte
	line   int
	col    int
	endCol int
}

func lex(src string) ([]token, error) {
	var out []token
	line, col := 1, 1
	i := 0
	n := len(src)

	advance := func(count int) {
		for range count {
			if i < n && src[i] == '\n' {
				line++
				col = 1
			} else {
				col++
			}
			i++
		}
	}

	for i < n {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			advance(1)
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '/' {
			for i < n && src[i] != '\n' {
				advance(1)
			}
			continue
		}
		sl, sc := line, col

		// Bytes literal b"..." / b'...'
		if (c == 'b' || c == 'B') && i+1 < n && (src[i+1] == '"' || src[i+1] == '\'') {
			advance(1)
			str, err := scanString(src, &i, &line, &col, false)
			if err != nil {
				return nil, diagErr("LEX_STRING", err.Error(), "", sl, sc, col)
			}
			out = append(out, token{kind: tokBytes, bVal: []byte(str), line: sl, col: sc, endCol: col})
			continue
		}
		// Raw string r"..." / r'...'
		if (c == 'r' || c == 'R') && i+1 < n && (src[i+1] == '"' || src[i+1] == '\'') {
			advance(1)
			str, err := scanString(src, &i, &line, &col, true)
			if err != nil {
				return nil, diagErr("LEX_STRING", err.Error(), "", sl, sc, col)
			}
			out = append(out, token{kind: tokString, text: str, line: sl, col: sc, endCol: col})
			continue
		}
		if c == '"' || c == '\'' {
			str, err := scanString(src, &i, &line, &col, false)
			if err != nil {
				return nil, diagErr("LEX_STRING", err.Error(), "", sl, sc, col)
			}
			out = append(out, token{kind: tokString, text: str, line: sl, col: sc, endCol: col})
			continue
		}
		if c >= '0' && c <= '9' {
			tok, err := scanNumber(src, &i, &line, &col)
			if err != nil {
				return nil, diagErr("LEX_NUMBER", err.Error(), "", sl, sc, col)
			}
			tok.line, tok.col, tok.endCol = sl, sc, col
			out = append(out, tok)
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' {
			start := i
			for i < n && ((src[i] >= 'a' && src[i] <= 'z') || (src[i] >= 'A' && src[i] <= 'Z') || (src[i] >= '0' && src[i] <= '9') || src[i] == '_') {
				advance(1)
			}
			word := src[start:i]
			kind := tokIdent
			switch word {
			case "true":
				kind = tokTrue
			case "false":
				kind = tokFalse
			case "null":
				kind = tokNull
			case "in":
				kind = tokIn
			}
			out = append(out, token{kind: kind, text: word, line: sl, col: sc, endCol: col})
			continue
		}

		// Two-character operators
		if i+1 < n {
			two := src[i : i+2]
			var tk tokenKind
			switch two {
			case "==":
				tk = tokEq
			case "!=":
				tk = tokNeq
			case "<=":
				tk = tokLte
			case ">=":
				tk = tokGte
			case "&&":
				tk = tokAnd
			case "||":
				tk = tokOr
			}
			if tk != tokEOF {
				advance(2)
				out = append(out, token{kind: tk, text: two, line: sl, col: sc, endCol: col})
				continue
			}
		}

		var tk tokenKind
		switch c {
		case '+':
			tk = tokPlus
		case '-':
			tk = tokMinus
		case '*':
			tk = tokStar
		case '/':
			tk = tokSlash
		case '%':
			tk = tokPercent
		case '<':
			tk = tokLt
		case '>':
			tk = tokGt
		case '!':
			tk = tokNot
		case '?':
			tk = tokQuestion
		case ':':
			tk = tokColon
		case '.':
			tk = tokDot
		case ',':
			tk = tokComma
		case '(':
			tk = tokLParen
		case ')':
			tk = tokRParen
		case '[':
			tk = tokLBracket
		case ']':
			tk = tokRBracket
		case '{':
			tk = tokLBrace
		case '}':
			tk = tokRBrace
		default:
			return nil, diagErr("LEX_CHAR", fmt.Sprintf("unexpected character %q", c), "", sl, sc, sc+1)
		}
		advance(1)
		out = append(out, token{kind: tk, text: string(c), line: sl, col: sc, endCol: col})
	}
	out = append(out, token{kind: tokEOF, line: line, col: col, endCol: col})
	return out, nil
}

func scanString(src string, idx, line, col *int, raw bool) (string, error) {
	quote := src[*idx]
	*idx++
	*col++
	var b strings.Builder
	for *idx < len(src) {
		ch := src[*idx]
		if ch == '\n' {
			return "", fmt.Errorf("unterminated string literal")
		}
		if ch == quote {
			*idx++
			*col++
			return b.String(), nil
		}
		if !raw && ch == '\\' {
			*idx++
			*col++
			if *idx >= len(src) {
				return "", fmt.Errorf("unterminated escape sequence")
			}
			esc := src[*idx]
			*idx++
			*col++
			switch esc {
			case '\\', '"', '\'':
				b.WriteByte(esc)
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '0':
				b.WriteByte(0)
			case 'x':
				if *idx+2 > len(src) {
					return "", fmt.Errorf("invalid \\x escape")
				}
				v, err := strconv.ParseUint(src[*idx:*idx+2], 16, 8)
				if err != nil {
					return "", fmt.Errorf("invalid \\x escape")
				}
				b.WriteByte(byte(v))
				*idx += 2
				*col += 2
			default:
				return "", fmt.Errorf("unknown escape \\%c", esc)
			}
			continue
		}
		b.WriteByte(ch)
		*idx++
		*col++
	}
	return "", fmt.Errorf("unterminated string literal")
}

func scanNumber(src string, idx, line, col *int) (token, error) {
	start := *idx
	isFloat := false
	isHex := false
	if src[*idx] == '0' && *idx+1 < len(src) && (src[*idx+1] == 'x' || src[*idx+1] == 'X') {
		isHex = true
		*idx += 2
		*col += 2
		for *idx < len(src) && isHexDigit(src[*idx]) {
			*idx++
			*col++
		}
	} else {
		for *idx < len(src) && src[*idx] >= '0' && src[*idx] <= '9' {
			*idx++
			*col++
		}
		if *idx < len(src) && src[*idx] == '.' && *idx+1 < len(src) && src[*idx+1] >= '0' && src[*idx+1] <= '9' {
			isFloat = true
			*idx++
			*col++
			for *idx < len(src) && src[*idx] >= '0' && src[*idx] <= '9' {
				*idx++
				*col++
			}
		}
		if *idx < len(src) && (src[*idx] == 'e' || src[*idx] == 'E') {
			isFloat = true
			*idx++
			*col++
			if *idx < len(src) && (src[*idx] == '+' || src[*idx] == '-') {
				*idx++
				*col++
			}
			digits := 0
			for *idx < len(src) && src[*idx] >= '0' && src[*idx] <= '9' {
				*idx++
				*col++
				digits++
			}
			if digits == 0 {
				return token{}, fmt.Errorf("invalid exponent in number literal")
			}
		}
	}
	isUint := false
	if !isFloat && *idx < len(src) && (src[*idx] == 'u' || src[*idx] == 'U') {
		isUint = true
		*idx++
		*col++
	}
	raw := src[start:*idx]
	if isUint {
		v, err := strconv.ParseUint(raw[:len(raw)-1], 0, 64)
		if err != nil {
			return token{}, fmt.Errorf("invalid uint literal %q", raw)
		}
		return token{kind: tokUint, text: raw, uVal: v}, nil
	}
	if isFloat {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return token{}, fmt.Errorf("invalid float literal %q", raw)
		}
		return token{kind: tokDouble, text: raw, fVal: v}, nil
	}
	if isHex && len(raw) <= 2 {
		return token{}, fmt.Errorf("invalid hex literal %q", raw)
	}
	v, err := strconv.ParseInt(raw, 0, 64)
	if err != nil {
		return token{}, fmt.Errorf("invalid int literal %q", raw)
	}
	return token{kind: tokInt, text: raw, intVal: v}, nil
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
