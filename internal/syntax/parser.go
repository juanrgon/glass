package syntax

import (
	"fmt"
	"strings"
	"unicode"
)

type parser struct {
	file    string
	src     []string // source lines
	toks    []Token
	i       int
	prevEnd Pos
}

type bailout struct{ err *Error }

// ParseFile parses a whole .glass file.
func ParseFile(name, src string) (f *File, err error) {
	toks, comments, lerr := Lex(name, src)
	if lerr != nil {
		return nil, lerr
	}
	p := &parser{file: name, src: strings.Split(src, "\n"), toks: toks}
	defer func() {
		if r := recover(); r != nil {
			b, ok := r.(bailout)
			if !ok {
				panic(r)
			}
			f, err = nil, b.err
		}
	}()
	f = &File{Name: name, Comments: comments}
	for {
		p.skipNewlines()
		if p.peek().Kind == EOF {
			break
		}
		f.Decls = append(f.Decls, p.decl())
	}
	return f, nil
}

// ParseExpr parses a single expression. It is used by tests and tools.
func ParseExpr(src string) (e Expr, err error) {
	toks, _, lerr := Lex("<expr>", src)
	if lerr != nil {
		return nil, lerr
	}
	p := &parser{file: "<expr>", src: []string{src}, toks: toks}
	defer func() {
		if r := recover(); r != nil {
			b, ok := r.(bailout)
			if !ok {
				panic(r)
			}
			e, err = nil, b.err
		}
	}()
	e = p.expr()
	p.skipNewlines()
	p.expectKind(EOF)
	return e, nil
}

// ---- token helpers ----

func (p *parser) peek() Token { return p.toks[p.i] }

func (p *parser) peekAt(n int) Token {
	if p.i+n < len(p.toks) {
		return p.toks[p.i+n]
	}
	return p.toks[len(p.toks)-1]
}

func (p *parser) next() Token {
	t := p.toks[p.i]
	if t.Kind != EOF {
		p.i++
	}
	if t.Kind != Newline {
		p.prevEnd = t.End
	}
	return t
}

func (p *parser) fail(pos Pos, hint string, format string, args ...any) {
	panic(bailout{&Error{File: p.file, Pos: pos, Msg: fmt.Sprintf(format, args...), Hint: hint}})
}

func (p *parser) is(text string) bool {
	t := p.peek()
	return (t.Kind == Punct || t.Kind == Keyword) && t.Text == text
}

func (p *parser) accept(text string) bool {
	if p.is(text) {
		p.next()
		return true
	}
	return false
}

func (p *parser) expect(text string) Token {
	if !p.is(text) {
		t := p.peek()
		p.fail(t.Pos, "", "expected %s but found %s", Quote(text), t)
	}
	return p.next()
}

func (p *parser) expectKind(k Kind) Token {
	t := p.peek()
	if t.Kind != k {
		p.fail(t.Pos, "", "expected %s but found %s", k, t)
	}
	return p.next()
}

func (p *parser) ident() Token {
	t := p.peek()
	if t.Kind == Keyword {
		p.fail(t.Pos, "", "%s is a reserved word and cannot be used as a name", Quote(t.Text))
	}
	return p.expectKind(Ident)
}

func (p *parser) skipNewlines() {
	for p.peek().Kind == Newline {
		p.next()
	}
}

// endStmt requires a statement to end at a newline or a closing brace.
func (p *parser) endStmt() {
	t := p.peek()
	if t.Kind == Newline {
		p.next()
		return
	}
	if p.is("}") || t.Kind == EOF {
		return
	}
	p.fail(t.Pos, "put each statement on its own line", "expected a new line but found %s", t)
}

// source returns the source text between two positions on one or more lines.
func (p *parser) source(start, end Pos) string {
	if start.Line < 1 || end.Line > len(p.src) {
		return ""
	}
	if start.Line == end.Line {
		line := []rune(p.src[start.Line-1])
		a, b := start.Col-1, end.Col-1
		if a < 0 || b > len(line) || a > b {
			return ""
		}
		return string(line[a:b])
	}
	var sb strings.Builder
	sb.WriteString(string([]rune(p.src[start.Line-1])[start.Col-1:]))
	for l := start.Line; l < end.Line-1; l++ {
		sb.WriteString(" " + strings.TrimSpace(p.src[l]))
	}
	sb.WriteString(" " + strings.TrimSpace(string([]rune(p.src[end.Line-1])[:end.Col-1])))
	return sb.String()
}

