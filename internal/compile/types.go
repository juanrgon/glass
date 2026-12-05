package compile

import (
	"fmt"
	"strings"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/syntax"
)

// Every Glass type maps to one Go type:
//
//	Int, Int[u]   int64 (units are checked at compile time and only kept for printing)
//	Dec, Dec[u]   rt.Dec
//	Str           string
//	Bool          bool
//	()            rt.Unit
//	List[T]       rt.List[T]
//	Map[K, V]     rt.Map[K, V]
//	T or E        rt.Result[T, E]
//	record        a Go struct
//	enum          a Go interface, with one struct per variant
//	Fn(A) -> R    func(int32, A) R, where the int32 is the call position
//
// Generic Glass code is compiled once per set of type arguments, so every
// type here is concrete.

// key returns a name for a type that is the same for identical types.
func (g *gen) key(t check.Type) string {
	switch t := t.(type) {
	case *check.Basic:
		return t.String()
	case *check.List:
		return "List[" + g.key(t.Elem) + "]"
	case *check.Map:
		return "Map[" + g.key(t.Key) + "," + g.key(t.Val) + "]"
	case *check.Tuple:
		return "Tup" + g.argKeys(t.Elems)
	case *check.Result:
		return "Res[" + g.key(t.Ok) + "," + g.key(t.Err) + "]"
	case *check.Record:
		return "R:" + t.Module + "." + t.Name + g.argKeys(t.Args)
	case *check.Enum:
		return "E:" + t.Module + "." + t.Name + g.argKeys(t.Args)
	case *check.Fn:
		var ps []string
		for _, p := range t.Params {
			ps = append(ps, g.key(p))
		}
		return "Fn(" + strings.Join(ps, ",") + ")" + g.key(t.Ret)
	case nil:
		panic("compile: a type is not known; add a type annotation")
	}
	if check.IsNever(t) {
		return "()"
	}
	panic(fmt.Sprintf("compile: unexpected type %T", t))
}

func (g *gen) argKeys(args []check.Type) string {
	if len(args) == 0 {
		return ""
	}
	var ks []string
	for _, a := range args {
		ks = append(ks, g.key(a))
	}
	return "[" + strings.Join(ks, ",") + "]"
}

// id returns a small number for a type, used in generated names.
func (g *gen) id(t check.Type) int {
	k := g.key(t)
	if n, ok := g.typeIDs[k]; ok {
		return n
	}
	n := len(g.typeIDs)
	g.typeIDs[k] = n
	return n
}

func ident(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	return sb.String()
}

func (g *gen) gotype(t check.Type) string {
	switch t := t.(type) {
	case *check.Basic:
		switch t.Name {
		case "Int":
			return "int64"
		case "Dec":
			return "rt.Dec"
		case "Str":
			return "string"
		case "Bool":
			return "bool"
		case "()":
			return "rt.Unit"
		case "Range":
			return "rt.Range"
		}
	case *check.List:
		return "rt.List[" + g.gotype(t.Elem) + "]"
	case *check.Map:
		return "rt.Map[" + g.gotype(t.Key) + ", " + g.gotype(t.Val) + "]"
	case *check.Tuple:
		return g.tupleType(t)
	case *check.Result:
		return "rt.Result[" + g.gotype(t.Ok) + ", " + g.gotype(t.Err) + "]"
	case *check.Record:
		return g.recordType(t)
	case *check.Enum:
		return g.enumType(t)
	case *check.Fn:
		var sb strings.Builder
		sb.WriteString("func(int32")
		for _, p := range t.Params {
			sb.WriteString(", " + g.gotype(p))
		}
		sb.WriteString(") " + g.gotype(t.Ret))
		return sb.String()
	case nil:
		panic("compile: a type is not known; add a type annotation")
	}
	if check.IsNever(t) {
		return "rt.Unit"
	}
	panic(fmt.Sprintf("compile: unexpected type %T", t))
}

func (g *gen) recordType(r *check.Record) string {
	name := fmt.Sprintf("R%d_%s", g.id(r), ident(r.Name))
	if g.declared[name] {
		return name
	}
	g.declared[name] = true
	var sb strings.Builder
	fmt.Fprintf(&sb, "// %s\ntype %s struct {\n", r, name)
	for _, f := range r.Fields() {
		fmt.Fprintf(&sb, "\tF_%s %s\n", f.Name, g.gotype(f.Type))
	}
	sb.WriteString("}\n\n")
	g.types.WriteString(sb.String())
	return name
}

