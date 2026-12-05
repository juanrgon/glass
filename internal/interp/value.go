// Package interp runs checked Glass programs.
package interp

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/syntax"
)

// Value is a runtime value. Values never change once made; mutation
// builds a new value and stores it in the variable.
type Value interface{}

// Int is a whole number with an optional unit.
type Int struct {
	N    int64
	Unit string
}

// Dec is an exact decimal with an optional unit.
type Dec struct {
	R    *big.Rat
	Unit string
}

// Str is text.
type Str string

// Bool is true or false.
type Bool bool

// UnitV is the empty value ().
type UnitV struct{}

// List is an immutable list. claimed records that one push has already
// reused the spare capacity after Items, so a second push must copy.
type List struct {
	Items   []Value
	claimed bool
}

// Record is a value of a record type.
type Record struct {
	Type   string
	Names  []string
	Fields []Value
}

// Get returns a field by name.
func (r *Record) Get(name string) Value {
	for i, n := range r.Names {
		if n == name {
			return r.Fields[i]
		}
	}
	return nil
}

// EnumV is a value of an enum type.
type EnumV struct {
	Enum    string
	Variant string
	Args    []Value
}

// Result is ok(v) or err(v).
type Result struct {
	Ok bool
	V  Value
}

// Range is lo..hi, not including hi.
type Range struct{ Lo, Hi int64 }

// Callable is a function value.
type Callable interface{ callable() }

// Closure is an anonymous function.
type Closure struct {
	Params []string
	Body   *syntax.Block
	Env    *env
	Mod    *check.Module
}

// FnRef refers to a named function.
type FnRef struct {
	Info *check.FnInfo
}

// Ctor builds an enum variant that holds values.
type Ctor struct {
	Enum    string
	Variant string
	N       int
}

func (*Closure) callable() {}
func (*FnRef) callable()   {}
func (*Ctor) callable()    {}

// Show formats a value the way Glass prints it. Top-level text is shown
// without quotes.
func Show(v Value) string {
	if s, ok := v.(Str); ok {
		return string(s)
	}
	return Repr(v)
}

// Repr formats a value as Glass source would write it.
func Repr(v Value) string {
	switch v := v.(type) {
	case Int:
		return strconv.FormatInt(v.N, 10) + v.Unit
	case Dec:
		return DecString(v.R) + v.Unit
	case Str:
		return strconv.Quote(string(v))
	case Bool:
		if v {
			return "true"
		}
		return "false"
	case UnitV:
		return "()"
	case *List:
		var parts []string
		for _, x := range v.Items {
			parts = append(parts, Repr(x))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *Record:
		var parts []string
		for i, n := range v.Names {
			parts = append(parts, n+": "+Repr(v.Fields[i]))
		}
		return v.Type + "(" + strings.Join(parts, ", ") + ")"
	case *EnumV:
		s := v.Enum + "." + v.Variant
		if len(v.Args) > 0 {
			var parts []string
			for _, a := range v.Args {
				parts = append(parts, Repr(a))
			}
			s += "(" + strings.Join(parts, ", ") + ")"
		}
		return s
	case *Result:
		if v.Ok {
			if _, isUnit := v.V.(UnitV); isUnit {
				return "ok()"
			}
			return "ok(" + Repr(v.V) + ")"
		}
		return "err(" + Repr(v.V) + ")"
	case Range:
		return fmt.Sprintf("%d..%d", v.Lo, v.Hi)
	case Callable:
		return "<fn>"
	}
	return fmt.Sprintf("<%T>", v)
}

// DecString prints an exact decimal. Values like 1/3 that never end are
// cut after 20 digits and marked with "...".
func DecString(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	// Find the number of digits needed, if the decimal ends.
	d := new(big.Int).Set(r.Denom())
	two, five, ten := big.NewInt(2), big.NewInt(5), big.NewInt(10)
	zero := new(big.Int)
	mod := new(big.Int)
	digits := 0
	for {
		if d.Cmp(big.NewInt(1)) == 0 {
			break
		}
		if mod.Mod(d, ten).Cmp(zero) == 0 {
			d.Div(d, ten)
		} else if mod.Mod(d, two).Cmp(zero) == 0 {
			d.Div(d, two)
		} else if mod.Mod(d, five).Cmp(zero) == 0 {
			d.Div(d, five)
		} else {
			digits = -1
			break
		}
		digits++
	}
	if digits >= 0 {
		s := r.FloatString(digits)
		if strings.Contains(s, ".") {
			s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		}
		return s
	}
	return strings.TrimRight(r.FloatString(20), "0") + "..."
}

// Equal reports whether two values are the same.
func Equal(a, b Value) bool {
	switch a := a.(type) {
	case Int:
		b, ok := b.(Int)
		return ok && a.N == b.N && a.Unit == b.Unit
	case Dec:
		b, ok := b.(Dec)
		return ok && a.R.Cmp(b.R) == 0 && a.Unit == b.Unit
	case Str:
		b, ok := b.(Str)
		return ok && a == b
	case Bool:
		b, ok := b.(Bool)
		return ok && a == b
	case UnitV:
		_, ok := b.(UnitV)
		return ok
	case *List:
		b, ok := b.(*List)
		if !ok || len(a.Items) != len(b.Items) {
			return false
		}
		for i := range a.Items {
			if !Equal(a.Items[i], b.Items[i]) {
				return false
			}
		}
		return true
	case *Record:
		b, ok := b.(*Record)
		if !ok || a.Type != b.Type {
			return false
		}
		for i := range a.Fields {
			if !Equal(a.Fields[i], b.Fields[i]) {
				return false
			}
		}
		return true
	case *EnumV:
		b, ok := b.(*EnumV)
		if !ok || a.Enum != b.Enum || a.Variant != b.Variant || len(a.Args) != len(b.Args) {
			return false
		}
		for i := range a.Args {
			if !Equal(a.Args[i], b.Args[i]) {
				return false
			}
		}
		return true
	case *Result:
		b, ok := b.(*Result)
		return ok && a.Ok == b.Ok && Equal(a.V, b.V)
	case Range:
		b, ok := b.(Range)
		return ok && a == b
	}
	return false
}

// compare orders two Ints, Decs or Strs.
func compare(a, b Value) int {
	switch a := a.(type) {
	case Int:
		bn := b.(Int).N
		switch {
		case a.N < bn:
			return -1
		case a.N > bn:
			return 1
		}
		return 0
	case Dec:
		return a.R.Cmp(b.(Dec).R)
	case Str:
		return strings.Compare(string(a), string(b.(Str)))
	}
	panic("compare: not ordered")
}
