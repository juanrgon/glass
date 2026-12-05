package check

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/juanrgon/glass/internal/syntax"
)

type builtin struct {
	params []string // parameter names, for messages; "mut x" marks mutable
	doc    string
	check  func(c *checker, e *syntax.Call, args []syntax.Expr, want Type) Type
}

// BuiltinDocs returns one line per built-in function, for docs.
func BuiltinDocs() []string {
	var out []string
	for name, b := range builtins {
		out = append(out, fmt.Sprintf("%s(%s): %s", name, strings.Join(b.params, ", "), b.doc))
	}
	sort.Strings(out)
	return out
}

// IsBuiltin reports whether name is a built-in function.
func IsBuiltin(name string) bool { return builtins[name] != nil }

var builtins map[string]*builtin

func init() {
	builtins = map[string]*builtin{
		"print": {params: []string{"x"}, doc: "write a line to the console (uses console)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.anyValue(a[0])
			c.useEffect(syntax.Effect{Name: "console"}, e.P, "print")
			return tUnit
		}},
		"stdin": {params: nil, doc: "read all of standard input (uses console)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.useEffect(syntax.Effect{Name: "console"}, e.P, "stdin")
			return tStr
		}},
		"len": {params: []string{"x"}, doc: "length of a List, Map or Str", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			t := c.expr(a[0], nil)
			switch t.(type) {
			case *List, *Map:
			default:
				if !isBasic(t, "Str") && !isInvalid(t) {
					c.errorf(a[0].At(), "", "len needs a List, Map or Str, not %s", typeStr(t))
				}
			}
			return tInt
		}},
		"keys": {params: []string{"m"}, doc: "the keys of a Map, in the order they were added", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			if m := c.mapArg(a[0], "keys"); m != nil {
				return &List{Elem: m.Key}
			}
			return tInvalid
		}},
		"values": {params: []string{"m"}, doc: "the values of a Map, in the order their keys were added", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			if m := c.mapArg(a[0], "values"); m != nil {
				return &List{Elem: m.Val}
			}
			return tInvalid
		}},
		"entries": {params: []string{"m"}, doc: "the (key, value) pairs of a Map, in the order the keys were added", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			if m := c.mapArg(a[0], "entries"); m != nil {
				return &List{Elem: &Tuple{Elems: []Type{m.Key, m.Val}}}
			}
			return tInvalid
		}},
		"enumerate": {params: []string{"xs"}, doc: "the (index, item) pairs of a List, starting at 0", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			if lt := c.listArg(a[0], "enumerate"); lt != nil {
				return &List{Elem: &Tuple{Elems: []Type{tInt, lt.Elem}}}
			}
			return tInvalid
		}},
		"zip": {params: []string{"xs", "ys"}, doc: "pairs of items at the same place in two lists; the lists must be the same length", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			xt := c.listArg(a[0], "zip")
			yt := c.listArg(a[1], "zip")
			if xt == nil || yt == nil {
				return tInvalid
			}
			return &List{Elem: &Tuple{Elems: []Type{xt.Elem, yt.Elem}}}
		}},
		"get": {params: []string{"m", "key"}, doc: "Option.Some(value) for key, or Option.None if the Map does not have it", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			m := c.mapArg(a[0], "get")
			if m == nil {
				c.expr(a[1], nil)
				return tInvalid
			}
			c.argType(a[1], m.Key, "the key for get")
			return instEnum(c.prelude("Option").(*Enum), []Type{m.Val})
		}},
		"remove": {params: []string{"mut m", "key"}, doc: "take key and its value out of a Map; does nothing if the key is not there", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			m := c.mapArg(a[0], "remove")
			if m == nil {
				c.expr(a[1], nil)
				return tUnit
			}
			c.argType(a[1], m.Key, "the key for remove")
			return tUnit
		}},
		"push": {params: []string{"mut xs", "x"}, doc: "add x to the end of xs", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "push")
			if lt != nil {
				c.argType(a[1], lt.Elem, "the item for push")
			} else {
				c.expr(a[1], nil)
			}
			return tUnit
		}},
		"sort": {params: []string{"mut xs"}, doc: "sort xs in place, smallest first", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			if lt := c.listArg(a[0], "sort"); lt != nil && !isNum(lt.Elem) && !isBasic(lt.Elem, "Str") && !isInvalid(lt.Elem) {
				c.errorf(a[0].At(), "", "sort works on lists of Int, Dec or Str, not %s", typeStr(lt))
			}
			return tUnit
		}},
		"sort_by": {params: []string{"mut xs", "key"}, doc: "sort xs in place by key(item), smallest first; ties keep their order", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "sort_by")
			if lt == nil {
				c.expr(a[1], nil)
				return tUnit
			}
			if f := c.fnArg(a[1], []Type{lt.Elem}, nil, "sort_by"); f != nil && !isNum(f.Ret) && !isBasic(f.Ret, "Str") && !isInvalid(f.Ret) {
				c.errorf(a[1].At(), "", "sort_by needs a key of Int, Dec or Str, not %s", typeStr(f.Ret))
			}
			return tUnit
		}},
		"reverse": {params: []string{"xs"}, doc: "a new list in the opposite order", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			if lt := c.listArg(a[0], "reverse"); lt != nil {
				return lt
			}
			return tInvalid
		}},
		"map": {params: []string{"xs", "f"}, doc: "a new list with f applied to each item", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "map")
			if lt == nil {
				c.expr(a[1], nil)
				return tInvalid
			}
			f := c.fnArg(a[1], []Type{lt.Elem}, nil, "map")
			if f == nil {
				return tInvalid
			}
			return &List{Elem: f.Ret}
		}},
		"filter": {params: []string{"xs", "keep"}, doc: "a new list with only the items where keep is true", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "filter")
			if lt == nil {
				c.expr(a[1], nil)
				return tInvalid
			}
			c.fnArg(a[1], []Type{lt.Elem}, tBool, "filter")
			return lt
		}},
		"fold": {params: []string{"xs", "start", "f"}, doc: "combine the items into one value, starting from start", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "fold")
			st := c.expr(a[1], nil)
			if lt == nil {
				c.expr(a[2], nil)
				return st
			}
			c.fnArg(a[2], []Type{st, lt.Elem}, st, "fold")
			return st
		}},
		"sum": {params: []string{"xs"}, doc: "add up a list of numbers", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "sum")
			if lt == nil {
				return tInvalid
			}
			if !isNum(lt.Elem) && !isInvalid(lt.Elem) {
				c.errorf(a[0].At(), "", "sum needs a list of Int or Dec, not %s", typeStr(lt))
				return tInvalid
			}
			return lt.Elem
		}},
		"contains": {params: []string{"xs", "x"}, doc: "whether a List has an item, a Map has a key, or a Str has a piece of text", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			t := c.expr(a[0], nil)
			switch tt := t.(type) {
			case *List:
				c.argType(a[1], tt.Elem, "the item for contains")
			case *Map:
				c.argType(a[1], tt.Key, "the key for contains")
			default:
				if isBasic(t, "Str") {
					c.argType(a[1], tStr, "the text for contains")
				} else if !isInvalid(t) {
					c.errorf(a[0].At(), "", "contains needs a List, Map or Str, not %s", typeStr(t))
				}
			}
			return tBool
		}},
		"any": predicate("any", "whether keep is true for at least one item", tBool),
		"all": predicate("all", "whether keep is true for every item; true for an empty list", tBool),
		"find": {params: []string{"xs", "keep"}, doc: "Option.Some(the first item where keep is true), or Option.None", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "find")
			if lt == nil {
				c.expr(a[1], nil)
				return tInvalid
			}
			c.fnArg(a[1], []Type{lt.Elem}, tBool, "find")
			return c.option(lt.Elem)
		}},
		"index_of": {params: []string{"xs", "x"}, doc: "Option.Some(the place of the first x in a List, or of a piece of text in a Str), or Option.None", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			t := c.expr(a[0], nil)
			switch tt := t.(type) {
			case *List:
				if tt.Elem == nil {
					c.expr(a[1], nil)
				} else {
					c.argType(a[1], tt.Elem, "the item for index_of")
					c.comparableElem(a[0], tt, "index_of")
				}
			default:
				if isBasic(t, "Str") {
					c.argType(a[1], tStr, "the text for index_of")
				} else {
					if !isInvalid(t) {
						c.errorf(a[0].At(), "", "index_of needs a List or Str, not %s", typeStr(t))
					}
					c.expr(a[1], nil)
				}
			}
			return c.option(tInt)
		}},
		"slice": {params: []string{"xs", "lo", "hi"}, doc: "the items (or characters of a Str) from lo up to but not including hi", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			t := c.expr(a[0], nil)
			c.argType(a[1], tInt, "lo")
			c.argType(a[2], tInt, "hi")
			if _, ok := t.(*List); ok || isBasic(t, "Str") || isInvalid(t) {
				return t
			}
			c.errorf(a[0].At(), "", "slice needs a List or Str, not %s", typeStr(t))
			return tInvalid
		}},
		"insert": {params: []string{"mut xs", "i", "x"}, doc: "put x at place i in xs, moving later items along", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "insert")
			c.argType(a[1], tInt, "i")
			if lt != nil {
				c.argType(a[2], lt.Elem, "the item for insert")
			} else {
				c.expr(a[2], nil)
			}
			return tUnit
		}},
		"remove_at": {params: []string{"mut xs", "i"}, doc: "take the item at place i out of xs and return it", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "remove_at")
			c.argType(a[1], tInt, "i")
			if lt == nil {
				return tInvalid
			}
			return lt.Elem
		}},
		"pop": {params: []string{"mut xs"}, doc: "take the last item out of xs: Option.Some(item), or Option.None if xs is empty", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "pop")
			if lt == nil {
				return tInvalid
			}
			return c.option(lt.Elem)
		}},
		"fill": {params: []string{"n", "x"}, doc: "a list of n copies of x", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tInt, "n")
			t := c.expr(a[1], nil)
			if _, ok := t.(*Fn); ok {
				c.errorf(a[1].At(), "", "fill cannot make a list of functions")
				return tInvalid
			}
			return &List{Elem: t}
		}},
		"unique": {params: []string{"xs"}, doc: "a new list without repeats, keeping the first of each", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "unique")
			if lt == nil {
				return tInvalid
			}
			c.comparableElem(a[0], lt, "unique")
			if isInvalid(lt.Elem) {
				return &List{} // an empty [] takes its type from where it goes
			}
			return lt
		}},
		"flatten": {params: []string{"xss"}, doc: "join a list of lists into one list", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			lt := c.listArg(a[0], "flatten")
			if lt == nil {
				return tInvalid
			}
			if inner, ok := lt.Elem.(*List); ok {
				return &List{Elem: inner.Elem}
			}
			if isInvalid(lt.Elem) {
				return &List{} // an empty [] takes its type from where it goes
			}
			c.errorf(a[0].At(), "", "flatten needs a list of lists, not %s", typeStr(lt))
			return tInvalid
		}},
		"pow": {params: []string{"base", "exp"}, doc: "base multiplied by itself exp times; both are plain Ints", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tInt, "base")
			c.argType(a[1], tInt, "exp")
			return tInt
		}},
		"get_or": {params: []string{"opt", "fallback"}, doc: "the value inside Option.Some, or fallback for Option.None", check: func(c *checker, e *syntax.Call, a []syntax.Expr, want Type) Type {
			el := c.optionArg(a[0], "get_or")
			if el == nil {
				return c.expr(a[1], want)
			}
			c.argType(a[1], el, "the fallback for get_or")
			return el
		}},
		"is_some":     optionTest("is_some", "whether an Option holds a value"),
		"is_none":     optionTest("is_none", "whether an Option is empty"),
		"starts_with": strFn([]string{"s", "prefix"}, "whether s begins with prefix", tBool),
		"ends_with":   strFn([]string{"s", "suffix"}, "whether s ends with suffix", tBool),
		"replace":     strFn([]string{"s", "old", "new"}, "s with every old changed to new; old cannot be empty", tStr),
		"pad_left":    {params: []string{"s", "width"}, doc: "s with spaces added in front until it is width characters long", check: padCheck},
		"pad_right":   {params: []string{"s", "width"}, doc: "s with spaces added after it until it is width characters long", check: padCheck},
		"split":       strFn([]string{"s", "sep"}, "split s at each sep", &List{Elem: tStr}),
		"join":        {params: []string{"xs", "sep"}, doc: "join a list of Str with sep between them", check: joinCheck},
		"trim":        strFn([]string{"s"}, "remove spaces from both ends", tStr),
		"upper":       strFn([]string{"s"}, "upper case", tStr),
		"lower":       strFn([]string{"s"}, "lower case", tStr),
		"lines":       strFn([]string{"s"}, "split text into lines", &List{Elem: tStr}),
		"chars":       strFn([]string{"s"}, "split text into single characters", &List{Elem: tStr}),
		"char_code":   strFn([]string{"c"}, "the Unicode number of a single character", tInt),
		"from_char_code": {params: []string{"n"}, doc: "the character with Unicode number n", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tInt, "n")
			return tStr
		}},
		"is_letter": strFn([]string{"c"}, "whether a single character is a letter", tBool),
		"is_digit":  strFn([]string{"c"}, "whether a single character is a digit", tBool),
		"is_upper":  strFn([]string{"c"}, "whether a single character is an upper case letter", tBool),
		"sha256":    strFn([]string{"s"}, "the SHA-256 hash of s, as 64 hex digits", tStr),
		"repeat":    {params: []string{"s", "n"}, doc: "s repeated n times", check: repeatCheck},
		"parse_int": strFn([]string{"s"}, "read an Int from text",
			&Result{Ok: tInt, Err: nil}),
		"parse_dec": strFn([]string{"s"}, "read a Dec from text",
			&Result{Ok: tDec, Err: nil}),
		"str": {params: []string{"x"}, doc: "turn any value into text", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.anyValue(a[0])
			return tStr
		}},
		"dec": {params: []string{"x"}, doc: "turn an Int into a Dec, keeping its unit", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			t := c.expr(a[0], nil)
			if b, ok := t.(*Basic); ok && b.Name == "Int" {
				return &Basic{Name: "Dec", Unit: b.Unit}
			}
			if !isInvalid(t) {
				c.errorf(a[0].At(), "", "dec needs an Int, not %s", typeStr(t))
			}
			return tInvalid
		}},
		"round": decToInt("round", "round a Dec to the nearest Int (halves round away from zero)"),
		"floor": decToInt("floor", "round a Dec down to an Int"),
		"div": {params: []string{"a", "b"}, doc: "divide two Ints, rounding down; div(5usd, 1usd) drops the unit", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			t := c.expr(a[0], nil)
			b, ok := t.(*Basic)
			if !ok || b.Name != "Int" {
				if !isInvalid(t) {
					c.errorf(a[0].At(), "", "div needs an Int, not %s", typeStr(t))
				}
				c.expr(a[1], nil)
				return tInvalid
			}
			bt := c.expr(a[1], nil)
			if d, ok := bt.(*Basic); ok && d.Name == "Int" && b.Unit != "" && d.Unit == b.Unit {
				return tInt // div(5usd, 1usd) drops the unit
			}
			if !assignable(bt, tInt) {
				c.errorf(a[1].At(), "", "div needs a plain Int or a %s divisor, not %s", typeStr(b), typeStr(bt))
			}
			return b
		}},
		"abs": {params: []string{"x"}, doc: "absolute value", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			t := c.expr(a[0], nil)
			if !isNum(t) && !isInvalid(t) {
				c.errorf(a[0].At(), "", "abs needs a number, not %s", typeStr(t))
			}
			return t
		}},
		"min": minMax("min"),
		"max": minMax("max"),
		"now": {params: nil, doc: "milliseconds since 1970 (uses clock)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.useEffect(syntax.Effect{Name: "clock"}, e.P, "now")
			return tInt
		}},
		"random": {params: []string{"lo", "hi"}, doc: "a random Int from lo up to but not including hi (uses random)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tInt, "lo")
			c.argType(a[1], tInt, "hi")
			c.useEffect(syntax.Effect{Name: "random"}, e.P, "random")
			return tInt
		}},
		"env": {params: []string{"name"}, doc: "Option.Some(value) of an environment variable, or Option.None if it is not set (uses env)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tStr, "name")
			c.useEffect(syntax.Effect{Name: "env", Arg: literalOr(a[0])}, e.P, "env")
			return instEnum(c.prelude("Option").(*Enum), []Type{tStr})
		}},
		"read_file": {params: []string{"path"}, doc: "read a file (uses fs.read)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tStr, "path")
			c.useEffect(syntax.Effect{Name: "fs.read", Arg: cleanPath(literalOr(a[0]))}, e.P, "read_file")
			return &Result{Ok: tStr, Err: c.prelude("IoError")}
		}},
		"write_file": {params: []string{"path", "text"}, doc: "write a file (uses fs.write)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tStr, "path")
			c.argType(a[1], tStr, "text")
			c.useEffect(syntax.Effect{Name: "fs.write", Arg: cleanPath(literalOr(a[0]))}, e.P, "write_file")
			return &Result{Ok: tUnit, Err: c.prelude("IoError")}
		}},
		"list_dir": pathFn("list_dir", "the names in a folder, sorted (uses fs.read)", "fs.read",
			func(c *checker) Type { return &Result{Ok: &List{Elem: tStr}, Err: c.prelude("IoError")} }),
		"is_dir": pathFn("is_dir", "whether path is a folder (uses fs.read)", "fs.read",
			func(c *checker) Type { return tBool }),
		"make_dir": pathFn("make_dir", "make a folder and any folders above it that are missing (uses fs.write)", "fs.write",
			func(c *checker) Type { return &Result{Ok: tUnit, Err: c.prelude("IoError")} }),
		"remove_path": pathFn("remove_path", "remove a file, or a folder and everything in it (uses fs.write)", "fs.write",
			func(c *checker) Type { return &Result{Ok: tUnit, Err: c.prelude("IoError")} }),
		"make_temp_dir": pathFn("make_temp_dir", "make a new empty folder inside path and return its path (uses fs.write)", "fs.write",
			func(c *checker) Type { return &Result{Ok: tStr, Err: c.prelude("IoError")} }),
		"rename_path": {params: []string{"from", "to"}, doc: "move a file or folder (uses fs.write)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tStr, "from")
			c.argType(a[1], tStr, "to")
			c.useEffect(syntax.Effect{Name: "fs.write", Arg: cleanPath(literalOr(a[0]))}, e.P, "rename_path")
			c.useEffect(syntax.Effect{Name: "fs.write", Arg: cleanPath(literalOr(a[1]))}, e.P, "rename_path")
			return &Result{Ok: tUnit, Err: c.prelude("IoError")}
		}},
		"copy_file": {params: []string{"from", "to"}, doc: "copy a file, keeping whether it can be run (uses fs.read and fs.write)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tStr, "from")
			c.argType(a[1], tStr, "to")
			c.useEffect(syntax.Effect{Name: "fs.read", Arg: cleanPath(literalOr(a[0]))}, e.P, "copy_file")
			c.useEffect(syntax.Effect{Name: "fs.write", Arg: cleanPath(literalOr(a[1]))}, e.P, "copy_file")
			return &Result{Ok: tUnit, Err: c.prelude("IoError")}
		}},
		"exec": {params: []string{"cmd", "args", "env"}, doc: "run a program and wait for it, with extra environment variables; gives its exit code and output (uses proc)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.execArgs(e, a, "exec")
			c.argType(a[2], &Map{Key: tStr, Val: tStr}, "env")
			return &Result{Ok: c.prelude("ProcOutput"), Err: c.prelude("ProcError")}
		}},
		"exec_live": {params: []string{"cmd", "args"}, doc: "run a program with this program's input and output, and give its exit code (uses proc)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.execArgs(e, a, "exec_live")
			return &Result{Ok: tInt, Err: c.prelude("ProcError")}
		}},
		"eprint": {params: []string{"x"}, doc: "write a line to standard error (uses console)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.anyValue(a[0])
			c.useEffect(syntax.Effect{Name: "console"}, e.P, "eprint")
			return tUnit
		}},
		"http_get": {params: []string{"url"}, doc: "fetch a URL (uses net)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tStr, "url")
			c.useEffect(syntax.Effect{Name: "net", Arg: hostOf(a[0])}, e.P, "http_get")
			return &Result{Ok: tStr, Err: c.prelude("NetError")}
		}},
		"db_get": {params: []string{"table", "key"}, doc: "read a value from the database (uses db.read)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tStr, "table")
			c.argType(a[1], tStr, "key")
			c.useEffect(syntax.Effect{Name: "db.read", Arg: literalOr(a[0])}, e.P, "db_get")
			return &Result{Ok: tStr, Err: c.prelude("DbError")}
		}},
		"db_put": {params: []string{"table", "key", "value"}, doc: "store a value in the database (uses db.write)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tStr, "table")
			c.argType(a[1], tStr, "key")
			c.argType(a[2], tStr, "value")
			c.useEffect(syntax.Effect{Name: "db.write", Arg: literalOr(a[0])}, e.P, "db_put")
			return tUnit
		}},
		"db_keys": {params: []string{"table"}, doc: "all keys in a table, sorted (uses db.read)", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tStr, "table")
			c.useEffect(syntax.Effect{Name: "db.read", Arg: literalOr(a[0])}, e.P, "db_keys")
			return &List{Elem: tStr}
		}},
		"panic": {params: []string{"message"}, doc: "stop the program with a message", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
			c.argType(a[0], tStr, "message")
			return tNever
		}},
	}
	builtins["parse_int"].check = parseCheck(tInt)
	builtins["parse_dec"].check = parseCheck(tDec)
}

