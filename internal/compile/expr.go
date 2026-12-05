package compile

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/format"
	"github.com/juanrgon/glass/internal/syntax"
)

// never marks an expression that does not finish, like return or panic.
// Code after it is never reached, so it has no Go value.
const never = "\x00never"

const unitV = "rt.Unit{}"

type local struct {
	goName string
	t      check.Type
	ptr    bool // a mut parameter: goName is a pointer to the caller's variable
}

// read returns a Go expression for the local's current value.
func (l *local) read() string {
	if l.ptr {
		return "(*" + l.goName + ")"
	}
	return l.goName
}

// addr returns a Go pointer to the local.
func (l *local) addr() string {
	if l.ptr {
		return l.goName
	}
	return "&" + l.goName
}

// fnGen writes the Go code for one function, lambda or example.
type fnGen struct {
	g      *gen
	mod    *check.Module
	buf    *strings.Builder
	ind    int
	scopes []map[string]*local
	ret    check.Type // the result type of the enclosing function or lambda

	// subst gives the type arguments of the generic function instance
	// being written. Every checked type passes through it.
	subst map[*check.TypeVar]check.Type

	// loops holds the Go labels of the loops around the current statement,
	// innermost last. Every loop is labeled because a Glass break may sit
	// inside generated code that Go would take as its own target.
	loops []string
}

// loop writes a labeled Go for statement around body. head is the for
// clause, like "for {". The body ends with a continue so Go sees the
// label used even when the Glass code has no break or continue.
func (f *fnGen) loop(head string, body func()) {
	label := "L" + f.tmp()
	f.emit("%s:", label)
	f.emit("%s", head)
	f.ind++
	f.loops = append(f.loops, label)
	body()
	f.loops = f.loops[:len(f.loops)-1]
	f.emit("continue %s", label)
	f.ind--
	f.emit("}")
}

func (g *gen) newFn(mod *check.Module, buf *strings.Builder, ind int, subst map[*check.TypeVar]check.Type) *fnGen {
	return &fnGen{g: g, mod: mod, buf: buf, ind: ind, scopes: []map[string]*local{{}}, subst: subst}
}

// sub returns a generator for a nested Go function that can see the
// current locals.
func (f *fnGen) sub(buf *strings.Builder, ind int) *fnGen {
	scopes := append([]map[string]*local(nil), f.scopes...)
	return &fnGen{g: f.g, mod: f.mod, buf: buf, ind: ind, scopes: append(scopes, map[string]*local{}), ret: f.ret, subst: f.subst}
}

// ty fills in the type arguments of the current instance.
func (f *fnGen) ty(t check.Type) check.Type { return check.Subst(t, f.subst) }

// raw returns the checked type of e, with type arguments filled in.
func (f *fnGen) raw(e syntax.Expr) check.Type { return f.ty(f.g.prog.TypeOf(e)) }

func (f *fnGen) emit(format string, args ...any) {
	f.buf.WriteString(strings.Repeat("\t", f.ind))
	fmt.Fprintf(f.buf, format, args...)
	f.buf.WriteByte('\n')
}

func (f *fnGen) tmp() string {
	f.g.tmpN++
	return fmt.Sprintf("_t%d", f.g.tmpN)
}

func (f *fnGen) push() { f.scopes = append(f.scopes, map[string]*local{}) }
func (f *fnGen) pop()  { f.scopes = f.scopes[:len(f.scopes)-1] }

func (f *fnGen) define(name string, t check.Type, ptr bool) *local {
	l := &local{goName: "v_" + name, t: t, ptr: ptr}
	f.scopes[len(f.scopes)-1][name] = l
	return l
}

func (f *fnGen) lookup(name string) *local {
	for i := len(f.scopes) - 1; i >= 0; i-- {
		if l, ok := f.scopes[i][name]; ok {
			return l
		}
	}
	return nil
}

func (f *fnGen) pos(p syntax.Pos) string { return f.g.pos(f.mod.Path, p) }

// typeOf returns the checked type of e, filling unknown parts from want.
func (f *fnGen) typeOf(e syntax.Expr, want check.Type) check.Type {
	t := f.raw(e)
	if check.IsNever(t) && want != nil {
		return want
	}
	if !check.Complete(t) && want != nil {
		t = check.Merge(t, want)
	}
	return t
}

func atomic(s string) bool {
	if strings.HasPrefix(s, "_t") || strings.HasPrefix(s, "_dec") || s == "true" || s == "false" || s == unitV {
		return !strings.ContainsAny(s, ".()[ ")
	}
	if strings.HasPrefix(s, "int64(") && !strings.ContainsAny(s[6:], "(") {
		return true
	}
	if strings.HasPrefix(s, `"`) {
		_, err := strconv.Unquote(s)
		return err == nil
	}
	return false
}

// seq compiles n expressions left to right. When a later one needs
// statements of its own, earlier results are saved in temps first, so
// they still run first.
func (f *fnGen) seq(n int, one func(i int) string) ([]string, bool) {
	out := make([]string, 0, n)
	var spilled []string
	for i := 0; i < n; i++ {
		saved := f.buf
		var sub strings.Builder
		f.buf = &sub
		s := one(i)
		f.buf = saved
		if sub.Len() > 0 {
			for k, prev := range out {
				if !atomic(prev) {
					t := f.tmp()
					f.emit("%s := %s", t, prev)
					out[k] = t
					spilled = append(spilled, t)
				}
			}
			f.buf.WriteString(sub.String())
		}
		if s == never {
			for _, t := range spilled {
				f.emit("_ = %s", t)
			}
			for _, prev := range out {
				if !atomic(prev) {
					f.emit("_ = %s", prev)
				}
			}
			return nil, true
		}
		out = append(out, s)
	}
	return out, false
}

// spill saves a value in a temp unless it is already simple.
func (f *fnGen) spill(s string) string {
	if atomic(s) {
		return s
	}
	t := f.tmp()
	f.emit("%s := %s", t, s)
	return t
}

// ---- declarations ----

