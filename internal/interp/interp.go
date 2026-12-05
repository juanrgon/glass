package interp

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"math/big"
	"math/rand"
	"strings"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/format"
	"github.com/juanrgon/glass/internal/syntax"
)

// Runtime holds the outside world a program can reach.
type Runtime struct {
	Out io.Writer
	In  io.Reader
	// Sandbox is used for examples: files and network return errors, the
	// clock reads 0, random numbers are seeded, and the database starts
	// empty.
	Sandbox bool
	// HTTPGet fetches a URL. When nil, the network is offline.
	HTTPGet func(url string) (body string, status int, err error)
	// ReadFile and WriteFile reach the file system. When nil, files are
	// not available.
	ReadFile  func(path string) (string, error)
	WriteFile func(path, text string) error
	// Now returns milliseconds since 1970.
	Now func() int64
	// MaxSteps stops runaway loops. Zero means no limit.
	MaxSteps int64

	db    map[string]map[string]string
	rand  *rand.Rand
	stdin *string
}

// RuntimeError is an error that stops a running program.
type RuntimeError struct {
	Msg    string
	File   string
	Pos    syntax.Pos
	Detail []string
	Stack  []string
}

func (e *RuntimeError) Error() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s:%s: %s", e.File, e.Pos, e.Msg)
	for _, d := range e.Detail {
		sb.WriteString("\n    " + d)
	}
	for _, s := range e.Stack {
		sb.WriteString("\n    at " + s)
	}
	return sb.String()
}

type cell struct{ v Value }

type env struct {
	vars   map[string]*cell
	parent *env
}

func newEnv(parent *env) *env { return &env{vars: map[string]*cell{}, parent: parent} }

func (e *env) lookup(name string) *cell {
	for ; e != nil; e = e.parent {
		if c, ok := e.vars[name]; ok {
			return c
		}
	}
	return nil
}

type frame struct {
	name string
	mod  *check.Module
	uses []syntax.Effect
	call syntax.Pos // where this frame was called from
}

type machine struct {
	prog  *check.Program
	rt    *Runtime
	stack []*frame
	steps int64
}

type returnSignal struct{ v Value }

func newMachine(prog *check.Program, rt *Runtime) *machine {
	if rt.Out == nil {
		rt.Out = io.Discard
	}
	if rt.db == nil {
		rt.db = map[string]map[string]string{}
	}
	if rt.rand == nil {
		rt.rand = rand.New(rand.NewSource(1))
	}
	return &machine{prog: prog, rt: rt}
}

func (m *machine) top() *frame { return m.stack[len(m.stack)-1] }

func (m *machine) fail(pos syntax.Pos, detail []string, format string, args ...any) {
	e := &RuntimeError{Msg: fmt.Sprintf(format, args...), Pos: pos, Detail: detail}
	if len(m.stack) > 0 {
		e.File = m.top().mod.Path
		for i := len(m.stack) - 1; i > 0; i-- {
			f := m.stack[i]
			caller := m.stack[i-1]
			if caller.name == "<start>" {
				continue
			}
			e.Stack = append(e.Stack, fmt.Sprintf("%s, called from %s at %s:%s", f.name, caller.name, caller.mod.Path, f.call))
		}
	}
	panic(e)
}

func (m *machine) step(pos syntax.Pos) {
	m.steps++
	if m.rt.MaxSteps > 0 && m.steps > m.rt.MaxSteps {
		m.fail(pos, nil, "stopped after %d steps; this may be an endless loop", m.rt.MaxSteps)
	}
}

// catch runs f and turns runtime errors into a returned error.
func catch(f func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if re, ok := r.(*RuntimeError); ok {
				err = re
				return
			}
			panic(r)
		}
	}()
	f()
	return nil
}