func isUpper(s string) bool {
	for _, r := range s {
		return unicode.IsUpper(r)
	}
	return false
}

// ---- declarations ----

func (p *parser) decl() Decl {
	t := p.peek()
	switch {
	case p.is("use"):
		return p.useDecl()
	case p.is("unit"):
		start := p.next().Pos
		name := p.ident()
		d := &UnitDecl{Name: name.Text}
		d.Start, d.End = start, p.prevEnd
		p.endStmt()
		return d
	case p.is("type"):
		return p.typeDecl()
	case p.is("enum"):
		return p.enumDecl()
	case p.is("fn"):
		return p.fnDecl()
	case p.is("const"):
		start := p.next().Pos
		name := p.ident()
		d := &ConstDecl{Name: name.Text}
		if p.accept(":") {
			d.Type = p.typeExpr()
		}
		p.expect("=")
		d.Value = p.expr()
		d.Start, d.End = start, p.prevEnd
		p.endStmt()
		return d
	case p.is("example"):
		start := p.next().Pos
		name := p.expectKind(String)
		d := &ExampleDecl{Name: plainString(name)}
		d.Body = p.block()
		d.Start, d.End = start, p.prevEnd
		p.endStmt()
		return d
	}
	p.fail(t.Pos, "top-level code goes inside fn main() or an example block",
		"expected fn, type, enum, const, unit, use or example but found %s", t)
	return nil
}

func plainString(t Token) string {
	var sb strings.Builder
	for _, part := range t.Parts {
		if part.IsExpr {
			sb.WriteString("{" + part.Text + "}")
		} else {
			sb.WriteString(part.Text)
		}
	}
	return sb.String()
}

func (p *parser) useDecl() Decl {
	start := p.next().Pos
	mod := p.ident()
	d := &UseDecl{Module: mod.Text}
	p.expect(".")
	if p.is("*") {
		star := p.next()
		p.fail(star.Pos, fmt.Sprintf("list each name you need: use %s.{name1, name2}", mod.Text),
			"wildcard imports are not allowed, because a reader could not tell where names come from")
	}
	if p.peek().Kind == Ident {
		d.Names = []string{p.next().Text}
	} else {
		p.expect("{")
		for !p.is("}") {
			d.Names = append(d.Names, p.ident().Text)
			if !p.accept(",") {
				break
			}
		}
		p.expect("}")
	}
	d.Start, d.End = start, p.prevEnd
	p.endStmt()
	return d
}

func (p *parser) typeDecl() Decl {
	start := p.next().Pos
	name := p.ident()
	if !isUpper(name.Text) {
		p.fail(name.Pos, "", "type names start with a capital letter")
	}
	d := &TypeDecl{Name: name.Text, TypeParams: p.typeParams()}
	p.expect("{")
	p.skipNewlines()
	for !p.is("}") {
		fname := p.ident()
		p.expect(":")
		d.Fields = append(d.Fields, Field{Name: fname.Text, Type: p.typeOr(), Pos: fname.Pos})
		if !p.accept(",") {
			if p.peek().Kind != Newline {
				break
			}
		}
		p.skipNewlines()
	}
	p.expect("}")
	d.Start, d.End = start, p.prevEnd
	p.endStmt()
	return d
}

func (p *parser) enumDecl() Decl {
	start := p.next().Pos
	name := p.ident()
	if !isUpper(name.Text) {
		p.fail(name.Pos, "", "enum names start with a capital letter")
	}
	d := &EnumDecl{Name: name.Text, TypeParams: p.typeParams()}
	p.expect("{")
	p.skipNewlines()
	for !p.is("}") {
		vname := p.ident()
		if !isUpper(vname.Text) {
			p.fail(vname.Pos, "", "variant names start with a capital letter")
		}
		v := Variant{Name: vname.Text, Pos: vname.Pos}
		if p.accept("(") {
			for !p.is(")") {
				v.Payload = append(v.Payload, p.typeOr())
				if !p.accept(",") {
					break
				}
			}
			p.expect(")")
		}
		d.Variants = append(d.Variants, v)
		if !p.accept(",") {
			if p.peek().Kind != Newline {
				break
			}
		}
		p.skipNewlines()
	}
	p.expect("}")
	d.Start, d.End = start, p.prevEnd
	p.endStmt()
	return d
}

