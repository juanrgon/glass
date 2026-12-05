package compile

import (
	"fmt"
	"strings"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/syntax"
)

// builtin compiles a call to a built-in function.
func (f *fnGen) builtin(name string, e *syntax.Call, want check.Type) string {
	g := f.g
	p := f.pos(e.P)
	argT := func(i int) check.Type { return f.typeOf(e.Args[i].Value, nil) }
	// args compiles every argument in order. Mut arguments become pointers.
	args := func(wants ...check.Type) ([]string, bool) {
		return f.seq(len(e.Args), func(i int) string {
			a := e.Args[i]
			if a.Mut {
				return f.lookup(a.Value.(*syntax.Name).Name).addr()
			}
			var w check.Type
			if i < len(wants) {
				w = wants[i]
			}
			return f.expr(a.Value, w)
		})
	}
	elemOf := func(i int) check.Type {
		if l, ok := argT(i).(*check.List); ok {
			return l.Elem
		}
		return nil
	}
	rt := f.typeOf(e, want)

	switch name {
	case "panic":
		a, nv := args()
		if nv {
			return never
		}
		f.emit("rt.Panic(%s, %s)", a[0], p)
		return never
	}

	// Values stored into a list are copies.
	var a []string
	var nv bool
	switch name {
	case "push":
		a, nv = f.seq(2, func(i int) string {
			if i == 0 {
				return f.lookup(e.Args[0].Value.(*syntax.Name).Name).addr()
			}
			return f.val(e.Args[1].Value, elemOf(0))
		})
	case "fold":
		a, nv = f.seq(3, func(i int) string {
			if i == 1 {
				return f.val(e.Args[1].Value, rt)
			}
			var w check.Type
			if i == 2 {
				w = &check.Fn{Params: []check.Type{rt, elemOf(0)}, Ret: rt}
			}
			return f.expr(e.Args[i].Value, w)
		})
	case "contains", "get", "remove":
		switch t := argT(0).(type) {
		case *check.List:
			a, nv = args(nil, t.Elem)
		case *check.Map:
			a, nv = args(nil, t.Key)
		default:
			a, nv = args()
		}
	default:
		a, nv = args()
	}
	if nv {
		return never
	}

	switch name {
	case "print":
		return fmt.Sprintf("rt.Print(%s, %s)", g.showExpr(argT(0), a[0]), p)
	case "stdin":
		return "rt.Stdin(" + p + ")"
	case "len":
		if isBasicName(argT(0), "Str") {
			return "rt.LenStr(" + a[0] + ")"
		}
		return "(" + a[0] + ").Len()"
	case "push":
		return fmt.Sprintf("rt.Push(%s, %s, %s)", a[0], a[1], g.shFn(elemOf(0)))
	case "sort":
		el := elemOf(0)
		return fmt.Sprintf("rt.Sort(%s, %s, %s)", a[0], g.lessFn(el), g.shFn(el))
	case "sort_by":
		el := elemOf(0)
		kt := f.typeOf(e.Args[1].Value, nil).(*check.Fn).Ret
		return fmt.Sprintf("rt.SortBy(%s, %s, %s, %s, %s)", a[0], a[1], g.lessFn(kt), g.shFn(el), p)
	case "reverse":
		return fmt.Sprintf("rt.Reverse(%s, %s)", a[0], g.shFn(elemOf(0)))
	case "map":
		return fmt.Sprintf("rt.MapList(%s, %s, %s)", a[0], a[1], p)
	case "filter":
		return fmt.Sprintf("rt.Filter(%s, %s, %s, %s)", a[0], a[1], g.shFn(elemOf(0)), p)
	case "fold":
		return fmt.Sprintf("rt.Fold(%s, %s, %s, %s)", a[0], a[1], a[2], p)
	case "sum":
		if isBasicName(elemOf(0), "Dec") {
			return "rt.SumD(" + a[0] + ")"
		}
		return fmt.Sprintf("rt.SumI(%s, %s)", a[0], p)
	case "contains":
		if isBasicName(argT(0), "Str") {
			return fmt.Sprintf("rt.ContainsStr(%s, %s)", a[0], a[1])
		}
		if m, ok := argT(0).(*check.Map); ok {
			return fmt.Sprintf("rt.MapHas(%s, %s, %s)", a[0], a[1], g.mapOps(m))
		}
		return fmt.Sprintf("rt.Contains(%s, %s, %s)", a[0], a[1], g.eqFn(elemOf(0)))
	case "keys":
		m := argT(0).(*check.Map)
		return fmt.Sprintf("rt.MapKeys(%s, %s)", a[0], g.shFn(m.Key))
	case "values":
		m := argT(0).(*check.Map)
		return fmt.Sprintf("rt.MapValues(%s, %s)", a[0], g.shFn(m.Val))
	case "remove":
		m := f.typeOf(e.Args[0].Value, nil).(*check.Map)
		return fmt.Sprintf("rt.MapRemove(%s, %s, %s)", a[0], a[1], g.mapOps(m))
	case "get":
		m := argT(0).(*check.Map)
		return f.mapGet(m, rt.(*check.Enum), a[0], a[1])
	case "entries", "enumerate", "zip":
		return f.pairs(name, rt.(*check.List), a, p)
	case "split":
		return fmt.Sprintf("rt.Split(%s, %s, %s)", a[0], a[1], p)
	case "join":
		return fmt.Sprintf("rt.Join(%s, %s)", a[0], a[1])
	case "trim":
		return "rt.Trim(" + a[0] + ")"
	case "upper":
		return "rt.Upper(" + a[0] + ")"
	case "lower":
		return "rt.Lower(" + a[0] + ")"
	case "lines":
		return "rt.Lines(" + a[0] + ")"
	case "chars":
		return "rt.Chars(" + a[0] + ")"
	case "repeat":
		return fmt.Sprintf("rt.Repeat(%s, %s, %s)", a[0], a[1], p)
	case "parse_int":
		return f.preludeCall("parse_int", rt, a)
	case "parse_dec":
		return f.preludeCall("parse_dec", rt, a)
	case "str":
		return g.showExpr(argT(0), a[0])
	case "dec":
		return "rt.DecFromInt(" + a[0] + ")"
	case "round", "floor":
		unit := argT(0).(*check.Basic).Unit
		fn := "rt.RoundD"
		if name == "floor" {
			fn = "rt.FloorD"
		}
		return fmt.Sprintf("%s(%s, %q, %s)", fn, a[0], unit, p)
	case "div":
		return fmt.Sprintf("rt.DivI(%s, %s, %s)", a[0], a[1], p)
	case "abs":
		if isBasicName(argT(0), "Dec") {
			return "rt.AbsD(" + a[0] + ")"
		}
		return fmt.Sprintf("rt.AbsI(%s, %s)", a[0], p)
	case "min", "max":
		return f.minMax(name, argT(0), a)
	case "now":
		return "rt.Now(" + p + ")"
	case "env":
		opt := rt.(*check.Enum)
		fn := fmt.Sprintf("env%d", g.id(opt))
		g.helper(fn, func(sb *strings.Builder) {
			fmt.Fprintf(sb, "func %s(name string, pos int32) %s {\n\tif v, ok := rt.Env(name, pos); ok {\n\t\treturn %s{F0: v}\n\t}\n\treturn %s{}\n}\n\n",
				fn, g.gotype(opt), g.variant(opt, "Some"), g.variant(opt, "None"))
		})
		return fmt.Sprintf("%s(%s, %s)", fn, a[0], p)
	case "random":
		return fmt.Sprintf("rt.Random(%s, %s, %s)", a[0], a[1], p)
	case "read_file", "write_file", "http_get", "db_get":
		if name == "http_get" {
			g.needHTTP = true
		}
		return f.preludeCall(name, rt, append(a, p))
	case "db_put":
		return fmt.Sprintf("rt.DbPut(%s, %s, %s, %s)", a[0], a[1], a[2], p)
	case "db_keys":
		return fmt.Sprintf("rt.DbKeys(%s, %s)", a[0], p)
	}
	g.fail("compile: built-in %s is not supported yet", name)
	return never
}