// Run calls main in the program's entry module.
func Run(prog *check.Program, rt *Runtime) error {
	info := prog.Entry.Fn("main")
	if info == nil || info.Module != prog.Entry {
		return fmt.Errorf("%s has no fn main()", prog.Entry.Path)
	}
	if len(info.Decl.Params) > 0 {
		return fmt.Errorf("%s: fn main() cannot take parameters", prog.Entry.Path)
	}
	m := newMachine(prog, rt)
	m.stack = []*frame{{name: "<start>", mod: prog.Entry}}
	var result Value
	err := catch(func() { result = m.callFn(info, nil, nil, info.Decl.Start) })
	if err != nil {
		return err
	}
	if r, ok := result.(*Result); ok && !r.Ok {
		return fmt.Errorf("main returned an error: %s", Repr(r.V))
	}
	return nil
}

// ExampleResult is the outcome of one example block.
type ExampleResult struct {
	Module string
	Name   string
	Pos    syntax.Pos
	Pass   bool
	Errors []string
	Output string
}

// RunExamples runs every example in the entry module, each in a fresh
// sandbox.
func RunExamples(prog *check.Program) []ExampleResult {
	var out []ExampleResult
	for _, d := range prog.Entry.File.Decls {
		if ex, ok := d.(*syntax.ExampleDecl); ok {
			out = append(out, RunExample(prog, prog.Entry, ex))
		}
	}
	return out
}

// ExampleMaxSteps limits how long one example may run, so an endless
// loop fails the example instead of hanging.
var ExampleMaxSteps int64 = 50_000_000

// RunExample runs one example in a fresh sandbox.
func RunExample(prog *check.Program, mod *check.Module, ex *syntax.ExampleDecl) ExampleResult {
	var buf bytes.Buffer
	rt := &Runtime{Out: &buf, Sandbox: true, MaxSteps: ExampleMaxSteps}
	m := newMachine(prog, rt)
	m.stack = []*frame{{name: "example " + fmt.Sprintf("%q", ex.Name), mod: mod}}
	res := ExampleResult{Module: mod.Name, Name: ex.Name, Pos: ex.Start}
	var failures []string
	err := catch(func() {
		en := newEnv(nil)
		for _, s := range ex.Body.Stmts {
			if es, ok := s.(*syntax.ExpectStmt); ok {
				v := m.eval(es.Cond, en)
				if !bool(v.(Bool)) {
					msg := fmt.Sprintf("%s:%s: expect failed: %s", mod.Path, es.Start, es.Src)
					for _, d := range m.explain(es.Cond, en) {
						msg += "\n    " + d
					}
					failures = append(failures, msg)
				}
				continue
			}
			m.exec(s, en)
		}
	})
	if err != nil {
		failures = append(failures, err.Error())
	}
	res.Errors = failures
	res.Pass = len(failures) == 0
	res.Output = buf.String()
	return res
}

// ---- functions ----

func (m *machine) callFn(info *check.FnInfo, vals []Value, cells []*cell, pos syntax.Pos) (result Value) {
	d := info.Decl
	m.step(pos)
	if len(m.stack) > 10_000 {
		m.fail(pos, nil, "too many nested calls (over 10000); this may be endless recursion")
	}
	m.stack = append(m.stack, &frame{name: d.Name, mod: info.Module, uses: d.Uses, call: pos})
	defer func() { m.stack = m.stack[:len(m.stack)-1] }()
	en := newEnv(nil)
	for i, p := range d.Params {
		if p.Mut && cells != nil && cells[i] != nil {
			en.vars[p.Name] = cells[i]
		} else {
			en.vars[p.Name] = &cell{v: vals[i]}
		}
	}
	for _, n := range d.Needs {
		if !bool(m.eval(n, en).(Bool)) {
			m.fail(n.At(), m.explain(n, en), "%s was called with a broken needs condition: %s", d.Name, format.Expr(n))
		}
	}
	result = m.body(d.Body, en)
	if len(d.Gives) > 0 {
		gen := newEnv(en)
		gen.vars["result"] = &cell{v: result}
		for _, g := range d.Gives {
			ge := newEnv(gen)
			if g.Pat != nil && !m.matchPat(g.Pat, result, ge) {
				continue
			}
			if !bool(m.eval(g.Cond, ge).(Bool)) {
				detail := append([]string{"result is " + Repr(result)}, m.explain(g.Cond, ge)...)
				m.fail(g.Cond.At(), detail, "%s broke its gives promise: %s", d.Name, format.Expr(g.Cond))
			}
		}
	}
	return result
}

