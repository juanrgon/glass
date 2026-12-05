// Package syntax turns Glass source text into an AST.
package syntax

import (
	"fmt"
	"strings"
	"unicode"
)

// Pos is a position in a source file. Lines and columns start at 1.
type Pos struct {
	Line int
	Col  int
}

func (p Pos) String() string { return fmt.Sprintf("%d:%d", p.Line, p.Col) }

// Kind is the kind of a token.
type Kind int

const (
	EOF Kind = iota
	Newline
	Ident
	Int
	Dec
	String
	Keyword
	Punct
)

func (k Kind) String() string {
	switch k {
	case EOF:
		return "end of file"
	case Newline:
		return "newline"
	case Ident:
		return "name"
	case Int:
		return "integer"
	case Dec:
		return "decimal"
	case String:
		return "string"
	case Keyword:
		return "keyword"
	case Punct:
		return "symbol"
	}
	return "token"
}

// StrPart is one piece of a string literal: plain text, or an
// interpolated expression written as {expr}.
type StrPart struct {
	Text   string // plain text, or the source of the expression
	IsExpr bool
	Pos    Pos // position of the expression source
}

// Token is one lexical token.
type Token struct {
	Kind  Kind
	Text  string // the token text; for numbers, the digits without the unit
	Unit  string // unit suffix for number literals, like "usd" in 5usd
	Parts []StrPart
	Pos   Pos
	End   Pos // position just after the token
}

func (t Token) String() string {
	switch t.Kind {
	case EOF, Newline:
		return t.Kind.String()
	case String:
		return "string"
	}
	return Quote(t.Text + t.Unit)
}

// Comment is a // comment. Trailing is true when code comes before it on
// the same line.
type Comment struct {
	Text     string
	Pos      Pos
	Trailing bool
}

var keywords = map[string]bool{
	"fn": true, "let": true, "var": true, "if": true, "else": true,
	"match": true, "for": true, "in": true, "while": true, "return": true,
	"break": true, "continue": true, "const": true,
	"true": true, "false": true, "and": true, "or": true, "not": true,
	"type": true, "enum": true, "unit": true, "use": true, "uses": true,
	"needs": true, "gives": true, "example": true, "expect": true,
	"try": true, "mut": true, "with": true, "because": true, "ok": true,
	"err": true,
}

// IsKeyword reports whether s is a reserved word.
func IsKeyword(s string) bool { return keywords[s] }

// Error is a syntax or type error with a position.
type Error struct {
	File string
	Pos  Pos
	Msg  string
	Hint string
}

func (e *Error) Error() string {
	s := fmt.Sprintf("%s:%s: %s", e.File, e.Pos, e.Msg)
	if e.Hint != "" {
		s += "\n    hint: " + e.Hint
	}
	return s
}

type lexer struct {
	file     string
	src      []rune
	i        int
	line     int
	col      int
	toks     []Token
	comments []Comment
	depth    []rune // open ( and [ suppress newlines; { does not
}

// Lex splits src into tokens and comments.
func Lex(file, src string) ([]Token, []Comment, error) {
	lx := &lexer{file: file, src: []rune(src), line: 1, col: 1}
	if err := lx.run(); err != nil {
		return nil, nil, err
	}
	return lx.toks, lx.comments, nil
}

func (lx *lexer) errf(p Pos, format string, args ...any) error {
	return &Error{File: lx.file, Pos: p, Msg: fmt.Sprintf(format, args...)}
}

func (lx *lexer) peek(off int) rune {
	if lx.i+off < len(lx.src) {
		return lx.src[lx.i+off]
	}
	return 0
}

func (lx *lexer) advance() rune {
	r := lx.src[lx.i]
	lx.i++
	if r == '\n' {
		lx.line++
		lx.col = 1
	} else {
		lx.col++
	}
	return r
}

func (lx *lexer) pos() Pos { return Pos{lx.line, lx.col} }

func (lx *lexer) emit(t Token) {
	t.End = lx.pos()
	lx.toks = append(lx.toks, t)
}

// needsNewline reports whether a newline after the last token ends a
// statement, like Go's automatic semicolons.
func (lx *lexer) needsNewline() bool {
	if len(lx.depth) > 0 && lx.depth[len(lx.depth)-1] != '{' {
		return false
	}
	if len(lx.toks) == 0 {
		return false
	}
	t := lx.toks[len(lx.toks)-1]
	switch t.Kind {
	case Ident, Int, Dec, String:
		return true
	case Keyword:
		switch t.Text {
		case "return", "true", "false", "ok", "err":
			return true
		}
	case Punct:
		switch t.Text {
		case ")", "]", "}":
			return true
		}
	}
	return false
}