func (c *checker) prelude(name string) Type { return c.prog.Prelude.types[name] }

func cleanPath(p string) string {
	if p == "*" {
		return p
	}
	return path.Clean(p)
}

func (c *checker) callBuiltin(e *syntax.Call, name string, b *builtin, want Type) Type {
	if len(e.Args) != len(b.params) {
		c.errorf(e.P, "", "%s takes %d argument(s), but got %d", name, len(b.params), len(e.Args))
		for _, a := range e.Args {
			c.expr(a.Value, nil)
		}
		return tInvalid
	}
	c.mutOverlap(e.Args)
	var args []syntax.Expr
	for i, a := range e.Args {
		if a.Name != "" {
			c.errorf(a.Value.At(), "", "%s does not take named arguments", name)
		}
		mutParam := strings.HasPrefix(b.params[i], "mut ")
		p := param{name: strings.TrimPrefix(b.params[i], "mut "), mut: mutParam}
		c.mutArg(&e.Args[i], p, name)
		args = append(args, a.Value)
	}
	return b.check(c, e, args, want)
}

func (c *checker) anyValue(e syntax.Expr) {
	t := c.expr(e, nil)
	if _, ok := t.(*Fn); ok {
		c.errorf(e.At(), "", "a function cannot be printed")
	}
}