// body runs a function body and catches return.
func (m *machine) body(b *syntax.Block, en *env) (v Value) {
	defer func() {
		if r := recover(); r != nil {
			if rs, ok := r.(returnSignal); ok {
				v = rs.v
				return
			}
			panic(r)
		}
	}()
	return m.block(b, en)
}

func (m *machine) callValue(f Value, vals []Value, pos syntax.Pos) Value {
	switch f := f.(type) {
	case *Closure:
		m.step(pos)
		m.stack = append(m.stack, &frame{name: "anonymous fn", mod: f.Mod, call: pos})
		defer func() { m.stack = m.stack[:len(m.stack)-1] }()
		en := newEnv(f.Env)
		for i, p := range f.Params {
			en.vars[p] = &cell{v: vals[i]}
		}
		return m.body(f.Body, en)
	case *FnRef:
		return m.callFn(f.Info, vals, nil, pos)
	case *Ctor:
		return &EnumV{Enum: f.Enum, Variant: f.Variant, Args: vals}
	}
	m.fail(pos, nil, "not a function")
	return nil
}

// explain describes the values in a failed condition.
func (m *machine) explain(e syntax.Expr, en *env) []string {
	var out []string
	var walk func(e syntax.Expr)
	show := func(x syntax.Expr) {
		switch x.(type) {
		case *syntax.IntLit, *syntax.DecLit, *syntax.StrLit, *syntax.BoolLit, *syntax.UnitLit:
			return
		}
		var v Value
		if err := catch(func() { v = m.eval(x, en) }); err != nil {
			return
		}
		out = append(out, fmt.Sprintf("%s is %s", format.Expr(x), Repr(v)))
	}
	walk = func(e syntax.Expr) {
		switch e := e.(type) {
		case *syntax.Binary:
			switch e.Op {
			case "and":
				var l Value
				if catch(func() { l = m.eval(e.X, en) }) == nil && !bool(l.(Bool)) {
					walk(e.X)
				} else {
					walk(e.Y)
				}
			case "or":
				walk(e.X)
				walk(e.Y)
			default:
				show(e.X)
				show(e.Y)
			}
		case *syntax.Unary:
			walk(e.X)
		default:
			show(e)
		}
	}
	walk(e)
	return out
}

// ---- statements ----

func (m *machine) block(b *syntax.Block, parent *env) Value {
	en := newEnv(parent)
	var v Value = UnitV{}
	for i, s := range b.Stmts {
		if i == len(b.Stmts)-1 {
			if es, ok := s.(*syntax.ExprStmt); ok {
				return m.eval(es.X, en)
			}
		}
		m.exec(s, en)
	}
	return v
}

func (m *machine) exec(s syntax.Stmt, en *env) {
	switch s := s.(type) {
	case *syntax.LetStmt:
		v := m.eval(s.Value, en)
		if s.Name != "_" {
			en.vars[s.Name] = &cell{v: v}
		}
	case *syntax.AssignStmt:
		m.assign(s.Target, m.eval(s.Value, en), en)
	case *syntax.ReturnStmt:
		var v Value = UnitV{}
		if s.Value != nil {
			v = m.eval(s.Value, en)
		}
		panic(returnSignal{v})
	case *syntax.ForStmt:
		iter := m.eval(s.Iter, en)
		run := func(v Value) {
			m.step(s.Start)
			inner := newEnv(en)
			inner.vars[s.Name] = &cell{v: v}
			m.block(s.Body, inner)
		}
		switch it := iter.(type) {
		case *List:
			for _, v := range it.Items {
				run(v)
			}
		case Range:
			for i := it.Lo; i < it.Hi; i++ {
				run(Int{N: i})
			}
		}
	case *syntax.WhileStmt:
		for bool(m.eval(s.Cond, en).(Bool)) {
			m.step(s.Start)
			m.block(s.Body, en)
		}
	case *syntax.ExpectStmt:
		if !bool(m.eval(s.Cond, en).(Bool)) {
			m.fail(s.Start, m.explain(s.Cond, en), "expect failed: %s", s.Src)
		}
	case *syntax.ExprStmt:
		m.eval(s.X, en)
	}
}

