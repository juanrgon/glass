// Package compile turns a checked Glass program into Go source, then into
// a native binary with the Go toolchain.
package compile

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/syntax"
)

// Mode says what kind of binary to build.
type Mode int

const (
	// Program builds a binary that runs main.
	Program Mode = iota
	// Tests builds a binary that runs every example in the entry file.
	Tests
)

// ExampleMaxSteps limits how long one example may run, so an endless loop
// fails the example instead of hanging.
var ExampleMaxSteps int64 = 50_000_000

type gen struct {
	prog *check.Program
	mode Mode

	typeIDs  map[string]int
	declared map[string]bool

	types   strings.Builder
	helpers strings.Builder
	funcs   strings.Builder
	consts  strings.Builder

	positions []string
	posIdx    map[string]int32
	fnInfos   []string
	fnNames   map[*syntax.FnDecl]string
	fnIdx     map[*syntax.FnDecl]int32
	decs      map[string]string

	// constNames gives the Go getter of each constant that was read.
	constNames map[*check.ConstInfo]string
	tmpN       int

	// Generic functions are written once per set of type arguments, as
	// calls to them are found.
	instances map[string]string
	pending   []pendingInst

	needHTTP bool
}

type pendingInst struct {
	fi    *check.FnInfo
	name  string
	subst map[*check.TypeVar]check.Type
}

// maxInstances stops generic code that would need endless versions, like
// a function that calls itself with List[T] in place of T.
const maxInstances = 2000

// instance returns the Go name of a generic function for some type
// arguments, queueing it to be written if it is new.
func (g *gen) instance(fi *check.FnInfo, args []check.Type) (string, map[*check.TypeVar]check.Type) {
	subst := map[*check.TypeVar]check.Type{}
	for i, tv := range fi.TypeParams {
		subst[tv] = args[i]
	}
	k := fmt.Sprintf("%d%s", g.fnIdx[fi.Decl], g.argKeys(args))
	if name, ok := g.instances[k]; ok {
		return name, subst
	}
	if len(g.instances) >= maxInstances {
		g.fail("%s: %s needs more than %d versions for different types; it may call itself with an ever bigger type",
			fi.Module.Path, fi.Decl.Name, maxInstances)
	}
	name := fmt.Sprintf("%s_%d", g.fnNames[fi.Decl], len(g.instances))
	g.instances[k] = name
	g.pending = append(g.pending, pendingInst{fi: fi, name: name, subst: subst})
	return name, subst
}

// drain writes queued generic instances until none are left.
func (g *gen) drain() {
	for len(g.pending) > 0 {
		p := g.pending[0]
		g.pending = g.pending[1:]
		g.fnDecl(p.fi, p.name, p.subst)
	}
}

// Error is a problem found while generating code. It points at Glass
// source, like a checker error.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

// Generate returns the Go source for a checked program, and whether the
// program uses the network.
func Generate(prog *check.Program, mode Mode) (src string, needHTTP bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*Error); ok {
				err = e
				return
			}
			panic(r)
		}
	}()
	g := &gen{
		prog: prog, mode: mode,
		typeIDs: map[string]int{}, declared: map[string]bool{},
		posIdx: map[string]int32{}, fnNames: map[*syntax.FnDecl]string{},
		fnIdx: map[*syntax.FnDecl]int32{}, decs: map[string]string{},
		instances: map[string]string{}, constNames: map[*check.ConstInfo]string{},
	}
	return g.program(), g.needHTTP, nil
}

func (g *gen) fail(format string, args ...any) {
	panic(&Error{Msg: fmt.Sprintf(format, args...)})
}

// pos returns the index of a source position in the positions table.
func (g *gen) pos(file string, p syntax.Pos) string {
	k := fmt.Sprintf("%s:%d:%d", file, p.Line, p.Col)
	if n, ok := g.posIdx[k]; ok {
		return strconv.Itoa(int(n))
	}
	n := int32(len(g.positions))
	g.posIdx[k] = n
	g.positions = append(g.positions, fmt.Sprintf("{File: %s, Line: %d, Col: %d}", syntax.Quote(file), p.Line, p.Col))
	return strconv.Itoa(int(n))
}

// addFn adds an entry to the function table and returns its index.
func (g *gen) addFn(name, file string, uses []syntax.Effect) int32 {
	var effs []string
	for _, u := range uses {
		effs = append(effs, fmt.Sprintf("{Name: %s, Arg: %s}", syntax.Quote(u.Name), syntax.Quote(u.Arg)))
	}
	use := "nil"
	if len(effs) > 0 {
		use = "[]rt.Effect{" + strings.Join(effs, ", ") + "}"
	}
	g.fnInfos = append(g.fnInfos, fmt.Sprintf("{Name: %s, File: %s, Uses: %s}", syntax.Quote(name), syntax.Quote(file), use))
	return int32(len(g.fnInfos) - 1)
}

