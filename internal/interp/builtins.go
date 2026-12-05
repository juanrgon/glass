package interp

import (
	"fmt"
	"io"
	"math"
	"math/big"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/syntax"
)

var decPattern = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// need checks at runtime that the running function listed an effect. The
// checker already proved the effect kind is listed; this catches values
// only known at runtime, like a host built from a string.
func (m *machine) need(eff syntax.Effect, pos syntax.Pos) {
	if m.rt.Sandbox {
		return
	}
	f := m.top()
	for _, d := range f.uses {
		if check.Covers(d, eff) {
			return
		}
	}
	var allowed []string
	for _, d := range f.uses {
		if d.Name == eff.Name {
			allowed = append(allowed, d.String())
		}
	}
	m.fail(pos, []string{"its signature allows: " + strings.Join(allowed, ", ")},
		"%s tried to use %s, which its signature does not allow", f.name, eff)
}

func (m *machine) prelude(enum, variant string, args ...Value) Value {
	return &EnumV{Enum: enum, Variant: variant, Args: args}
}

func ok(v Value) Value  { return &Result{Ok: true, V: v} }
func bad(v Value) Value { return &Result{Ok: false, V: v} }

func (m *machine) builtin(name string, e *syntax.Call, en *env) Value {
	args := make([]Value, len(e.Args))
	for i, a := range e.Args {
		if !a.Mut {
			args[i] = m.eval(a.Value, en)
		}
	}
	mutCell := func(i int) *cell { return en.lookup(e.Args[i].Value.(*syntax.Name).Name) }
	str := func(i int) string { return string(args[i].(Str)) }
	list := func(i int) *List { return args[i].(*List) }
	p := e.P

	switch name {
	case "print":
		m.need(syntax.Effect{Name: "console"}, p)
		fmt.Fprintln(m.rt.Out, Show(args[0]))
		return UnitV{}
	case "stdin":
		m.need(syntax.Effect{Name: "console"}, p)
		if m.rt.Sandbox || m.rt.In == nil {
			return Str("")
		}
		if m.rt.stdin == nil {
			b, _ := io.ReadAll(m.rt.In)
			s := string(b)
			m.rt.stdin = &s
		}
		return Str(*m.rt.stdin)
	case "len":
		if s, isStr := args[0].(Str); isStr {
			return Int{N: int64(len([]rune(string(s))))}
		}
		return Int{N: int64(len(list(0).Items))}
	case "push":
		c := mutCell(0)
		old := c.v.(*List)
		v := args[1]
		if !old.claimed && len(old.Items) < cap(old.Items) {
			old.claimed = true
			c.v = &List{Items: append(old.Items, v)}
		} else {
			items := make([]Value, len(old.Items), len(old.Items)*2+4)
			copy(items, old.Items)
			c.v = &List{Items: append(items, v)}
		}
		return UnitV{}
	case "sort":
		c := mutCell(0)
		items := append([]Value(nil), c.v.(*List).Items...)
		sort.SliceStable(items, func(i, j int) bool { return compare(items[i], items[j]) < 0 })
		c.v = &List{Items: items}
		return UnitV{}
	case "sort_by":
		c := mutCell(0)
		items := append([]Value(nil), c.v.(*List).Items...)
		keys := make([]Value, len(items))
		for i, v := range items {
			keys[i] = m.callValue(args[1], []Value{v}, p)
		}
		idx := make([]int, len(items))
		for i := range idx {
			idx[i] = i
		}
		sort.SliceStable(idx, func(i, j int) bool { return compare(keys[idx[i]], keys[idx[j]]) < 0 })
		sorted := make([]Value, len(items))
		for i, k := range idx {
			sorted[i] = items[k]
		}
		c.v = &List{Items: sorted}
		return UnitV{}
	case "reverse":
		src := list(0).Items
		items := make([]Value, len(src))
		for i, v := range src {
			items[len(src)-1-i] = v
		}
		return &List{Items: items}
	case "map":
		var items []Value
		for _, v := range list(0).Items {
			items = append(items, m.callValue(args[1], []Value{v}, p))
		}
		return &List{Items: items}
	case "filter":
		var items []Value
		for _, v := range list(0).Items {
			if bool(m.callValue(args[1], []Value{v}, p).(Bool)) {
				items = append(items, v)
			}
		}
		return &List{Items: items}
	case "fold":
		acc := args[1]
		for _, v := range list(0).Items {
			acc = m.callValue(args[2], []Value{acc, v}, p)
		}
		return acc
	case "sum":
		t, _ := m.prog.TypeOf(e).(*check.Basic)
		unit := ""
		if t != nil {
			unit = t.Unit
		}
		if t != nil && t.Name == "Dec" {
			r := new(big.Rat)
			for _, v := range list(0).Items {
				r.Add(r, v.(Dec).R)
			}
			return Dec{R: r, Unit: unit}
		}
		var n int64
		for _, v := range list(0).Items {
			n = m.add(n, v.(Int).N, p)
		}
		return Int{N: n, Unit: unit}
	case "contains":
		if s, isStr := args[0].(Str); isStr {
			return Bool(strings.Contains(string(s), str(1)))
		}
		for _, v := range list(0).Items {
			if Equal(v, args[1]) {
				return Bool(true)
			}
		}
		return Bool(false)
	case "split":
		if str(1) == "" {
			m.fail(p, nil, "split needs a separator; use chars(s) to get single characters")
		}
		return strList(strings.Split(str(0), str(1)))
	case "join":
		var parts []string
		for _, v := range list(0).Items {
			parts = append(parts, string(v.(Str)))
		}
		return Str(strings.Join(parts, str(1)))
	case "trim":
		return Str(strings.TrimSpace(str(0)))
	case "upper":
		return Str(strings.ToUpper(str(0)))
	case "lower":
		return Str(strings.ToLower(str(0)))
	case "lines":
		s := strings.TrimSuffix(str(0), "\n")
		if s == "" {
			return &List{}
		}
		return strList(strings.Split(s, "\n"))
	case "chars":
		var parts []string
		for _, r := range str(0) {
			parts = append(parts, string(r))
		}
		return strList(parts)
	case "repeat":
		n := args[1].(Int).N
		if n < 0 {
			m.fail(p, nil, "repeat needs a count of 0 or more, not %d", n)
		}
		return Str(strings.Repeat(str(0), int(n)))
	case "parse_int":
		n, err := strconv.ParseInt(str(0), 10, 64)
		if err != nil {
			return bad(m.prelude("ParseError", "Invalid", args[0]))
		}
		return ok(Int{N: n})
	case "parse_dec":
		if !decPattern.MatchString(str(0)) {
			return bad(m.prelude("ParseError", "Invalid", args[0]))
		}
		r, _ := new(big.Rat).SetString(str(0))
		return ok(Dec{R: r})
	case "str":
		return Str(Show(args[0]))
	case "dec":
		i := args[0].(Int)
		return Dec{R: new(big.Rat).SetInt64(i.N), Unit: i.Unit}
	case "round", "floor":
		d := args[0].(Dec)
		num := new(big.Int).Set(d.R.Num())
		den := d.R.Denom()
		q := new(big.Int)
		if name == "floor" {
			q.Div(num, den) // Euclidean division rounds down for a positive divisor
		} else {
			abs := new(big.Int).Abs(num)
			r := new(big.Int)
			q.QuoRem(abs, den, r)
			if r.Mul(r, big.NewInt(2)).Cmp(den) >= 0 {
				q.Add(q, big.NewInt(1))
			}
			if num.Sign() < 0 {
				q.Neg(q)
			}
		}
		if !q.IsInt64() {
			m.fail(p, nil, "%s(%s) is too big for Int", name, Repr(d))
		}
		return Int{N: q.Int64(), Unit: d.Unit}
	case "div":
		a, b := args[0].(Int), args[1].(Int)
		if b.N == 0 {
			m.fail(p, nil, "div by zero")
		}
		if a.N == math.MinInt64 && b.N == -1 {
			m.fail(p, nil, "Int overflow")
		}
		q := a.N / b.N
		if a.N%b.N != 0 && (a.N < 0) != (b.N < 0) {
			q--
		}
		unit := a.Unit
		if b.Unit == a.Unit {
			unit = ""
		}
		return Int{N: q, Unit: unit}
	case "abs":
		switch v := args[0].(type) {
		case Int:
			if v.N == math.MinInt64 {
				m.fail(p, nil, "Int overflow")
			}
			if v.N < 0 {
				return Int{N: -v.N, Unit: v.Unit}
			}
			return v
		case Dec:
			return Dec{R: new(big.Rat).Abs(v.R), Unit: v.Unit}
		}
	case "min":
		if compare(args[1], args[0]) < 0 {
			return args[1]
		}
		return args[0]
	case "max":
		if compare(args[1], args[0]) > 0 {
			return args[1]
		}
		return args[0]
	case "now":
		m.need(syntax.Effect{Name: "clock"}, p)
		if m.rt.Sandbox || m.rt.Now == nil {
			return Int{N: 0}
		}
		return Int{N: m.rt.Now()}
	case "random":
		m.need(syntax.Effect{Name: "random"}, p)
		lo, hi := args[0].(Int).N, args[1].(Int).N
		if hi <= lo {
			m.fail(p, nil, "random needs lo < hi, but got %d and %d", lo, hi)
		}
		return Int{N: lo + m.rt.rand.Int63n(hi-lo)}
	case "read_file":
		fp := path.Clean(str(0))
		m.need(syntax.Effect{Name: "fs.read", Arg: fp}, p)
		if m.rt.Sandbox || m.rt.ReadFile == nil {
			return bad(m.prelude("IoError", "Denied", Str("files are not available here")))
		}
		s, err := m.rt.ReadFile(fp)
		if err != nil {
			return bad(m.prelude("IoError", "NotFound", Str(err.Error())))
		}
		return ok(Str(s))
	case "write_file":
		fp := path.Clean(str(0))
		m.need(syntax.Effect{Name: "fs.write", Arg: fp}, p)
		if m.rt.Sandbox || m.rt.WriteFile == nil {
			return bad(m.prelude("IoError", "Denied", Str("files are not available here")))
		}
		if err := m.rt.WriteFile(fp, str(1)); err != nil {
			return bad(m.prelude("IoError", "Failed", Str(err.Error())))
		}
		return ok(UnitV{})
	case "http_get":
		u, err := url.Parse(str(0))
		if err != nil || u.Host == "" {
			return bad(m.prelude("NetError", "Failed", Str("not a valid URL: "+str(0))))
		}
		m.need(syntax.Effect{Name: "net", Arg: u.Hostname()}, p)
		if m.rt.Sandbox || m.rt.HTTPGet == nil {
			return bad(m.prelude("NetError", "Offline"))
		}
		body, status, err := m.rt.HTTPGet(str(0))
		if err != nil {
			return bad(m.prelude("NetError", "Failed", Str(err.Error())))
		}
		if status < 200 || status > 299 {
			return bad(m.prelude("NetError", "Status", Int{N: int64(status)}))
		}
		return ok(Str(body))
	case "db_get":
		m.need(syntax.Effect{Name: "db.read", Arg: str(0)}, p)
		v, found := m.rt.db[str(0)][str(1)]
		if !found {
			return bad(m.prelude("DbError", "Missing", args[1]))
		}
		return ok(Str(v))
	case "db_put":
		m.need(syntax.Effect{Name: "db.write", Arg: str(0)}, p)
		if m.rt.db[str(0)] == nil {
			m.rt.db[str(0)] = map[string]string{}
		}
		m.rt.db[str(0)][str(1)] = str(2)
		return UnitV{}
	case "db_keys":
		m.need(syntax.Effect{Name: "db.read", Arg: str(0)}, p)
		var keys []string
		for k := range m.rt.db[str(0)] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return strList(keys)
	case "panic":
		m.fail(p, nil, "panic: %s", str(0))
	}
	m.fail(p, nil, "unknown built-in %s", name)
	return nil
}

func strList(ss []string) *List {
	items := make([]Value, len(ss))
	for i, s := range ss {
		items[i] = Str(s)
	}
	return &List{Items: items}
}
