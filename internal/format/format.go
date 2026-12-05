// Package format prints Glass code in its one standard layout.
package format

import (
	"strings"
	"unicode/utf8"

	"github.com/juanrgon/glass/internal/syntax"
)

const indentStr = "    "

type printer struct {
	sb       strings.Builder
	indent   int
	comments []syntax.Comment
	ci       int
	lastLine int
	col      int
	flat     bool              // measuring: never break lines
	ren      map[string]string // renames for comparing code, see Normalized
}

func (p *printer) nm(s string) string {
	if r, ok := p.ren[s]; ok {
		return r
	}
	return s
}

// Normalized formats a function with its name hidden and names renamed
// by ren. Two functions that differ only in local names print the same
// when ren maps those names to the same placeholders.
func Normalized(d *syntax.FnDecl, ren map[string]string) string {
	cp := *d
	cp.Name = "_"
	p := &printer{ren: ren}
	p.decl(&cp)
	return p.sb.String()
}

// DeclRenamed formats a declaration without comments, renaming names by ren.
func DeclRenamed(d syntax.Decl, ren map[string]string) string {
	p := &printer{ren: ren}
	p.decl(d)
	return p.sb.String()
}

// Body formats only the statements of a function body, without comments.
func Body(d *syntax.FnDecl) string {
	p := &printer{}
	p.blockBody(d.Body)
	return p.sb.String()
}

// Source parses and formats src.
func Source(name, src string) (string, error) {
	f, err := syntax.ParseFile(name, src)
	if err != nil {
		return "", err
	}
	return File(f), nil
}

// File formats a parsed file, keeping its comments.
func File(f *syntax.File) string {
	p := &printer{comments: f.Comments}
	p.file(f)
	return p.sb.String()
}

// FileNoComments formats a file without its comments.
func FileNoComments(f *syntax.File) string {
	p := &printer{}
	p.file(f)
	return p.sb.String()
}

// Decl formats one declaration without comments.
func Decl(d syntax.Decl) string {
	p := &printer{}
	p.decl(d)
	return p.sb.String()
}

// Expr formats one expression.
func Expr(e syntax.Expr) string {
	p := &printer{}
	p.expr(e, 0)
	return p.sb.String()
}

// Type formats a type expression.
func Type(t *syntax.TypeExpr) string {
	p := &printer{}
	p.typ(t)
	return p.sb.String()
}

// Signature formats a function's first line and clauses, without its body.
func Signature(d *syntax.FnDecl) string {
	p := &printer{}
	p.fnHeader(d)
	return strings.TrimRight(p.sb.String(), " {\n")
}

// ---- output helpers ----

// maxWidth is the line length after which argument lists break.
const maxWidth = 100

func (p *printer) w(s string) {
	p.sb.WriteString(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		p.col = utf8.RuneCountInString(s[i+1:])
	} else {
		p.col += utf8.RuneCountInString(s)
	}
}

// measure prints with f into a scratch printer and returns the text.
func (p *printer) measure(f func(q *printer)) string {
	q := &printer{ren: p.ren, indent: p.indent, col: p.col, flat: true}
	f(q)
	return q.sb.String()
}

// commentWithin reports whether an unprinted comment sits between
// lines a and b, so a list spanning those lines must stay broken to keep
// it in place. A comment trailing line b comes after the list.
func (p *printer) commentWithin(a, b int) bool {
	for k := p.ci; k < len(p.comments); k++ {
		l := p.comments[k].Pos.Line
		if l >= a && l < b {
			return true
		}
		if l >= b {
			break
		}
	}
	return false
}

// seq prints open, n items separated by commas, and close. It keeps them
// on one line when they fit, and otherwise puts one item on each line.
func (p *printer) seq(open, close string, startLine, n int, line func(i int) int, item func(q *printer, i int)) {
	flat := p.measure(func(q *printer) {
		q.w(open)
		for i := 0; i < n; i++ {
			if i > 0 {
				q.w(", ")
			}
			item(q, i)
		}
		q.w(close)
	})
	lastLine := startLine
	if n > 0 {
		lastLine = line(n - 1)
	}
	first, _, multi := strings.Cut(flat, "\n")
	fits := p.col+utf8.RuneCountInString(first) <= maxWidth
	if n == 0 || p.flat || (fits && !p.commentWithin(startLine, lastLine)) {
		if !multi {
			p.w(flat)
			return
		}
		// A block inside, like a lambda: print it in place.
		p.w(open)
		for i := 0; i < n; i++ {
			if i > 0 {
				p.w(", ")
			}
			item(p, i)
		}
		p.w(close)
		return
	}
	p.w(open)
	p.newline(startLine)
	p.indent++
	for i := 0; i < n; i++ {
		p.leading(line(i), false)
		p.writeIndent()
		item(p, i)
		p.w(",")
		p.newline(line(i))
	}
	p.indent--
	p.writeIndent()
	p.w(close)
}

