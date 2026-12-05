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

// Record is a user-defined record type.
type Record struct {
	Name   string
	Fields []RecField
	Decl   *syntax.TypeDecl
	Module string
}

// RecField is one field of a record.
type RecField struct {
	Name string
	Type Type
}

func (r *Record) String() string { return r.Name }

// Field returns the field with the given name.
func (r *Record) Field(name string) (RecField, bool) {
	for _, f := range r.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return RecField{}, false
}

// Enum is a user-defined enum.
type Enum struct {
	Name     string
	Variants []EnumVariant
	Decl     *syntax.EnumDecl
	Module   string
}

// EnumVariant is one variant of an enum.
type EnumVariant struct {
	Name    string
	Payload []Type
}

func (e *Enum) String() string { return e.Name }

// Variant returns the variant with the given name.
func (e *Enum) Variant(name string) (EnumVariant, bool) {
	for _, v := range e.Variants {
		if v.Name == name {
			return v, true
		}
	}
	return EnumVariant{}, false
}

// Result is "T or E". A nil side is not known yet.
type Result struct{ Ok, Err Type }

func (r *Result) String() string { return typeStr(r.Ok) + " or " + typeStr(r.Err) }

// Fn is a function type.
type Fn struct {
	Params []Type
	Muts   []bool
	Ret    Type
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
	return "Fn(" + strings.Join(ps, ", ") + ") -> " + typeStr(f.Ret)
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
	case *Result:
		return complete(t.Ok) && complete(t.Err)
	case *Fn:
		for _, p := range t.Params {
			if !complete(p) {
				return false
			}
		}
		return complete(t.Ret)
	}
	return true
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
	case *Result:
		b, ok := b.(*Result)
		return ok && same(a.Ok, b.Ok) && same(a.Err, b.Err)
	case *Fn:
		b, ok := b.(*Fn)
		if !ok || len(a.Params) != len(b.Params) || !same(a.Ret, b.Ret) {
			return false
		}
		for i := range a.Params {
			if !same(a.Params[i], b.Params[i]) {
				return false
			}
		}
		return true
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
	case *Result:
		d, ok := dst.(*Result)
		return ok && assignable(s.Ok, d.Ok) && assignable(s.Err, d.Err)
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
	}
	return a, same(a, b)
}

// Map is Map[K, V].
type Map struct{ Key, Val Type }

func (m *Map) String() string { return "Map[" + typeStr(m.Key) + ", " + typeStr(m.Val) + "]" }

// ReprName is the name used when printing a value of the enum.
func (e *Enum) ReprName() string { return e.Name }