func (g *gen) tupleType(t *check.Tuple) string {
	name := fmt.Sprintf("T%d", g.id(t))
	if g.declared[name] {
		return name
	}
	g.declared[name] = true
	var sb strings.Builder
	fmt.Fprintf(&sb, "// %s\ntype %s struct {\n", t, name)
	for k, e := range t.Elems {
		fmt.Fprintf(&sb, "\tF%d %s\n", k, g.gotype(e))
	}
	sb.WriteString("}\n\n")
	g.types.WriteString(sb.String())
	return name
}

func (g *gen) enumType(e *check.Enum) string {
	n := g.id(e)
	name := fmt.Sprintf("E%d_%s", n, ident(e.Name))
	if g.declared[name] {
		return name
	}
	g.declared[name] = true
	var sb strings.Builder
	fmt.Fprintf(&sb, "// %s\ntype %s interface{ tag%d() int }\n\n", e, name, n)
	for i, v := range e.Variants() {
		vt := name + "_" + v.Name
		fmt.Fprintf(&sb, "type %s struct {", vt)
		for k, p := range v.Payload {
			if k == 0 {
				sb.WriteString("\n")
			}
			fmt.Fprintf(&sb, "\tF%d %s\n", k, g.gotype(p))
		}
		fmt.Fprintf(&sb, "}\n\nfunc (%s) tag%d() int { return %d }\n\n", vt, n, i)
	}
	g.types.WriteString(sb.String())
	return name
}

// variant returns the Go struct type for one enum variant.
func (g *gen) variant(e *check.Enum, name string) string { return g.enumType(e) + "_" + name }

func (g *gen) tag(e *check.Enum) string { return fmt.Sprintf("tag%d()", g.id(e)) }

func variantIndex(e *check.Enum, name string) int {
	for i, v := range e.Variants() {
		if v.Name == name {
			return i
		}
	}
	return -1
}

// hasContainers reports whether values of t hold a list or map, which must
// be shared when copied.
func (g *gen) hasContainers(t check.Type) bool { return g.containers(t, map[string]bool{}) }

// containers walks t. seen is keyed by type key, not pointer, because a
// recursive generic enum makes a new instance each time it is unfolded.
func (g *gen) containers(t check.Type, seen map[string]bool) bool {
	switch t := t.(type) {
	case *check.List, *check.Map:
		return true
	case *check.Result:
		return g.containers(t.Ok, seen) || g.containers(t.Err, seen)
	case *check.Tuple:
		for _, e := range t.Elems {
			if g.containers(e, seen) {
				return true
			}
		}
	case *check.Record:
		k := g.key(t)
		if seen[k] {
			return false
		}
		seen[k] = true
		for _, f := range t.Fields() {
			if g.containers(f.Type, seen) {
				return true
			}
		}
	case *check.Enum:
		k := g.key(t)
		if seen[k] {
			return false
		}
		seen[k] = true
		for _, v := range t.Variants() {
			for _, p := range v.Payload {
				if g.containers(p, seen) {
					return true
				}
			}
		}
	}
	return false
}

// helper writes a generated helper function once. body is called only the
// first time, and may request other helpers, even recursively.
func (g *gen) helper(name string, body func(sb *strings.Builder)) string {
	if g.declared[name] {
		return name
	}
	g.declared[name] = true
	var sb strings.Builder
	body(&sb)
	g.helpers.WriteString(sb.String())
	return name
}