func (f *fnGen) minMax(name string, t check.Type, a []string) string {
	g := f.g
	gt := g.gotype(t)
	fn := fmt.Sprintf("%s%d", name, g.id(t))
	g.helper(fn, func(sb *strings.Builder) {
		// min keeps a unless b is smaller; max keeps
		// a unless b is larger.
		test := g.lessExpr(t, "b", "a")
		if name == "max" {
			test = g.lessExpr(t, "a", "b")
		}
		fmt.Fprintf(sb, "func %s(a, b %s) %s {\n\tif %s {\n\t\treturn b\n\t}\n\treturn a\n}\n\n", fn, gt, gt, test)
	})
	return fn + "(" + a[0] + ", " + a[1] + ")"
}

// pairs compiles entries, enumerate and zip, which build a list of
// tuples. Items copied into the tuples are marked shared.
func (f *fnGen) pairs(name string, lt *check.List, a []string, pos string) string {
	g := f.g
	tt := lt.Elem.(*check.Tuple)
	t0, t1 := tt.Elems[0], tt.Elems[1]
	tup := g.gotype(tt)
	sh := func(t check.Type, x string) string {
		if !g.hasContainers(t) {
			return ""
		}
		return fmt.Sprintf("\t\t%s(%s)\n", g.shFn(t), x)
	}
	fn := fmt.Sprintf("%s%d", name, g.id(lt))
	g.helper(fn, func(sb *strings.Builder) {
		switch name {
		case "entries":
			mt := &check.Map{Key: t0, Val: t1}
			fmt.Fprintf(sb, "func %s(m %s) %s {\n\tout := make([]%s, 0, m.Len())\n\trt.MapEach(m, func(k %s, v %s) {\n%s%s\t\tout = append(out, %s{F0: k, F1: v})\n\t})\n\treturn rt.ListOf(out...)\n}\n\n",
				fn, g.gotype(mt), g.gotype(lt), tup, g.gotype(t0), g.gotype(t1), sh(t0, "k"), sh(t1, "v"), tup)
		case "enumerate":
			fmt.Fprintf(sb, "func %s(xs rt.List[%s]) %s {\n\tout := make([]%s, 0, xs.Len())\n\tfor i, x := range xs.Items() {\n%s\t\tout = append(out, %s{F0: int64(i), F1: x})\n\t}\n\treturn rt.ListOf(out...)\n}\n\n",
				fn, g.gotype(t1), g.gotype(lt), tup, sh(t1, "x"), tup)
		case "zip":
			fmt.Fprintf(sb, "func %s(xs rt.List[%s], ys rt.List[%s], pos int32) %s {\n\tif xs.Len() != ys.Len() {\n\t\trt.Fail(pos, nil, \"zip needs lists of the same length, but got %%d and %%d\", xs.Len(), ys.Len())\n\t}\n\tout := make([]%s, 0, xs.Len())\n\tfor i, x := range xs.Items() {\n\t\ty := ys.Items()[i]\n%s%s\t\tout = append(out, %s{F0: x, F1: y})\n\t}\n\treturn rt.ListOf(out...)\n}\n\n",
				fn, g.gotype(t0), g.gotype(t1), g.gotype(lt), tup, sh(t0, "x"), sh(t1, "y"), tup)
		}
	})
	if name == "zip" {
		return fn + "(" + a[0] + ", " + a[1] + ", " + pos + ")"
	}
	return fn + "(" + a[0] + ")"
}