// typeParams parses the optional type parameters of a generic declaration:
// [T] or [K, V].
func (p *parser) typeParams() []TypeParam {
	if !p.accept("[") {
		return nil
	}
	var tps []TypeParam
	for !p.is("]") {
		t := p.ident()
		if !isUpper(t.Text) {
			p.fail(t.Pos, "", "type parameter names start with a capital letter, like T")
		}
		tps = append(tps, TypeParam{Name: t.Text, Pos: t.Pos})
		if !p.accept(",") {
			break
		}
	}
	end := p.expect("]")
	if len(tps) == 0 {
		p.fail(end.Pos, "", "[] needs at least one type parameter, like [T]")
	}
	return tps
}

func (p *parser) params() []Param {
	p.expect("(")
	var ps []Param
	for !p.is(")") {
		mut := p.accept("mut")
		name := p.ident()
		p.expect(":")
		ps = append(ps, Param{Name: name.Text, Mut: mut, Type: p.typeOr(), Pos: name.Pos})
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
	return ps
}

func (p *parser) fnDecl() Decl {
	start := p.next().Pos
	name := p.ident()
	d := &FnDecl{Name: name.Text, TypeParams: p.typeParams()}
	d.Params = p.params()
	if p.accept("->") {
		d.Ret = p.typeExpr()
		if p.accept("or") {
			d.Err = p.typeExpr()
		}
	}
	for {
		p.skipNewlines()
		switch {
		case p.is("uses"):
			p.next()
			for {
				d.Uses = append(d.Uses, p.effect())
				if !p.accept(",") {
					break
				}
			}
		case p.is("needs"):
			p.next()
			for {
				d.Needs = append(d.Needs, p.expr())
				if !p.accept(",") {
					break
				}
			}
		case p.is("gives"):
			p.next()
			d.Gives = append(d.Gives, p.gives())
		default:
			if !p.is("{") {
				t := p.peek()
				p.fail(t.Pos, "", "expected uses, needs, gives or { but found %s", t)
			}
			d.Body = p.block()
			d.Start, d.End = start, p.prevEnd
			p.endStmt()
			return d
		}
	}
}

func (p *parser) gives() Gives {
	// Try "pattern => cond" first, then fall back to a plain condition.
	save := p.i
	if pat, ok := p.tryPattern(); ok && p.accept("=>") {
		return Gives{Pat: pat, Cond: p.expr()}
	}
	p.i = save
	return Gives{Cond: p.expr()}
}

func (p *parser) tryPattern() (pat Pattern, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, isBail := r.(bailout); !isBail {
				panic(r)
			}
			pat, ok = nil, false
		}
	}()
	return p.pattern(), true
}

// effectRoots are the first words of the known effects.
var effectRoots = map[string]bool{"console": true, "clock": true, "random": true, "fs": true, "net": true, "db": true, "env": true, "proc": true}

// effectList parses the effects after uses in a function type or an
// anonymous function. A comma goes on to another effect only when one
// follows, so a parameter list can continue after a function type:
// f: Fn(Str) -> () uses console, n: Int.
func (p *parser) effectList() []Effect {
	out := []Effect{p.effect()}
	for p.is(",") && p.peekAt(1).Kind == Ident && effectRoots[p.peekAt(1).Text] && p.peekAt(2).Text != ":" {
		p.next()
		out = append(out, p.effect())
	}
	return out
}

func (p *parser) effect() Effect {
	t := p.ident()
	e := Effect{Name: t.Text, Pos: t.Pos}
	for p.is(".") && p.peekAt(1).Kind == Ident {
		p.next()
		e.Name += "." + p.next().Text
	}
	if p.accept("(") {
		if p.peek().Kind == String {
			e.Arg = plainString(p.next())
		} else {
			var sb strings.Builder
			for !p.is(")") {
				tok := p.next()
				if tok.Kind == EOF || tok.Kind == Newline {
					p.fail(tok.Pos, "", "effect argument is never closed")
				}
				sb.WriteString(tok.Text + tok.Unit)
			}
			e.Arg = sb.String()
		}
		p.expect(")")
	}
	return e
}

