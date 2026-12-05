// Package check loads Glass programs and checks their types, effects and
// mutation rules.
package check

import (
	"strings"

	"github.com/juanrgon/glass/internal/syntax"
)

// Type is a Glass type.
type Type interface{ String() string }

// Basic is Int, Dec, Str, Bool, () or Range. Int and Dec may carry a unit.
type Basic struct {
	Name string
	Unit string
}

func (b *Basic) String() string {
	if b.Unit != "" {
		return b.Name + "[" + b.Unit + "]"
	}
	return b.Name
}

// List is List[T]. A nil Elem means the element type is not known yet,
// as in an empty list literal.
type List struct{ Elem Type }

func (l *List) String() string { return "List[" + typeStr(l.Elem) + "]" }

// TypeVar is a type parameter, like T in fn first[T](xs: List[T]) -> T.
// Inside the generic declaration it stands for a type the caller picks.
type TypeVar struct {
	Name string
	id   int
}

func (v *TypeVar) String() string { return v.Name }

// Record is a user-defined record type.
//
// A generic record like Pair[A, B] is declared once, with Params, and
// each use like Pair[Int, Str] is an instance whose Origin is the
// declaration and whose Args are the type arguments. An argument is nil
// when it is not known yet.
type Record struct {
	Name   string
	Decl   *syntax.TypeDecl
	Module string
	Params []*TypeVar
	Origin *Record
	Args   []Type

	fields []RecField
	filled bool
}

// RecField is one field of a record.
type RecField struct {
	Name string
	Type Type
}

func (r *Record) String() string { return r.Name + argsStr(r.Args) }

// Base returns the declaration a record comes from.
func (r *Record) Base() *Record {
	if r.Origin != nil {
		return r.Origin
	}
	return r
}

// Fields returns the record's fields, with type arguments filled in.
func (r *Record) Fields() []RecField {
	if r.Origin == nil || r.filled {
		return r.fields
	}
	m := bindings(r.Origin.Params, r.Args)
	var fs []RecField
	for _, f := range r.Origin.fields {
		fs = append(fs, RecField{Name: f.Name, Type: Subst(f.Type, m)})
	}
	if r.Origin.filled {
		r.fields, r.filled = fs, true
	}
	return fs
}

// Field returns the field with the given name.
func (r *Record) Field(name string) (RecField, bool) {
	for _, f := range r.Fields() {
		if f.Name == name {
			return f, true
		}
	}
	return RecField{}, false
}

// Enum is a user-defined enum. Generic enums work like generic records.
type Enum struct {
	Name   string
	Decl   *syntax.EnumDecl
	Module string
	Params []*TypeVar
	Origin *Enum
	Args   []Type

	variants []EnumVariant
	filled   bool
}

// EnumVariant is one variant of an enum.
type EnumVariant struct {
	Name    string
	Payload []Type
}

func (e *Enum) String() string { return e.Name + argsStr(e.Args) }

// Base returns the declaration an enum comes from.
func (e *Enum) Base() *Enum {
	if e.Origin != nil {
		return e.Origin
	}
	return e
}

// Variants returns the enum's variants, with type arguments filled in.
func (e *Enum) Variants() []EnumVariant {
	if e.Origin == nil || e.filled {
		return e.variants
	}
	m := bindings(e.Origin.Params, e.Args)
	var vs []EnumVariant
	for _, v := range e.Origin.variants {
		nv := EnumVariant{Name: v.Name}
		for _, p := range v.Payload {
			nv.Payload = append(nv.Payload, Subst(p, m))
		}
		vs = append(vs, nv)
	}
	if e.Origin.filled {
		e.variants, e.filled = vs, true
	}
	return vs
}

// Variant returns the variant with the given name.
func (e *Enum) Variant(name string) (EnumVariant, bool) {
	for _, v := range e.Variants() {
		if v.Name == name {
			return v, true
		}
	}
	return EnumVariant{}, false
}

// Generic reports whether a declaration has type parameters.
func (r *Record) Generic() bool { return len(r.Base().Params) > 0 }