// mapGet looks up a key and wraps the answer in an Option.
func (f *fnGen) mapGet(m *check.Map, opt *check.Enum, mp, k string) string {
	g := f.g
	fn := fmt.Sprintf("get%d", g.id(m))
	g.helper(fn, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "func %s(m %s, k %s) %s {\n\tif v, ok := rt.MapGet(m, k, %s); ok {\n\t\treturn %s{F0: v}\n\t}\n\treturn %s{}\n}\n\n",
			fn, g.gotype(m), g.gotype(m.Key), g.gotype(opt), g.mapOps(m), g.variant(opt, "Some"), g.variant(opt, "None"))
	})
	return fn + "(" + mp + ", " + k + ")"
}

// preludeCall calls a generated wrapper for a built-in that returns one of
// the prelude error enums.
func (f *fnGen) preludeCall(name string, rt check.Type, args []string) string {
	g := f.g
	res := rt.(*check.Result)
	en := res.Err.(*check.Enum)
	resT := g.gotype(res)
	okT, errT := g.gotype(res.Ok), g.gotype(en)
	v := func(variant, arg string) string {
		if arg == "" {
			return fmt.Sprintf("rt.Err[%s, %s](%s{})", okT, errT, g.variant(en, variant))
		}
		return fmt.Sprintf("rt.Err[%s, %s](%s{F0: %s})", okT, errT, g.variant(en, variant), arg)
	}
	fn := "bi_" + name
	g.helper(fn, func(sb *strings.Builder) {
		switch name {
		case "parse_int":
			fmt.Fprintf(sb, "func %s(s string) %s {\n\tif n, ok := rt.ParseInt(s); ok {\n\t\treturn rt.OK[%s, %s](n)\n\t}\n\treturn %s\n}\n\n",
				fn, resT, okT, errT, v("Invalid", "s"))
		case "parse_dec":
			fmt.Fprintf(sb, "func %s(s string) %s {\n\tif d, ok := rt.ParseDec(s); ok {\n\t\treturn rt.OK[%s, %s](d)\n\t}\n\treturn %s\n}\n\n",
				fn, resT, okT, errT, v("Invalid", "s"))
		case "read_file":
			fmt.Fprintf(sb, "func %s(p string, pos int32) %s {\n\ttext, kind, msg := rt.ReadFile(p, pos)\n\tswitch kind {\n\tcase \"Denied\":\n\t\treturn %s\n\tcase \"NotFound\":\n\t\treturn %s\n\t}\n\treturn rt.OK[%s, %s](text)\n}\n\n",
				fn, resT, v("Denied", "msg"), v("NotFound", "msg"), okT, errT)
		case "write_file":
			fmt.Fprintf(sb, "func %s(p, text string, pos int32) %s {\n\tkind, msg := rt.WriteFile(p, text, pos)\n\tswitch kind {\n\tcase \"Denied\":\n\t\treturn %s\n\tcase \"Failed\":\n\t\treturn %s\n\t}\n\treturn rt.OK[%s, %s](rt.Unit{})\n}\n\n",
				fn, resT, v("Denied", "msg"), v("Failed", "msg"), okT, errT)
		case "http_get":
			fmt.Fprintf(sb, "func %s(url string, pos int32) %s {\n\tbody, kind, msg, status := rt.Fetch(url, pos)\n\tswitch kind {\n\tcase \"Offline\":\n\t\treturn %s\n\tcase \"Failed\":\n\t\treturn %s\n\tcase \"Status\":\n\t\treturn %s\n\t}\n\t_ = msg\n\t_ = status\n\treturn rt.OK[%s, %s](body)\n}\n\n",
				fn, resT, v("Offline", ""), v("Failed", "msg"), v("Status", "status"), okT, errT)
		case "db_get":
			fmt.Fprintf(sb, "func %s(table, key string, pos int32) %s {\n\tif v, ok := rt.DbGet(table, key, pos); ok {\n\t\treturn rt.OK[%s, %s](v)\n\t}\n\treturn %s\n}\n\n",
				fn, resT, okT, errT, v("Missing", "key"))
		}
	})
	return fn + "(" + strings.Join(args, ", ") + ")"
}