// fnDecl writes one function. A generic function is written once per set
// of type arguments; subst gives them.
func (g *gen) fnDecl(fi *check.FnInfo, name string, subst map[*check.TypeVar]check.Type) {
	d := fi.Decl
	ft := check.Subst(fi.Type, subst).(*check.Fn)
	ret := g.gotype(ft.Ret)
	var params, names []string
	for i, p := range d.Params {
		t := g.gotype(ft.Params[i])
		if p.Mut {
			t = "*" + t
		}
		params = append(params, "v_"+p.Name+" "+t)
		names = append(names, "v_"+p.Name)
	}

	// The wrapper enters the call frame and checks the contracts. The body
	// is its own function so return can be used freely inside it.
	var w strings.Builder
	f := g.newFn(fi.Module, &w, 1, subst)
	for i, p := range d.Params {
		f.define(p.Name, ft.Params[i], p.Mut)
	}
	fmt.Fprintf(&w, "func %s(%s) %s {\n", name, strings.Join(append([]string{"_cp int32"}, params...), ", "), ret)
	f.emit("rt.Enter(%d, _cp)", g.fnIdx[d])
	for _, n := range d.Needs {
		f.contract(n, nil, fmt.Sprintf("%%s was called with a broken needs condition: %%s"), d.Name)
	}
	f.emit("_r := fb%s(%s)", name[1:], strings.Join(names, ", "))
	if len(d.Gives) > 0 {
		f.push()
		f.define("result", ft.Ret, false)
		f.emit("v_result := _r")
		f.emit("_ = v_result")
		for _, gv := range d.Gives {
			f.push()
			if gv.Pat != nil {
				var conds []string
				var binds []bind
				f.pattern(gv.Pat, "_r", ft.Ret, &conds, &binds)
				f.emit("if %s {", joinConds(conds))
				f.ind++
				f.bindAll(binds)
			}
			detail := fmt.Sprintf("[]string{\"result is \" + %s(_r)}", g.reprFn(ft.Ret))
			f.contract(gv.Cond, &detail, "%s broke its gives promise: %s", d.Name)
			if gv.Pat != nil {
				f.ind--
				f.emit("}")
			}
			f.pop()
		}
		f.pop()
	}
	f.emit("rt.Leave()")
	f.emit("return _r")
	w.WriteString("}\n\n")

	fmt.Fprintf(&w, "func fb%s(%s) %s {\n", name[1:], strings.Join(params, ", "), ret)
	b := g.newFn(fi.Module, &w, 1, subst)
	b.ret = ft.Ret
	for i, p := range d.Params {
		b.define(p.Name, ft.Params[i], p.Mut)
	}
	b.body(d.Body, ft.Ret)
	w.WriteString("}\n\n")
	g.funcs.WriteString(w.String())
}

// body writes a function body that returns its value.
func (f *fnGen) body(b *syntax.Block, ret check.Type) {
	stmts := b.Stmts
	var tail syntax.Expr
	if n := len(stmts); n > 0 {
		if es, ok := stmts[n-1].(*syntax.ExprStmt); ok {
			tail = es.X
			stmts = stmts[:n-1]
		}
	}
	for _, s := range stmts {
		f.stmt(s)
	}
	unit := isUnit(ret)
	switch {
	case tail == nil:
		if unit {
			f.emit("return rt.Unit{}")
		} else {
			f.emit("panic(\"unreachable\")")
		}
	case unit:
		if v := f.expr(tail, ret); v != never {
			f.discard(v)
			f.emit("return rt.Unit{}")
		} else {
			f.emit("panic(\"unreachable\")")
		}
	default:
		if v := f.val(tail, ret); v != never {
			f.emit("return %s", v)
		} else {
			f.emit("panic(\"unreachable\")")
		}
	}
}

func isUnit(t check.Type) bool {
	b, ok := t.(*check.Basic)
	return ok && b.Name == "()"
}

// contract checks a needs or gives condition and stops with a message
// that shows the values involved.
func (f *fnGen) contract(cond syntax.Expr, detail *string, msg, fname string) {
	c := f.expr(cond, check.Bool)
	if c == never {
		return
	}
	f.emit("if !(%s) {", c)
	f.ind++
	exp := f.explain(cond)
	d := exp
	if detail != nil {
		d = "append(" + *detail + ", " + exp + "...)"
	}
	f.emit("rt.Fail(%s, %s, %s, %s, %s)", f.pos(cond.At()), d, syntax.Quote(msg), syntax.Quote(fname), syntax.Quote(format.Expr(cond)))
	f.ind--
	f.emit("}")
}

// constRef returns a Go expression that reads a constant. Each constant
// is worked out the first time it is read, inside running code, so a
// failure like a division by zero is reported like any other.
func (g *gen) constRef(ci *check.ConstInfo) string {
	if name, ok := g.constNames[ci]; ok {
		return name + "()"
	}
	name := fmt.Sprintf("k%d_%s", len(g.constNames), ci.Decl.Name)
	g.constNames[ci] = name
	gt := g.gotype(ci.Type)
	var w strings.Builder
	fmt.Fprintf(&w, "var %s_v %s\nvar %s_ok bool\n\n", name, gt, name)
	fmt.Fprintf(&w, "func %s() %s {\n\tif !%s_ok {\n\t\t%s_v = %s_init()\n\t\t%s_ok = true\n\t}\n\treturn %s_v\n}\n\n",
		name, gt, name, name, name, name, name)
	fmt.Fprintf(&w, "func %s_init() %s {\n", name, gt)
	f := g.newFn(ci.Module, &w, 1, nil)
	f.emit("return %s", f.val(ci.Decl.Value, ci.Type))
	w.WriteString("}\n\n")
	g.funcs.WriteString(w.String())
	return name + "()"
}

func (g *gen) exampleDecl(mod *check.Module, ex *syntax.ExampleDecl, name string) {
	var w strings.Builder
	fmt.Fprintf(&w, "func %s() {\n", name)
	f := g.newFn(mod, &w, 1, nil)
	for _, s := range ex.Body.Stmts {
		f.stmt(s)
	}
	w.WriteString("}\n\n")
	g.funcs.WriteString(w.String())
}

// explain returns a Go expression listing "x is value" for the parts of a
// failed condition.
func (f *fnGen) explain(e syntax.Expr) string {
	var b strings.Builder
	s := f.sub(&b, f.ind+1)
	s.walkExplain(e, nil)
	return "func() []string {\n" + strings.Repeat("\t", f.ind+1) + "var _o []string\n" + b.String() +
		strings.Repeat("\t", f.ind+1) + "return _o\n" + strings.Repeat("\t", f.ind) + "}()"
}