func (p *printer) writeIndent() { p.w(strings.Repeat(indentStr, p.indent)) }

// newline ends the current output line, which came from source line
// line, adding any comment that trails that line.
func (p *printer) newline(line int) {
	for p.ci < len(p.comments) && p.comments[p.ci].Trailing && p.comments[p.ci].Pos.Line <= line {
		p.w("  " + p.comments[p.ci].Text)
		p.ci++
	}
	p.w("\n")
	if line > p.lastLine {
		p.lastLine = line
	}
}

// leading prints comments that come before source line line, each on
// its own line, keeping single blank lines from the source.
func (p *printer) leading(line int, blanks bool) {
	for p.ci < len(p.comments) && p.comments[p.ci].Pos.Line < line {
		c := p.comments[p.ci]
		if blanks && p.lastLine > 0 && c.Pos.Line > p.lastLine+1 {
			p.w("\n")
		}
		p.writeIndent()
		p.w(c.Text)
		p.w("\n")
		p.lastLine = c.Pos.Line
		p.ci++
	}
	if blanks && p.lastLine > 0 && line > p.lastLine+1 {
		p.w("\n")
	}
}

// ---- declarations ----

func (p *printer) file(f *syntax.File) {
	var prev syntax.Decl
	for _, d := range f.Decls {
		start, _ := d.Span()
		if prev != nil {
			_, prevEnd := prev.Span()
			if !groupable(prev, d) || start.Line > prevEnd.Line+1 || p.hasCommentBetween(prevEnd.Line, start.Line) {
				p.w("\n")
			}
		}
		p.lastLine = 0
		p.leading(start.Line, true)
		p.decl(d)
		prev = d
	}
	if p.ci < len(p.comments) {
		if prev != nil {
			p.w("\n")
		}
		for ; p.ci < len(p.comments); p.ci++ {
			p.w(p.comments[p.ci].Text + "\n")
		}
	}
}

func (p *printer) hasCommentBetween(a, b int) bool {
	for k := p.ci; k < len(p.comments); k++ {
		l := p.comments[k].Pos.Line
		if l > a && l < b {
			return true
		}
		if l >= b {
			break
		}
	}
	return false
}

func groupable(a, b syntax.Decl) bool {
	switch a.(type) {
	case *syntax.UseDecl:
		_, ok := b.(*syntax.UseDecl)
		return ok
	case *syntax.UnitDecl:
		_, ok := b.(*syntax.UnitDecl)
		return ok
	case *syntax.ConstDecl:
		_, ok := b.(*syntax.ConstDecl)
		return ok
	}
	return false
}

func (p *printer) decl(d syntax.Decl) {
	start, end := d.Span()
	switch d := d.(type) {
	case *syntax.UseDecl:
		p.w("use " + d.Module + ".{" + strings.Join(d.Names, ", ") + "}")
		p.newline(end.Line)
	case *syntax.UnitDecl:
		p.w("unit " + d.Name)
		p.newline(end.Line)
	case *syntax.ConstDecl:
		p.w("const " + d.Name)
		if d.Type != nil {
			p.w(": ")
			p.typ(d.Type)
		}
		p.w(" = ")
		p.expr(d.Value, 0)
		p.newline(end.Line)
	case *syntax.TypeDecl:
		p.w("type " + d.Name + typeParams(d.TypeParams) + " {")
		p.newline(start.Line)
		p.indent++
		for _, f := range d.Fields {
			p.leading(f.Pos.Line, true)
			p.writeIndent()
			p.w(f.Name + ": ")
			p.typ(f.Type)
			p.newline(f.Pos.Line)
		}
		p.leading(end.Line, true)
		p.indent--
		p.w("}")
		p.newline(end.Line)
	case *syntax.EnumDecl:
		p.w("enum " + d.Name + typeParams(d.TypeParams) + " {")
		p.newline(start.Line)
		p.indent++
		for _, v := range d.Variants {
			p.leading(v.Pos.Line, true)
			p.writeIndent()
			p.w(v.Name)
			if len(v.Payload) > 0 {
				p.w("(")
				for i, t := range v.Payload {
					if i > 0 {
						p.w(", ")
					}
					p.typ(t)
				}
				p.w(")")
			}
			p.newline(v.Pos.Line)
		}
		p.leading(end.Line, true)
		p.indent--
		p.w("}")
		p.newline(end.Line)
	case *syntax.FnDecl:
		p.fnHeader(d)
		p.blockBody(d.Body)
		p.newline(end.Line)
	case *syntax.ExampleDecl:
		p.w("example " + quote(d.Name) + " ")
		p.blockBody(d.Body)
		p.newline(end.Line)
	}
}