func (c *checker) listArg(e syntax.Expr, fname string) *List {
	t := c.expr(e, nil)
	if l, ok := t.(*List); ok {
		if l.Elem == nil {
			return &List{Elem: tInvalid}
		}
		return l
	}
	if !isInvalid(t) {
		c.errorf(e.At(), "", "%s needs a List, not %s", fname, typeStr(t))
	}
	return nil
}

func (c *checker) mapArg(e syntax.Expr, fname string) *Map {
	t := c.expr(e, nil)
	if m, ok := t.(*Map); ok {
		if m.Key == nil || m.Val == nil {
			k, v := m.Key, m.Val
			if k == nil {
				k = tInvalid
			}
			if v == nil {
				v = tInvalid
			}
			return &Map{Key: k, Val: v}
		}
		return m
	}
	if !isInvalid(t) {
		c.errorf(e.At(), "", "%s needs a Map, not %s", fname, typeStr(t))
	}
	return nil
}

func (c *checker) fnArg(e syntax.Expr, params []Type, ret Type, fname string) *Fn {
	want := &Fn{Params: params, Ret: ret}
	t := c.expr(e, want)
	f, ok := t.(*Fn)
	if !ok {
		if !isInvalid(t) {
			c.errorf(e.At(), "", "%s needs a function, not %s", fname, typeStr(t))
		}
		return nil
	}
	okShape := len(f.Params) == len(params)
	if okShape {
		for i := range params {
			if !assignable(params[i], f.Params[i]) {
				okShape = false
			}
		}
	}
	if okShape && ret != nil && !assignable(f.Ret, ret) {
		okShape = false
	}
	if !okShape {
		w := &Fn{Params: params, Ret: ret}
		if ret == nil {
			w.Ret = &Basic{Name: "T"}
		}
		c.errorf(e.At(), "", "%s needs a function like %s, not %s", fname, w, f)
		return nil
	}
	if len(f.Uses) > 0 {
		// Built-ins run the function out of sight, so its effects would not
		// show at the call.
		what := "this function"
		if n, ok := e.(*syntax.Name); ok {
			what = n.Name
		}
		c.errorf(e.At(), "use a for loop, so the effect shows in the function that runs it",
			"%s only takes functions without effects, but %s uses %s", fname, what, effectsStr(f.Uses))
		return nil
	}
	return f
}