// eqFn returns the name of a func(a, b T) bool.
func (g *gen) eqFn(t check.Type) string {
	gt := g.gotype(t)
	return g.helper(fmt.Sprintf("eq%d", g.id(t)), func(sb *strings.Builder) {
		fmt.Fprintf(sb, "func eq%d(a, b %s) bool {\n", g.id(t), gt)
		switch t := t.(type) {
		case *check.Basic:
			if t.Name == "Dec" {
				sb.WriteString("\treturn rt.CmpD(a, b) == 0\n")
			} else {
				sb.WriteString("\treturn a == b\n")
			}
		case *check.List:
			fmt.Fprintf(sb, "\treturn rt.Equal(a, b, %s)\n", g.eqFn(t.Elem))
		case *check.Map:
			fmt.Fprintf(sb, "\treturn rt.MapEqual(a, b, %s, %s)\n", g.mapOps(t), g.eqFn(t.Val))
		case *check.Result:
			fmt.Fprintf(sb, "\tif a.Ok != b.Ok {\n\t\treturn false\n\t}\n\tif a.Ok {\n\t\treturn %s\n\t}\n\treturn %s\n",
				g.eqExpr(t.Ok, "a.V", "b.V"), g.eqExpr(t.Err, "a.E", "b.E"))
		case *check.Tuple:
			var parts []string
			for k, e := range t.Elems {
				parts = append(parts, g.eqExpr(e, fmt.Sprintf("a.F%d", k), fmt.Sprintf("b.F%d", k)))
			}
			fmt.Fprintf(sb, "\treturn %s\n", strings.Join(parts, " && "))
		case *check.Record:
			var parts []string
			for _, f := range t.Fields() {
				parts = append(parts, g.eqExpr(f.Type, "a.F_"+f.Name, "b.F_"+f.Name))
			}
			if len(parts) == 0 {
				parts = []string{"true"}
			}
			fmt.Fprintf(sb, "\treturn %s\n", strings.Join(parts, " && "))
		case *check.Enum:
			tag := g.tag(t)
			fmt.Fprintf(sb, "\tif a.%s != b.%s {\n\t\treturn false\n\t}\n\tswitch a := a.(type) {\n", tag, tag)
			for _, v := range t.Variants() {
				if len(v.Payload) == 0 {
					continue
				}
				vt := g.variant(t, v.Name)
				fmt.Fprintf(sb, "\tcase %s:\n\t\tb := b.(%s)\n", vt, vt)
				var parts []string
				for k, p := range v.Payload {
					parts = append(parts, g.eqExpr(p, fmt.Sprintf("a.F%d", k), fmt.Sprintf("b.F%d", k)))
				}
				fmt.Fprintf(sb, "\t\treturn %s\n", strings.Join(parts, " && "))
			}
			sb.WriteString("\tdefault:\n\t\t_ = a\n\t}\n\treturn true\n")
		default:
			sb.WriteString("\treturn false\n")
		}
		sb.WriteString("}\n\n")
	})
}

// eqExpr compares two Go expressions of type t.
func (g *gen) eqExpr(t check.Type, a, b string) string {
	if bt, ok := t.(*check.Basic); ok && bt.Name != "Dec" {
		return "(" + a + " == " + b + ")"
	}
	return g.eqFn(t) + "(" + a + ", " + b + ")"
}

// reprFn returns the name of a func(T) string that prints a value as
// Glass source would write it.
func (g *gen) reprFn(t check.Type) string { return g.reprOrKey(t, false) }

// keyFn returns the name of a func(T) string that gives a different
// string for every value of t that == tells apart. It is like repr, but
// decimals are exact and map entries are sorted.
func (g *gen) keyFn(t check.Type) string { return g.reprOrKey(t, true) }

