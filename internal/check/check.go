package check

import (
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/juanrgon/glass/internal/format"
	"github.com/juanrgon/glass/internal/syntax"
)

// KnownEffects lists every effect name and whether it takes an argument.
var KnownEffects = map[string]bool{
	"console":  false,
	"clock":    false,
	"random":   false,
	"fs.read":  true,
	"fs.write": true,
	"net":      true,
	"db.read":  true,
	"db.write": true,
	"env":      true,
	"proc":     true,
}

// Errors is a list of errors sorted by position.
type Errors []*syntax.Error

func (es Errors) Error() string {
	var parts []string
	for _, e := range es {
		parts = append(parts, e.Error())
	}
	return strings.Join(parts, "\n")
}

type varInfo struct {
	t       Type
	mutable bool
	pos     syntax.Pos
}

type fnCtx struct {
	name     string
	parent   *fnCtx // set for lambdas
	ret      Type
	errT     Type // error type for "T or E" functions
	uses     []syntax.Effect
	used     []bool
	effects  bool // effects allowed here
	example  bool
	contract bool
	scopes   []map[string]*varInfo
	missing  map[string]bool // effect kinds reported as missing
	loops    int             // loops around the statement being checked
}

type checker struct {
	prog *Program
	mod  *Module
	errs Errors
	fn   *fnCtx

	// tparams holds the type parameters of the declaration being checked.
	tparams map[string]*TypeVar
	nextVar int

	// typesKnown is set once every record and enum has its fields and
	// variants. Checks that look inside types wait in later until then.
	typesKnown bool
	later      []func()

	// checked holds expressions that were checked ahead of time. The next
	// c.expr call on one returns its type instead of checking it again.
	checked map[syntax.Expr]Type
}

// whenTypesKnown runs f now if every type is complete, or else once it is.
func (c *checker) whenTypesKnown(f func()) {
	if c.typesKnown {
		f()
		return
	}
	m := c.mod
	c.later = append(c.later, func() {
		saved := c.mod
		c.mod = m
		f()
		c.mod = saved
	})
}

// typeParams makes type variables for a declaration's type parameters.
func (c *checker) typeParams(tps []syntax.TypeParam) []*TypeVar {
	var out []*TypeVar
	seen := map[string]bool{}
	for _, tp := range tps {
		if seen[tp.Name] {
			c.errorf(tp.Pos, "", "type parameter %s is listed twice", tp.Name)
		}
		seen[tp.Name] = true
		if _, clash := c.mod.types[tp.Name]; clash || builtinTypes[tp.Name] {
			c.errorf(tp.Pos, "pick a short name like T that is not a type", "%s is already the name of a type", tp.Name)
		}
		c.nextVar++
		out = append(out, &TypeVar{Name: tp.Name, id: c.nextVar})
	}
	return out
}

func (c *checker) setTypeParams(tvs []*TypeVar) {
	c.tparams = map[string]*TypeVar{}
	for _, tv := range tvs {
		c.tparams[tv.Name] = tv
	}
}