func (f *fnGen) walkExplain(e syntax.Expr, want check.Type) {
	switch e := e.(type) {
	case *syntax.Binary:
		switch e.Op {
		case "and":
			cond := f.closure("bool", func(g *fnGen) string { return g.expr(e.X, check.Bool) })
			f.emit("if !rt.TryBool(%s) {", cond)
			f.ind++
			f.walkExplain(e.X, check.Bool)
			f.ind--
			f.emit("} else {")
			f.ind++
			f.walkExplain(e.Y, check.Bool)
			f.ind--
			f.emit("}")
		case "or":
			f.walkExplain(e.X, check.Bool)
			f.walkExplain(e.Y, check.Bool)
		default:
			mt := check.Merge(f.raw(e.X), f.raw(e.Y))
			f.show(e.X, mt)
			f.show(e.Y, mt)
		}
	case *syntax.Unary:
		f.walkExplain(e.X, nil)
	default:
		f.show(e, want)
	}
}

func (f *fnGen) show(x syntax.Expr, want check.Type) {
	switch x.(type) {
	case *syntax.IntLit, *syntax.DecLit, *syntax.StrLit, *syntax.BoolLit, *syntax.UnitLit:
		return
	}
	t := f.typeOf(x, want)
	fn := f.closure("string", func(g *fnGen) string {
		v := g.expr(x, t)
		if v == never {
			return never
		}
		return g.g.reprFn(t) + "(" + v + ")"
	})
	f.emit("rt.Show(&_o, %s, %s)", syntax.Quote(format.Expr(x)), fn)
}

// closure builds a Go func literal returning the value body computes.
func (f *fnGen) closure(ret string, body func(g *fnGen) string) string {
	var b strings.Builder
	s := f.sub(&b, f.ind+1)
	v := body(s)
	if v == never {
		s.emit("panic(\"unreachable\")")
	} else {
		s.emit("return %s", v)
	}
	return "func() " + ret + " {\n" + b.String() + strings.Repeat("\t", f.ind) + "}"
}

// ---- statements ----

func (f *fnGen) stmt(s syntax.Stmt) {
	switch s := s.(type) {
	case *syntax.LetStmt:
		t := f.ty(f.g.prog.LetType(s))
		v := f.val(s.Value, t)
		if v == never {
			return
		}
		if s.Pat != nil {
			tmp := f.tmp()
			f.emit("%s := %s", tmp, v)
			var conds []string
			var binds []bind
			f.pattern(s.Pat, tmp, t, &conds, &binds)
			if len(binds) == 0 {
				f.emit("_ = %s", tmp)
			}
			f.bindAll(binds)
			return
		}
		if s.Name == "_" {
			f.discard(v)
			return
		}
		l := f.define(s.Name, t, false)
		f.emit("var %s %s = %s", l.goName, f.g.gotype(t), v)
		f.emit("_ = %s", l.goName)
	case *syntax.AssignStmt:
		f.assign(s)
	case *syntax.ReturnStmt:
		if s.Value == nil {
			f.emit("return rt.Unit{}")
			return
		}
		if v := f.val(s.Value, f.ret); v != never {
			f.emit("return %s", v)
		}
	case *syntax.ForStmt:
		f.forStmt(s)
	case *syntax.WhileStmt:
		f.loop("for {", func() {
			c := f.expr(s.Cond, check.Bool)
			if c != never {
				f.emit("if !(%s) {", c)
				f.emit("\tbreak")
				f.emit("}")
				f.emit("rt.Step(%s)", f.pos(s.Start))
				f.blockStmts(s.Body)
			}
		})
	case *syntax.BreakStmt, *syntax.ContinueStmt:
		if len(f.loops) == 0 {
			f.g.fail("compile: %T outside a loop", s)
			return
		}
		word := "break"
		if _, ok := s.(*syntax.ContinueStmt); ok {
			word = "continue"
		}
		f.emit("%s %s", word, f.loops[len(f.loops)-1])
	case *syntax.ExpectStmt:
		c := f.expr(s.Cond, check.Bool)
		if c == never {
			return
		}
		f.emit("if !(%s) {", c)
		f.ind++
		f.emit("rt.ExpectFailed(%s, %s, %s)", f.pos(s.Start), syntax.Quote(s.Src), f.explain(s.Cond))
		f.ind--
		f.emit("}")
	case *syntax.ExprStmt:
		if v := f.expr(s.X, nil); v != never {
			f.discard(v)
		}
	default:
		f.g.fail("compile: unknown statement %T", s)
	}
}

func (f *fnGen) discard(v string) {
	if v == unitV || v == never || v == "" {
		return
	}
	if strings.HasPrefix(v, "rt.Print(") || strings.HasPrefix(v, "rt.Push(") || strings.HasPrefix(v, "rt.DbPut(") {
		f.emit("%s", v)
		return
	}
	f.emit("_ = %s", v)
}

// blockStmts writes a block's statements in a new scope, discarding its
// value.
func (f *fnGen) blockStmts(b *syntax.Block) {
	f.push()
	for _, s := range b.Stmts {
		f.stmt(s)
	}
	f.pop()
}

func (f *fnGen) forStmt(s *syntax.ForStmt) {
	it := f.typeOf(s.Iter, nil)
	if lst, ok := it.(*check.List); ok {
		xs := f.val(s.Iter, it)
		if xs == never {
			return
		}
		f.push()
		f.loop(fmt.Sprintf("for _, _it := range (%s).Items() {", xs), func() {
			if s.Pat != nil {
				var conds []string
				var binds []bind
				f.pattern(s.Pat, "_it", lst.Elem, &conds, &binds)
				f.emit("_ = _it")
				f.bindAll(binds)
			} else {
				l := f.define(s.Name, lst.Elem, false)
				f.emit("%s := _it", l.goName)
				f.emit("_ = %s", l.goName)
			}
			f.emit("rt.Step(%s)", f.pos(s.Start))
			f.blockStmts(s.Body)
		})
		f.pop()
		return
	} else {
		var lo, hi string
		if r, ok := s.Iter.(*syntax.Binary); ok && r.Op == ".." {
			parts, nv := f.seq(2, func(i int) string {
				return f.expr([]syntax.Expr{r.X, r.Y}[i], check.IntType)
			})
			if nv {
				return
			}
			lo, hi = f.spill(parts[0]), f.spill(parts[1])
		} else {
			rv := f.expr(s.Iter, it)
			if rv == never {
				return
			}
			rv = f.spill(rv)
			lo, hi = rv+".Lo", rv+".Hi"
		}
		f.push()
		l := f.define(s.Name, check.IntType, false)
		f.loop(fmt.Sprintf("for %s := %s; %s < %s; %s++ {", l.goName, lo, l.goName, hi, l.goName), func() {
			f.emit("_ = %s", l.goName)
			f.emit("rt.Step(%s)", f.pos(s.Start))
			f.blockStmts(s.Body)
		})
		f.pop()
	}
}

