package schema

import (
	"fmt"
	"strings"
)

// Node is a JSONC AST node with 1-based source positions.
type Node struct {
	Kind  NodeKind
	Line  int
	Col   int
	Str   string      // string / number raw / bool raw
	Num   float64
	Bool  bool
	Keys  []string          // object keys in order
	KeyPos map[string]Pos   // key positions
	Items []*Node           // array items
	Props map[string]*Node  // object values
}

// NodeKind enumerates AST node kinds.
type NodeKind int

const (
	KindObject NodeKind = iota
	KindArray
	KindString
	KindNumber
	KindBool
	KindNull
)

// Pos is a 1-based source position.
type Pos struct{ Line, Col int }

// ParseError is a syntax error with position.
type ParseError struct {
	Line, Col int
	Msg       string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("%d:%d: %s", e.Line, e.Col, e.Msg)
}

// ParseJSONC parses JSONC (BOM, // and /* */ comments, trailing commas)
// into a Node tree with exact positions.
func ParseJSONC(src string) (*Node, error) {
	if strings.HasPrefix(src, "\uFEFF") {
		src = strings.TrimPrefix(src, "\uFEFF")
	}
	p := &jsoncParser{src: []rune(src), line: 1, col: 1}
	p.skipWS()
	n, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos < len(p.src) {
		return nil, p.errf("unexpected trailing content")
	}
	return n, nil
}

type jsoncParser struct {
	src  []rune
	pos  int
	line int
	col  int
}

func (p *jsoncParser) errf(format string, args ...any) error {
	return &ParseError{Line: p.line, Col: p.col, Msg: fmt.Sprintf(format, args...)}
}

func (p *jsoncParser) peek() rune {
	if p.pos >= len(p.src) {
		return 0
	}
	return p.src[p.pos]
}

func (p *jsoncParser) next() rune {
	r := p.src[p.pos]
	p.pos++
	if r == '\n' {
		p.line++
		p.col = 1
	} else {
		p.col++
	}
	return r
}

func (p *jsoncParser) skipWS() {
	for p.pos < len(p.src) {
		r := p.peek()
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			p.next()
			continue
		}
		if r == '/' && p.pos+1 < len(p.src) {
			n := p.src[p.pos+1]
			if n == '/' {
				for p.pos < len(p.src) && p.peek() != '\n' {
					p.next()
				}
				continue
			}
			if n == '*' {
				p.next()
				p.next()
				for p.pos < len(p.src) {
					if p.peek() == '*' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '/' {
						p.next()
						p.next()
						break
					}
					p.next()
				}
				continue
			}
		}
		return
	}
}

func (p *jsoncParser) parseValue() (*Node, error) {
	p.skipWS()
	switch r := p.peek(); {
	case r == '{':
		return p.parseObject()
	case r == '[':
		return p.parseArray()
	case r == '"':
		s, err := p.parseString()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: KindString, Line: s.line, Col: s.col, Str: s.val}, nil
	case r == '-' || (r >= '0' && r <= '9'):
		return p.parseNumber()
	case r == 't' || r == 'f':
		return p.parseBool()
	case r == 'n':
		return p.parseNull()
	default:
		return nil, p.errf("unexpected character %q", string(r))
	}
}

type strRes struct {
	line, col int
	val       string
}

func (p *jsoncParser) parseString() (strRes, error) {
	line, col := p.line, p.col
	p.next() // opening quote
	var b strings.Builder
	for {
		if p.pos >= len(p.src) {
			return strRes{}, p.errf("unterminated string")
		}
		r := p.next()
		switch r {
		case '"':
			return strRes{line, col, b.String()}, nil
		case '\\':
			if p.pos >= len(p.src) {
				return strRes{}, p.errf("unterminated escape")
			}
			e := p.next()
			switch e {
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			case '/':
				b.WriteByte('/')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				if p.pos+4 > len(p.src) {
					return strRes{}, p.errf("bad unicode escape")
				}
				var v rune
				for i := 0; i < 4; i++ {
					c := p.next()
					var d rune
					switch {
					case c >= '0' && c <= '9':
						d = c - '0'
					case c >= 'a' && c <= 'f':
						d = c - 'a' + 10
					case c >= 'A' && c <= 'F':
						d = c - 'A' + 10
					default:
						return strRes{}, p.errf("bad unicode escape")
					}
					v = v*16 + d
				}
				b.WriteRune(v)
			default:
				return strRes{}, p.errf("bad escape \\%s", string(e))
			}
		default:
			b.WriteRune(r)
		}
	}
}

func (p *jsoncParser) parseObject() (*Node, error) {
	line, col := p.line, p.col
	p.next() // {
	n := &Node{Kind: KindObject, Line: line, Col: col,
		Keys: []string{}, KeyPos: map[string]Pos{}, Props: map[string]*Node{}}
	p.skipWS()
	if p.peek() == '}' {
		p.next()
		return n, nil
	}
	for {
		p.skipWS()
		if p.peek() != '"' {
			return nil, p.errf("expected object key string")
		}
		kres, err := p.parseString()
		if err != nil {
			return nil, err
		}
		key := kres.val
		if _, exists := n.Props[key]; !exists {
			n.Keys = append(n.Keys, key)
		}
		n.KeyPos[key] = Pos{kres.line, kres.col}
		p.skipWS()
		if p.peek() != ':' {
			return nil, p.errf("expected ':' after key %q", key)
		}
		p.next()
		v, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		n.Props[key] = v
		p.skipWS()
		switch p.peek() {
		case ',':
			p.next()
			p.skipWS()
			if p.peek() == '}' { // trailing comma
				p.next()
				return n, nil
			}
		case '}':
			p.next()
			return n, nil
		default:
			return nil, p.errf("expected ',' or '}' in object")
		}
	}
}