func (g *gen) reprOrKey(t check.Type, exact bool) string {
	gt := g.gotype(t)
	prefix := "repr"
	if exact {
		prefix = "key"
	}
	name := fmt.Sprintf("%s%d", prefix, g.id(t))
	sub := func(t check.Type) string { return g.reprOrKey(t, exact) }
	return g.helper(name, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "func %s(v %s) string {\n", name, gt)
		switch t := t.(type) {
		case *check.Basic:
			switch t.Name {
			case "Int":
				fmt.Fprintf(sb, "\treturn rt.ReprInt(v, %s)\n", syntax.Quote(t.Unit))
			case "Dec":
				if exact {
					sb.WriteString("\treturn rt.DecKey(v)\n")
				} else {
					fmt.Fprintf(sb, "\treturn rt.ReprDec(v, %s)\n", syntax.Quote(t.Unit))
				}
			case "Str":
				sb.WriteString("\treturn rt.ReprStr(v)\n")
			case "Bool":
				sb.WriteString("\treturn rt.ReprBool(v)\n")
			case "()":
				sb.WriteString("\treturn \"()\"\n")
			case "Range":
				sb.WriteString("\treturn rt.ReprRange(v)\n")
			}
		case *check.List:
			fmt.Fprintf(sb, "\treturn rt.ReprList(v, %s)\n", sub(t.Elem))
		case *check.Map:
			if exact {
				fmt.Fprintf(sb, "\treturn rt.KeyMap(v, %s, %s)\n", sub(t.Key), sub(t.Val))
			} else {
				fmt.Fprintf(sb, "\treturn rt.ReprMap(v, %s, %s)\n", sub(t.Key), sub(t.Val))
			}
		case *check.Result:
			ok := "\"ok(\" + " + sub(t.Ok) + "(v.V) + \")\""
			if b, isBasic := t.Ok.(*check.Basic); isBasic && b.Name == "()" {
				ok = "\"ok()\""
			}
			fmt.Fprintf(sb, "\tif v.Ok {\n\t\treturn %s\n\t}\n\treturn \"err(\" + %s(v.E) + \")\"\n", ok, sub(t.Err))
		case *check.Tuple:
			parts := []string{`"("`}
			for k, e := range t.Elems {
				if k > 0 {
					parts = append(parts, `", "`)
				}
				parts = append(parts, fmt.Sprintf("%s(v.F%d)", sub(e), k))
			}
			parts = append(parts, `")"`)
			fmt.Fprintf(sb, "\treturn %s\n", strings.Join(parts, " + "))
		case *check.Record:
			parts := []string{syntax.Quote(t.Name + "(")}
			for i, f := range t.Fields() {
				sep := ", "
				if i == 0 {
					sep = ""
				}
				parts = append(parts, syntax.Quote(sep+f.Name+": "), sub(f.Type)+"(v.F_"+f.Name+")")
			}
			parts = append(parts, `")"`)
			fmt.Fprintf(sb, "\treturn %s\n", strings.Join(parts, " + "))
		case *check.Enum:
			sb.WriteString("\tswitch a := v.(type) {\n")
			for _, vr := range t.Variants() {
				fmt.Fprintf(sb, "\tcase %s:\n", g.variant(t, vr.Name))
				label := t.ReprName() + "." + vr.Name
				if len(vr.Payload) == 0 {
					fmt.Fprintf(sb, "\t\treturn %s\n", syntax.Quote(label))
					continue
				}
				parts := []string{syntax.Quote(label + "(")}
				for k, p := range vr.Payload {
					if k > 0 {
						parts = append(parts, `", "`)
					}
					parts = append(parts, fmt.Sprintf("%s(a.F%d)", sub(p), k))
				}
				parts = append(parts, `")"`)
				fmt.Fprintf(sb, "\t\treturn %s\n", strings.Join(parts, " + "))
			}
			sb.WriteString("\tdefault:\n\t\t_ = a\n\t}\n\treturn \"?\"\n")
		case *check.Fn:
			sb.WriteString("\treturn \"<fn>\"\n")
		default:
			sb.WriteString("\treturn \"?\"\n")
		}
		sb.WriteString("}\n\n")
	})
}

// showExpr turns a value into text the way print and "{x}" do: like repr,
// but text is not quoted.
func (g *gen) showExpr(t check.Type, x string) string {
	if b, ok := t.(*check.Basic); ok {
		switch b.Name {
		case "Str":
			return x
		case "Int":
			return fmt.Sprintf("rt.ReprInt(%s, %s)", x, syntax.Quote(b.Unit))
		}
	}
	return g.reprFn(t) + "(" + x + ")"
}