func (f *fnGen) assign(s *syntax.AssignStmt) {
	t := f.typeOf(s.Target, nil)
	v := f.val(s.Value, t)
	if v == never {
		return
	}
	if n, ok := s.Target.(*syntax.Name); ok {
		l := f.lookup(n.Name)
		f.emit("%s = %s", l.read(), v)
		return
	}
	v = f.spill(v)
	if ix, ok := s.Target.(*syntax.Index); ok {
		if mt, ok := f.typeOf(ix.X, nil).(*check.Map); ok {
			// m[k] = v adds or replaces an entry. The checker allows a map
			// only as the last step of a target, so nothing inside it
			// changes in place.
			p := f.lvalue(ix.X)
			if p == never {
				return
			}
			p = f.spill(p)
			k := f.val(ix.Index, mt.Key)
			if k == never {
				return
			}
			f.emit("rt.MapPut(%s, %s, %s, %s)", p, k, v, f.g.mapOps(mt))
			return
		}
	}
	p := f.lvalue(s.Target)
	if p == never {
		return
	}
	f.emit("*%s = %s", p, v)
}

// lvalue returns a Go pointer to the place an assignment changes. Lists on
// the way are made unique first, so the change never shows in a copy.
func (f *fnGen) lvalue(e syntax.Expr) string {
	switch e := e.(type) {
	case *syntax.Name:
		return f.lookup(e.Name).addr()
	case *syntax.FieldExpr:
		p := f.lvalue(e.X)
		if p == never {
			return never
		}
		return "&(*" + p + ").F_" + e.Name
	case *syntax.Index:
		p := f.lvalue(e.X)
		if p == never {
			return never
		}
		p = f.spill(p)
		i := f.expr(e.Index, check.IntType)
		if i == never {
			return never
		}
		elem := f.typeOf(e, nil)
		return fmt.Sprintf("rt.At(%s, %s, %s, %s)", p, i, f.g.shFn(elem), f.pos(e.P))
	}
	f.g.fail("compile: cannot assign to %T", e)
	return never
}

// ---- expressions ----

// val compiles e where its value is copied into a new place: a variable,
// an argument, a field or a list. Lists inside are marked shared so a
// later change to either copy does not show in the other.
func (f *fnGen) val(e syntax.Expr, want check.Type) string {
	s := f.expr(e, want)
	if s == never {
		return never
	}
	t := f.typeOf(e, want)
	if c, ok := e.(*syntax.Call); ok {
		if m := f.g.prog.Method(c); m != nil {
			e = m
		}
	}
	if f.g.hasContainers(t) && !fresh(e) {
		return f.g.share(t, s)
	}
	return s
}

// arg compiles a function argument. A parameter can never be changed, and
// every place that keeps a value (a variable, a field, a list, a return)
// shares it first, so an argument is passed without sharing it. That
// keeps a later change to the caller's variable in place instead of
// copying it. The exception is a call that also takes a mut argument: the
// callee could change one through the other, so the rest are shared.
func (f *fnGen) arg(e syntax.Expr, want check.Type, share bool) string {
	if share {
		return f.val(e, want)
	}
	return f.expr(e, want)
}

// shareCaptured shares the containers an anonymous function reads from
// the function around it. The anonymous function can outlive the call,
// and a parameter it reads was passed without sharing, so without this a
// later change by the caller would show inside it.
func (f *fnGen) shareCaptured(e *syntax.Lambda) {
	seen := map[string]bool{}
	syntax.Inspect(e.Body, func(x syntax.Expr) bool {
		n, ok := x.(*syntax.Name)
		if !ok || seen[n.Name] {
			return true
		}
		seen[n.Name] = true
		if l := f.lookup(n.Name); l != nil && !l.ptr && f.g.hasContainers(l.t) {
			f.emit("%s = %s", l.goName, f.g.share(l.t, l.goName))
		}
		return true
	})
}

// fresh reports whether e always makes a new value that nothing else
// holds yet.
func fresh(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.ListLit, *syntax.MapLit, *syntax.TupleLit, *syntax.Lambda, *syntax.OkExpr, *syntax.ErrExpr, *syntax.With,
		*syntax.IntLit, *syntax.DecLit, *syntax.StrLit, *syntax.BoolLit, *syntax.UnitLit:
		return true
	case *syntax.Binary:
		return true
	case *syntax.Call:
		if n, ok := e.Fn.(*syntax.Name); ok && check.IsBuiltin(n.Name) {
			return !aliasBuiltins[n.Name]
		}
		return true
	}
	return false
}

// aliasBuiltins return a value that may also be held elsewhere.
var aliasBuiltins = map[string]bool{
	"fold": true, "min": true, "max": true, "find": true, "first": true, "last": true,
	"get": true, "pop": true, "remove_at": true, "get_or": true,
}