// option is Option[t].
func (c *checker) option(t Type) Type {
	return instEnum(c.prelude("Option").(*Enum), []Type{t})
}

// optionArg checks that e is an Option and returns the type it holds, or
// nil when that is not known.
func (c *checker) optionArg(e syntax.Expr, fname string) Type {
	t := c.expr(e, nil)
	if en, ok := t.(*Enum); ok && en.Origin != nil && en.Origin == c.prelude("Option") {
		if len(en.Args) == 1 && en.Args[0] != nil && !isInvalid(en.Args[0]) {
			return en.Args[0]
		}
		return nil
	}
	if !isInvalid(t) {
		c.errorf(e.At(), "", "%s needs an Option, not %s", fname, typeStr(t))
	}
	return nil
}

// comparableElem reports an error when the items of lt cannot be compared
// with ==.
func (c *checker) comparableElem(e syntax.Expr, lt *List, fname string) {
	if hasFn(lt.Elem) {
		c.errorf(e.At(), "", "%s compares items with ==, but functions cannot be compared", fname)
	}
}

func predicate(name, doc string, ret Type) *builtin {
	return &builtin{params: []string{"xs", "keep"}, doc: doc, check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
		lt := c.listArg(a[0], name)
		if lt == nil {
			c.expr(a[1], nil)
			return ret
		}
		c.fnArg(a[1], []Type{lt.Elem}, tBool, name)
		return ret
	}}
}