// typeOr parses a type that may be a result: T or E.
func (p *parser) typeOr() *TypeExpr {
	t := p.typeExpr()
	if p.accept("or") {
		return &TypeExpr{Name: "or", Args: []*TypeExpr{t, p.typeExpr()}, Pos: t.Pos}
	}
	return t
}

func (p *parser) typeExpr() *TypeExpr {
	t := p.peek()
	if p.accept("(") {
		if p.accept(")") {
			return &TypeExpr{Name: "()", Pos: t.Pos}
		}
		te := &TypeExpr{Name: "tuple", Pos: t.Pos}
		for !p.is(")") {
			te.Args = append(te.Args, p.typeOr())
			if !p.accept(",") {
				break
			}
		}
		p.expect(")")
		if len(te.Args) < 2 {
			p.fail(t.Pos, "", "a tuple type needs at least two items, like (Int, Str)")
		}
		return te
	}
	name := p.ident()
	te := &TypeExpr{Name: name.Text, Pos: name.Pos}
	if name.Text == "Fn" {
		p.expect("(")
		for !p.is(")") {
			te.Args = append(te.Args, p.typeOr())
			if !p.accept(",") {
				break
			}
		}
		p.expect(")")
		p.expect("->")
		te.Ret = p.typeOr()
		// The effects of a function type sit on the same line, so the uses
		// of a function that returns one stay on the lines below.
		if p.accept("uses") {
			te.Uses = p.effectList()
		}
		return te
	}
	if p.accept("[") {
		for !p.is("]") {
			te.Args = append(te.Args, p.typeOr())
			if !p.accept(",") {
				break
			}
		}
		p.expect("]")
	}
	return te
}

// ---- statements ----

func (p *parser) block() *Block {
	open := p.expect("{")
	b := &Block{}
	b.P = open.Pos
	for {
		p.skipNewlines()
		if p.is("}") {
			break
		}
		if p.peek().Kind == EOF {
			p.fail(open.Pos, "", "this { is never closed")
		}
		b.Stmts = append(b.Stmts, p.stmt())
	}
	b.End = p.expect("}").Pos
	return b
}

func (p *parser) stmt() Stmt {
	t := p.peek()
	start := t.Pos
	var s Stmt
	switch {
	case p.is("let") || p.is("var"):
		isVar := p.next().Text == "var"
		ls := &LetStmt{Var: isVar}
		if p.is("(") {
			ls.Pat = p.tuplePat()
		} else {
			ls.Name = p.ident().Text
		}
		if p.accept(":") {
			ls.Type = p.typeOr()
		}
		p.expect("=")
		ls.Value = p.expr()
		ls.Start, ls.End = start, p.prevEnd
		s = ls
	case p.is("return"):
		p.next()
		rs := &ReturnStmt{}
		if p.peek().Kind != Newline && !p.is("}") {
			rs.Value = p.expr()
		}
		rs.Start, rs.End = start, p.prevEnd
		s = rs
	case p.is("break"):
		p.next()
		bs := &BreakStmt{}
		bs.Start, bs.End = start, p.prevEnd
		s = bs
	case p.is("continue"):
		p.next()
		cs := &ContinueStmt{}
		cs.Start, cs.End = start, p.prevEnd
		s = cs
	case p.is("for"):
		p.next()
		fs := &ForStmt{}
		if p.is("(") {
			fs.Pat = p.tuplePat()
		} else {
			fs.Name = p.ident().Text
		}
		p.expect("in")
		fs.Iter = p.expr()
		fs.Body = p.block()
		fs.Start, fs.End = start, p.prevEnd
		s = fs
	case p.is("while"):
		p.next()
		ws := &WhileStmt{Cond: p.expr()}
		ws.Body = p.block()
		ws.Start, ws.End = start, p.prevEnd
		s = ws
	case p.is("expect"):
		p.next()
		cstart := p.peek().Pos
		es := &ExpectStmt{Cond: p.expr()}
		es.Src = p.source(cstart, p.prevEnd)
		es.Start, es.End = start, p.prevEnd
		s = es
	default:
		x := p.expr()
		if p.is("=") {
			eq := p.next()
			switch x.(type) {
			case *Name, *FieldExpr, *Index:
			default:
				p.fail(eq.Pos, "", "you can only assign to a variable, a field, or a list element")
			}
			as := &AssignStmt{Target: x, Value: p.expr()}
			as.Start, as.End = start, p.prevEnd
			s = as
		} else {
			es := &ExprStmt{X: x}
			es.Start, es.End = start, p.prevEnd
			s = es
		}
	}
	p.endStmt()
	return s
}