func (f *fnGen) expr(e syntax.Expr, want check.Type) string {
	switch e := e.(type) {
	case *syntax.IntLit:
		n, ok := new(big.Int).SetString(e.Text, 10)
		if !ok || !n.IsInt64() {
			f.g.fail("%s:%s: number %s is too big for Int", f.mod.Path, e.P, e.Text)
		}
		return "int64(" + e.Text + ")"
	case *syntax.DecLit:
		return f.g.dec(e.Text)
	case *syntax.BoolLit:
		return strconv.FormatBool(e.Value)
	case *syntax.UnitLit:
		return unitV
	case *syntax.StrLit:
		return f.strLit(e)
	case *syntax.Name:
		if l := f.lookup(e.Name); l != nil {
			return l.read()
		}
		if ci := f.mod.Const(e.Name); ci != nil {
			return f.g.constRef(ci)
		}
		if fi := f.mod.Fn(e.Name); fi != nil {
			return f.g.fnNames[fi.Decl]
		}
		f.g.fail("compile: unknown name %s", e.Name)
	case *syntax.ListLit:
		lt, _ := f.typeOf(e, want).(*check.List)
		if lt == nil {
			f.g.fail("%s:%s: cannot tell the type of this list", f.mod.Path, e.P)
		}
		et := f.g.gotype(lt.Elem)
		if len(e.Elems) == 0 {
			return "rt.List[" + et + "]{}"
		}
		parts, nv := f.seq(len(e.Elems), func(i int) string { return f.val(e.Elems[i], lt.Elem) })
		if nv {
			return never
		}
		return "rt.ListOf[" + et + "](" + strings.Join(parts, ", ") + ")"
	case *syntax.TupleLit:
		tt, _ := f.typeOf(e, want).(*check.Tuple)
		if tt == nil || !check.Complete(tt) {
			f.g.fail("%s:%s: cannot tell the type of this tuple", f.mod.Path, e.P)
		}
		parts, nv := f.seq(len(e.Elems), func(i int) string { return f.val(e.Elems[i], tt.Elems[i]) })
		if nv {
			return never
		}
		var fs []string
		for k, p := range parts {
			fs = append(fs, fmt.Sprintf("F%d: %s", k, p))
		}
		return f.g.gotype(tt) + "{" + strings.Join(fs, ", ") + "}"
	case *syntax.MapLit:
		mt, _ := f.typeOf(e, want).(*check.Map)
		if mt == nil || !check.Complete(mt) {
			f.g.fail("%s:%s: cannot tell the type of this map", f.mod.Path, e.P)
		}
		if len(e.Keys) == 0 {
			return f.g.gotype(mt) + "{}"
		}
		parts, nv := f.seq(2*len(e.Keys), func(i int) string {
			if i%2 == 0 {
				return f.val(e.Keys[i/2], mt.Key)
			}
			return f.val(e.Vals[i/2], mt.Val)
		})
		if nv {
			return never
		}
		var ks, vs []string
		for i := 0; i < len(parts); i += 2 {
			ks = append(ks, parts[i])
			vs = append(vs, parts[i+1])
		}
		return fmt.Sprintf("rt.MapOf(%s, []%s{%s}, []%s{%s})", f.g.mapOps(mt),
			f.g.gotype(mt.Key), strings.Join(ks, ", "), f.g.gotype(mt.Val), strings.Join(vs, ", "))
	case *syntax.OkExpr, *syntax.ErrExpr:
		rt, _ := f.typeOf(e, want).(*check.Result)
		if rt == nil || !check.Complete(rt) {
			f.g.fail("%s:%s: cannot tell the full type of this result; add a type annotation", f.mod.Path, e.At())
		}
		gen := "[" + f.g.gotype(rt.Ok) + ", " + f.g.gotype(rt.Err) + "]"
		if ok, isOk := e.(*syntax.OkExpr); isOk {
			v := f.val(ok.X, rt.Ok)
			if v == never {
				return never
			}
			return "rt.OK" + gen + "(" + v + ")"
		}
		v := f.val(e.(*syntax.ErrExpr).X, rt.Err)
		if v == never {
			return never
		}
		return "rt.Err" + gen + "(" + v + ")"
	case *syntax.Call:
		return f.call(e, want)
	case *syntax.FieldExpr:
		if en, v, ok := f.variantRef(e, f.typeOf(e, want)); ok {
			vt := f.g.variant(en, v.Name)
			if len(v.Payload) == 0 {
				return f.g.gotype(en) + "(" + vt + "{})"
			}
			var ps, fs []string
			for k, p := range v.Payload {
				ps = append(ps, fmt.Sprintf("a%d %s", k, f.g.gotype(p)))
				fs = append(fs, fmt.Sprintf("F%d: a%d", k, k))
			}
			return fmt.Sprintf("func(_ int32, %s) %s { return %s{%s} }", strings.Join(ps, ", "), f.g.gotype(en), vt, strings.Join(fs, ", "))
		}
		x := f.expr(e.X, nil)
		if x == never {
			return never
		}
		return x + ".F_" + e.Name
	case *syntax.Index:
		mt, isMap := f.typeOf(e.X, nil).(*check.Map)
		parts, nv := f.seq(2, func(i int) string {
			if i == 0 {
				return f.expr(e.X, nil)
			}
			if isMap {
				return f.expr(e.Index, mt.Key)
			}
			return f.expr(e.Index, check.IntType)
		})
		if nv {
			return never
		}
		if isMap {
			return fmt.Sprintf("rt.MapAt(%s, %s, %s, %s, %s)", parts[0], parts[1], f.g.mapOps(mt), f.g.reprFn(mt.Key), f.pos(e.P))
		}
		return fmt.Sprintf("rt.Get(%s, %s, %s)", parts[0], parts[1], f.pos(e.P))
	case *syntax.Unary:
		x := f.expr(e.X, want)
		if x == never {
			return never
		}
		if e.Op == "not" {
			return "!(" + x + ")"
		}
		if isBasicName(f.typeOf(e.X, want), "Dec") {
			return "rt.NegD(" + x + ")"
		}
		return fmt.Sprintf("rt.NegI(%s, %s)", x, f.pos(e.P))
	case *syntax.Binary:
		return f.binary(e, want)
	case *syntax.If:
		return f.ifExpr(e, want)
	case *syntax.Block:
		return f.blockExpr(e, want)
	case *syntax.Match:
		return f.match(e, want)
	case *syntax.Lambda:
		return f.lambda(e, want)
	case *syntax.Try:
		return f.try(e)
	case *syntax.With:
		rt := f.typeOf(e, want).(*check.Record)
		x := f.val(e.X, rt)
		if x == never {
			return never
		}
		w := f.tmp()
		f.emit("%s := %s", w, x)
		for _, a := range e.Args {
			fld, _ := rt.Field(a.Name)
			v := f.val(a.Value, fld.Type)
			if v == never {
				f.emit("_ = %s", w)
				return never
			}
			f.emit("%s.F_%s = %s", w, a.Name, v)
		}
		return w
	}
	f.g.fail("compile: unknown expression %T", e)
	return never
}