// shFn returns a func(T) that marks the lists and maps inside a value as
// shared, or "nil" when values of t hold none.
func (g *gen) shFn(t check.Type) string {
	if !g.hasContainers(t) {
		return "nil"
	}
	gt := g.gotype(t)
	name := fmt.Sprintf("sh%d", g.id(t))
	return g.helper(name, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "func %s(v %s) {\n", name, gt)
		switch t := t.(type) {
		case *check.List:
			sb.WriteString("\trt.Share(v)\n")
		case *check.Map:
			sb.WriteString("\trt.ShareMap(v)\n")
		case *check.Result:
			sb.WriteString("\tif v.Ok {\n")
			if g.hasContainers(t.Ok) {
				fmt.Fprintf(sb, "\t\t%s(v.V)\n", g.shFn(t.Ok))
			}
			sb.WriteString("\t} else {\n")
			if g.hasContainers(t.Err) {
				fmt.Fprintf(sb, "\t\t%s(v.E)\n", g.shFn(t.Err))
			}
			sb.WriteString("\t}\n")
		case *check.Tuple:
			for k, e := range t.Elems {
				if g.hasContainers(e) {
					fmt.Fprintf(sb, "\t%s(v.F%d)\n", g.shFn(e), k)
				}
			}
		case *check.Record:
			for _, f := range t.Fields() {
				if g.hasContainers(f.Type) {
					fmt.Fprintf(sb, "\t%s(v.F_%s)\n", g.shFn(f.Type), f.Name)
				}
			}
		case *check.Enum:
			sb.WriteString("\tswitch a := v.(type) {\n")
			for _, vr := range t.Variants() {
				var lines []string
				for k, p := range vr.Payload {
					if g.hasContainers(p) {
						lines = append(lines, fmt.Sprintf("\t\t%s(a.F%d)\n", g.shFn(p), k))
					}
				}
				if len(lines) > 0 {
					fmt.Fprintf(sb, "\tcase %s:\n%s", g.variant(t, vr.Name), strings.Join(lines, ""))
				}
			}
			sb.WriteString("\tdefault:\n\t\t_ = a\n\t}\n")
		}
		sb.WriteString("}\n\n")
	})
}

// share marks the containers in x as shared and returns x.
func (g *gen) share(t check.Type, x string) string {
	if !g.hasContainers(t) {
		return x
	}
	switch t.(type) {
	case *check.List:
		return "rt.Share(" + x + ")"
	case *check.Map:
		return "rt.ShareMap(" + x + ")"
	}
	sh := g.shFn(t)
	gt := g.gotype(t)
	name := fmt.Sprintf("shv%d", g.id(t))
	g.helper(name, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "func %s(v %s) %s {\n\t%s(v)\n\treturn v\n}\n\n", name, gt, gt, sh)
	})
	return name + "(" + x + ")"
}

// lessFn returns a func(a, b T) bool for Int, Dec or Str.
func (g *gen) lessFn(t check.Type) string {
	gt := g.gotype(t)
	name := fmt.Sprintf("lt%d", g.id(t))
	return g.helper(name, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "func %s(a, b %s) bool {\n\treturn %s\n}\n\n", name, gt, g.lessExpr(t, "a", "b"))
	})
}

func (g *gen) lessExpr(t check.Type, a, b string) string {
	if b2, ok := t.(*check.Basic); ok && b2.Name == "Dec" {
		return "rt.CmpD(" + a + ", " + b + ") < 0"
	}
	return a + " < " + b
}

// cmpExpr compares two ordered values with op (<, <=, >, >=).
func (g *gen) cmpExpr(t check.Type, op, a, b string) string {
	if b2, ok := t.(*check.Basic); ok && b2.Name == "Dec" {
		return "(rt.CmpD(" + a + ", " + b + ") " + op + " 0)"
	}
	return "(" + a + " " + op + " " + b + ")"
}

// hashFn returns a func(K) any giving a comparable stand-in for a map key.
func (g *gen) hashFn(t check.Type) string {
	gt := g.gotype(t)
	name := fmt.Sprintf("hash%d", g.id(t))
	return g.helper(name, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "func %s(v %s) any {\n", name, gt)
		if b, ok := t.(*check.Basic); ok && b.Name != "Dec" {
			sb.WriteString("\treturn v\n")
		} else {
			fmt.Fprintf(sb, "\treturn %s(v)\n", g.keyFn(t))
		}
		sb.WriteString("}\n\n")
	})
}

// mapOps returns a pointer to the shared rt.MapOps for a map type.
func (g *gen) mapOps(t *check.Map) string {
	name := fmt.Sprintf("mapops%d", g.id(t))
	return "&" + g.helper(name, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "var %s = rt.MapOps[%s, %s]{Hash: %s, ShareK: %s, ShareV: %s}\n\n",
			name, g.gotype(t.Key), g.gotype(t.Val), g.hashFn(t.Key), g.shFn(t.Key), g.shFn(t.Val))
	})
}