// Generic reports whether a declaration has type parameters.
func (e *Enum) Generic() bool { return len(e.Base().Params) > 0 }

func argsStr(args []Type) string {
	if len(args) == 0 {
		return ""
	}
	var parts []string
	for _, a := range args {
		parts = append(parts, typeStr(a))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func bindings(params []*TypeVar, args []Type) map[*TypeVar]Type {
	m := map[*TypeVar]Type{}
	for i, p := range params {
		if i < len(args) {
			m[p] = args[i]
		}
	}
	return m
}

func instRecord(base *Record, args []Type) *Record {
	return &Record{Name: base.Name, Decl: base.Decl, Module: base.Module, Origin: base, Args: args}
}

func instEnum(base *Enum, args []Type) *Enum {
	return &Enum{Name: base.Name, Decl: base.Decl, Module: base.Module, Origin: base, Args: args}
}

// selfArgs returns a declaration's own parameters as type arguments, for
// uses like Pair[A, B] inside the declaration of Pair.
func selfArgs(params []*TypeVar) []Type {
	args := make([]Type, len(params))
	for i, p := range params {
		args[i] = p
	}
	return args
}

// Subst replaces type parameters in t using m. A parameter that maps to
// nil becomes unknown; one missing from m stays as it is.
func Subst(t Type, m map[*TypeVar]Type) Type {
	if len(m) == 0 {
		return t
	}
	switch t := t.(type) {
	case *TypeVar:
		if r, ok := m[t]; ok {
			return r
		}
		return t
	case *List:
		return &List{Elem: Subst(t.Elem, m)}
	case *Map:
		return &Map{Key: Subst(t.Key, m), Val: Subst(t.Val, m)}
	case *Tuple:
		return &Tuple{Elems: substAll(t.Elems, m)}
	case *Result:
		return &Result{Ok: Subst(t.Ok, m), Err: Subst(t.Err, m)}
	case *Fn:
		f := &Fn{Muts: t.Muts, Ret: Subst(t.Ret, m), Uses: t.Uses}
		for _, p := range t.Params {
			f.Params = append(f.Params, Subst(p, m))
		}
		return f
	case *Record:
		if t.Origin == nil {
			return t
		}
		return instRecord(t.Origin, substAll(t.Args, m))
	case *Enum:
		if t.Origin == nil {
			return t
		}
		return instEnum(t.Origin, substAll(t.Args, m))
	}
	return t
}

func substAll(ts []Type, m map[*TypeVar]Type) []Type {
	out := make([]Type, len(ts))
	for i, t := range ts {
		out[i] = Subst(t, m)
	}
	return out
}

// unify matches a type that has parameters (pat) against a known type,
// recording what each parameter in binds must be. It never reports
// errors; the caller checks the filled-in type afterwards.
func unify(pat, actual Type, binds map[*TypeVar]Type) {
	if actual == nil || isInvalid(actual) || isNever(actual) {
		return
	}
	switch p := pat.(type) {
	case *TypeVar:
		if _, mine := binds[p]; !mine {
			return
		}
		if m, ok := merge(binds[p], actual); ok {
			binds[p] = m
		}
	case *List:
		if a, ok := actual.(*List); ok {
			unify(p.Elem, a.Elem, binds)
		}
	case *Map:
		if a, ok := actual.(*Map); ok {
			unify(p.Key, a.Key, binds)
			unify(p.Val, a.Val, binds)
		}
	case *Tuple:
		if a, ok := actual.(*Tuple); ok && len(a.Elems) == len(p.Elems) {
			unifyArgs(p.Elems, a.Elems, binds)
		}
	case *Result:
		if a, ok := actual.(*Result); ok {
			unify(p.Ok, a.Ok, binds)
			unify(p.Err, a.Err, binds)
		}
	case *Fn:
		if a, ok := actual.(*Fn); ok && len(a.Params) == len(p.Params) {
			for i := range p.Params {
				unify(p.Params[i], a.Params[i], binds)
			}
			unify(p.Ret, a.Ret, binds)
		}
	case *Record:
		if a, ok := actual.(*Record); ok && a.Base() == p.Base() {
			unifyArgs(p.Args, a.Args, binds)
		}
	case *Enum:
		if a, ok := actual.(*Enum); ok && a.Base() == p.Base() {
			unifyArgs(p.Args, a.Args, binds)
		}
	}
}

func unifyArgs(pats, actual []Type, binds map[*TypeVar]Type) {
	for i := range pats {
		if i < len(actual) {
			unify(pats[i], actual[i], binds)
		}
	}
}

// hasFn reports whether a type holds a function anywhere.
func hasFn(t Type) bool {
	switch t := t.(type) {
	case *Fn:
		return true
	case *List:
		return hasFn(t.Elem)
	case *Map:
		return hasFn(t.Key) || hasFn(t.Val)
	case *Tuple:
		return anyFn(t.Elems)
	case *Result:
		return hasFn(t.Ok) || hasFn(t.Err)
	case *Record:
		return anyFn(t.Args)
	case *Enum:
		return anyFn(t.Args)
	}
	return false
}

// holdsFn reports whether a value of t can hold a function anywhere
// inside it, including in record fields and enum payloads. Such values
// cannot be compared, so they cannot be map keys or type arguments.
func holdsFn(t Type) bool { return holdsFnSeen(t, map[string]bool{}) }

func holdsFnSeen(t Type, seen map[string]bool) bool {
	switch t := t.(type) {
	case *Fn:
		return true
	case *List:
		return holdsFnSeen(t.Elem, seen)
	case *Map:
		return holdsFnSeen(t.Key, seen) || holdsFnSeen(t.Val, seen)
	case *Tuple:
		for _, e := range t.Elems {
			if holdsFnSeen(e, seen) {
				return true
			}
		}
	case *Result:
		return holdsFnSeen(t.Ok, seen) || holdsFnSeen(t.Err, seen)
	case *Record:
		k := typeStr(t)
		if seen[k] {
			return false
		}
		seen[k] = true
		for _, f := range t.Fields() {
			if holdsFnSeen(f.Type, seen) {
				return true
			}
		}
	case *Enum:
		k := typeStr(t)
		if seen[k] {
			return false
		}
		seen[k] = true
		for _, v := range t.Variants() {
			for _, p := range v.Payload {
				if holdsFnSeen(p, seen) {
					return true
				}
			}
		}
	}
	return false
}

func anyFn(ts []Type) bool {
	for _, t := range ts {
		if hasFn(t) {
			return true
		}
	}
	return false
}

// Result is "T or E". A nil side is not known yet.
type Result struct{ Ok, Err Type }

func (r *Result) String() string { return typeStr(r.Ok) + " or " + typeStr(r.Err) }

// Fn is a function type.
type Fn struct {
	Params []Type
	Muts   []bool
	Ret    Type
	Uses   []syntax.Effect // what calling it may touch
}

func (f *Fn) String() string {
	var ps []string
	for i, p := range f.Params {
		s := typeStr(p)
		if f.Muts != nil && f.Muts[i] {
			s = "mut " + s
		}
		ps = append(ps, s)
	}
	s := "Fn(" + strings.Join(ps, ", ") + ") -> " + typeStr(f.Ret)
	if len(f.Uses) > 0 {
		s += " uses " + effectsStr(f.Uses)
	}
	return s
}

func effectsStr(es []syntax.Effect) string {
	var parts []string
	for _, e := range es {
		parts = append(parts, e.String())
	}
	return strings.Join(parts, ", ")
}

// effectsWithin reports whether every effect in src is allowed by dst. A
// function that touches less fits where more is allowed.
func effectsWithin(src, dst []syntax.Effect) bool {
	for _, s := range src {
		ok := false
		for _, d := range dst {
			if covers(d, s) {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// never is the type of code that does not finish, like return.
type never struct{}

func (never) String() string { return "Never" }

// invalid is the type of an expression that already had an error. It is
// accepted everywhere so one mistake does not cause many messages.
type invalid struct{}

func (invalid) String() string { return "<invalid>" }

var (
	tInt     = &Basic{Name: "Int"}
	tDec     = &Basic{Name: "Dec"}
	tStr     = &Basic{Name: "Str"}
	tBool    = &Basic{Name: "Bool"}
	tUnit    = &Basic{Name: "()"}
	tRange   = &Basic{Name: "Range"}
	tNever   = never{}
	tInvalid = invalid{}
)

func typeStr(t Type) string {
	if t == nil {
		return "?"
	}
	return t.String()
}

func isInvalid(t Type) bool { _, ok := t.(invalid); return ok }
func isNever(t Type) bool   { _, ok := t.(never); return ok }

func isBasic(t Type, name string) bool {
	b, ok := t.(*Basic)
	return ok && b.Name == name
}

func isNum(t Type) bool { return isBasic(t, "Int") || isBasic(t, "Dec") }

// complete reports whether t has no unknown parts.
func complete(t Type) bool {
	switch t := t.(type) {
	case nil:
		return false
	case *List:
		return complete(t.Elem)
	case *Map:
		return complete(t.Key) && complete(t.Val)
	case *Tuple:
		return allComplete(t.Elems)
	case *Result:
		return complete(t.Ok) && complete(t.Err)
	case *Fn:
		return allComplete(t.Params) && complete(t.Ret)
	case *Record:
		return allComplete(t.Args)
	case *Enum:
		return allComplete(t.Args)
	}
	return true
}

func allComplete(ts []Type) bool {
	for _, t := range ts {
		if !complete(t) {
			return false
		}
	}
	return true
}

func allSame(a, b []Type) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !same(a[i], b[i]) {
			return false
		}
	}
	return true
}

func allAssignable(src, dst []Type) bool {
	if len(src) != len(dst) {
		return false
	}
	for i := range src {
		if !assignable(src[i], dst[i]) {
			return false
		}
	}
	return true
}

func mergeAll(a, b []Type) ([]Type, bool) {
	if len(a) != len(b) {
		return nil, false
	}
	out := make([]Type, len(a))
	for i := range a {
		m, ok := merge(a[i], b[i])
		if !ok {
			return nil, false
		}
		out[i] = m
	}
	return out, true
}

// same reports whether two types are identical.
func same(a, b Type) bool {
	switch a := a.(type) {
	case *Basic:
		b, ok := b.(*Basic)
		return ok && a.Name == b.Name && a.Unit == b.Unit
	case *List:
		b, ok := b.(*List)
		return ok && same(a.Elem, b.Elem)
	case *Map:
		b, ok := b.(*Map)
		return ok && same(a.Key, b.Key) && same(a.Val, b.Val)
	case *Tuple:
		b, ok := b.(*Tuple)
		return ok && allSame(a.Elems, b.Elems)
	case *Result:
		b, ok := b.(*Result)
		return ok && same(a.Ok, b.Ok) && same(a.Err, b.Err)
	case *Fn:
		b, ok := b.(*Fn)
		return ok && same(a.Ret, b.Ret) && allSame(a.Params, b.Params) &&
			effectsWithin(a.Uses, b.Uses) && effectsWithin(b.Uses, a.Uses)
	case *Record:
		b, ok := b.(*Record)
		return ok && a.Base() == b.Base() && allSame(a.Args, b.Args)
	case *Enum:
		b, ok := b.(*Enum)
		return ok && a.Base() == b.Base() && allSame(a.Args, b.Args)
	case nil:
		return b == nil
	}
	return a == b
}

// assignable reports whether a value of type src can be used where dst is
// expected. Unknown parts of src (like the element of []) fit anything.
func assignable(src, dst Type) bool {
	if src == nil || isInvalid(src) || isInvalid(dst) || isNever(src) {
		return true
	}
	switch s := src.(type) {
	case *List:
		d, ok := dst.(*List)
		return ok && assignable(s.Elem, d.Elem)
	case *Map:
		d, ok := dst.(*Map)
		return ok && assignable(s.Key, d.Key) && assignable(s.Val, d.Val)
	case *Tuple:
		d, ok := dst.(*Tuple)
		return ok && allAssignable(s.Elems, d.Elems)
	case *Result:
		d, ok := dst.(*Result)
		return ok && assignable(s.Ok, d.Ok) && assignable(s.Err, d.Err)
	case *Record:
		d, ok := dst.(*Record)
		return ok && s.Base() == d.Base() && allAssignable(s.Args, d.Args)
	case *Enum:
		d, ok := dst.(*Enum)
		return ok && s.Base() == d.Base() && allAssignable(s.Args, d.Args)
	case *Fn:
		d, ok := dst.(*Fn)
		return ok && same(s.Ret, d.Ret) && allSame(s.Params, d.Params) && effectsWithin(s.Uses, d.Uses)
	}
	return same(src, dst)
}

// merge combines two types that should be the same, filling unknown parts.
func merge(a, b Type) (Type, bool) {
	if a == nil || isNever(a) || isInvalid(a) {
		return b, true
	}
	if b == nil || isNever(b) || isInvalid(b) {
		return a, true
	}
	switch at := a.(type) {
	case *List:
		bt, ok := b.(*List)
		if !ok {
			return nil, false
		}
		e, ok := merge(at.Elem, bt.Elem)
		return &List{Elem: e}, ok
	case *Result:
		bt, ok := b.(*Result)
		if !ok {
			return nil, false
		}
		o, ok1 := merge(at.Ok, bt.Ok)
		e, ok2 := merge(at.Err, bt.Err)
		return &Result{Ok: o, Err: e}, ok1 && ok2
	case *Map:
		bt, ok := b.(*Map)
		if !ok {
			return nil, false
		}
		k, ok1 := merge(at.Key, bt.Key)
		v, ok2 := merge(at.Val, bt.Val)
		return &Map{Key: k, Val: v}, ok1 && ok2
	case *Tuple:
		bt, ok := b.(*Tuple)
		if !ok {
			return nil, false
		}
		es, ok := mergeAll(at.Elems, bt.Elems)
		if !ok {
			return nil, false
		}
		return &Tuple{Elems: es}, true
	case *Fn:
		// Two functions of the same shape merge into one that may use the
		// effects of either.
		bt, ok := b.(*Fn)
		if !ok || !same(at.Ret, bt.Ret) || !allSame(at.Params, bt.Params) {
			return a, same(a, b)
		}
		uses := append([]syntax.Effect{}, at.Uses...)
		for _, e := range bt.Uses {
			if !effectsWithin([]syntax.Effect{e}, uses) {
				uses = append(uses, e)
			}
		}
		return &Fn{Params: at.Params, Muts: at.Muts, Ret: at.Ret, Uses: uses}, true
	case *Record:
		bt, ok := b.(*Record)
		if !ok || at.Base() != bt.Base() || at.Origin == nil {
			return a, same(a, b)
		}
		args, ok := mergeAll(at.Args, bt.Args)
		if !ok {
			return nil, false
		}
		return instRecord(at.Origin, args), true
	case *Enum:
		bt, ok := b.(*Enum)
		if !ok || at.Base() != bt.Base() || at.Origin == nil {
			return a, same(a, b)
		}
		args, ok := mergeAll(at.Args, bt.Args)
		if !ok {
			return nil, false
		}
		return instEnum(at.Origin, args), true
	}
	return a, same(a, b)
}

// Tuple is (A, B, ...), with at least two items.
type Tuple struct{ Elems []Type }

func (t *Tuple) String() string {
	var parts []string
	for _, e := range t.Elems {
		parts = append(parts, typeStr(e))
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// Map is Map[K, V].
type Map struct{ Key, Val Type }

func (m *Map) String() string { return "Map[" + typeStr(m.Key) + ", " + typeStr(m.Val) + "]" }

// ReprName is the name used when printing a value of the enum.
func (e *Enum) ReprName() string { return e.Name }