func isBasicName(t check.Type, name string) bool {
	b, ok := t.(*check.Basic)
	return ok && b.Name == name
}

// variantRef recognizes Enum.Variant. t is the type of the value it
// makes, which gives the type arguments of a generic enum.
func (f *fnGen) variantRef(e *syntax.FieldExpr, t check.Type) (*check.Enum, check.EnumVariant, bool) {
	n, ok := e.X.(*syntax.Name)
	if !ok || f.lookup(n.Name) != nil {
		return nil, check.EnumVariant{}, false
	}
	en, ok := f.mod.Type(n.Name).(*check.Enum)
	if !ok {
		return nil, check.EnumVariant{}, false
	}
	if en.Generic() {
		inst, ok := t.(*check.Enum)
		if !ok || inst.Base() != en {
			f.g.fail("compile: cannot tell the type of %s.%s", n.Name, e.Name)
		}
		en = inst
	}
	v, ok := en.Variant(e.Name)
	return en, v, ok
}

func (f *fnGen) strLit(e *syntax.StrLit) string {
	vals, nv := f.seq(len(e.Exprs), func(i int) string {
		x := e.Exprs[i]
		v := f.expr(x, nil)
		if v == never {
			return never
		}
		return f.g.showExpr(f.typeOf(x, nil), v)
	})
	if nv {
		return never
	}
	var parts []string
	k := 0
	for _, p := range e.Parts {
		if p.IsExpr {
			parts = append(parts, vals[k])
			k++
		} else if p.Text != "" {
			parts = append(parts, syntax.Quote(p.Text))
		}
	}
	if len(parts) == 0 {
		return `""`
	}
	if len(parts) == 1 && !strings.HasPrefix(parts[0], `"`) {
		return "(" + parts[0] + ")"
	}
	return "(" + strings.Join(parts, " + ") + ")"
}

func (f *fnGen) binary(e *syntax.Binary, want check.Type) string {
	if e.Op == "and" || e.Op == "or" {
		x := f.expr(e.X, check.Bool)
		if x == never {
			return never
		}
		saved := f.buf
		var sub strings.Builder
		f.buf = &sub
		f.ind++
		y := f.expr(e.Y, check.Bool)
		f.ind--
		f.buf = saved
		if sub.Len() == 0 && y != never {
			op := "&&"
			if e.Op == "or" {
				op = "||"
			}
			return "(" + x + " " + op + " " + y + ")"
		}
		t := f.tmp()
		f.emit("%s := %s", t, x)
		if e.Op == "and" {
			f.emit("if %s {", t)
		} else {
			f.emit("if !%s {", t)
		}
		f.buf.WriteString(sub.String())
		if y != never {
			f.emit("\t%s = %s", t, y)
		}
		f.emit("}")
		return t
	}
	xt := f.raw(e.X)
	yt := f.raw(e.Y)
	mt := check.Merge(xt, yt)
	if e.Op == "==" || e.Op == "!=" {
		xt, yt = mt, mt
	}
	parts, nv := f.seq(2, func(i int) string {
		if i == 0 {
			return f.expr(e.X, xt)
		}
		return f.expr(e.Y, yt)
	})
	if nv {
		return never
	}
	x, y := parts[0], parts[1]
	p := f.pos(e.P)
	rt := f.typeOf(e, want)
	switch e.Op {
	case "==":
		return f.g.eqExpr(mt, x, y)
	case "!=":
		return "!" + f.g.eqExpr(mt, x, y)
	case "<", "<=", ">", ">=":
		return f.g.cmpExpr(mt, e.Op, x, y)
	case "..":
		return "rt.Range{Lo: " + x + ", Hi: " + y + "}"
	}
	if lt, ok := rt.(*check.List); ok {
		return fmt.Sprintf("rt.Concat(%s, %s, %s)", x, y, f.g.shFn(lt.Elem))
	}
	if isBasicName(rt, "Str") {
		return "(" + x + " + " + y + ")"
	}
	if isBasicName(xt, "Dec") {
		switch e.Op {
		case "+":
			return "rt.AddD(" + x + ", " + y + ")"
		case "-":
			return "rt.SubD(" + x + ", " + y + ")"
		case "*":
			return "rt.MulD(" + x + ", " + y + ")"
		case "/":
			return fmt.Sprintf("rt.QuoD(%s, %s, %s)", x, y, p)
		}
	}
	switch e.Op {
	case "+":
		return fmt.Sprintf("rt.AddI(%s, %s, %s)", x, y, p)
	case "-":
		return fmt.Sprintf("rt.SubI(%s, %s, %s)", x, y, p)
	case "*":
		return fmt.Sprintf("rt.MulI(%s, %s, %s)", x, y, p)
	case "%":
		return fmt.Sprintf("rt.ModI(%s, %s, %s)", x, y, p)
	}
	f.g.fail("compile: unknown operator %s", e.Op)
	return never
}

// valueTemp declares a temp for a value that branches assign, or returns
// "" when the value is () or never comes.
func (f *fnGen) valueTemp(t check.Type) string {
	if t == nil || check.IsNever(t) || isUnit(t) {
		return ""
	}
	tmp := f.tmp()
	f.emit("var %s %s", tmp, f.g.gotype(t))
	return tmp
}

func (f *fnGen) result(tmp string, t check.Type) string {
	switch {
	case tmp != "":
		return tmp
	case check.IsNever(t):
		return never
	}
	return unitV
}

func (f *fnGen) ifExpr(e *syntax.If, want check.Type) string {
	c := f.expr(e.Cond, check.Bool)
	if c == never {
		return never
	}
	if e.Else == nil {
		f.emit("if %s {", c)
		f.ind++
		f.blockStmts(e.Then)
		f.ind--
		f.emit("}")
		return unitV
	}
	t := f.typeOf(e, want)
	raw := f.raw(e)
	if check.IsNever(raw) {
		t = raw
	}
	tmp := f.valueTemp(t)
	f.emit("if %s {", c)
	f.ind++
	f.assignTo(tmp, func() string { return f.blockExpr(e.Then, t) })
	f.ind--
	f.emit("} else {")
	f.ind++
	f.assignTo(tmp, func() string { return f.expr(e.Else, t) })
	f.ind--
	f.emit("}")
	return f.result(tmp, t)
}