func typeParams(tps []syntax.TypeParam) string {
	if len(tps) == 0 {
		return ""
	}
	var names []string
	for _, tp := range tps {
		names = append(names, tp.Name)
	}
	return "[" + strings.Join(names, ", ") + "]"
}

func (p *printer) params(ps []syntax.Param) {
	p.w("(")
	for i, prm := range ps {
		if i > 0 {
			p.w(", ")
		}
		if prm.Mut {
			p.w("mut ")
		}
		p.w(p.nm(prm.Name) + ": ")
		p.typ(prm.Type)
	}
	p.w(")")
}

func (p *printer) fnHeader(d *syntax.FnDecl) {
	p.w("fn " + d.Name + typeParams(d.TypeParams))
	p.params(d.Params)
	if d.Ret != nil {
		p.w(" -> ")
		p.typ(d.Ret)
		if d.Err != nil {
			p.w(" or ")
			p.typ(d.Err)
		}
	}
	if len(d.Uses) == 0 && len(d.Needs) == 0 && len(d.Gives) == 0 {
		p.w(" ")
		return
	}
	p.newline(d.Start.Line)
	if len(d.Uses) > 0 {
		p.leading(d.Uses[0].Pos.Line, false)
		var parts []string
		for _, e := range d.Uses {
			parts = append(parts, effect(e))
		}
		p.w(indentStr + "uses " + strings.Join(parts, ", "))
		p.newline(d.Uses[len(d.Uses)-1].Pos.Line)
	}
	if len(d.Needs) > 0 {
		p.leading(d.Needs[0].At().Line, false)
		p.w(indentStr + "needs ")
		for i, n := range d.Needs {
			if i > 0 {
				p.w(", ")
			}
			p.expr(n, 0)
		}
		p.newline(d.Needs[len(d.Needs)-1].At().Line)
	}
	for _, g := range d.Gives {
		p.leading(g.Cond.At().Line, false)
		p.w(indentStr + "gives ")
		if g.Pat != nil {
			p.pattern(g.Pat)
			p.w(" => ")
		}
		p.expr(g.Cond, 0)
		p.newline(g.Cond.At().Line)
	}
	p.leading(d.Body.P.Line, false)
}

// usesSuffix writes " uses a, b" for a function type or an anonymous
// function, or nothing when it has no effects.
func usesSuffix(uses []syntax.Effect) string {
	if len(uses) == 0 {
		return ""
	}
	var parts []string
	for _, e := range uses {
		parts = append(parts, effect(e))
	}
	return " uses " + strings.Join(parts, ", ")
}

func effect(e syntax.Effect) string {
	if e.Arg == "" {
		return e.Name
	}
	for _, r := range e.Arg {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-/:", r)) {
			return e.Name + "(" + quote(e.Arg) + ")"
		}
	}
	return e.Name + "(" + e.Arg + ")"
}

func (p *printer) typ(t *syntax.TypeExpr) {
	switch t.Name {
	case "()":
		p.w("()")
		return
	case "or":
		p.typ(t.Args[0])
		p.w(" or ")
		p.typ(t.Args[1])
		return
	case "tuple":
		p.w("(")
		for i, a := range t.Args {
			if i > 0 {
				p.w(", ")
			}
			p.typ(a)
		}
		p.w(")")
		return
	case "Fn":
		p.w("Fn(")
		for i, a := range t.Args {
			if i > 0 {
				p.w(", ")
			}
			p.typ(a)
		}
		p.w(") -> ")
		p.typ(t.Ret)
		p.w(usesSuffix(t.Uses))
		return
	}
	p.w(t.Name)
	if len(t.Args) > 0 {
		p.w("[")
		for i, a := range t.Args {
			if i > 0 {
				p.w(", ")
			}
			p.typ(a)
		}
		p.w("]")
	}
}