func (g *gen) dec(text string) string {
	if n, ok := g.decs[text]; ok {
		return n
	}
	n := fmt.Sprintf("_dec%d", len(g.decs))
	g.decs[text] = n
	fmt.Fprintf(&g.consts, "var %s = rt.DecLit(%s)\n", n, syntax.Quote(text))
	return n
}

func (g *gen) program() string {
	mods := g.prog.Sorted()
	var fns []*check.FnInfo
	for _, m := range mods {
		for _, d := range m.File.Decls {
			if fd, ok := d.(*syntax.FnDecl); ok {
				if fi := m.Fn(fd.Name); fi != nil && fi.Decl == fd {
					g.fnIdx[fd] = g.addFn(fd.Name, m.Path, fd.Uses)
					g.fnNames[fd] = fmt.Sprintf("f%d_%s", g.fnIdx[fd], fd.Name)
					fns = append(fns, fi)
				}
			}
		}
	}
	for _, fi := range fns {
		if len(fi.TypeParams) == 0 {
			g.fnDecl(fi, g.fnNames[fi.Decl], nil)
		}
	}

	var main strings.Builder
	entry := g.prog.Entry
	switch g.mode {
	case Program:
		info := entry.Fn("main")
		if info == nil || info.Module != entry {
			g.fail("%s has no fn main()", entry.Path)
		}
		// The checker allows main to take the arguments as a List[Str] and
		// to return an exit code as an Int, either one maybe with an error.
		pos := g.pos(entry.Path, info.Decl.Start)
		args := ""
		if len(info.Decl.Params) == 1 {
			args = ", rt.ListOf[string](os.Args[1:]...)"
		}
		call := fmt.Sprintf("%s(%s%s)", g.fnNames[info.Decl], pos, args)
		var body strings.Builder
		ret, val := info.Type.Ret, "r"
		if r, ok := ret.(*check.Result); ok {
			fmt.Fprintf(&body, "\t\tif !r.Ok {\n\t\t\treturn \"main returned an error: \" + %s(r.E), 1\n\t\t}\n", g.reprFn(r.Err))
			ret, val = r.Ok, "r.V"
		}
		if isUnit(ret) {
			body.WriteString("\t\t_ = r\n\t\treturn \"\", 0\n")
		} else {
			fmt.Fprintf(&body, "\t\treturn \"\", rt.ExitCode(%s, %s)\n", val, pos)
		}
		fmt.Fprintf(&main, "func main() {\n\trt.Init(positions, fns)\n\tos.Exit(rt.RunMain(%s, func() (string, int) {\n\t\tr := %s\n%s\t}))\n}\n",
			syntax.Quote(entry.Path), call, body.String())
	case Tests:
		var exs []string
		n := 0
		for _, d := range entry.File.Decls {
			ex, ok := d.(*syntax.ExampleDecl)
			if !ok {
				continue
			}
			name := fmt.Sprintf("ex%d", n)
			n++
			g.exampleDecl(entry, ex, name)
			exs = append(exs, fmt.Sprintf("\t\t{Name: %s, Pos: %s, Run: %s},\n", syntax.Quote(ex.Name), g.pos(entry.Path, ex.Start), name))
		}
		fmt.Fprintf(&main, "func main() {\n\trt.Init(positions, fns)\n\trt.RunExamples(%s, %d, []rt.Example{\n%s\t})\n}\n",
			syntax.Quote(entry.Path), ExampleMaxSteps, strings.Join(exs, ""))
	}
	g.drain()

	var sb strings.Builder
	sb.WriteString("// Code generated by glass. DO NOT EDIT.\n\npackage main\n\nimport (\n\t\"os\"\n\n\t\"glassprog/rt\"\n)\n\nvar _ = os.Exit\n\n")
	sb.WriteString("var positions = []rt.Pos{\n")
	for _, p := range g.positions {
		sb.WriteString("\t" + p + ",\n")
	}
	sb.WriteString("}\n\nvar fns = []rt.FnInfo{\n")
	for _, f := range g.fnInfos {
		sb.WriteString("\t" + f + ",\n")
	}
	sb.WriteString("}\n\n")
	sb.WriteString(g.consts.String())
	sb.WriteString("\n")
	sb.WriteString(g.types.String())
	sb.WriteString(g.helpers.String())
	sb.WriteString(g.funcs.String())
	sb.WriteString(main.String())
	return sb.String()
}

// sortedKeys returns map keys in order, for stable output.
func sortedKeys[V any](m map[string]V) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