func (lx *lexer) run() error {
	for lx.i < len(lx.src) {
		r := lx.peek(0)
		switch {
		case r == '\n':
			if lx.needsNewline() {
				lx.emit(Token{Kind: Newline, Text: "\n", Pos: lx.pos()})
			}
			lx.advance()
		case r == ' ' || r == '\t' || r == '\r':
			lx.advance()
		case r == '/' && lx.peek(1) == '/':
			p := lx.pos()
			trailing := len(lx.toks) > 0 && lx.toks[len(lx.toks)-1].Pos.Line == p.Line &&
				lx.toks[len(lx.toks)-1].Kind != Newline
			var sb strings.Builder
			for lx.i < len(lx.src) && lx.peek(0) != '\n' {
				sb.WriteRune(lx.advance())
			}
			lx.comments = append(lx.comments, Comment{Text: strings.TrimRight(sb.String(), " \t\r"), Pos: p, Trailing: trailing})
		case unicode.IsLetter(r) || r == '_':
			p := lx.pos()
			var sb strings.Builder
			for lx.i < len(lx.src) && (unicode.IsLetter(lx.peek(0)) || unicode.IsDigit(lx.peek(0)) || lx.peek(0) == '_') {
				sb.WriteRune(lx.advance())
			}
			s := sb.String()
			if keywords[s] {
				lx.emit(Token{Kind: Keyword, Text: s, Pos: p})
			} else {
				lx.emit(Token{Kind: Ident, Text: s, Pos: p})
			}
		case unicode.IsDigit(r):
			if err := lx.number(); err != nil {
				return err
			}
		case r == '"':
			if err := lx.str(); err != nil {
				return err
			}
		default:
			if err := lx.punct(); err != nil {
				return err
			}
		}
	}
	if lx.needsNewline() {
		lx.emit(Token{Kind: Newline, Text: "\n", Pos: lx.pos()})
	}
	lx.emit(Token{Kind: EOF, Pos: lx.pos()})
	return nil
}

func (lx *lexer) number() error {
	p := lx.pos()
	var sb strings.Builder
	digits := func() {
		for lx.i < len(lx.src) && (unicode.IsDigit(lx.peek(0)) || lx.peek(0) == '_') {
			r := lx.advance()
			if r != '_' {
				sb.WriteRune(r)
			}
		}
	}
	digits()
	kind := Int
	// A dot only starts a fraction when a digit follows, so 0..10 is a range.
	if lx.peek(0) == '.' && unicode.IsDigit(lx.peek(1)) {
		kind = Dec
		sb.WriteRune(lx.advance())
		digits()
	}
	var unit strings.Builder
	for lx.i < len(lx.src) && (unicode.IsLetter(lx.peek(0)) || (unit.Len() > 0 && (unicode.IsDigit(lx.peek(0)) || lx.peek(0) == '_'))) {
		unit.WriteRune(lx.advance())
	}
	lx.emit(Token{Kind: kind, Text: sb.String(), Unit: unit.String(), Pos: p})
	return nil
}

func (lx *lexer) str() error {
	p := lx.pos()
	lx.advance() // opening quote
	var parts []StrPart
	var sb strings.Builder
	flush := func() {
		if sb.Len() > 0 {
			parts = append(parts, StrPart{Text: sb.String()})
			sb.Reset()
		}
	}
	for {
		if lx.i >= len(lx.src) || lx.peek(0) == '\n' {
			return lx.errf(p, "this string is never closed")
		}
		r := lx.advance()
		switch r {
		case '"':
			flush()
			lx.emit(Token{Kind: String, Parts: parts, Pos: p})
			return nil
		case '\\':
			if lx.i >= len(lx.src) {
				return lx.errf(p, "this string is never closed")
			}
			e := lx.advance()
			switch e {
			case 'n':
				sb.WriteRune('\n')
			case 't':
				sb.WriteRune('\t')
			case '"', '\\', '{', '}':
				sb.WriteRune(e)
			default:
				return lx.errf(Pos{lx.line, lx.col - 2}, "unknown escape \\%c", e)
			}
		case '{':
			flush()
			ep := lx.pos()
			var expr strings.Builder
			depth := 1
			for {
				if lx.i >= len(lx.src) || lx.peek(0) == '\n' {
					return lx.errf(ep, "this {expression} inside a string is never closed")
				}
				c := lx.advance()
				if c == '{' {
					depth++
				} else if c == '}' {
					depth--
					if depth == 0 {
						break
					}
				} else if c == '"' {
					return lx.errf(ep, "strings inside {expression} are not allowed")
				}
				expr.WriteRune(c)
			}
			parts = append(parts, StrPart{Text: expr.String(), IsExpr: true, Pos: ep})
		default:
			sb.WriteRune(r)
		}
	}
}

var puncts = []string{
	"..", "->", "=>", "==", "!=", "<=", ">=",
	"(", ")", "[", "]", "{", "}", ",", ":", ".", "=", "+", "-", "*", "/", "%", "<", ">",
}

func (lx *lexer) punct() error {
	p := lx.pos()
	for _, s := range puncts {
		rs := []rune(s)
		match := true
		for k, c := range rs {
			if lx.peek(k) != c {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		for range rs {
			lx.advance()
		}
		switch s {
		case "(", "[", "{":
			lx.depth = append(lx.depth, rs[0])
		case ")", "]", "}":
			if len(lx.depth) > 0 {
				lx.depth = lx.depth[:len(lx.depth)-1]
			}
		}
		lx.emit(Token{Kind: Punct, Text: s, Pos: p})
		return nil
	}
	r := lx.peek(0)
	switch r {
	case '!':
		return lx.errf(p, "Glass has no ! operator")
	case '&', '|':
		return lx.errf(p, "Glass uses the words and, or, not instead of symbols")
	case '\'':
		return lx.errf(p, "strings use double quotes")
	}
	return lx.errf(p, "unexpected character %s", QuoteRune(r))
}