func optionTest(name, doc string) *builtin {
	return &builtin{params: []string{"opt"}, doc: doc, check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
		c.optionArg(a[0], name)
		return tBool
	}}
}

func padCheck(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
	c.argType(a[0], tStr, "s")
	c.argType(a[1], tInt, "width")
	return tStr
}

// pathFn is a built-in that takes one path and uses a file effect on it.
func pathFn(name, doc, effect string, ret func(c *checker) Type) *builtin {
	return &builtin{params: []string{"path"}, doc: doc, check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
		c.argType(a[0], tStr, "path")
		c.useEffect(syntax.Effect{Name: effect, Arg: cleanPath(literalOr(a[0]))}, e.P, name)
		return ret(c)
	}}
}

// execArgs checks the program and arguments of exec and exec_live. The
// effect names the program when it is written as text, like proc(go).
func (c *checker) execArgs(e *syntax.Call, a []syntax.Expr, name string) {
	c.argType(a[0], tStr, "cmd")
	c.argType(a[1], &List{Elem: tStr}, "args")
	c.useEffect(syntax.Effect{Name: "proc", Arg: literalOr(a[0])}, e.P, name)
}

func strFn(params []string, doc string, ret Type) *builtin {
	return &builtin{params: params, doc: doc, check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
		for i := range a {
			c.argType(a[i], tStr, params[i])
		}
		return ret
	}}
}