// assign stores v at target, rebuilding records and lists on the way.
func (m *machine) assign(target syntax.Expr, v Value, en *env) {
	switch t := target.(type) {
	case *syntax.Name:
		en.lookup(t.Name).v = v
	case *syntax.FieldExpr:
		old := m.eval(t.X, en).(*Record)
		nr := &Record{Type: old.Type, Names: old.Names, Fields: append([]Value(nil), old.Fields...)}
		for i, n := range nr.Names {
			if n == t.Name {
				nr.Fields[i] = v
			}
		}
		m.assign(t.X, nr, en)
	case *syntax.Index:
		old := m.eval(t.X, en).(*List)
		i := m.index(old, m.eval(t.Index, en), t.P)
		items := append([]Value(nil), old.Items...)
		items[i] = v
		m.assign(t.X, &List{Items: items}, en)
	}
}

func (m *machine) index(l *List, iv Value, pos syntax.Pos) int {
	i := iv.(Int).N
	if i < 0 || i >= int64(len(l.Items)) {
		m.fail(pos, nil, "index %d is out of range for a list of length %d", i, len(l.Items))
	}
	return int(i)
}

// ---- expressions ----

func (m *machine) mod() *check.Module { return m.top().mod }

func (m *machine) eval(e syntax.Expr, en *env) Value {
	switch e := e.(type) {
	case *syntax.IntLit:
		var n int64
		for _, ch := range e.Text {
			d := int64(ch - '0')
			if n > (math.MaxInt64-d)/10 {
				m.fail(e.P, nil, "number %s is too big for Int", e.Text)
			}
			n = n*10 + d
		}
		return Int{N: n, Unit: e.Unit}
	case *syntax.DecLit:
		r, _ := new(big.Rat).SetString(e.Text)
		return Dec{R: r, Unit: e.Unit}
	case *syntax.BoolLit:
		return Bool(e.Value)
	case *syntax.UnitLit:
		return UnitV{}
	case *syntax.StrLit:
		var sb strings.Builder
		k := 0
		for _, p := range e.Parts {
			if p.IsExpr {
				sb.WriteString(Show(m.eval(e.Exprs[k], en)))
				k++
			} else {
				sb.WriteString(p.Text)
			}
		}
		return Str(sb.String())
	case *syntax.Name:
		if c := en.lookup(e.Name); c != nil {
			return c.v
		}
		if fi := m.mod().Fn(e.Name); fi != nil {
			return &FnRef{Info: fi}
		}
		m.fail(e.P, nil, "unknown name %s", e.Name)
	case *syntax.ListLit:
		items := make([]Value, len(e.Elems))
		for i, x := range e.Elems {
			items[i] = m.eval(x, en)
		}
		return &List{Items: items}
	case *syntax.OkExpr:
		return &Result{Ok: true, V: m.eval(e.X, en)}
	case *syntax.ErrExpr:
		return &Result{Ok: false, V: m.eval(e.X, en)}
	case *syntax.FieldExpr:
		if n, ok := e.X.(*syntax.Name); ok && en.lookup(n.Name) == nil {
			if en, ok := m.mod().Type(n.Name).(*check.Enum); ok {
				v, _ := en.Variant(e.Name)
				if len(v.Payload) == 0 {
					return &EnumV{Enum: en.Name, Variant: v.Name}
				}
				return &Ctor{Enum: en.Name, Variant: v.Name, N: len(v.Payload)}
			}
		}
		return m.eval(e.X, en).(*Record).Get(e.Name)
	case *syntax.Index:
		l := m.eval(e.X, en).(*List)
		return l.Items[m.index(l, m.eval(e.Index, en), e.P)]
	case *syntax.Call:
		return m.call(e, en)
	case *syntax.Unary:
		v := m.eval(e.X, en)
		if e.Op == "not" {
			return !v.(Bool)
		}
		switch v := v.(type) {
		case Int:
			if v.N == math.MinInt64 {
				m.fail(e.P, nil, "Int overflow")
			}
			return Int{N: -v.N, Unit: v.Unit}
		case Dec:
			return Dec{R: new(big.Rat).Neg(v.R), Unit: v.Unit}
		}
	case *syntax.Binary:
		return m.binary(e, en)
	case *syntax.If:
		if bool(m.eval(e.Cond, en).(Bool)) {
			v := m.block(e.Then, en)
			if e.Else == nil {
				return UnitV{}
			}
			return v
		}
		if e.Else == nil {
			return UnitV{}
		}
		return m.eval(e.Else, en)
	case *syntax.Block:
		return m.block(e, en)
	case *syntax.Match:
		v := m.eval(e.X, en)
		for _, arm := range e.Arms {
			ae := newEnv(en)
			if m.matchPat(arm.Pat, v, ae) {
				return m.eval(arm.Body, ae)
			}
		}
		m.fail(e.P, nil, "no match arm fits %s", Repr(v))
	case *syntax.Lambda:
		cl := &Closure{Body: e.Body, Env: en, Mod: m.mod()}
		for _, p := range e.Params {
			cl.Params = append(cl.Params, p.Name)
		}
		return cl
	case *syntax.Try:
		r := m.eval(e.X, en).(*Result)
		if r.Ok {
			return r.V
		}
		errV := r.V
		if e.Else != nil {
			mapper := m.eval(e.Else, en)
			if f, ok := mapper.(Callable); ok {
				errV = m.callValue(f, []Value{errV}, e.P)
			} else {
				errV = mapper
			}
		}
		panic(returnSignal{&Result{Ok: false, V: errV}})
	case *syntax.With:
		old := m.eval(e.X, en).(*Record)
		nr := &Record{Type: old.Type, Names: old.Names, Fields: append([]Value(nil), old.Fields...)}
		for _, a := range e.Args {
			v := m.eval(a.Value, en)
			for i, n := range nr.Names {
				if n == a.Name {
					nr.Fields[i] = v
				}
			}
		}
		return nr
	}
	m.fail(e.At(), nil, "cannot evaluate %T", e)
	return nil
}