func (p *jsoncParser) parseArray() (*Node, error) {
	line, col := p.line, p.col
	p.next() // [
	n := &Node{Kind: KindArray, Line: line, Col: col}
	p.skipWS()
	if p.peek() == ']' {
		p.next()
		return n, nil
	}
	for {
		v, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		n.Items = append(n.Items, v)
		p.skipWS()
		switch p.peek() {
		case ',':
			p.next()
			p.skipWS()
			if p.peek() == ']' { // trailing comma
				p.next()
				return n, nil
			}
		case ']':
			p.next()
			return n, nil
		default:
			return nil, p.errf("expected ',' or ']' in array")
		}
	}
}

func (p *jsoncParser) parseNumber() (*Node, error) {
	line, col := p.line, p.col
	start := p.pos
	if p.peek() == '-' {
		p.next()
	}
	digits := false
	for p.pos < len(p.src) && ((p.peek() >= '0' && p.peek() <= '9') || p.peek() == '.' ||
		p.peek() == 'e' || p.peek() == 'E' || p.peek() == '+' || p.peek() == '-') {
		if p.peek() >= '0' && p.peek() <= '9' {
			digits = true
		}
		p.next()
	}
	if !digits {
		return nil, p.errf("invalid number")
	}
	raw := string(p.src[start:p.pos])
	num, err := strconvParseFloat(raw)
	if err != nil {
		return nil, p.errf("invalid number %q", raw)
	}
	return &Node{Kind: KindNumber, Line: line, Col: col, Num: num, Str: raw}, nil
}

// strconvParseFloat is a minimal JSON-number parser (no fmt dependency loop).
func strconvParseFloat(s string) (float64, error) {
	mant, exp := 0.0, 0.0
	neg := false
	i := 0
	if i < len(s) && s[i] == '-' {
		neg = true
		i++
	}
	dot := false
	scale := 0.1
	digits := false
	for ; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			digits = true
			d := float64(c - '0')
			if !dot {
				mant = mant*10 + d
			} else {
				mant += d * scale
				scale /= 10
			}
		case c == '.':
			if dot {
				return 0, fmt.Errorf("two dots")
			}
			dot = true
		case c == 'e' || c == 'E':
			i++
			expNeg := false
			if i < len(s) && (s[i] == '+' || s[i] == '-') {
				expNeg = s[i] == '-'
				i++
			}
			e, eDigits := 0, false
			for ; i < len(s); i++ {
				if s[i] < '0' || s[i] > '9' {
					return 0, fmt.Errorf("bad exponent")
				}
				eDigits = true
				e = e*10 + int(s[i]-'0')
			}
			if !eDigits {
				return 0, fmt.Errorf("bad exponent")
			}
			if expNeg {
				e = -e
			}
			exp = float64(e)
			i = len(s)
			digits = true
		default:
			return 0, fmt.Errorf("bad char %q", string(c))
		}
	}
	if !digits {
		return 0, fmt.Errorf("no digits")
	}
	out := mant
	if exp > 0 {
		for j := 0; j < int(exp) && j < 400; j++ {
			out *= 10
		}
	} else if exp < 0 {
		for j := 0; j < -int(exp) && j < 400; j++ {
			out /= 10
		}
	}
	if neg {
		out = -out
	}
	return out, nil
}

func (p *jsoncParser) parseBool() (*Node, error) {
	line, col := p.line, p.col
	if p.matchWord("true") {
		return &Node{Kind: KindBool, Line: line, Col: col, Bool: true, Str: "true"}, nil
	}
	if p.matchWord("false") {
		return &Node{Kind: KindBool, Line: line, Col: col, Bool: false, Str: "false"}, nil
	}
	return nil, p.errf("invalid literal")
}

func (p *jsoncParser) parseNull() (*Node, error) {
	line, col := p.line, p.col
	if p.matchWord("null") {
		return &Node{Kind: KindNull, Line: line, Col: col, Str: "null"}, nil
	}
	return nil, p.errf("invalid literal")
}

func (p *jsoncParser) matchWord(w string) bool {
	end := p.pos + len([]rune(w))
	if end > len(p.src) || string(p.src[p.pos:end]) != w {
		return false
	}
	if end < len(p.src) {
		nr := p.src[end]
		if (nr >= 'a' && nr <= 'z') || (nr >= 'A' && nr <= 'Z') || nr == '_' {
			return false
		}
	}
	for i := 0; i < len([]rune(w)); i++ {
		p.next()
	}
	return true
}

// ToValue converts a Node to plain Go values (map[string]any, []any,
// string, float64, bool, nil).
func (n *Node) ToValue() any {
	if n == nil {
		return nil
	}
	switch n.Kind {
	case KindObject:
		m := make(map[string]any, len(n.Keys))
		for _, k := range n.Keys {
			m[k] = n.Props[k].ToValue()
		}
		return m
	case KindArray:
		out := make([]any, 0, len(n.Items))
		for _, it := range n.Items {
			out = append(out, it.ToValue())
		}
		return out
	case KindString:
		return n.Str
	case KindNumber:
		return n.Num
	case KindBool:
		return n.Bool
	}
	return nil
}

// ForbiddenKeys must never be accepted in dot-path get/set.
var ForbiddenKeys = []string{"__proto__", "prototype", "constructor"}

// IsForbiddenKey reports whether key is a prototype-pollution vector.
func IsForbiddenKey(key string) bool {
	for _, k := range ForbiddenKeys {
		if key == k {
			return true
		}
	}
	return false
}