// assignTo compiles a branch value into tmp, or as a statement when tmp is
// empty.
func (f *fnGen) assignTo(tmp string, compile func() string) {
	v := compile()
	if v == never {
		return
	}
	if tmp == "" {
		f.discard(v)
		return
	}
	f.emit("%s = %s", tmp, v)
}

func (f *fnGen) blockExpr(b *syntax.Block, want check.Type) string {
	if len(b.Stmts) == 1 {
		if es, ok := b.Stmts[0].(*syntax.ExprStmt); ok {
			return f.expr(es.X, want)
		}
	}
	t := f.typeOf(b, want)
	raw := f.raw(b)
	if check.IsNever(raw) {
		t = raw
	}
	tmp := f.valueTemp(t)
	f.emit("{")
	f.ind++
	f.push()
	stmts := b.Stmts
	var tail syntax.Expr
	if n := len(stmts); n > 0 {
		if es, ok := stmts[n-1].(*syntax.ExprStmt); ok {
			tail = es.X
			stmts = stmts[:n-1]
		}
	}
	for _, s := range stmts {
		f.stmt(s)
	}
	if tail != nil {
		f.assignTo(tmp, func() string { return f.expr(tail, t) })
	}
	f.pop()
	f.ind--
	f.emit("}")
	return f.result(tmp, t)
}

type bind struct {
	name string
	x    string
	t    check.Type
}

func joinConds(conds []string) string {
	if len(conds) == 0 {
		return "true"
	}
	return strings.Join(conds, " && ")
}

func (f *fnGen) bindAll(binds []bind) {
	for _, b := range binds {
		l := f.define(b.name, b.t, false)
		f.emit("%s := %s", l.goName, b.x)
		f.emit("_ = %s", l.goName)
	}
}

// pattern turns a match pattern into conditions on x and the names it
// binds.
func (f *fnGen) pattern(p syntax.Pattern, x string, t check.Type, conds *[]string, binds *[]bind) {
	switch p := p.(type) {
	case *syntax.WildPat:
	case *syntax.BindPat:
		*binds = append(*binds, bind{p.Name, x, t})
	case *syntax.LitPat:
		lit := f.expr(p.Lit, t)
		*conds = append(*conds, f.g.eqExpr(t, x, lit))
	case *syntax.TuplePat:
		tt := t.(*check.Tuple)
		for k, e := range p.Elems {
			f.pattern(e, fmt.Sprintf("%s.F%d", x, k), tt.Elems[k], conds, binds)
		}
	case *syntax.RecordPat:
		rt := t.(*check.Record)
		for _, fp := range p.Fields {
			ft, _ := rt.Field(fp.Name)
			f.pattern(fp.Pat, x+".F_"+fp.Name, ft.Type, conds, binds)
		}
	case *syntax.VariantPat:
		switch tt := t.(type) {
		case *check.Result:
			if p.Name == "ok" {
				*conds = append(*conds, x+".Ok")
				if len(p.Args) > 0 {
					f.pattern(p.Args[0], x+".V", tt.Ok, conds, binds)
				}
			} else {
				*conds = append(*conds, "!"+x+".Ok")
				if len(p.Args) > 0 {
					f.pattern(p.Args[0], x+".E", tt.Err, conds, binds)
				}
			}
		case *check.Enum:
			v, _ := tt.Variant(p.Name)
			*conds = append(*conds, fmt.Sprintf("%s.%s == %d", x, f.g.tag(tt), variantIndex(tt, p.Name)))
			vt := f.g.variant(tt, p.Name)
			for k, a := range p.Args {
				f.pattern(a, fmt.Sprintf("%s.(%s).F%d", x, vt, k), v.Payload[k], conds, binds)
			}
		default:
			f.g.fail("compile: cannot match %s against %s", p.Name, t)
		}
	}
}

func (f *fnGen) match(e *syntax.Match, want check.Type) string {
	st := f.typeOf(e.X, nil)
	x := f.expr(e.X, st)
	if x == never {
		return never
	}
	subj := f.tmp()
	f.emit("%s := %s", subj, x)
	t := f.typeOf(e, want)
	raw := f.raw(e)
	if check.IsNever(raw) {
		t = raw
	}
	tmp := f.valueTemp(t)
	for _, arm := range e.Arms {
		if arm.Guard != nil {
			return f.guardedMatch(e, subj, st, tmp, t)
		}
	}
	for i, arm := range e.Arms {
		var conds []string
		var binds []bind
		f.pattern(arm.Pat, subj, st, &conds, &binds)
		if i == 0 {
			f.emit("if %s {", joinConds(conds))
		} else {
			f.emit("} else if %s {", joinConds(conds))
		}
		f.ind++
		f.push()
		f.bindAll(binds)
		f.assignTo(tmp, func() string { return f.expr(arm.Body, t) })
		f.pop()
		f.ind--
	}
	f.emit("} else {")
	f.emit("\trt.Fail(%s, nil, \"no match arm fits %%s\", %s(%s))", f.pos(e.P), f.g.reprFn(st), subj)
	f.emit("}")
	return f.result(tmp, t)
}

// guardedMatch compiles a match with guards. An arm whose pattern fits
// but whose guard is false falls through to the next arm, so each arm is
// its own if, and a flag records whether one has run.
func (f *fnGen) guardedMatch(e *syntax.Match, subj string, st check.Type, tmp string, t check.Type) string {
	done := f.tmp()
	f.emit("%s := false", done)
	for _, arm := range e.Arms {
		var conds []string
		var binds []bind
		f.pattern(arm.Pat, subj, st, &conds, &binds)
		f.emit("if !%s && %s {", done, joinConds(conds))
		f.ind++
		f.push()
		f.bindAll(binds)
		if arm.Guard != nil {
			g := f.expr(arm.Guard, check.Bool)
			f.emit("if %s {", g)
			f.ind++
		}
		f.emit("%s = true", done)
		f.assignTo(tmp, func() string { return f.expr(arm.Body, t) })
		if arm.Guard != nil {
			f.ind--
			f.emit("}")
		}
		f.pop()
		f.ind--
		f.emit("}")
	}
	f.emit("if !%s {", done)
	f.emit("\trt.Fail(%s, nil, \"no match arm fits %%s\", %s(%s))", f.pos(e.P), f.g.reprFn(st), subj)
	f.emit("}")
	return f.result(tmp, t)
}