func (m *machine) call(e *syntax.Call, en *env) Value {
	if n, ok := e.Fn.(*syntax.Name); ok && en.lookup(n.Name) == nil {
		if fi := m.mod().Fn(n.Name); fi != nil {
			d := fi.Decl
			vals := make([]Value, len(d.Params))
			cells := make([]*cell, len(d.Params))
			for k, a := range e.Args {
				idx := k
				if a.Name != "" {
					for i, p := range d.Params {
						if p.Name == a.Name {
							idx = i
						}
					}
				}
				if a.Mut {
					c := en.lookup(a.Value.(*syntax.Name).Name)
					cells[idx] = c
					vals[idx] = c.v
				} else {
					vals[idx] = m.eval(a.Value, en)
				}
			}
			return m.callFn(fi, vals, cells, e.P)
		}
		if check.IsBuiltin(n.Name) {
			return m.builtin(n.Name, e, en)
		}
		if r, ok := m.mod().Type(n.Name).(*check.Record); ok {
			rec := &Record{Type: r.Name}
			for _, f := range r.Fields {
				rec.Names = append(rec.Names, f.Name)
				for _, a := range e.Args {
					if a.Name == f.Name {
						rec.Fields = append(rec.Fields, m.eval(a.Value, en))
					}
				}
			}
			return rec
		}
	}
	f := m.eval(e.Fn, en)
	vals := make([]Value, len(e.Args))
	for i, a := range e.Args {
		vals[i] = m.eval(a.Value, en)
	}
	return m.callValue(f, vals, e.P)
}