// ---- expressions ----

func (p *parser) expr() Expr { return p.orExpr() }

func (p *parser) orExpr() Expr {
	x := p.andExpr()
	for p.is("or") {
		t := p.next()
		b := &Binary{Op: "or", X: x, Y: p.andExpr()}
		b.P = t.Pos
		x = b
	}
	return x
}

func (p *parser) andExpr() Expr {
	x := p.notExpr()
	for p.is("and") {
		t := p.next()
		b := &Binary{Op: "and", X: x, Y: p.notExpr()}
		b.P = t.Pos
		x = b
	}
	return x
}

func (p *parser) notExpr() Expr {
	if p.is("not") {
		t := p.next()
		u := &Unary{Op: "not", X: p.notExpr()}
		u.P = t.Pos
		return u
	}
	return p.cmpExpr()
}

var cmpOps = map[string]bool{"==": true, "!=": true, "<": true, "<=": true, ">": true, ">=": true}

func (p *parser) cmpExpr() Expr {
	x := p.rangeExpr()
	t := p.peek()
	if t.Kind == Punct && cmpOps[t.Text] {
		p.next()
		b := &Binary{Op: t.Text, X: x, Y: p.rangeExpr()}
		b.P = t.Pos
		if n := p.peek(); n.Kind == Punct && cmpOps[n.Text] {
			p.fail(n.Pos, "write a < b and b < c", "comparisons cannot be chained")
		}
		return b
	}
	return x
}

func (p *parser) rangeExpr() Expr {
	x := p.addExpr()
	if p.is("..") {
		t := p.next()
		b := &Binary{Op: "..", X: x, Y: p.addExpr()}
		b.P = t.Pos
		return b
	}
	return x
}

func (p *parser) addExpr() Expr {
	x := p.mulExpr()
	for p.is("+") || p.is("-") {
		t := p.next()
		b := &Binary{Op: t.Text, X: x, Y: p.mulExpr()}
		b.P = t.Pos
		x = b
	}
	return x
}

func (p *parser) mulExpr() Expr {
	x := p.unaryExpr()
	for p.is("*") || p.is("/") || p.is("%") {
		t := p.next()
		b := &Binary{Op: t.Text, X: x, Y: p.unaryExpr()}
		b.P = t.Pos
		x = b
	}
	return x
}

func (p *parser) unaryExpr() Expr {
	t := p.peek()
	if p.is("-") {
		p.next()
		u := &Unary{Op: "-", X: p.unaryExpr()}
		u.P = t.Pos
		return u
	}
	if p.is("try") {
		p.next()
		tr := &Try{X: p.unaryExpr()}
		tr.P = t.Pos
		if p.is("else") {
			p.next()
			tr.Else = p.postfixExpr()
		}
		return tr
	}
	return p.postfixExpr()
}