// ---- statements ----

// blockBody prints { ... } across lines, without a final newline.
func (p *printer) blockBody(b *syntax.Block) {
	p.w("{")
	p.newline(b.P.Line)
	p.indent++
	saved := p.lastLine
	p.lastLine = b.P.Line
	for _, s := range b.Stmts {
		start, end := s.Span()
		p.leading(start.Line, true)
		p.writeIndent()
		p.stmt(s)
		p.newline(end.Line)
	}
	p.leading(b.End.Line, false)
	p.indent--
	p.writeIndent()
	p.w("}")
	if saved > p.lastLine {
		p.lastLine = saved
	}
}

func (p *printer) stmt(s syntax.Stmt) {
	switch s := s.(type) {
	case *syntax.LetStmt:
		if s.Var {
			p.w("var ")
		} else {
			p.w("let ")
		}
		if s.Pat != nil {
			p.pattern(s.Pat)
		} else {
			p.w(p.nm(s.Name))
		}
		if s.Type != nil {
			p.w(": ")
			p.typ(s.Type)
		}
		p.w(" = ")
		p.expr(s.Value, 0)
	case *syntax.AssignStmt:
		p.expr(s.Target, 0)
		p.w(" = ")
		p.expr(s.Value, 0)
	case *syntax.BreakStmt:
		p.w("break")
	case *syntax.ContinueStmt:
		p.w("continue")
	case *syntax.ReturnStmt:
		p.w("return")
		if s.Value != nil {
			p.w(" ")
			p.expr(s.Value, 0)
		}
	case *syntax.ForStmt:
		p.w("for ")
		if s.Pat != nil {
			p.pattern(s.Pat)
		} else {
			p.w(p.nm(s.Name))
		}
		p.w(" in ")
		p.expr(s.Iter, 0)
		p.w(" ")
		p.blockBody(s.Body)
	case *syntax.WhileStmt:
		p.w("while ")
		p.expr(s.Cond, 0)
		p.w(" ")
		p.blockBody(s.Body)
	case *syntax.ExpectStmt:
		p.w("expect ")
		p.expr(s.Cond, 0)
	case *syntax.ExprStmt:
		if ifx, ok := s.X.(*syntax.If); ok {
			p.ifExpr(ifx, true)
			return
		}
		p.expr(s.X, 0)
	}
}

// ---- expressions ----

const (
	precOr = iota + 1
	precAnd
	precNot
	precCmp
	precRange
	precAdd
	precMul
	precUnary
	precPostfix
)

func binPrec(op string) int {
	switch op {
	case "or":
		return precOr
	case "and":
		return precAnd
	case "==", "!=", "<", "<=", ">", ">=":
		return precCmp
	case "..":
		return precRange
	case "+", "-":
		return precAdd
	}
	return precMul
}

func exprPrec(e syntax.Expr) int {
	switch e := e.(type) {
	case *syntax.Binary:
		return binPrec(e.Op)
	case *syntax.Unary:
		if e.Op == "not" {
			return precNot
		}
		return precUnary
	case *syntax.Try:
		return precUnary
	}
	return precPostfix + 1
}