func (f *fnGen) lambda(e *syntax.Lambda, want check.Type) string {
	ft, _ := f.typeOf(e, want).(*check.Fn)
	f.shareCaptured(e)
	idx := f.g.addFn("anonymous fn", f.mod.Path, e.Uses)
	ret := f.g.gotype(ft.Ret)
	var params []string
	for i, p := range e.Params {
		params = append(params, "v_"+p.Name+" "+f.g.gotype(ft.Params[i]))
	}
	var b strings.Builder
	s := f.sub(&b, f.ind+2)
	s.ret = ft.Ret
	for i, p := range e.Params {
		s.define(p.Name, ft.Params[i], false)
	}
	s.body(e.Body, ft.Ret)
	in := strings.Repeat("\t", f.ind)
	return fmt.Sprintf("func(%s) %s {\n%s\trt.Enter(%d, _cp)\n%s\t_r := func() %s {\n%s%s\t}()\n%s\trt.Leave()\n%s\treturn _r\n%s}",
		strings.Join(append([]string{"_cp int32"}, params...), ", "), ret,
		in, idx, in, ret, b.String(), in, in, in, in)
}

func (f *fnGen) try(e *syntax.Try) string {
	x := f.expr(e.X, nil)
	if x == never {
		return never
	}
	xt := f.typeOf(e.X, nil).(*check.Result)
	t := f.tmp()
	f.emit("%s := %s", t, x)
	fr := f.ret.(*check.Result)
	f.emit("if !%s.Ok {", t)
	f.ind++
	errV := t + ".E"
	if e.Else != nil {
		if mt, ok := f.typeOf(e.Else, nil).(*check.Fn); ok {
			fv := f.expr(e.Else, mt)
			if fv != never {
				errV = fmt.Sprintf("(%s)(%s, %s)", fv, f.pos(e.P), errV)
			} else {
				errV = never
			}
		} else {
			errV = f.val(e.Else, fr.Err)
		}
	}
	if errV != never {
		f.emit("return rt.Err[%s, %s](%s)", f.g.gotype(fr.Ok), f.g.gotype(fr.Err), errV)
	}
	f.ind--
	f.emit("}")
	_ = xt
	return t + ".V"
}

// ---- calls ----

func (f *fnGen) call(e *syntax.Call, want check.Type) string {
	if m := f.g.prog.Method(e); m != nil {
		return f.call(m, want)
	}
	if n, ok := e.Fn.(*syntax.Name); ok && f.lookup(n.Name) == nil {
		if fi := f.mod.Fn(n.Name); fi != nil {
			return f.callUser(e, fi)
		}
		if check.IsBuiltin(n.Name) {
			return f.builtin(n.Name, e, want)
		}
		if r, ok := f.mod.Type(n.Name).(*check.Record); ok {
			if r.Generic() {
				r = f.typeOf(e, want).(*check.Record)
			}
			return f.construct(e, r)
		}
	}
	if fe, ok := e.Fn.(*syntax.FieldExpr); ok {
		if en, v, ok := f.variantRef(fe, f.typeOf(e, want)); ok {
			parts, nv := f.seq(len(e.Args), func(i int) string { return f.val(e.Args[i].Value, v.Payload[i]) })
			if nv {
				return never
			}
			var fs []string
			for k, p := range parts {
				fs = append(fs, fmt.Sprintf("F%d: %s", k, p))
			}
			return f.g.gotype(en) + "(" + f.g.variant(en, v.Name) + "{" + strings.Join(fs, ", ") + "})"
		}
	}
	ft := f.typeOf(e.Fn, nil).(*check.Fn)
	parts, nv := f.seq(len(e.Args)+1, func(i int) string {
		if i == 0 {
			return f.expr(e.Fn, ft)
		}
		return f.arg(e.Args[i-1].Value, ft.Params[i-1], false)
	})
	if nv {
		return never
	}
	return "(" + parts[0] + ")(" + strings.Join(append([]string{f.pos(e.P)}, parts[1:]...), ", ") + ")"
}

func (f *fnGen) callUser(e *syntax.Call, fi *check.FnInfo) string {
	d := fi.Decl
	name, ft := f.g.fnNames[d], fi.Type
	if len(fi.TypeParams) > 0 {
		var args []check.Type
		for _, a := range f.g.prog.TypeArgs(e) {
			args = append(args, f.ty(a))
		}
		var subst map[*check.TypeVar]check.Type
		name, subst = f.g.instance(fi, args)
		ft = check.Subst(fi.Type, subst).(*check.Fn)
	}
	idx := make([]int, len(e.Args))
	reordered := false
	for k, a := range e.Args {
		idx[k] = k
		if a.Name != "" {
			for i, p := range d.Params {
				if p.Name == a.Name {
					idx[k] = i
				}
			}
		}
		if idx[k] != k {
			reordered = true
		}
	}
	anyMut := false
	for _, a := range e.Args {
		anyMut = anyMut || a.Mut
	}
	parts, nv := f.seq(len(e.Args), func(k int) string {
		a := e.Args[k]
		pt := ft.Params[idx[k]]
		if a.Mut {
			return f.lvalue(a.Value)
		}
		return f.arg(a.Value, pt, anyMut)
	})
	if nv {
		return never
	}
	args := make([]string, len(d.Params))
	for k, s := range parts {
		if reordered && !e.Args[k].Mut {
			s = f.spill(s)
		}
		args[idx[k]] = s
	}
	return name + "(" + strings.Join(append([]string{f.pos(e.P)}, args...), ", ") + ")"
}

func (f *fnGen) construct(e *syntax.Call, r *check.Record) string {
	parts, nv := f.seq(len(e.Args), func(i int) string {
		fld, _ := r.Field(e.Args[i].Name)
		return f.val(e.Args[i].Value, fld.Type)
	})
	if nv {
		return never
	}
	var fs []string
	for i, a := range e.Args {
		fs = append(fs, "F_"+a.Name+": "+parts[i])
	}
	return f.g.gotype(r) + "{" + strings.Join(fs, ", ") + "}"
}