func (m *machine) matchPat(p syntax.Pattern, v Value, en *env) bool {
	switch p := p.(type) {
	case *syntax.WildPat:
		return true
	case *syntax.BindPat:
		en.vars[p.Name] = &cell{v: v}
		return true
	case *syntax.LitPat:
		return Equal(m.eval(p.Lit, en), v)
	case *syntax.VariantPat:
		switch v := v.(type) {
		case *Result:
			if (p.Name == "ok") != v.Ok {
				return false
			}
			if len(p.Args) == 0 {
				return true
			}
			return m.matchPat(p.Args[0], v.V, en)
		case *EnumV:
			if v.Variant != p.Name {
				return false
			}
			for i, a := range p.Args {
				if !m.matchPat(a, v.Args[i], en) {
					return false
				}
			}
			return true
		}
	}
	return false
}

func (m *machine) binary(e *syntax.Binary, en *env) Value {
	switch e.Op {
	case "and":
		return Bool(bool(m.eval(e.X, en).(Bool)) && bool(m.eval(e.Y, en).(Bool)))
	case "or":
		return Bool(bool(m.eval(e.X, en).(Bool)) || bool(m.eval(e.Y, en).(Bool)))
	}
	x := m.eval(e.X, en)
	y := m.eval(e.Y, en)
	switch e.Op {
	case "==":
		return Bool(Equal(x, y))
	case "!=":
		return Bool(!Equal(x, y))
	case "<":
		return Bool(compare(x, y) < 0)
	case "<=":
		return Bool(compare(x, y) <= 0)
	case ">":
		return Bool(compare(x, y) > 0)
	case ">=":
		return Bool(compare(x, y) >= 0)
	case "..":
		return Range{Lo: x.(Int).N, Hi: y.(Int).N}
	}
	switch xv := x.(type) {
	case Int:
		yv := y.(Int)
		unit := xv.Unit
		if unit == "" {
			unit = yv.Unit
		}
		switch e.Op {
		case "+":
			return Int{N: m.add(xv.N, yv.N, e.P), Unit: unit}
		case "-":
			if yv.N == math.MinInt64 {
				m.fail(e.P, nil, "Int overflow")
			}
			return Int{N: m.add(xv.N, -yv.N, e.P), Unit: unit}
		case "*":
			return Int{N: m.mul(xv.N, yv.N, e.P), Unit: unit}
		case "%":
			if yv.N == 0 {
				m.fail(e.P, nil, "%% by zero")
			}
			r := xv.N % yv.N
			if r != 0 && (r < 0) != (yv.N < 0) {
				r += yv.N
			}
			return Int{N: r, Unit: xv.Unit}
		}
	case Dec:
		yv := y.(Dec)
		r := new(big.Rat)
		unit := xv.Unit
		if unit == "" {
			unit = yv.Unit
		}
		switch e.Op {
		case "+":
			return Dec{R: r.Add(xv.R, yv.R), Unit: unit}
		case "-":
			return Dec{R: r.Sub(xv.R, yv.R), Unit: unit}
		case "*":
			return Dec{R: r.Mul(xv.R, yv.R), Unit: unit}
		case "/":
			if yv.R.Sign() == 0 {
				m.fail(e.P, nil, "division by zero")
			}
			if xv.Unit == yv.Unit {
				unit = ""
			} else {
				unit = xv.Unit
			}
			return Dec{R: r.Quo(xv.R, yv.R), Unit: unit}
		}
	case Str:
		return xv + y.(Str)
	case *List:
		items := append(append([]Value(nil), xv.Items...), y.(*List).Items...)
		return &List{Items: items}
	}
	m.fail(e.P, nil, "cannot use %s on %s and %s", e.Op, Repr(x), Repr(y))
	return nil
}

func (m *machine) add(a, b int64, pos syntax.Pos) int64 {
	r := a + b
	if (a > 0 && b > 0 && r < 0) || (a < 0 && b < 0 && r >= 0) {
		m.fail(pos, nil, "Int overflow")
	}
	return r
}

func (m *machine) mul(a, b int64, pos syntax.Pos) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	r := a * b
	if r/b != a || (a == -1 && b == math.MinInt64) || (b == -1 && a == math.MinInt64) {
		m.fail(pos, nil, "Int overflow")
	}
	return r
}