func (p *parser) args() []Arg {
	p.expect("(")
	var args []Arg
	for !p.is(")") {
		var a Arg
		a.Mut = p.accept("mut")
		if p.peek().Kind == Ident && p.peekAt(1).Kind == Punct && p.peekAt(1).Text == ":" {
			a.Name = p.next().Text
			p.next()
		}
		a.Value = p.expr()
		args = append(args, a)
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
	return args
}

func (p *parser) postfixExpr() Expr {
	x := p.primary()
	for {
		t := p.peek()
		switch {
		case p.is("("):
			c := &Call{Fn: x, Args: p.args()}
			c.P = t.Pos
			x = c
		case p.is("."):
			p.next()
			name := p.ident()
			f := &FieldExpr{X: x, Name: name.Text}
			f.P = name.Pos
			x = f
		case p.is("["):
			p.next()
			ix := &Index{X: x, Index: p.expr()}
			ix.P = t.Pos
			p.expect("]")
			x = ix
		case p.is("with"):
			p.next()
			w := &With{X: x, Args: p.args()}
			w.P = t.Pos
			for _, a := range w.Args {
				if a.Name == "" {
					p.fail(t.Pos, "write x with (field: value)", "with needs named fields")
				}
			}
			x = w
		default:
			return x
		}
	}
}

func (p *parser) primary() Expr {
	t := p.peek()
	switch t.Kind {
	case Int:
		p.next()
		e := &IntLit{Text: t.Text, Unit: t.Unit}
		e.P = t.Pos
		return e
	case Dec:
		p.next()
		e := &DecLit{Text: t.Text, Unit: t.Unit}
		e.P = t.Pos
		return e
	case String:
		p.next()
		return p.strLit(t)
	case Ident:
		p.next()
		e := &Name{Name: t.Text}
		e.P = t.Pos
		return e
	}
	switch {
	case p.is("true") || p.is("false"):
		p.next()
		e := &BoolLit{Value: t.Text == "true"}
		e.P = t.Pos
		return e
	case p.is("ok") || p.is("err"):
		p.next()
		p.expect("(")
		var x Expr
		if p.is(")") {
			u := &UnitLit{}
			u.P = p.peek().Pos
			x = u
		} else {
			x = p.expr()
		}
		p.expect(")")
		if t.Text == "ok" {
			e := &OkExpr{X: x}
			e.P = t.Pos
			return e
		}
		e := &ErrExpr{X: x}
		e.P = t.Pos
		return e
	case p.is("("):
		p.next()
		if p.accept(")") {
			e := &UnitLit{}
			e.P = t.Pos
			return e
		}
		x := p.expr()
		if p.accept(",") {
			tl := &TupleLit{Elems: []Expr{x}}
			tl.P = t.Pos
			for !p.is(")") {
				tl.Elems = append(tl.Elems, p.expr())
				if !p.accept(",") {
					break
				}
			}
			p.expect(")")
			if len(tl.Elems) < 2 {
				p.fail(t.Pos, "remove the comma", "a tuple needs at least two items")
			}
			return tl
		}
		p.expect(")")
		return x
	case p.is("["):
		p.next()
		if p.accept(":") {
			p.expect("]")
			m := &MapLit{}
			m.P = t.Pos
			return m
		}
		l := &ListLit{}
		l.P = t.Pos
		var m *MapLit
		for !p.is("]") {
			x := p.expr()
			if m == nil && len(l.Elems) == 0 && p.is(":") {
				m = &MapLit{}
				m.P = t.Pos
			}
			if m != nil {
				p.expect(":")
				m.Keys = append(m.Keys, x)
				m.Vals = append(m.Vals, p.expr())
			} else {
				l.Elems = append(l.Elems, x)
			}
			if !p.accept(",") {
				break
			}
		}
		p.expect("]")
		if m != nil {
			return m
		}
		return l
	case p.is("if"):
		return p.ifExpr()
	case p.is("match"):
		return p.matchExpr()
	case p.is("fn"):
		p.next()
		l := &Lambda{Params: p.params()}
		l.P = t.Pos
		if p.accept("->") {
			l.Ret = p.typeOr()
		}
		if p.accept("uses") {
			l.Uses = p.effectList()
		}
		l.Body = p.block()
		return l
	case p.is("{"):
		return p.block()
	}
	p.fail(t.Pos, "", "expected an expression but found %s", t)
	return nil
}

func (p *parser) strLit(t Token) Expr {
	s := &StrLit{Parts: t.Parts}
	s.P = t.Pos
	for _, part := range t.Parts {
		if !part.IsExpr {
			continue
		}
		toks, _, err := Lex(p.file, part.Text)
		if err != nil {
			if e, ok := err.(*Error); ok {
				e.Pos = Pos{part.Pos.Line, part.Pos.Col + e.Pos.Col - 1}
				panic(bailout{e})
			}
			panic(err)
		}
		for k := range toks {
			toks[k].Pos = Pos{part.Pos.Line, part.Pos.Col + toks[k].Pos.Col - 1}
			toks[k].End = Pos{part.Pos.Line, part.Pos.Col + toks[k].End.Col - 1}
		}
		sub := &parser{file: p.file, src: p.src, toks: toks}
		x := sub.expr()
		sub.skipNewlines()
		if sub.peek().Kind != EOF {
			p.fail(sub.peek().Pos, "", "unexpected %s inside {expression}", sub.peek())
		}
		s.Exprs = append(s.Exprs, x)
	}
	return s
}

func (p *parser) ifExpr() Expr {
	t := p.expect("if")
	e := &If{Cond: p.expr()}
	e.P = t.Pos
	e.Then = p.block()
	if p.peek().Kind == Newline && p.peekAt(1).Kind == Keyword && p.peekAt(1).Text == "else" {
		p.next()
	}
	if p.accept("else") {
		if p.is("if") {
			e.Else = p.ifExpr()
		} else {
			e.Else = p.block()
		}
	}
	return e
}

func (p *parser) matchExpr() Expr {
	t := p.expect("match")
	m := &Match{X: p.expr()}
	m.P = t.Pos
	p.expect("{")
	p.skipNewlines()
	for !p.is("}") {
		armPos := p.peek().Pos
		arm := MatchArm{Pat: p.pattern(), Pos: armPos}
		if p.accept("if") {
			arm.Guard = p.expr()
		}
		if p.accept("because") {
			arm.Because = plainString(p.expectKind(String))
		}
		p.expect("=>")
		arm.Body = p.expr()
		m.Arms = append(m.Arms, arm)
		if !p.accept(",") {
			if p.peek().Kind != Newline && !p.is("}") {
				p.fail(p.peek().Pos, "", "expected a new line or , after a match arm but found %s", p.peek())
			}
		}
		p.skipNewlines()
	}
	m.End = p.expect("}").Pos
	return m
}

func (p *parser) pattern() Pattern {
	t := p.peek()
	switch t.Kind {
	case Int, Dec, String:
		lit := p.primary()
		lp := &LitPat{Lit: lit}
		lp.P = t.Pos
		return lp
	case Ident:
		p.next()
		if t.Text == "_" {
			w := &WildPat{}
			w.P = t.Pos
			return w
		}
		if !isUpper(t.Text) {
			b := &BindPat{Name: t.Text}
			b.P = t.Pos
			return b
		}
		if p.is("(") && p.peekAt(1).Kind == Ident && p.peekAt(2).Text == ":" {
			rp := &RecordPat{Name: t.Text}
			rp.P = t.Pos
			p.next()
			for !p.is(")") {
				f := p.ident()
				p.expect(":")
				rp.Fields = append(rp.Fields, FieldPat{Name: f.Text, Pat: p.pattern(), Pos: f.Pos})
				if !p.accept(",") {
					break
				}
			}
			p.expect(")")
			return rp
		}
		vp := &VariantPat{Name: t.Text}
		vp.P = t.Pos
		if p.is(".") {
			p.next()
			vp.Enum = t.Text
			vp.Name = p.ident().Text
		}
		if p.accept("(") {
			for !p.is(")") {
				vp.Args = append(vp.Args, p.pattern())
				if !p.accept(",") {
					break
				}
			}
			p.expect(")")
		}
		return vp
	}
	switch {
	case p.is("-"):
		p.next()
		n := p.peek()
		if n.Kind != Int && n.Kind != Dec {
			p.fail(n.Pos, "", "expected a number after -")
		}
		u := &Unary{Op: "-", X: p.primary()}
		u.P = t.Pos
		lp := &LitPat{Lit: u}
		lp.P = t.Pos
		return lp
	case p.is("true") || p.is("false"):
		lit := p.primary()
		lp := &LitPat{Lit: lit}
		lp.P = t.Pos
		return lp
	case p.is("ok") || p.is("err"):
		p.next()
		vp := &VariantPat{Name: t.Text}
		vp.P = t.Pos
		p.expect("(")
		if !p.is(")") {
			vp.Args = []Pattern{p.pattern()}
		}
		p.expect(")")
		return vp
	}
	if p.is("(") {
		return p.tuplePat()
	}
	p.fail(t.Pos, "", "expected a pattern but found %s", t)
	return nil
}

// tuplePat parses (a, b), a pattern that takes a tuple apart.
func (p *parser) tuplePat() *TuplePat {
	open := p.expect("(")
	tp := &TuplePat{}
	tp.P = open.Pos
	for !p.is(")") {
		tp.Elems = append(tp.Elems, p.pattern())
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
	if len(tp.Elems) < 2 {
		p.fail(open.Pos, "", "a tuple pattern needs at least two items, like (a, b)")
	}
	return tp
}