func parseCheck(ok Type) func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
	return func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
		c.argType(a[0], tStr, "s")
		return &Result{Ok: ok, Err: c.prelude("ParseError")}
	}
}

func joinCheck(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
	c.argType(a[0], &List{Elem: tStr}, "xs")
	c.argType(a[1], tStr, "sep")
	return tStr
}

func repeatCheck(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
	c.argType(a[0], tStr, "s")
	c.argType(a[1], tInt, "n")
	return tStr
}

func decToInt(name, doc string) *builtin {
	return &builtin{params: []string{"x"}, doc: doc, check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
		t := c.expr(a[0], nil)
		if b, ok := t.(*Basic); ok && b.Name == "Dec" {
			return &Basic{Name: "Int", Unit: b.Unit}
		}
		if !isInvalid(t) {
			c.errorf(a[0].At(), "", "%s needs a Dec, not %s", name, typeStr(t))
		}
		return tInvalid
	}}
}

func minMax(name string) *builtin {
	return &builtin{params: []string{"a", "b"}, doc: "the " + map[string]string{"min": "smaller", "max": "larger"}[name] + " of two values", check: func(c *checker, e *syntax.Call, a []syntax.Expr, _ Type) Type {
		t := c.expr(a[0], nil)
		if !isNum(t) && !isBasic(t, "Str") && !isInvalid(t) {
			c.errorf(a[0].At(), "", "%s needs numbers or Str, not %s", name, typeStr(t))
		}
		c.argType(a[1], t, "b")
		return t
	}}
}