// expr prints e, adding parentheses when its precedence is below min.
func (p *printer) expr(e syntax.Expr, min int) {
	if exprPrec(e) < min {
		p.w("(")
		p.expr(e, 0)
		p.w(")")
		return
	}
	switch e := e.(type) {
	case *syntax.IntLit:
		p.w(groupDigits(e.Text) + e.Unit)
	case *syntax.DecLit:
		whole, frac, _ := strings.Cut(e.Text, ".")
		p.w(groupDigits(whole) + "." + frac + e.Unit)
	case *syntax.BoolLit:
		if e.Value {
			p.w("true")
		} else {
			p.w("false")
		}
	case *syntax.UnitLit:
		p.w("()")
	case *syntax.StrLit:
		p.w(`"`)
		k := 0
		for _, part := range e.Parts {
			if part.IsExpr {
				p.w("{")
				if k < len(e.Exprs) {
					// A string cannot hold a line break, so the
					// expression stays on one line.
					wasFlat := p.flat
					p.flat = true
					p.expr(e.Exprs[k], 0)
					p.flat = wasFlat
				} else {
					p.w(part.Text)
				}
				k++
				p.w("}")
			} else {
				p.w(escape(part.Text))
			}
		}
		p.w(`"`)
	case *syntax.Name:
		p.w(p.nm(e.Name))
	case *syntax.ListLit:
		p.seq("[", "]", e.P.Line, len(e.Elems),
			func(i int) int { return e.Elems[i].At().Line },
			func(q *printer, i int) { q.expr(e.Elems[i], 0) })
	case *syntax.TupleLit:
		p.seq("(", ")", e.P.Line, len(e.Elems),
			func(i int) int { return e.Elems[i].At().Line },
			func(q *printer, i int) { q.expr(e.Elems[i], 0) })
	case *syntax.MapLit:
		if len(e.Keys) == 0 {
			p.w("[:]")
			break
		}
		p.seq("[", "]", e.P.Line, len(e.Keys),
			func(i int) int { return e.Keys[i].At().Line },
			func(q *printer, i int) {
				q.expr(e.Keys[i], 0)
				q.w(": ")
				q.expr(e.Vals[i], 0)
			})
	case *syntax.OkExpr:
		p.w("ok(")
		if _, isUnit := e.X.(*syntax.UnitLit); !isUnit {
			p.expr(e.X, 0)
		}
		p.w(")")
	case *syntax.ErrExpr:
		p.w("err(")
		p.expr(e.X, 0)
		p.w(")")
	case *syntax.Call:
		if fe, ok := e.Fn.(*syntax.FieldExpr); ok {
			// x.f(a) may call the function f, which review may rename.
			p.expr(fe.X, precPostfix)
			p.w("." + p.nm(fe.Name))
		} else {
			p.expr(e.Fn, precPostfix)
		}
		p.args(e.P.Line, e.Args)
	case *syntax.FieldExpr:
		p.expr(e.X, precPostfix)
		p.w("." + e.Name)
	case *syntax.Index:
		p.expr(e.X, precPostfix)
		p.w("[")
		p.expr(e.Index, 0)
		p.w("]")
	case *syntax.Unary:
		if e.Op == "not" {
			p.w("not ")
			p.expr(e.X, precNot)
		} else {
			p.w("-")
			p.expr(e.X, precUnary)
		}
	case *syntax.Binary:
		prec := binPrec(e.Op)
		left, right := prec, prec+1
		if prec == precCmp || prec == precRange {
			left = prec + 1
		}
		p.expr(e.X, left)
		if e.Op == ".." {
			p.w("..")
		} else {
			p.w(" " + e.Op + " ")
		}
		p.expr(e.Y, right)
	case *syntax.If:
		p.ifExpr(e, false)
	case *syntax.Block:
		p.blockBody(e)
	case *syntax.Match:
		p.w("match ")
		p.expr(e.X, 0)
		p.w(" {")
		p.newline(e.P.Line)
		p.indent++
		for _, arm := range e.Arms {
			p.leading(arm.Pos.Line, true)
			p.writeIndent()
			p.pattern(arm.Pat)
			if arm.Guard != nil {
				p.w(" if ")
				p.expr(arm.Guard, 0)
			}
			if arm.Because != "" {
				p.w(" because " + quote(arm.Because))
			}
			p.w(" => ")
			p.expr(arm.Body, 0)
			p.newline(endLine(arm.Body, arm.Pos.Line))
		}
		p.leading(e.End.Line, false)
		p.indent--
		p.writeIndent()
		p.w("}")
	case *syntax.Lambda:
		p.w("fn")
		p.params(e.Params)
		if e.Ret != nil {
			p.w(" -> ")
			p.typ(e.Ret)
		}
		p.w(usesSuffix(e.Uses))
		p.w(" ")
		p.inlineOrBlock(e.Body)
	case *syntax.Try:
		p.w("try ")
		p.expr(e.X, precUnary)
		if e.Else != nil {
			p.w(" else ")
			p.expr(e.Else, precPostfix)
		}
	case *syntax.With:
		p.expr(e.X, precPostfix)
		p.w(" with ")
		p.args(e.P.Line, e.Args)
	}
}