// Check type-checks a loaded program and returns every error found.
func Check(prog *Program) Errors {
	c := &checker{prog: prog}
	all := append([]*Module{prog.Prelude}, prog.Sorted()...)
	for _, m := range all {
		m.fns = map[string]*FnInfo{}
		m.types = map[string]Type{}
		m.units = map[string]bool{}
		m.consts = map[string]*ConstInfo{}
	}
	// Register type names and units first so declarations can refer to
	// each other in any order.
	for _, m := range all {
		c.mod = m
		for _, d := range m.File.Decls {
			switch d := d.(type) {
			case *syntax.TypeDecl:
				c.defineType(d.Name, &Record{Name: d.Name, Decl: d, Module: m.Name}, d.Start)
			case *syntax.EnumDecl:
				c.defineType(d.Name, &Enum{Name: d.Name, Decl: d, Module: m.Name}, d.Start)
			}
		}
	}
	// Type parameters are made after every type name is known, so a
	// parameter that clashes with a type declared later is still caught.
	for _, m := range all {
		c.mod = m
		for _, d := range m.File.Decls {
			switch d := d.(type) {
			case *syntax.TypeDecl:
				if r, ok := m.types[d.Name].(*Record); ok && r.Decl == d {
					r.Params = c.typeParams(d.TypeParams)
				}
			case *syntax.EnumDecl:
				if e, ok := m.types[d.Name].(*Enum); ok && e.Decl == d {
					e.Params = c.typeParams(d.TypeParams)
				}
			case *syntax.UnitDecl:
				if m.units[d.Name] {
					c.errorf(d.Start, "", "unit %s is declared twice", d.Name)
				}
				m.units[d.Name] = true
			}
		}
	}
	for _, m := range prog.Sorted() {
		c.mod = m
		for _, d := range m.File.Decls {
			var name string
			switch d := d.(type) {
			case *syntax.TypeDecl:
				name = d.Name
			case *syntax.EnumDecl:
				name = d.Name
			}
			if _, clash := prog.Prelude.types[name]; clash {
				start, _ := d.Span()
				c.errorf(start, "pick another name", "%s is a built-in type", name)
			}
		}
		for k, v := range prog.Prelude.types {
			m.types[k] = v
		}
	}
	c.imports(false)
	for _, m := range all {
		c.mod = m
		for _, d := range m.File.Decls {
			switch d := d.(type) {
			case *syntax.TypeDecl:
				r, ok := m.types[d.Name].(*Record)
				if !ok || r.Decl != d {
					continue
				}
				c.setTypeParams(r.Params)
				seen := map[string]bool{}
				for _, f := range d.Fields {
					if seen[f.Name] {
						c.errorf(f.Pos, "", "field %s is declared twice", f.Name)
					}
					seen[f.Name] = true
					r.fields = append(r.fields, RecField{Name: f.Name, Type: c.resolve(f.Type)})
				}
				r.filled = true
			case *syntax.EnumDecl:
				e, ok := m.types[d.Name].(*Enum)
				if !ok || e.Decl != d {
					continue
				}
				c.setTypeParams(e.Params)
				seen := map[string]bool{}
				for _, v := range d.Variants {
					if seen[v.Name] {
						c.errorf(v.Pos, "", "variant %s is declared twice", v.Name)
					}
					seen[v.Name] = true
					ev := EnumVariant{Name: v.Name}
					for _, p := range v.Payload {
						ev.Payload = append(ev.Payload, c.resolve(p))
					}
					e.variants = append(e.variants, ev)
				}
				e.filled = true
			}
			c.tparams = nil
		}
	}
	c.typesKnown = true
	for _, f := range c.later {
		f()
	}
	c.later = nil
	for _, m := range prog.Sorted() {
		c.mod = m
		for _, d := range m.File.Decls {
			if fd, ok := d.(*syntax.FnDecl); ok {
				c.declareFn(fd)
			}
		}
		for _, d := range m.File.Decls {
			if cd, ok := d.(*syntax.ConstDecl); ok {
				c.declareConst(cd)
			}
		}
	}
	c.imports(true)
	for _, m := range prog.Sorted() {
		c.mod = m
		for _, d := range m.File.Decls {
			if cd, ok := d.(*syntax.ConstDecl); ok {
				if ci := m.consts[cd.Name]; ci != nil && ci.Decl == cd {
					c.constType(ci, cd.Start)
				}
			}
		}
	}
	for _, m := range prog.Sorted() {
		c.mod = m
		for _, d := range m.File.Decls {
			switch d := d.(type) {
			case *syntax.FnDecl:
				c.checkFn(d)
			case *syntax.ExampleDecl:
				c.checkExample(d)
			}
		}
	}
	c.checkMain()
	sort.SliceStable(c.errs, func(i, j int) bool {
		a, b := c.errs[i], c.errs[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Pos.Line != b.Pos.Line {
			return a.Pos.Line < b.Pos.Line
		}
		return a.Pos.Col < b.Pos.Col
	})
	return c.errs
}

func (c *checker) errorf(pos syntax.Pos, hint, format string, args ...any) {
	c.errs = append(c.errs, &syntax.Error{File: c.mod.Path, Pos: pos, Msg: fmt.Sprintf(format, args...), Hint: hint})
}

func (c *checker) defineType(name string, t Type, pos syntax.Pos) {
	if _, ok := c.mod.types[name]; ok {
		c.errorf(pos, "", "type %s is declared twice", name)
		return
	}
	if builtinTypes[name] {
		c.errorf(pos, "", "%s is a built-in type name", name)
		return
	}
	c.mod.types[name] = t
}

var builtinTypes = map[string]bool{"Int": true, "Dec": true, "Str": true, "Bool": true, "List": true, "Map": true, "Fn": true, "Range": true}

// imports copies imported names into each module. Types and units are
// imported first, functions second, after their signatures are known.
func (c *checker) imports(fns bool) {
	for _, m := range c.prog.Sorted() {
		c.mod = m
		for _, d := range m.File.Decls {
			u, ok := d.(*syntax.UseDecl)
			if !ok {
				continue
			}
			src := c.prog.Modules[u.Module]
			if src == nil {
				continue
			}
			for _, name := range u.Names {
				found := false
				if t, ok := src.types[name]; ok {
					found = true
					if !fns {
						m.types[name] = t
					}
				}
				if src.units[name] {
					found = true
					if !fns {
						m.units[name] = true
					}
				}
				if fi, ok := src.fns[name]; ok && fi.Module == src {
					found = true
					if fns {
						if _, dup := m.fns[name]; dup || m.consts[name] != nil {
							c.errorf(u.Start, "", "%s is already defined in this file", name)
						}
						m.fns[name] = fi
					}
				} else if ci, ok := src.consts[name]; ok && ci.Module == src {
					found = true
					if fns {
						if _, dup := m.consts[name]; dup || m.fns[name] != nil {
							c.errorf(u.Start, "", "%s is already defined in this file", name)
						}
						m.consts[name] = ci
					}
				} else if fns && !found {
					c.errorf(u.Start, "", "module %s has no %s", u.Module, name)
				}
			}
		}
	}
}

func (c *checker) resolve(te *syntax.TypeExpr) Type {
	if te == nil {
		return tUnit
	}
	switch te.Name {
	case "()":
		return tUnit
	case "or":
		return &Result{Ok: c.resolve(te.Args[0]), Err: c.resolve(te.Args[1])}
	case "Int", "Dec":
		if len(te.Args) == 0 {
			if te.Name == "Int" {
				return tInt
			}
			return tDec
		}
		if len(te.Args) != 1 || len(te.Args[0].Args) != 0 {
			c.errorf(te.Pos, "", "%s takes one unit, like %s[usd]", te.Name, te.Name)
			return tInvalid
		}
		u := te.Args[0].Name
		if !c.mod.units[u] {
			c.errorf(te.Args[0].Pos, "declare it with: unit "+u, "unknown unit %s", u)
			return tInvalid
		}
		return &Basic{Name: te.Name, Unit: u}
	case "Str", "Bool":
		if len(te.Args) > 0 {
			c.errorf(te.Pos, "", "%s does not take type arguments", te.Name)
		}
		if te.Name == "Str" {
			return tStr
		}
		return tBool
	case "List":
		if len(te.Args) != 1 {
			c.errorf(te.Pos, "", "List takes one type, like List[Int]")
			return tInvalid
		}
		return &List{Elem: c.resolve(te.Args[0])}
	case "tuple":
		tt := &Tuple{}
		for _, a := range te.Args {
			tt.Elems = append(tt.Elems, c.resolve(a))
		}
		return tt
	case "Map":
		if len(te.Args) != 2 {
			c.errorf(te.Pos, "", "Map takes two types, like Map[Str, Int]")
			return tInvalid
		}
		k := c.resolve(te.Args[0])
		if hasFn(k) {
			c.errorf(te.Args[0].Pos, "", "a map key cannot be a function type, but this is %s", typeStr(k))
			k = tInvalid
		} else {
			pos := te.Args[0].Pos
			c.whenTypesKnown(func() {
				if holdsFn(k) {
					c.errorf(pos, "", "a map key cannot hold a function, but %s does", typeStr(k))
				}
			})
		}
		return &Map{Key: k, Val: c.resolve(te.Args[1])}
	case "Fn":
		f := &Fn{Ret: c.resolve(te.Ret), Uses: te.Uses}
		for _, a := range te.Args {
			f.Params = append(f.Params, c.resolve(a))
		}
		c.effectList(te.Uses)
		return f
	}
	if tv, ok := c.tparams[te.Name]; ok {
		if len(te.Args) > 0 {
			c.errorf(te.Pos, "", "%s is a type parameter; it does not take type arguments", te.Name)
		}
		return tv
	}
	if t, ok := c.mod.types[te.Name]; ok {
		var params []*TypeVar
		switch t := t.(type) {
		case *Record:
			params = t.Params
		case *Enum:
			params = t.Params
		}
		if len(params) == 0 {
			if len(te.Args) > 0 {
				c.errorf(te.Pos, "", "%s does not take type arguments", te.Name)
			}
			return t
		}
		if len(te.Args) != len(params) {
			var names []string
			for _, p := range params {
				names = append(names, p.Name)
			}
			c.errorf(te.Pos, fmt.Sprintf("write it like %s[%s]", te.Name, strings.Join(names, ", ")),
				"%s takes %d type argument(s), but got %d", te.Name, len(params), len(te.Args))
			return tInvalid
		}
		var args []Type
		for _, a := range te.Args {
			at := c.resolve(a)
			c.typeArgOK(at, a.Pos)
			args = append(args, at)
		}
		switch t := t.(type) {
		case *Record:
			return instRecord(t, args)
		case *Enum:
			return instEnum(t, args)
		}
	}
	hint := ""
	switch strings.ToLower(te.Name) {
	case "int", "integer", "i64", "number":
		hint = "did you mean Int?"
	case "string", "str":
		hint = "did you mean Str?"
	case "bool", "boolean":
		hint = "did you mean Bool?"
	case "float", "double", "f64", "decimal":
		hint = "Glass has no floats; use Dec for exact decimals"
	}
	c.errorf(te.Pos, hint, "unknown type %s", te.Name)
	return tInvalid
}

// typeArgOK reports an error when a type argument holds a function.
// Generic code may compare and print its values, which functions do not
// allow.
func (c *checker) typeArgOK(t Type, pos syntax.Pos) bool {
	if hasFn(t) {
		c.errorf(pos, "", "a type argument cannot be a function type, but this is %s", typeStr(t))
		return false
	}
	c.whenTypesKnown(func() {
		if holdsFn(t) {
			c.errorf(pos, "", "a type argument cannot hold a function, but %s does", typeStr(t))
		}
	})
	return true
}

func (c *checker) declareFn(d *syntax.FnDecl) {
	if _, ok := c.mod.fns[d.Name]; ok {
		c.errorf(d.Start, "", "function %s is declared twice", d.Name)
		return
	}
	if _, ok := builtins[d.Name]; ok {
		c.errorf(d.Start, "", "%s is a built-in function", d.Name)
		return
	}
	tvs := c.typeParams(d.TypeParams)
	c.setTypeParams(tvs)
	defer func() { c.tparams = nil }()
	ft := &Fn{}
	for _, p := range d.Params {
		ft.Params = append(ft.Params, c.resolve(p.Type))
		ft.Muts = append(ft.Muts, p.Mut)
	}
	ret := c.resolve(d.Ret)
	if d.Err != nil {
		ret = &Result{Ok: ret, Err: c.resolve(d.Err)}
	}
	ft.Ret = ret
	for _, tv := range tvs {
		if !mentions(ft, tv) {
			c.errorf(d.Start, "remove it, or use it in a parameter type",
				"type parameter %s is not used by any parameter or the result of %s", tv.Name, d.Name)
		}
	}
	c.effectList(d.Uses)
	ft.Uses = d.Uses
	c.mod.fns[d.Name] = &FnInfo{Decl: d, Type: ft, Module: c.mod, TypeParams: tvs}
}

// effectList reports unknown or repeated effects in a uses list.
func (c *checker) effectList(uses []syntax.Effect) {
	seen := map[string]bool{}
	for _, e := range uses {
		takesArg, known := KnownEffects[e.Name]
		switch {
		case !known:
			c.errorf(e.Pos, "known effects: console, clock, random, fs.read, fs.write, net, db.read, db.write, env, proc",
				"unknown effect %s", e.Name)
		case e.Arg != "" && !takesArg:
			c.errorf(e.Pos, "", "%s does not take an argument", e.Name)
		}
		if seen[e.String()] {
			c.errorf(e.Pos, "", "%s is listed twice", e)
		}
		seen[e.String()] = true
	}
}

func (c *checker) declareConst(d *syntax.ConstDecl) {
	switch {
	case c.mod.consts[d.Name] != nil:
		c.errorf(d.Start, "", "constant %s is declared twice", d.Name)
		return
	case c.mod.fns[d.Name] != nil || builtins[d.Name] != nil:
		c.errorf(d.Start, "pick a different name", "%s is already the name of a function", d.Name)
		return
	}
	c.mod.consts[d.Name] = &ConstInfo{Decl: d, Module: c.mod}
}

// constType checks a constant the first time it is needed and returns its
// type. pos is where it was needed, for the error when a constant is built
// from itself.
func (c *checker) constType(ci *ConstInfo, pos syntax.Pos) Type {
	if ci.Type != nil {
		return ci.Type
	}
	d := ci.Decl
	if ci.checking {
		c.errorf(pos, "", "constant %s is built from itself", d.Name)
		return tInvalid
	}
	ci.checking = true
	savedMod, savedFn, savedTP := c.mod, c.fn, c.tparams
	c.mod, c.tparams = ci.Module, nil
	c.fn = &fnCtx{name: "constant " + d.Name, scopes: []map[string]*varInfo{{}}}
	defer func() {
		c.mod, c.fn, c.tparams = savedMod, savedFn, savedTP
		ci.checking = false
	}()
	var want Type
	if d.Type != nil {
		want = c.resolve(d.Type)
	}
	if !c.plainData(d.Value) {
		ci.Type = tInvalid
		return ci.Type
	}
	t := c.expr(d.Value, want)
	switch {
	case want != nil:
		if !assignable(t, want) {
			c.errorf(d.Value.At(), "", "%s is declared as %s but the value is %s", d.Name, typeStr(want), typeStr(t))
		}
		t = want
	case !complete(t):
		c.errorf(d.Start, fmt.Sprintf("add a type: const %s: %s = ...", d.Name, exampleType(t)),
			"cannot tell the full type of %s from %s", d.Name, typeStr(t))
		t = tInvalid
	}
	if holdsFn(t) {
		c.errorf(d.Start, "", "a constant cannot hold a function, but %s is %s", d.Name, typeStr(t))
		t = tInvalid
	}
	ci.Type = t
	return t
}

// plainData reports an error and returns false when a constant's value
// does more than build data. A constant is read like a literal, so it may
// use literals, other constants, operators, and records, enum cases,
// lists, maps and tuples built from them, but not calls or control flow.
func (c *checker) plainData(e syntax.Expr) bool {
	bad := func(what string) bool {
		c.errorf(e.At(), "compute it in a function instead", "a constant holds plain data, so it cannot %s", what)
		return false
	}
	all := func(es ...syntax.Expr) bool {
		for _, x := range es {
			if !c.plainData(x) {
				return false
			}
		}
		return true
	}
	switch e := e.(type) {
	case *syntax.IntLit, *syntax.DecLit, *syntax.BoolLit, *syntax.UnitLit:
		return true
	case *syntax.StrLit:
		return all(e.Exprs...)
	case *syntax.Name:
		if c.mod.consts[e.Name] == nil && (c.mod.fns[e.Name] != nil || builtins[e.Name] != nil) {
			return bad("hold a function")
		}
		return true
	case *syntax.ListLit:
		return all(e.Elems...)
	case *syntax.TupleLit:
		return all(e.Elems...)
	case *syntax.MapLit:
		return all(e.Keys...) && all(e.Vals...)
	case *syntax.Unary:
		return all(e.X)
	case *syntax.Binary:
		return all(e.X, e.Y)
	case *syntax.FieldExpr:
		return all(e.X)
	case *syntax.Index:
		return all(e.X, e.Index)
	case *syntax.OkExpr:
		return all(e.X)
	case *syntax.ErrExpr:
		return all(e.X)
	case *syntax.With:
		for _, a := range e.Args {
			if !c.plainData(a.Value) {
				return false
			}
		}
		return all(e.X)
	case *syntax.Call:
		builds := false
		switch fn := e.Fn.(type) {
		case *syntax.Name:
			_, builds = c.mod.types[fn.Name].(*Record)
		case *syntax.FieldExpr:
			if n, ok := fn.X.(*syntax.Name); ok {
				_, builds = c.mod.types[n.Name].(*Enum)
			}
		}
		if !builds {
			return bad("call functions")
		}
		for _, a := range e.Args {
			if !c.plainData(a.Value) {
				return false
			}
		}
		return true
	case *syntax.If:
		return bad("use if")
	case *syntax.Match:
		return bad("use match")
	case *syntax.Block:
		return bad("use a block")
	case *syntax.Lambda:
		return bad("hold a function")
	case *syntax.Try:
		return bad("use try")
	}
	return bad("use this expression")
}

// mentions reports whether t refers to the type parameter tv.
func mentions(t Type, tv *TypeVar) bool {
	switch t := t.(type) {
	case *TypeVar:
		return t == tv
	case *List:
		return mentions(t.Elem, tv)
	case *Map:
		return mentions(t.Key, tv) || mentions(t.Val, tv)
	case *Tuple:
		for _, e := range t.Elems {
			if mentions(e, tv) {
				return true
			}
		}
	case *Result:
		return mentions(t.Ok, tv) || mentions(t.Err, tv)
	case *Fn:
		for _, p := range t.Params {
			if mentions(p, tv) {
				return true
			}
		}
		return mentions(t.Ret, tv)
	case *Record:
		for _, a := range t.Args {
			if mentions(a, tv) {
				return true
			}
		}
	case *Enum:
		for _, a := range t.Args {
			if mentions(a, tv) {
				return true
			}
		}
	}
	return false
}

// ---- scopes ----

func (c *checker) push() { c.fn.scopes = append(c.fn.scopes, map[string]*varInfo{}) }
func (c *checker) pop()  { c.fn.scopes = c.fn.scopes[:len(c.fn.scopes)-1] }

func (c *checker) define(name string, t Type, mutable bool, pos syntax.Pos) {
	if name == "_" {
		return
	}
	if c.mod.fns[name] != nil || builtins[name] != nil {
		c.errorf(pos, "pick a different name", "%s is already the name of a function", name)
	}
	if c.mod.consts[name] != nil {
		c.errorf(pos, "pick a different name", "%s is already the name of a constant", name)
	}
	if prev, _ := c.lookup(name); prev != nil {
		c.errorf(pos, "pick a new name so readers never have to guess which one is meant",
			"%s is already defined on line %d; Glass does not allow shadowing", name, prev.pos.Line)
	}
	c.fn.scopes[len(c.fn.scopes)-1][name] = &varInfo{t: t, mutable: mutable, pos: pos}
}

// lookup finds a variable. captured is true when it belongs to an outer
// function, seen from inside a lambda.
func (c *checker) lookup(name string) (v *varInfo, captured bool) {
	for f := c.fn; f != nil; f = f.parent {
		for i := len(f.scopes) - 1; i >= 0; i-- {
			if v, ok := f.scopes[i][name]; ok {
				return v, f != c.fn
			}
		}
	}
	return nil, false
}

// ---- functions ----

func (c *checker) checkFn(d *syntax.FnDecl) {
	info := c.mod.fns[d.Name]
	if info == nil || info.Decl != d {
		return
	}
	ft := info.Type
	c.setTypeParams(info.TypeParams)
	defer func() { c.tparams = nil }()
	ctx := &fnCtx{name: d.Name, uses: d.Uses, used: make([]bool, len(d.Uses)), effects: true}
	if r, ok := ft.Ret.(*Result); ok && d.Err != nil {
		ctx.ret, ctx.errT = r, r.Err
	} else {
		ctx.ret = ft.Ret
	}
	c.fn = ctx
	c.push()
	for i, p := range d.Params {
		c.define(p.Name, ft.Params[i], p.Mut, p.Pos)
	}
	// Contracts are pure: they cannot use effects.
	ctx.effects, ctx.contract = false, true
	for _, n := range d.Needs {
		c.expectType(n, tBool, "a needs condition")
	}
	ctx.effects, ctx.contract = true, false

	bt := c.block(d.Body, ft.Ret)
	if !assignable(bt, ft.Ret) {
		pos := d.Body.End
		if len(d.Body.Stmts) > 0 {
			pos, _ = d.Body.Stmts[len(d.Body.Stmts)-1].Span()
		}
		hint := ""
		if r, ok := ft.Ret.(*Result); ok && assignable(bt, r.Ok) {
			hint = "wrap the value: ok(...)"
		}
		if _, isResult := bt.(*Result); isResult && isBasic(ft.Ret, "()") {
			c.errorf(pos, "handle it with try, or match on ok(...) and err(...)",
				"this result can be an error, and it is ignored")
		} else {
			c.errorf(pos, hint, "%s should return %s but its body gives %s", d.Name, typeStr(ft.Ret), typeStr(bt))
		}
	}

	if len(d.Gives) > 0 {
		ctx.effects, ctx.contract = false, true
		c.push()
		c.define("result", ft.Ret, false, d.Start)
		for _, g := range d.Gives {
			c.push()
			if g.Pat != nil {
				c.pattern(g.Pat, ft.Ret)
			}
			c.expectType(g.Cond, tBool, "a gives condition")
			c.pop()
		}
		c.pop()
	}
	c.pop()

	for i, e := range d.Uses {
		if _, known := KnownEffects[e.Name]; !known || ctx.missing[e.Name] {
			continue // already reported
		}
		if !ctx.used[i] {
			c.errorf(e.Pos, "remove it, so the signature only lists what the function really does",
				"%s lists uses %s, but nothing in it needs %s", d.Name, e, e)
		}
	}
	c.fn = nil
}

// checkMain checks the shape of the entry file's main. It may take the
// program's arguments, so reading them shows in its signature, and it may
// return an Int to set the exit code.
func (c *checker) checkMain() {
	m := c.prog.Entry
	if m == nil {
		return
	}
	fi := m.fns["main"]
	if fi == nil || fi.Module != m {
		return
	}
	c.mod = m
	d := fi.Decl
	if len(fi.TypeParams) > 0 {
		c.errorf(d.Start, "", "fn main cannot be generic")
	}
	argsOK := len(d.Params) == 0 ||
		len(d.Params) == 1 && !d.Params[0].Mut && same(fi.Type.Params[0], &List{Elem: tStr})
	if !argsOK {
		c.errorf(d.Start, "write fn main(args: List[Str]) to read the program's arguments",
			"fn main takes no parameters, or one List[Str] that holds the program's arguments")
	}
	ret := fi.Type.Ret
	if r, ok := ret.(*Result); ok {
		ret = r.Ok
	}
	if b, ok := ret.(*Basic); !ok || b.Unit != "" || (b.Name != "()" && b.Name != "Int") {
		c.errorf(d.Start, "return Int to set the exit code, or () when there is none",
			"fn main returns (), or an Int exit code, maybe with an error, but this one returns %s", typeStr(fi.Type.Ret))
	}
}

func (c *checker) checkExample(d *syntax.ExampleDecl) {
	c.fn = &fnCtx{name: "example", ret: nil, effects: true, example: true}
	c.push()
	c.block(d.Body, nil)
	c.pop()
	c.fn = nil
}

// ---- effects ----

func covers(d, req syntax.Effect) bool {
	if d.Name != req.Name {
		return false
	}
	return d.Arg == "" || req.Arg == "*" || d.Arg == req.Arg ||
		((req.Name == "fs.read" || req.Name == "fs.write") && strings.HasPrefix(req.Arg, strings.TrimSuffix(d.Arg, "/")+"/"))
}

// useEffect records that the current function needs req.
func (c *checker) useEffect(req syntax.Effect, pos syntax.Pos, via string) {
	f := c.fn
	if f.example {
		return
	}
	show := req
	if show.Arg == "*" {
		show.Arg = ""
	}
	if f.contract {
		c.errorf(pos, "contracts must be pure checks", "needs and gives conditions cannot use effects, but %s uses %s", via, req)
		return
	}
	ok := false
	for i, d := range f.uses {
		if covers(d, req) {
			f.used[i] = true
			ok = true
		}
	}
	if ok {
		return
	}
	if f.missing == nil {
		f.missing = map[string]bool{}
	}
	f.missing[req.Name] = true
	if f.parent != nil {
		c.errorf(pos, fmt.Sprintf("list it: fn(...) -> T uses %s { ... }", show),
			"this anonymous function calls %s, which uses %s, but does not list it", via, show)
		return
	}
	c.errorf(pos, fmt.Sprintf("add it to the signature: uses %s", show),
		"%s calls %s, which uses %s, but %s does not list it", f.name, via, show, f.name)
}

// ---- statements ----

// block checks a block and returns its type. want is the expected type of
// its value, used to fill in things like ok(...) and [].
func (c *checker) block(b *syntax.Block, want Type) Type {
	c.push()
	defer c.pop()
	var t Type = tUnit
	for i, s := range b.Stmts {
		last := i == len(b.Stmts)-1
		if last {
			if es, ok := s.(*syntax.ExprStmt); ok {
				t = c.expr(es.X, want)
				continue
			}
		}
		if c.stmt(s) {
			t = tNever
		} else if last {
			t = tUnit
		}
	}
	return t
}

// stmt checks a statement and reports whether it never finishes.
func (c *checker) stmt(s syntax.Stmt) bool {
	switch s := s.(type) {
	case *syntax.LetStmt:
		var want Type
		if s.Type != nil {
			want = c.resolve(s.Type)
		}
		name := s.Name
		if s.Pat != nil {
			name = patStr(s.Pat)
		}
		t := c.expr(s.Value, want)
		if want != nil {
			if !assignable(t, want) {
				c.errorf(s.Value.At(), "", "%s is declared as %s but the value is %s", name, typeStr(want), typeStr(t))
			}
			t = want
		} else if !complete(t) {
			c.errorf(s.Start, fmt.Sprintf("add a type: let %s: %s = ...", name, exampleType(t)),
				"cannot tell the full type of %s from %s", name, typeStr(t))
			t = tInvalid
		}
		if isNever(t) || isBasic(t, "()") {
			c.errorf(s.Start, "", "%s would have no value", name)
		}
		if c.prog.lets == nil {
			c.prog.lets = map[*syntax.LetStmt]Type{}
		}
		c.prog.lets[s] = t
		if s.Pat != nil {
			c.bindPattern(s.Pat, t, s.Var, "let")
		} else {
			c.define(s.Name, t, s.Var, s.Start)
		}
	case *syntax.AssignStmt:
		c.assign(s)
	case *syntax.ReturnStmt:
		if c.fn.example {
			c.errorf(s.Start, "", "examples cannot return")
			return true
		}
		if s.Value == nil {
			if !isBasic(c.fn.ret, "()") {
				c.errorf(s.Start, "", "this function must return %s", typeStr(c.fn.ret))
			}
			return true
		}
		t := c.expr(s.Value, c.fn.ret)
		if c.fn.ret == nil {
			return true
		}
		if !assignable(t, c.fn.ret) {
			hint := ""
			if r, ok := c.fn.ret.(*Result); ok && assignable(t, r.Ok) {
				hint = "wrap the value: return ok(...)"
			}
			c.errorf(s.Value.At(), hint, "should return %s but this is %s", typeStr(c.fn.ret), typeStr(t))
		}
		return true
	case *syntax.ForStmt:
		it := c.expr(s.Iter, nil)
		var elem Type = tInvalid
		switch t := it.(type) {
		case *List:
			elem = t.Elem
		default:
			if isBasic(it, "Range") {
				elem = tInt
			} else if _, ok := it.(*Map); ok {
				c.errorf(s.Iter.At(), "loop over keys(m), values(m) or entries(m), which keep the order the keys were added",
					"for cannot loop over a map directly")
			} else if !isInvalid(it) {
				c.errorf(s.Iter.At(), "", "for needs a List or a range like 0..n, not %s", typeStr(it))
			}
		}
		c.push()
		if s.Pat != nil {
			c.bindPattern(s.Pat, elem, false, "for")
		} else {
			c.define(s.Name, elem, false, s.Start)
		}
		c.fn.loops++
		c.block(s.Body, nil)
		c.fn.loops--
		c.pop()
	case *syntax.WhileStmt:
		c.cond(s.Cond, "while")
		c.fn.loops++
		c.block(s.Body, nil)
		c.fn.loops--
	case *syntax.BreakStmt, *syntax.ContinueStmt:
		word := "break"
		if _, ok := s.(*syntax.ContinueStmt); ok {
			word = "continue"
		}
		start, _ := s.Span()
		if c.fn.loops == 0 {
			hint := ""
			if c.fn.parent != nil {
				hint = "an anonymous function cannot leave the loop around it; use a for loop instead of map or filter"
			}
			c.errorf(start, hint, "%s only works inside a for or while loop", word)
		}
		return true
	case *syntax.ExpectStmt:
		if !c.fn.example {
			c.errorf(s.Start, "use needs or gives for checks inside functions", "expect only works inside example blocks")
		}
		c.expectType(s.Cond, tBool, "expect")
	case *syntax.ExprStmt:
		t := c.expr(s.X, nil)
		if _, ok := t.(*Result); ok {
			c.errorf(s.Start, "handle it with try, or match on ok(...) and err(...)",
				"this result can be an error, and it is ignored")
		}
		return isNever(t)
	}
	return false
}

func exampleType(t Type) string {
	switch t := t.(type) {
	case *List:
		if t.Elem == nil {
			return "List[Int]"
		}
		return "List[" + exampleType(t.Elem) + "]"
	case *Result:
		ok, e := "Int", "MyError"
		if t.Ok != nil {
			ok = exampleType(t.Ok)
		}
		if t.Err != nil {
			e = exampleType(t.Err)
		}
		return ok + " or " + e
	}
	return typeStr(t)
}

func (c *checker) assign(s *syntax.AssignStmt) {
	root, ok := rootName(s.Target)
	if !ok {
		c.errorf(s.Target.At(), "", "you can only assign to a variable, or a field or element of one")
		return
	}
	v, captured := c.lookup(root.Name)
	switch {
	case v == nil && c.mod.consts[root.Name] != nil:
		c.errorf(root.P, fmt.Sprintf("copy it into a variable first: var x = %s", root.Name),
			"%s is a constant, so it cannot change", root.Name)
		return
	case v == nil:
		c.errorf(root.P, "", "unknown variable %s", root.Name)
		return
	case captured:
		c.errorf(root.P, "anonymous functions can read outer variables but not change them",
			"cannot change %s from inside an anonymous function", root.Name)
	case !v.mutable:
		c.errorf(root.P, fmt.Sprintf("declare it with var %s = ... if it needs to change", root.Name),
			"%s cannot be changed because it was declared with let", root.Name)
	}
	t := c.expr(s.Target, nil)
	c.mapInTarget(s.Target, true)
	vt := c.expr(s.Value, t)
	if !assignable(vt, t) {
		c.errorf(s.Value.At(), "", "cannot assign %s to something of type %s", typeStr(vt), typeStr(t))
	}
}

// mapInTarget reports a map lookup inside an assignment target, like
// m[k].x = 1 or m[k][0] = 1. Only the outermost step may be a map key:
// m[k] = v. Changing a value inside a map in place would hide whether the
// key was there.
func (c *checker) mapInTarget(e syntax.Expr, outer bool) {
	switch e := e.(type) {
	case *syntax.FieldExpr:
		c.mapInTarget(e.X, false)
	case *syntax.Index:
		if _, ok := c.prog.types[e.X].(*Map); ok && !outer {
			c.errorf(e.P, "copy the value out with let, change it, then put it back with m[k] = v",
				"cannot change a value inside a map in place")
			return
		}
		c.mapInTarget(e.X, false)
	}
}

// sameLiteral reports whether two map keys are the same plain literal.
func sameLiteral(a, b syntax.Expr) bool {
	switch a := a.(type) {
	case *syntax.IntLit:
		b, ok := b.(*syntax.IntLit)
		return ok && strings.ReplaceAll(a.Text, "_", "") == strings.ReplaceAll(b.Text, "_", "") && a.Unit == b.Unit
	case *syntax.BoolLit:
		b, ok := b.(*syntax.BoolLit)
		return ok && a.Value == b.Value
	case *syntax.StrLit:
		b, ok := b.(*syntax.StrLit)
		if !ok || len(a.Exprs) > 0 || len(b.Exprs) > 0 || len(a.Parts) != len(b.Parts) {
			return false
		}
		for i := range a.Parts {
			if a.Parts[i].Text != b.Parts[i].Text {
				return false
			}
		}
		return true
	}
	return false
}

func rootName(e syntax.Expr) (*syntax.Name, bool) {
	switch e := e.(type) {
	case *syntax.Name:
		return e, true
	case *syntax.FieldExpr:
		return rootName(e.X)
	case *syntax.Index:
		return rootName(e.X)
	}
	return nil, false
}

// ---- expressions ----

func (c *checker) expectType(e syntax.Expr, want Type, what string) Type {
	t := c.expr(e, want)
	if !assignable(t, want) {
		hint := ""
		if isBasic(want, "Bool") {
			hint = truthHint(t)
		}
		c.errorf(e.At(), hint, "%s needs %s, not %s", what, typeStr(want), typeStr(t))
	}
	return t
}

func truthHint(t Type) string {
	switch {
	case isBasic(t, "Int"), isBasic(t, "Dec"):
		return "Glass has no truthiness; compare explicitly, like x != 0"
	case isBasic(t, "Str"):
		return "Glass has no truthiness; compare explicitly, like s != \"\""
	}
	switch t.(type) {
	case *List, *Map:
		return "Glass has no truthiness; compare explicitly, like len(xs) > 0"
	case *Result:
		return "Glass has no truthiness; use match to look at ok(...) and err(...)"
	case *Record, *Enum:
		return "Glass has no truthiness; compare a specific field or use match"
	}
	return ""
}

func (c *checker) cond(e syntax.Expr, what string) {
	c.expectType(e, tBool, what)
}

func (c *checker) unitOK(unit string, pos syntax.Pos) bool {
	if unit == "" || c.mod.units[unit] {
		return true
	}
	c.errorf(pos, "declare it at the top of the file: unit "+unit, "unknown unit %s", unit)
	return false
}

func (c *checker) expr(e syntax.Expr, want Type) Type {
	if t, ok := c.checked[e]; ok {
		// Already checked once, like the receiver of a method call.
		delete(c.checked, e)
		return t
	}
	t := c.exprInner(e, want)
	if c.prog.types == nil {
		c.prog.types = map[syntax.Expr]Type{}
	}
	c.prog.types[e] = t
	return t
}

func (c *checker) exprInner(e syntax.Expr, want Type) Type {
	switch e := e.(type) {
	case *syntax.IntLit:
		if !c.unitOK(e.Unit, e.P) {
			return tInvalid
		}
		if e.Unit != "" {
			return &Basic{Name: "Int", Unit: e.Unit}
		}
		return tInt
	case *syntax.DecLit:
		if !c.unitOK(e.Unit, e.P) {
			return tInvalid
		}
		if e.Unit != "" {
			return &Basic{Name: "Dec", Unit: e.Unit}
		}
		return tDec
	case *syntax.BoolLit:
		return tBool
	case *syntax.UnitLit:
		return tUnit
	case *syntax.StrLit:
		for _, x := range e.Exprs {
			t := c.expr(x, nil)
			if _, ok := t.(*Fn); ok {
				c.errorf(x.At(), "", "a function cannot be put in a string")
			}
		}
		return tStr
	case *syntax.Name:
		return c.name(e)
	case *syntax.ListLit:
		var elem Type
		if l, ok := want.(*List); ok {
			elem = l.Elem
		}
		for _, x := range e.Elems {
			t := c.expr(x, elem)
			m, ok := merge(elem, t)
			if !ok {
				c.errorf(x.At(), "", "list items must all have the same type: %s and %s", typeStr(elem), typeStr(t))
				continue
			}
			elem = m
		}
		return &List{Elem: elem}
	case *syntax.TupleLit:
		var wants []Type
		if w, ok := want.(*Tuple); ok && len(w.Elems) == len(e.Elems) {
			wants = w.Elems
		}
		tt := &Tuple{}
		for i, x := range e.Elems {
			var w Type
			if wants != nil {
				w = wants[i]
			}
			t := c.expr(x, w)
			if isNever(t) || isBasic(t, "()") {
				c.errorf(x.At(), "", "a tuple item must have a value")
			}
			tt.Elems = append(tt.Elems, t)
		}
		return tt
	case *syntax.MapLit:
		var kt, vt Type
		if m, ok := want.(*Map); ok {
			kt, vt = m.Key, m.Val
		}
		for i := range e.Keys {
			t := c.expr(e.Keys[i], kt)
			if m, ok := merge(kt, t); ok {
				kt = m
			} else {
				c.errorf(e.Keys[i].At(), "", "map keys must all have the same type: %s and %s", typeStr(kt), typeStr(t))
			}
			t = c.expr(e.Vals[i], vt)
			if m, ok := merge(vt, t); ok {
				vt = m
			} else {
				c.errorf(e.Vals[i].At(), "", "map values must all have the same type: %s and %s", typeStr(vt), typeStr(t))
			}
		}
		if kt != nil && holdsFn(kt) {
			c.errorf(e.P, "", "a map key cannot hold a function")
			kt = tInvalid
		}
		for i, k := range e.Keys {
			for _, j := range e.Keys[:i] {
				if sameLiteral(k, j) {
					c.errorf(k.At(), "", "this key is listed twice in the map")
				}
			}
		}
		return &Map{Key: kt, Val: vt}
	case *syntax.OkExpr:
		var okWant, errT Type
		if r, ok := want.(*Result); ok {
			okWant, errT = r.Ok, r.Err
		}
		t := c.expr(e.X, okWant)
		if okWant != nil && !assignable(t, okWant) {
			c.errorf(e.X.At(), "", "expected ok(%s) but got ok(%s)", typeStr(okWant), typeStr(t))
			t = okWant
		}
		return &Result{Ok: t, Err: errT}
	case *syntax.ErrExpr:
		var okT, errWant Type
		if r, ok := want.(*Result); ok {
			okT, errWant = r.Ok, r.Err
		}
		t := c.expr(e.X, errWant)
		if errWant != nil && !assignable(t, errWant) {
			c.errorf(e.X.At(), "", "expected err(%s) but got err(%s)", typeStr(errWant), typeStr(t))
			t = errWant
		}
		return &Result{Ok: okT, Err: t}
	case *syntax.Call:
		return c.call(e, want)
	case *syntax.FieldExpr:
		return c.field(e, want)
	case *syntax.Index:
		xt := c.expr(e.X, nil)
		switch t := xt.(type) {
		case *List:
			c.expectType(e.Index, tInt, "a list index")
			return t.Elem
		case *Map:
			c.expectType(e.Index, t.Key, "a key of this map")
			return t.Val
		case invalid:
			c.expr(e.Index, nil)
			return tInvalid
		}
		c.expr(e.Index, nil)
		c.errorf(e.P, "", "only lists and maps can be indexed, not %s", typeStr(xt))
		return tInvalid
	case *syntax.Unary:
		t := c.expr(e.X, nil)
		if e.Op == "not" {
			if !assignable(t, tBool) {
				c.errorf(e.X.At(), truthHint(t), "not needs a Bool, not %s", typeStr(t))
			}
			return tBool
		}
		if !isNum(t) && !isInvalid(t) {
			c.errorf(e.P, "", "cannot negate %s", typeStr(t))
			return tInvalid
		}
		return t
	case *syntax.Binary:
		return c.binary(e)
	case *syntax.If:
		c.cond(e.Cond, "if")
		if e.Else == nil {
			c.block(e.Then, nil)
			return tUnit
		}
		tt := c.block(e.Then, want)
		w := want
		if w == nil {
			w = tt
		}
		et := c.expr(e.Else, w)
		m, ok := merge(tt, et)
		if !ok {
			c.errorf(e.P, "", "the branches of this if give different types: %s and %s", typeStr(tt), typeStr(et))
			return tInvalid
		}
		return m
	case *syntax.Block:
		return c.block(e, want)
	case *syntax.Match:
		return c.match(e, want)
	case *syntax.Lambda:
		return c.lambda(e, want)
	case *syntax.Try:
		return c.try(e)
	case *syntax.With:
		xt := c.expr(e.X, want)
		r, ok := xt.(*Record)
		if !ok {
			if !isInvalid(xt) {
				c.errorf(e.P, "", "with only works on records, not %s", typeStr(xt))
			}
			return tInvalid
		}
		seen := map[string]bool{}
		for _, a := range e.Args {
			if a.Mut {
				c.errorf(e.P, "", "mut makes no sense inside with")
			}
			f, ok := r.Field(a.Name)
			if !ok {
				c.errorf(a.Value.At(), "", "%s has no field %s", r.Name, a.Name)
				continue
			}
			if seen[a.Name] {
				c.errorf(a.Value.At(), "", "field %s is set twice", a.Name)
			}
			seen[a.Name] = true
			c.argType(a.Value, f.Type, "field "+a.Name)
		}
		return r
	}
	panic(fmt.Sprintf("check: unknown expression %T", e))
}

func (c *checker) argType(e syntax.Expr, want Type, what string) {
	t := c.expr(e, want)
	if !assignable(t, want) {
		c.errorf(e.At(), conversionHint(t, want), "%s needs %s, not %s", what, typeStr(want), typeStr(t))
	}
}

func conversionHint(got, want Type) string {
	g, ok1 := got.(*Basic)
	w, ok2 := want.(*Basic)
	if !ok1 || !ok2 {
		return ""
	}
	switch {
	case g.Name == "Int" && w.Name == "Dec" && g.Unit == w.Unit:
		return "convert it with dec(...)"
	case g.Name == "Dec" && w.Name == "Int" && g.Unit == w.Unit:
		return "convert it with round(...) or floor(...)"
	case g.Name == w.Name && g.Unit == "" && w.Unit != "":
		return fmt.Sprintf("give it a unit by multiplying: x * 1%s", w.Unit)
	case g.Name == "Int" && g.Unit != "" && w.Unit == "":
		return fmt.Sprintf("drop the unit with div(x, 1%s)", g.Unit)
	case g.Name == "Dec" && g.Unit != "" && w.Unit == "":
		return fmt.Sprintf("drop the unit by dividing: x / 1.0%s", g.Unit)
	case g.Name == w.Name && g.Unit != w.Unit:
		return "units never convert on their own"
	case w.Name == "Str":
		return "use \"{x}\" or str(x) to turn a value into text"
	}
	return ""
}

func (c *checker) name(e *syntax.Name) Type {
	if v, _ := c.lookup(e.Name); v != nil {
		return v.t
	}
	if ci := c.mod.consts[e.Name]; ci != nil {
		return c.constType(ci, e.P)
	}
	if fi := c.mod.fns[e.Name]; fi != nil {
		for _, m := range fi.Type.Muts {
			if m {
				c.errorf(e.P, "", "%s takes a mut parameter, so it cannot be passed around as a value", e.Name)
				break
			}
		}
		if len(fi.TypeParams) > 0 {
			c.errorf(e.P, "wrap it in an anonymous function with the types you need, like fn(x: Int) -> Int { "+e.Name+"(x) }",
				"%s is generic, so it cannot be passed around as a value", e.Name)
			return tInvalid
		}
		return fi.Type
	}
	if _, ok := builtins[e.Name]; ok {
		c.errorf(e.P, "wrap it: fn(x: T) -> R { "+e.Name+"(x) }", "built-in function %s cannot be used as a value", e.Name)
		return tInvalid
	}
	if t, ok := c.mod.types[e.Name]; ok {
		if _, isEnum := t.(*Enum); isEnum {
			c.errorf(e.P, fmt.Sprintf("pick a variant, like %s.%s", e.Name, t.(*Enum).firstVariant()), "%s is an enum, not a value", e.Name)
		} else {
			c.errorf(e.P, fmt.Sprintf("build one with %s(field: value, ...)", e.Name), "%s is a type, not a value", e.Name)
		}
		return tInvalid
	}
	switch e.Name {
	case "None":
		return c.unknown(e, "write Option.None, and give the name a type like Option[Int]")
	case "Some":
		return c.unknown(e, "write Option.Some(...)")
	case "null", "nil", "undefined":
		return c.unknown(e, "Glass has no null; use Option[T], with Option.Some(x) and Option.None")
	case "this", "self":
		return c.unknown(e, "Glass has no self; pass the value as a parameter")
	}
	return c.unknown(e, "")
}

func (c *checker) unknown(e *syntax.Name, hint string) Type {
	c.errorf(e.P, hint, "unknown name %s", e.Name)
	return tInvalid
}

func (en *Enum) firstVariant() string {
	if vs := en.Variants(); len(vs) > 0 {
		return vs[0].Name
	}
	return "X"
}

func (c *checker) field(e *syntax.FieldExpr, want Type) Type {
	if n, ok := e.X.(*syntax.Name); ok {
		if v, _ := c.lookup(n.Name); v == nil {
			if t, ok := c.mod.types[n.Name]; ok {
				en, ok := t.(*Enum)
				if !ok {
					c.errorf(e.P, "", "%s is a record type; it has no variants", n.Name)
					return tInvalid
				}
				v, ok := en.Variant(e.Name)
				if !ok {
					c.errorf(e.P, "", "%s has no variant %s", en.Name, e.Name)
					return tInvalid
				}
				if en.Generic() {
					if len(v.Payload) > 0 {
						c.errorf(e.P, fmt.Sprintf("call it, like %s.%s(...), or wrap it in an anonymous function", en.Name, v.Name),
							"%s is generic, so %s.%s cannot be passed around as a value", en.Name, en.Name, v.Name)
						return tInvalid
					}
					// The type arguments come from where the value goes,
					// like let x: Option[Int] = Option.None.
					args := make([]Type, len(en.Params))
					if w, ok := want.(*Enum); ok && w.Base() == en {
						copy(args, w.Args)
					}
					return instEnum(en, args)
				}
				if len(v.Payload) == 0 {
					return en
				}
				return &Fn{Params: v.Payload, Ret: en}
			}
			if strings.Contains("|http|fs|db|math|str|list|", "|"+n.Name+"|") {
				c.errorf(n.P, "Glass has no modules for built-ins; call functions directly, like http_get(url) or len(xs)", "unknown name %s", n.Name)
				return tInvalid
			}
		}
	}
	xt := c.expr(e.X, nil)
	switch t := xt.(type) {
	case *Record:
		f, ok := t.Field(e.Name)
		if !ok {
			c.errorf(e.P, "", "%s has no field %s", t.Name, e.Name)
			return tInvalid
		}
		return f.Type
	case invalid:
		return tInvalid
	}
	hint := ""
	if builtins[e.Name] != nil || c.mod.fns[e.Name] != nil {
		hint = fmt.Sprintf("%s is a function; call it, like x.%s()", e.Name, e.Name)
	}
	c.errorf(e.P, hint, "%s has no field %s", typeStr(xt), e.Name)
	return tInvalid
}

func (c *checker) binary(e *syntax.Binary) Type {
	if e.Op == "and" || e.Op == "or" {
		c.expectType(e.X, tBool, e.Op)
		c.expectType(e.Y, tBool, e.Op)
		return tBool
	}
	xt := c.expr(e.X, nil)
	yt := c.expr(e.Y, xt)
	if isInvalid(xt) || isInvalid(yt) {
		return tInvalid
	}
	bad := func(hint string) Type {
		if hint == "" {
			hint = mixHint(xt, yt)
		}
		for _, t := range []Type{xt, yt} {
			if tv, ok := t.(*TypeVar); ok {
				hint = fmt.Sprintf("%s can be any type, so generic code can only compare it with == and !=", tv.Name)
			}
		}
		c.errorf(e.P, hint, "cannot use %s on %s and %s", e.Op, typeStr(xt), typeStr(yt))
		return tInvalid
	}
	xb, xok := xt.(*Basic)
	yb, yok := yt.(*Basic)
	switch e.Op {
	case "==", "!=":
		if holdsFn(xt) || holdsFn(yt) {
			return bad("functions cannot be compared")
		}
		if !assignable(yt, xt) && !assignable(xt, yt) {
			return bad("")
		}
		return tBool
	case "<", "<=", ">", ">=":
		if !xok || !yok || xb.Name != yb.Name || xb.Unit != yb.Unit || !(isNum(xb) || xb.Name == "Str") {
			return bad("")
		}
		return tBool
	case "..":
		if !same(xt, tInt) || !same(yt, tInt) {
			return bad("ranges need plain Int on both sides, like 0..n")
		}
		return tRange
	case "+", "-":
		if e.Op == "+" {
			if xl, ok := xt.(*List); ok {
				if m, ok := merge(xl, yt); ok {
					return m
				}
				return bad("")
			}
			if same(xt, tStr) && same(yt, tStr) {
				return tStr
			}
		}
		if !xok || !yok || !isNum(xb) || xb.Name != yb.Name || xb.Unit != yb.Unit {
			return bad("")
		}
		return xb
	case "*":
		if !xok || !yok || !isNum(xb) || xb.Name != yb.Name {
			return bad("")
		}
		if xb.Unit != "" && yb.Unit != "" {
			drop := "div(y, 1" + yb.Unit + ")"
			if yb.Name == "Dec" {
				drop = "y / 1.0" + yb.Unit
			}
			return bad("multiplying two unit values is not supported; drop one unit first with " + drop)
		}
		if xb.Unit != "" {
			return xb
		}
		return yb
	case "/":
		if !xok || !yok || !isNum(xb) || xb.Name != yb.Name {
			return bad("")
		}
		if xb.Name == "Int" {
			return bad("Int division hides rounding; use div(a, b) to round down, or dec(a) / dec(b) for an exact answer")
		}
		switch {
		case xb.Unit == yb.Unit:
			return tDec
		case yb.Unit == "":
			return xb
		}
		return bad("")
	case "%":
		if !xok || !yok || xb.Name != "Int" || yb.Name != "Int" || yb.Unit != "" {
			return bad("% works on Int, like n % 2")
		}
		return xb
	}
	return bad("")
}

func mixHint(a, b Type) string {
	x, ok1 := a.(*Basic)
	y, ok2 := b.(*Basic)
	if !ok1 || !ok2 {
		return ""
	}
	switch {
	case (x.Name == "Str") != (y.Name == "Str"):
		return "Glass never turns values into text on its own; use \"{x}\" or str(x)"
	case x.Name != y.Name && isNum(x) && isNum(y):
		return "Int and Dec never mix on their own; convert with dec(x) or round(x)"
	case x.Unit != y.Unit:
		if x.Unit == "" || y.Unit == "" {
			u := x.Unit + y.Unit
			return fmt.Sprintf("one side has unit %s and the other has none; give it one with x * 1%s", u, u)
		}
		return fmt.Sprintf("%s and %s are different units, and units never convert on their own", x.Unit, y.Unit)
	}
	return ""
}

func (c *checker) try(e *syntax.Try) Type {
	t := c.expr(e.X, nil)
	r, ok := t.(*Result)
	if !ok {
		if !isInvalid(t) {
			c.errorf(e.P, "", "try only works on a result (T or E), but this is %s", typeStr(t))
		}
		return tInvalid
	}
	if c.fn.example || c.fn.parent != nil || c.fn.contract {
		c.errorf(e.P, "use match to handle both ok(...) and err(...)", "try can only be used inside a named function that returns T or E")
		return r.Ok
	}
	if c.fn.errT == nil {
		c.errorf(e.P, fmt.Sprintf("change the return type to %s or %s, or use match", typeStr(c.fn.ret), typeStr(r.Err)),
			"try can return an error early, but %s cannot return errors", c.fn.name)
		return r.Ok
	}
	if e.Else != nil {
		mt := c.expr(e.Else, nil)
		switch m := mt.(type) {
		case *Fn:
			if len(m.Params) != 1 || !assignable(r.Err, m.Params[0]) || !assignable(m.Ret, c.fn.errT) {
				c.errorf(e.Else.At(), "", "try ... else needs something that turns %s into %s", typeStr(r.Err), typeStr(c.fn.errT))
			}
		default:
			if !assignable(mt, c.fn.errT) {
				c.errorf(e.Else.At(), "", "try ... else needs a %s, not %s", typeStr(c.fn.errT), typeStr(mt))
			}
		}
		return r.Ok
	}
	if r.Err != nil && !assignable(r.Err, c.fn.errT) {
		hint := "convert it: try x else MyError.Variant"
		if en, ok := c.fn.errT.(*Enum); ok {
			for _, v := range en.Variants() {
				if len(v.Payload) == 1 && same(v.Payload[0], r.Err) {
					hint = fmt.Sprintf("convert it: try ... else %s.%s", en.Name, v.Name)
				}
			}
		}
		c.errorf(e.P, hint, "this can fail with %s, but %s returns %s errors", typeStr(r.Err), c.fn.name, typeStr(c.fn.errT))
	}
	return r.Ok
}

func (c *checker) lambda(e *syntax.Lambda, want Type) Type {
	ft := &Fn{}
	for _, p := range e.Params {
		if p.Mut {
			c.errorf(p.Pos, "", "anonymous functions cannot take mut parameters")
		}
		ft.Params = append(ft.Params, c.resolve(p.Type))
	}
	var ret Type
	if e.Ret != nil {
		ret = c.resolve(e.Ret)
	} else if wf, ok := want.(*Fn); ok {
		ret = wf.Ret
	}
	c.effectList(e.Uses)
	ctx := &fnCtx{name: "this anonymous function", parent: c.fn, ret: ret,
		uses: e.Uses, used: make([]bool, len(e.Uses)), effects: len(e.Uses) > 0}
	if r, ok := ret.(*Result); ok {
		ctx.errT = r.Err
	}
	outer := c.fn
	c.fn = ctx
	c.push()
	for i, p := range e.Params {
		c.define(p.Name, ft.Params[i], false, p.Pos)
	}
	bt := c.block(e.Body, ret)
	c.pop()
	c.fn = outer
	for i, u := range e.Uses {
		if _, known := KnownEffects[u.Name]; known && !ctx.used[i] && !ctx.missing[u.Name] {
			c.errorf(u.Pos, "remove it, so the list only shows what the function really does",
				"this anonymous function lists uses %s, but nothing in it needs %s", u, u)
		}
	}
	ft.Uses = e.Uses
	if ret == nil {
		ret = bt
	} else if !assignable(bt, ret) {
		c.errorf(e.P, "", "this function should return %s but its body gives %s", typeStr(ret), typeStr(bt))
	}
	ft.Ret = ret
	return ft
}

// ---- calls ----

type param struct {
	name string
	t    Type
	mut  bool
}

func (c *checker) call(e *syntax.Call, want Type) Type {
	switch fn := e.Fn.(type) {
	case *syntax.Name:
		if v, _ := c.lookup(fn.Name); v == nil {
			if fi := c.mod.fns[fn.Name]; fi != nil {
				return c.callUser(e, fi, want)
			}
			if b := builtins[fn.Name]; b != nil {
				return c.callBuiltin(e, fn.Name, b, want)
			}
			if t, ok := c.mod.types[fn.Name]; ok {
				if r, ok := t.(*Record); ok {
					return c.construct(e, r, want)
				}
			}
		}
	case *syntax.FieldExpr:
		if en, v, ok := c.variantOf(fn); ok && en.Generic() && len(v.Payload) > 0 {
			return c.callVariant(e, fn, en, v, want)
		}
		if !c.isTypeName(fn.X) {
			// x.f(a) calls a function stored in field f of x when there is
			// one, and the top-level function f(x, a) otherwise.
			xt := c.expr(fn.X, nil)
			if c.checked == nil {
				c.checked = map[syntax.Expr]Type{}
			}
			if r, ok := xt.(*Record); ok {
				if _, ok := r.Field(fn.Name); ok {
					c.checked[fn.X] = xt
					break
				}
			}
			if isInvalid(xt) {
				for _, a := range e.Args {
					c.expr(a.Value, nil)
				}
				return tInvalid
			}
			return c.method(e, fn, xt, want)
		}
	}
	ft := c.expr(e.Fn, nil)
	f, ok := ft.(*Fn)
	if !ok {
		if !isInvalid(ft) {
			c.errorf(e.P, "", "%s is not a function", typeStr(ft))
		}
		for _, a := range e.Args {
			c.expr(a.Value, nil)
		}
		return tInvalid
	}
	// Calling a function value uses its effects, just like a direct call.
	via := "this function value"
	switch fn := e.Fn.(type) {
	case *syntax.Name:
		via = fn.Name
	case *syntax.FieldExpr:
		via = format.Expr(fn)
	}
	for _, u := range f.Uses {
		c.useEffect(u, e.P, via)
	}
	var ps []param
	for i, t := range f.Params {
		ps = append(ps, param{name: fmt.Sprintf("#%d", i+1), t: t})
	}
	c.args(e, "this function", ps, false, nil)
	return f.Ret
}

// isTypeName reports whether e names a type, as in Shape.Dot, or looks
// like a module name, as in http.get.
func (c *checker) isTypeName(e syntax.Expr) bool {
	n, ok := e.(*syntax.Name)
	if !ok {
		return false
	}
	if v, _ := c.lookup(n.Name); v != nil {
		return false
	}
	if _, ok := c.mod.types[n.Name]; ok {
		return true
	}
	// field() explains these better than an unknown name error.
	return strings.Contains("|http|fs|db|math|str|list|", "|"+n.Name+"|")
}

// method checks x.f(a, b) as the call f(x, a, b). The receiver x has
// already been checked and has type xt. A function that changes its first
// argument cannot be called this way, so a change is never hidden behind a
// dot.
func (c *checker) method(e *syntax.Call, fn *syntax.FieldExpr, xt Type, want Type) Type {
	name := fn.Name
	fi := c.mod.fns[name]
	b := builtins[name]
	bad := func() Type {
		for _, a := range e.Args {
			c.expr(a.Value, nil)
		}
		return tInvalid
	}
	if fi == nil && b == nil {
		if _, ok := xt.(*Record); ok {
			c.errorf(fn.P, "", "%s has no field %s, and there is no function %s", typeStr(xt), name, name)
		} else {
			c.errorf(fn.P, "", "there is no function %s to call on %s", name, typeStr(xt))
		}
		return bad()
	}
	firstMut := false
	switch {
	case fi != nil:
		if len(fi.Decl.Params) == 0 {
			c.errorf(fn.P, fmt.Sprintf("call it as %s()", name), "%s takes no arguments, so it cannot be called with a dot", name)
			return bad()
		}
		firstMut = fi.Decl.Params[0].Mut
	default:
		if len(b.params) == 0 {
			c.errorf(fn.P, fmt.Sprintf("call it as %s()", name), "%s takes no arguments, so it cannot be called with a dot", name)
			return bad()
		}
		firstMut = strings.HasPrefix(b.params[0], "mut ")
	}
	if firstMut {
		c.errorf(fn.P, fmt.Sprintf("write %s(mut %s, ...) so readers can see the change", name, exprName(fn.X)),
			"%s changes its first argument, so it cannot be called with a dot", name)
		return bad()
	}
	nc := &syntax.Call{Args: append([]syntax.Arg{{Value: fn.X}}, e.Args...)}
	nc.P = e.P
	callee := &syntax.Name{Name: name}
	callee.P = fn.P
	nc.Fn = callee
	c.checked[fn.X] = xt
	t := c.expr(nc, want)
	delete(c.checked, fn.X)
	if c.prog.methods == nil {
		c.prog.methods = map[*syntax.Call]*syntax.Call{}
	}
	c.prog.methods[e] = nc
	return t
}

func (c *checker) callUser(e *syntax.Call, fi *FnInfo, want Type) Type {
	var ps []param
	for i, p := range fi.Decl.Params {
		ps = append(ps, param{name: p.Name, t: fi.Type.Params[i], mut: p.Mut})
	}
	binds := freshBinds(fi.TypeParams)
	c.args(e, fi.Decl.Name, ps, true, binds)
	for _, eff := range fi.Decl.Uses {
		c.useEffect(eff, e.P, fi.Decl.Name)
	}
	if binds == nil {
		return fi.Type.Ret
	}
	// What is still unknown may come from where the result goes, like
	// let xs: List[Int] = empty().
	unify(fi.Type.Ret, want, binds)
	args := c.solved(fi.TypeParams, binds, e.P, fi.Decl.Name)
	if c.prog.typeArgs == nil {
		c.prog.typeArgs = map[*syntax.Call][]Type{}
	}
	c.prog.typeArgs[e] = args
	return Subst(fi.Type.Ret, bindings(fi.TypeParams, args))
}

// variantOf finds the enum variant a name like Option.Some refers to.
func (c *checker) variantOf(e *syntax.FieldExpr) (*Enum, EnumVariant, bool) {
	n, ok := e.X.(*syntax.Name)
	if !ok {
		return nil, EnumVariant{}, false
	}
	if v, _ := c.lookup(n.Name); v != nil {
		return nil, EnumVariant{}, false
	}
	en, ok := c.mod.types[n.Name].(*Enum)
	if !ok {
		return nil, EnumVariant{}, false
	}
	v, ok := en.Variant(e.Name)
	return en, v, ok
}

// callVariant builds a value of a generic enum, like Option.Some(3),
// working out the type arguments from the values.
func (c *checker) callVariant(e *syntax.Call, fn *syntax.FieldExpr, en *Enum, v EnumVariant, want Type) Type {
	binds := freshBinds(en.Params)
	if w, ok := want.(*Enum); ok && w.Base() == en {
		unifyArgs(selfArgs(en.Params), w.Args, binds)
	}
	var ps []param
	for i, t := range v.Payload {
		ps = append(ps, param{name: fmt.Sprintf("#%d", i+1), t: t})
	}
	name := en.Name + "." + v.Name
	c.args(e, name, ps, false, binds)
	args := c.solved(en.Params, binds, e.P, name)
	ret := instEnum(en, args)
	m := bindings(en.Params, args)
	c.prog.types[fn] = &Fn{Params: substAll(v.Payload, m), Ret: ret}
	return ret
}

// freshBinds starts type inference for a generic declaration. It returns
// nil when there is nothing to infer.
func freshBinds(params []*TypeVar) map[*TypeVar]Type {
	if len(params) == 0 {
		return nil
	}
	binds := map[*TypeVar]Type{}
	for _, p := range params {
		binds[p] = nil
	}
	return binds
}

// solved returns the inferred type arguments, reporting the ones that
// could not be worked out.
func (c *checker) solved(params []*TypeVar, binds map[*TypeVar]Type, pos syntax.Pos, what string) []Type {
	args := make([]Type, len(params))
	for i, p := range params {
		t := binds[p]
		switch {
		case t == nil || !complete(t):
			c.errorf(pos, "give the value a type, like let x: List[Int] = ...",
				"cannot tell what %s is in this use of %s", p.Name, what)
			t = tInvalid
		case !c.typeArgOK(t, pos):
			t = tInvalid
		}
		args[i] = t
	}
	return args
}

// args matches call arguments to parameters and checks each one. For a
// generic function, binds holds its type parameters and collects what
// each argument says about them.
func (c *checker) args(e *syntax.Call, fname string, ps []param, named bool, binds map[*TypeVar]Type) {
	c.mutOverlap(e.Args)
	vals := make([]*syntax.Arg, len(ps))
	sawNamed := false
	for k := range e.Args {
		a := &e.Args[k]
		idx := -1
		if a.Name != "" {
			if !named {
				c.errorf(a.Value.At(), "", "%s does not take named arguments", fname)
				continue
			}
			sawNamed = true
			for i, p := range ps {
				if p.name == a.Name {
					idx = i
				}
			}
			if idx < 0 {
				c.errorf(a.Value.At(), "", "%s has no parameter named %s", fname, a.Name)
				c.expr(a.Value, nil)
				continue
			}
		} else {
			if sawNamed {
				c.errorf(a.Value.At(), "", "positional arguments must come before named ones")
			}
			idx = k
			if idx >= len(ps) {
				c.errorf(a.Value.At(), "", "%s takes %d argument(s), but got %d", fname, len(ps), len(e.Args))
				c.expr(a.Value, nil)
				continue
			}
		}
		if vals[idx] != nil {
			c.errorf(a.Value.At(), "", "%s is given twice", ps[idx].name)
		}
		vals[idx] = a
	}
	for i, p := range ps {
		a := vals[i]
		if a == nil {
			c.errorf(e.P, "", "missing argument %s for %s", p.name, fname)
			continue
		}
		c.mutArg(a, p, fname)
		c.inferArg(a.Value, p.t, binds, fmt.Sprintf("argument %s of %s", p.name, fname))
		c.mutExact(a, p, binds, fname)
	}
}

// mutExact requires a mut argument to have exactly the parameter's type.
// A function with fewer effects fits where more are allowed, but through
// mut the callee could put a function with more effects back into the
// caller's variable, where its type would no longer show them.
func (c *checker) mutExact(a *syntax.Arg, p param, binds map[*TypeVar]Type, fname string) {
	if !p.mut || !a.Mut {
		return
	}
	n, ok := a.Value.(*syntax.Name)
	if !ok {
		return
	}
	v, _ := c.lookup(n.Name)
	if v == nil || isInvalid(v.t) {
		return
	}
	want := Subst(p.t, binds)
	if complete(want) && assignable(v.t, want) && !same(v.t, want) {
		c.errorf(a.Value.At(), fmt.Sprintf("declare it with the same type: var %s: %s = ...", n.Name, typeStr(want)),
			"%s can change %s, so it must have exactly the type %s, not %s", fname, n.Name, typeStr(want), typeStr(v.t))
	}
}

// inferArg checks a value against a parameter type that may mention type
// parameters in binds, and records what the value says about them.
func (c *checker) inferArg(e syntax.Expr, pt Type, binds map[*TypeVar]Type, what string) {
	if binds == nil {
		c.argType(e, pt, what)
		return
	}
	t := c.expr(e, Subst(pt, binds))
	unify(pt, t, binds)
	want := Subst(pt, binds)
	if !assignable(t, want) {
		c.errorf(e.At(), conversionHint(t, want), "%s needs %s, not %s", what, typeStr(want), typeStr(t))
	}
}

func (c *checker) mutArg(a *syntax.Arg, p param, fname string) {
	if p.mut && !a.Mut {
		c.errorf(a.Value.At(), fmt.Sprintf("write mut before it, like %s(mut %s), so readers can see it changes", fname, exprName(a.Value)),
			"%s can change its argument %s, so the call must say mut", fname, p.name)
		return
	}
	if !p.mut && a.Mut {
		c.errorf(a.Value.At(), "remove mut", "%s does not change %s, so mut is not allowed here", fname, p.name)
		return
	}
	if !a.Mut {
		return
	}
	n, ok := mutRoot(a.Value)
	if !ok {
		c.errorf(a.Value.At(), "", "only a variable, or a field of one, can be passed as mut")
		return
	}
	v, captured := c.lookup(n.Name)
	if v == nil {
		if c.mod.consts[n.Name] != nil {
			c.errorf(n.P, fmt.Sprintf("copy it into a variable first: var x = %s", n.Name),
				"%s is a constant, so it cannot be passed as mut", n.Name)
		}
		return
	}
	if captured {
		c.errorf(n.P, "", "cannot change %s from inside an anonymous function", n.Name)
	} else if !v.mutable {
		c.errorf(n.P, fmt.Sprintf("declare it with var %s = ...", n.Name), "%s was declared with let, so it cannot be passed as mut", n.Name)
	}
}

// mutRoot returns the variable a mut argument changes. A mut argument is
// a variable or a field path inside one, like st.out. List elements are
// not allowed: another argument could grow the list and move them.
func mutRoot(e syntax.Expr) (*syntax.Name, bool) {
	switch e := e.(type) {
	case *syntax.Name:
		return e, true
	case *syntax.FieldExpr:
		return mutRoot(e.X)
	}
	return nil, false
}

// mutPath is a mut argument as a path of names, like ["st", "out"].
func mutPath(e syntax.Expr) []string {
	switch e := e.(type) {
	case *syntax.Name:
		return []string{e.Name}
	case *syntax.FieldExpr:
		if p := mutPath(e.X); p != nil {
			return append(p, e.Name)
		}
	}
	return nil
}

// mutOverlap reports two mut arguments of one call that reach the same
// value, like f(mut st, mut st.out). The callee would see one change
// through the other, so values would stop acting like values.
func (c *checker) mutOverlap(args []syntax.Arg) {
	var seen [][]string
	for _, a := range args {
		if !a.Mut {
			continue
		}
		p := mutPath(a.Value)
		if p == nil {
			continue
		}
		for _, q := range seen {
			if pathPrefix(p, q) || pathPrefix(q, p) {
				c.errorf(a.Value.At(), "pass each value as mut only once",
					"%s and %s are the same value, or one holds the other, so they cannot both be passed as mut",
					strings.Join(q, "."), strings.Join(p, "."))
				break
			}
		}
		seen = append(seen, p)
	}
}

func pathPrefix(a, b []string) bool {
	if len(a) > len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func exprName(e syntax.Expr) string {
	if p := mutPath(e); p != nil {
		return strings.Join(p, ".")
	}
	return "x"
}

func (c *checker) construct(e *syntax.Call, r *Record, want Type) Type {
	binds := freshBinds(r.Params)
	if w, ok := want.(*Record); ok && w.Base() == r && binds != nil {
		unifyArgs(selfArgs(r.Params), w.Args, binds)
	}
	seen := map[string]bool{}
	positional := false
	for _, a := range e.Args {
		if a.Name == "" {
			if !positional {
				var names []string
				for _, f := range r.Fields() {
					names = append(names, f.Name+": ...")
				}
				c.errorf(a.Value.At(), fmt.Sprintf("write %s(%s)", r.Name, strings.Join(names, ", ")),
					"building a %s needs field names, so readers can see which value goes where", r.Name)
			}
			positional = true
			c.expr(a.Value, nil)
			continue
		}
		if a.Mut {
			c.errorf(a.Value.At(), "", "mut makes no sense when building a record")
		}
		f, ok := r.Field(a.Name)
		if !ok {
			c.errorf(a.Value.At(), "", "%s has no field %s", r.Name, a.Name)
			c.expr(a.Value, nil)
			continue
		}
		if seen[a.Name] {
			c.errorf(a.Value.At(), "", "field %s is set twice", a.Name)
		}
		seen[a.Name] = true
		c.inferArg(a.Value, f.Type, binds, "field "+a.Name)
	}
	for _, f := range r.Fields() {
		if !seen[f.Name] && !positional {
			c.errorf(e.P, "", "missing field %s for %s", f.Name, r.Name)
		}
	}
	if binds == nil {
		return r
	}
	return instRecord(r, c.solved(r.Params, binds, e.P, r.Name))
}

// ---- match ----

func (c *checker) match(e *syntax.Match, want Type) Type {
	xt := c.expr(e.X, nil)
	var result Type
	var pats []syntax.Pattern
	for _, arm := range e.Arms {
		c.push()
		c.pattern(arm.Pat, xt)
		if arm.Guard != nil {
			c.cond(arm.Guard, "a match guard")
		}
		if irrefutable(arm.Pat) && arm.Guard == nil {
			switch xt.(type) {
			case *Enum, *Result:
				if arm.Because == "" {
					c.errorf(arm.Pos, "list the cases, or give a reason: _ because \"why\" => ...",
						"a catch-all arm on %s needs a reason, so a new case cannot slip by unnoticed", typeStr(xt))
				}
			}
		} else if arm.Because != "" {
			c.errorf(arm.Pos, "", "because is only for catch-all arms like _")
		}
		w := want
		if w == nil {
			w = result
		}
		bt := c.expr(arm.Body, w)
		m, ok := merge(result, bt)
		if !ok {
			c.errorf(arm.Body.At(), "", "match arms give different types: %s and %s", typeStr(result), typeStr(bt))
		} else {
			result = m
		}
		c.pop()
		// A guarded arm may not fit, so it covers nothing for sure.
		if arm.Guard == nil {
			pats = append(pats, arm.Pat)
		}
	}
	if !isInvalid(xt) {
		if missing := missingCases(pats, xt); len(missing) > 0 {
			c.errorf(e.P, "add an arm for each missing case",
				"this match does not handle: %s", strings.Join(missing, ", "))
		}
	}
	if result == nil {
		result = tUnit
	}
	return result
}

func irrefutable(p syntax.Pattern) bool {
	switch p := p.(type) {
	case *syntax.WildPat, *syntax.BindPat:
		return true
	case *syntax.TuplePat:
		for _, e := range p.Elems {
			if !irrefutable(e) {
				return false
			}
		}
		return true
	case *syntax.RecordPat:
		for _, f := range p.Fields {
			if !irrefutable(f.Pat) {
				return false
			}
		}
		return true
	}
	return false
}

// patStr writes a let or for pattern for messages, like (a, b).
func patStr(p syntax.Pattern) string {
	switch p := p.(type) {
	case *syntax.BindPat:
		return p.Name
	case *syntax.TuplePat:
		var parts []string
		for _, e := range p.Elems {
			parts = append(parts, patStr(e))
		}
		return "(" + strings.Join(parts, ", ") + ")"
	}
	return "_"
}

// bindPattern takes a value apart for let or for. Only names, _ and
// tuples are allowed, since there is no other case to fall back to.
func (c *checker) bindPattern(p syntax.Pattern, t Type, mutable bool, what string) {
	switch p := p.(type) {
	case *syntax.WildPat:
	case *syntax.BindPat:
		c.define(p.Name, t, mutable, p.P)
	case *syntax.TuplePat:
		tt, ok := t.(*Tuple)
		if !ok || len(tt.Elems) != len(p.Elems) {
			if !isInvalid(t) {
				c.errorf(p.P, "", "this pattern takes apart a tuple of %d items, but the value is %s", len(p.Elems), typeStr(t))
			}
			for _, e := range p.Elems {
				c.bindPattern(e, tInvalid, mutable, what)
			}
			return
		}
		for i, e := range p.Elems {
			c.bindPattern(e, tt.Elems[i], mutable, what)
		}
	default:
		c.errorf(p.At(), "use match to look at cases", "%s can only take apart tuples, not match other patterns", what)
	}
}

// pattern checks p against type t and defines the names it binds.
func (c *checker) pattern(p syntax.Pattern, t Type) {
	switch p := p.(type) {
	case *syntax.WildPat:
	case *syntax.BindPat:
		c.define(p.Name, t, false, p.P)
	case *syntax.LitPat:
		lt := c.expr(p.Lit, t)
		if !assignable(lt, t) {
			c.errorf(p.P, "", "this pattern is %s but the value is %s", typeStr(lt), typeStr(t))
		}
	case *syntax.TuplePat:
		tt, ok := t.(*Tuple)
		if !ok || len(tt.Elems) != len(p.Elems) {
			if !isInvalid(t) {
				c.errorf(p.P, "", "this pattern takes apart a tuple of %d items, but the value is %s", len(p.Elems), typeStr(t))
			}
			return
		}
		for i, e := range p.Elems {
			c.pattern(e, tt.Elems[i])
		}
	case *syntax.RecordPat:
		r, ok := t.(*Record)
		if !ok || r.Name != p.Name {
			if !isInvalid(t) {
				c.errorf(p.P, "", "this pattern looks inside a %s, but the value is %s", p.Name, typeStr(t))
			}
			return
		}
		seen := map[string]bool{}
		for _, fp := range p.Fields {
			f, ok := r.Field(fp.Name)
			if !ok {
				c.errorf(fp.Pos, "", "%s has no field %s", r.Name, fp.Name)
				continue
			}
			if seen[fp.Name] {
				c.errorf(fp.Pos, "", "field %s is named twice", fp.Name)
				continue
			}
			seen[fp.Name] = true
			c.pattern(fp.Pat, f.Type)
		}
	case *syntax.VariantPat:
		var payload []Type
		switch tt := t.(type) {
		case *Result:
			switch p.Name {
			case "ok":
				payload = []Type{tt.Ok}
			case "err":
				payload = []Type{tt.Err}
			default:
				c.errorf(p.P, "", "a result is matched with ok(...) or err(...), not %s", p.Name)
				return
			}
			if len(p.Args) == 0 {
				p.Args = []syntax.Pattern{&syntax.WildPat{}}
			}
		case *Enum:
			if p.Name == "ok" || p.Name == "err" {
				c.errorf(p.P, "", "%s is an enum, not a result", tt.Name)
				return
			}
			if p.Enum != "" && p.Enum != tt.Name {
				c.errorf(p.P, "", "this matches a %s but the value is a %s", p.Enum, tt.Name)
				return
			}
			v, ok := tt.Variant(p.Name)
			if !ok {
				c.errorf(p.P, "", "%s has no variant %s", tt.Name, p.Name)
				return
			}
			payload = v.Payload
		case invalid:
			return
		default:
			c.errorf(p.P, "", "cannot match %s against %s", p.Name, typeStr(t))
			return
		}
		if len(p.Args) != len(payload) {
			c.errorf(p.P, "", "%s holds %d value(s), but the pattern has %d", p.Name, len(payload), len(p.Args))
			return
		}
		for i, a := range p.Args {
			c.pattern(a, payload[i])
		}
	}
}

// missingCases lists cases of t that pats do not cover, one per missing
// top-level case, like Rect(_, _) or Some(false).
func missingCases(pats []syntax.Pattern, t Type) []string {
	rows := make([][]syntax.Pattern, len(pats))
	for i, p := range pats {
		rows[i] = []syntax.Pattern{p}
	}
	ctors := constructors(t)
	if ctors == nil {
		if w := uncovered(rows, []Type{t}); w != nil {
			if b, ok := t.(*Basic); ok {
				return []string{"_ (other " + b.Name + " values)"}
			}
			return []string{"_"}
		}
		return nil
	}
	var missing []string
	for _, k := range ctors {
		if w := uncovered(specialize(rows, k), k.payload); w != nil {
			missing = append(missing, k.show(w))
		}
	}
	return missing
}

// ctor is one way to build a value: an enum variant, ok or err, true or
// false, or the single shape of a tuple.
type ctor struct {
	name    string
	payload []Type
	matches func(p syntax.Pattern) ([]syntax.Pattern, bool)
	show    func(args []string) string
}

// constructors lists the ctors of t, or nil when t has too many values to
// list, like Int or Str.
func constructors(t Type) []ctor {
	variant := func(name string, payload []Type) ctor {
		return ctor{name: name, payload: payload,
			matches: func(p syntax.Pattern) ([]syntax.Pattern, bool) {
				vp, ok := p.(*syntax.VariantPat)
				if !ok || vp.Name != name || len(vp.Args) != len(payload) {
					return nil, false
				}
				return vp.Args, true
			},
			show: func(args []string) string {
				if len(args) == 0 {
					return name
				}
				return name + "(" + strings.Join(args, ", ") + ")"
			}}
	}
	switch tt := t.(type) {
	case *Enum:
		var out []ctor
		for _, v := range tt.Variants() {
			out = append(out, variant(v.Name, v.Payload))
		}
		return out
	case *Result:
		return []ctor{variant("ok", []Type{tt.Ok}), variant("err", []Type{tt.Err})}
	case *Tuple:
		n := len(tt.Elems)
		return []ctor{{name: "tuple", payload: tt.Elems,
			matches: func(p syntax.Pattern) ([]syntax.Pattern, bool) {
				tp, ok := p.(*syntax.TuplePat)
				if !ok || len(tp.Elems) != n {
					return nil, false
				}
				return tp.Elems, true
			},
			show: func(args []string) string { return "(" + strings.Join(args, ", ") + ")" }}}
	case *Record:
		fields := tt.Fields()
		var payload []Type
		for _, f := range fields {
			payload = append(payload, f.Type)
		}
		return []ctor{{name: tt.Name, payload: payload,
			matches: func(p syntax.Pattern) ([]syntax.Pattern, bool) {
				rp, ok := p.(*syntax.RecordPat)
				if !ok || rp.Name != tt.Name {
					return nil, false
				}
				args := make([]syntax.Pattern, len(fields))
				for i, f := range fields {
					args[i] = &syntax.WildPat{}
					for _, fp := range rp.Fields {
						if fp.Name == f.Name {
							args[i] = fp.Pat
						}
					}
				}
				return args, true
			},
			show: func(args []string) string {
				var parts []string
				for i, a := range args {
					if a != "_" {
						parts = append(parts, fields[i].Name+": "+a)
					}
				}
				if len(parts) == 0 {
					return "_"
				}
				return tt.Name + "(" + strings.Join(parts, ", ") + ")"
			}}}
	case *Basic:
		if tt.Name != "Bool" {
			return nil
		}
		boolean := func(v bool) ctor {
			return ctor{name: fmt.Sprint(v),
				matches: func(p syntax.Pattern) ([]syntax.Pattern, bool) {
					lp, ok := p.(*syntax.LitPat)
					if !ok {
						return nil, false
					}
					b, ok := lp.Lit.(*syntax.BoolLit)
					return nil, ok && b.Value == v
				},
				show: func([]string) string { return fmt.Sprint(v) }}
		}
		return []ctor{boolean(true), boolean(false)}
	}
	return nil
}

// specialize keeps the rows whose first pattern can match k, replacing
// that pattern by the patterns for k's payload.
func specialize(rows [][]syntax.Pattern, k ctor) [][]syntax.Pattern {
	var out [][]syntax.Pattern
	for _, r := range rows {
		head, rest := r[0], r[1:]
		var args []syntax.Pattern
		if irrefutable(head) {
			args = make([]syntax.Pattern, len(k.payload))
			for i := range args {
				args[i] = &syntax.WildPat{}
			}
		} else if a, ok := k.matches(head); ok {
			args = a
		} else {
			continue
		}
		out = append(out, append(append([]syntax.Pattern{}, args...), rest...))
	}
	return out
}

// uncovered returns one list of values, one per column of types, that no
// row matches, written as patterns. It returns nil when the rows cover
// every value.
func uncovered(rows [][]syntax.Pattern, types []Type) []string {
	if len(types) == 0 {
		if len(rows) > 0 {
			return nil
		}
		return []string{}
	}
	if len(rows) == 0 {
		w := make([]string, len(types))
		for i := range w {
			w[i] = "_"
		}
		return w
	}
	// Split by case only when some row looks inside this column. This also
	// stops the walk on recursive types like Tree[T].
	split := false
	for _, r := range rows {
		if !irrefutable(r[0]) {
			split = true
		}
	}
	var ctors []ctor
	if split {
		ctors = constructors(types[0])
	}
	if ctors == nil {
		var rest [][]syntax.Pattern
		for _, r := range rows {
			if irrefutable(r[0]) {
				rest = append(rest, r[1:])
			}
		}
		if w := uncovered(rest, types[1:]); w != nil {
			return append([]string{"_"}, w...)
		}
		return nil
	}
	for _, k := range ctors {
		ts := append(append([]Type{}, k.payload...), types[1:]...)
		if w := uncovered(specialize(rows, k), ts); w != nil {
			n := len(k.payload)
			return append([]string{k.show(w[:n])}, w[n:]...)
		}
	}
	return nil
}

// ---- built-in functions ----

// hostOf returns the host of a literal URL, or "*" when it is not known
// until the program runs.
// The host is known when it sits in the fixed text before any
// {interpolation}, as in "https://api.example.com/items/{id}".
func hostOf(e syntax.Expr) string {
	s, ok := e.(*syntax.StrLit)
	if !ok {
		return "*"
	}
	var prefix strings.Builder
	complete := true
	for _, p := range s.Parts {
		if p.IsExpr {
			complete = false
			break
		}
		prefix.WriteString(p.Text)
	}
	text := prefix.String()
	if !complete {
		// The host must be followed by a / before the first {expression}.
		scheme := strings.Index(text, "://")
		if scheme < 0 || !strings.Contains(text[scheme+3:], "/") {
			return "*"
		}
	}
	// A host written with % escapes is not worth decoding.
	if i := strings.Index(text, "//"); i >= 0 {
		auth := text[i+2:]
		if j := strings.IndexAny(auth, "/?#"); j >= 0 {
			auth = auth[:j]
		}
		if strings.Contains(auth, "%") {
			return "*"
		}
	}
	if u, err := url.Parse(text); err == nil && u.Host != "" {
		return u.Hostname()
	}
	return "*"
}

func literal(e syntax.Expr) (string, bool) {
	s, ok := e.(*syntax.StrLit)
	if !ok || len(s.Exprs) > 0 {
		return "", false
	}
	var sb strings.Builder
	for _, p := range s.Parts {
		sb.WriteString(p.Text)
	}
	return sb.String(), true
}

func literalOr(e syntax.Expr) string {
	if s, ok := literal(e); ok {
		return s
	}
	return "*"
}