func (p *printer) args(line int, args []syntax.Arg) {
	p.seq("(", ")", line, len(args),
		func(i int) int { return args[i].Value.At().Line },
		func(q *printer, i int) {
			a := args[i]
			if a.Mut {
				q.w("mut ")
			}
			if a.Name != "" {
				q.w(a.Name + ": ")
			}
			q.expr(a.Value, 0)
		})
}

// ifExpr prints an if. Statement-level ifs always use full blocks; ifs
// used as values may sit on one line when every branch is simple.
func (p *printer) ifExpr(e *syntax.If, stmt bool) {
	inline := !stmt && e.Else != nil && simpleIf(e)
	p.w("if ")
	p.expr(e.Cond, 0)
	p.w(" ")
	if inline {
		p.inline(e.Then)
	} else {
		p.blockBody(e.Then)
	}
	if e.Else == nil {
		return
	}
	p.w(" else ")
	switch el := e.Else.(type) {
	case *syntax.If:
		p.ifExpr(el, stmt)
	case *syntax.Block:
		if inline {
			p.inline(el)
		} else {
			p.blockBody(el)
		}
	}
}

func simpleIf(e *syntax.If) bool {
	if !simpleBlock(e.Then) {
		return false
	}
	switch el := e.Else.(type) {
	case *syntax.If:
		return el.Else != nil && simpleIf(el)
	case *syntax.Block:
		return simpleBlock(el)
	}
	return false
}

// simpleBlock reports whether a block is a single expression with no
// blocks inside it.
func simpleBlock(b *syntax.Block) bool {
	if len(b.Stmts) != 1 {
		return false
	}
	es, ok := b.Stmts[0].(*syntax.ExprStmt)
	return ok && !hasBlock(es.X)
}

func hasBlock(e syntax.Expr) bool {
	found := false
	syntax.Inspect(e, func(x syntax.Expr) bool {
		switch x.(type) {
		case *syntax.Block, *syntax.If, *syntax.Match, *syntax.Lambda:
			found = true
		}
		return !found
	})
	return found
}

func (p *printer) inlineOrBlock(b *syntax.Block) {
	if simpleBlock(b) {
		p.inline(b)
	} else {
		p.blockBody(b)
	}
}

func (p *printer) inline(b *syntax.Block) {
	p.w("{ ")
	p.expr(b.Stmts[0].(*syntax.ExprStmt).X, 0)
	p.w(" }")
}

func endLine(e syntax.Expr, fallback int) int {
	switch e := e.(type) {
	case *syntax.Block:
		return e.End.Line
	case *syntax.Match:
		return e.End.Line
	case *syntax.If:
		if e.Else != nil {
			return endLine(e.Else, fallback)
		}
		return e.Then.End.Line
	case *syntax.Lambda:
		return e.Body.End.Line
	}
	return fallback
}

func (p *printer) pattern(pat syntax.Pattern) {
	switch pt := pat.(type) {
	case *syntax.WildPat:
		p.w("_")
	case *syntax.BindPat:
		p.w(p.nm(pt.Name))
	case *syntax.TuplePat:
		p.w("(")
		for i, a := range pt.Elems {
			if i > 0 {
				p.w(", ")
			}
			p.pattern(a)
		}
		p.w(")")
	case *syntax.RecordPat:
		p.w(pt.Name + "(")
		for i, f := range pt.Fields {
			if i > 0 {
				p.w(", ")
			}
			p.w(f.Name + ": ")
			p.pattern(f.Pat)
		}
		p.w(")")
	case *syntax.LitPat:
		p.expr(pt.Lit, 0)
	case *syntax.VariantPat:
		if pt.Enum != "" {
			p.w(pt.Enum + ".")
		}
		p.w(pt.Name)
		if len(pt.Args) > 0 || pt.Name == "ok" || pt.Name == "err" {
			p.w("(")
			for i, a := range pt.Args {
				if i > 0 {
					p.w(", ")
				}
				p.pattern(a)
			}
			p.w(")")
		}
	}
}

func groupDigits(s string) string {
	if len(s) <= 4 {
		return s
	}
	var out []string
	for len(s) > 3 {
		out = append([]string{s[len(s)-3:]}, out...)
		s = s[:len(s)-3]
	}
	return strings.Join(append([]string{s}, out...), "_")
}

func escape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "{", `\{`, "}", `\}`, "\n", `\n`, "\t", `\t`)
	return r.Replace(s)
}

func quote(s string) string { return `"` + escape(s) + `"` }
