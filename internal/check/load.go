package check

import (
	"fmt"
	"path"
	"sort"

	"github.com/juanrgon/glass/internal/syntax"
)

// Prelude holds the types every program can use without importing them:
// Option, and the error enums that built-in functions return.
const Prelude = `enum Option[T] {
	Some(T)
	None
}

enum IoError {
	NotFound(Str)
	Denied(Str)
	Failed(Str)
}

enum NetError {
	Offline
	Status(Int)
	Failed(Str)
}

enum ParseError {
	Invalid(Str)
}

enum DbError {
	Missing(Str)
}

enum ProcError {
	NotFound(Str)
	Denied(Str)
	Failed(Str)
}

type ProcOutput {
	code: Int
	stdout: Str
	stderr: Str
}
`

// Module is one .glass file in a program.
type Module struct {
	Name string // file name without .glass
	Path string
	File *syntax.File

	fns    map[string]*FnInfo
	types  map[string]Type
	units  map[string]bool
	consts map[string]*ConstInfo
}

// ConstInfo describes a top-level constant.
type ConstInfo struct {
	Decl   *syntax.ConstDecl
	Type   Type // nil until checked
	Module *Module

	checking bool
}

// Const looks up a constant visible in this module, including imports.
func (m *Module) Const(name string) *ConstInfo { return m.consts[name] }

// FnInfo describes a top-level function.
type FnInfo struct {
	Decl       *syntax.FnDecl
	Type       *Fn
	Module     *Module
	TypeParams []*TypeVar
}

// Fn looks up a function visible in this module, including imports.
func (m *Module) Fn(name string) *FnInfo { return m.fns[name] }

// Type looks up a record or enum type visible in this module.
func (m *Module) Type(name string) Type { return m.types[name] }

// Covers reports whether a declared effect allows a needed one.
func Covers(declared, needed syntax.Effect) bool { return covers(declared, needed) }

// Program is a set of modules loaded from one entry file.
type Program struct {
	Entry   *Module
	Modules map[string]*Module
	Prelude *Module

	types    map[syntax.Expr]Type
	lets     map[*syntax.LetStmt]Type
	typeArgs map[*syntax.Call][]Type
	methods  map[*syntax.Call]*syntax.Call
}

// Method returns the plain call f(x, a) that a method call x.f(a) stands
// for, or nil if call is not a method call. Types are recorded for the
// returned call.
func (p *Program) Method(call *syntax.Call) *syntax.Call { return p.methods[call] }

// TypeArgs returns the type arguments a call to a generic function was
// checked with, in the order of the function's type parameters. They may
// mention the type parameters of the function the call is in.
func (p *Program) TypeArgs(call *syntax.Call) []Type { return p.typeArgs[call] }

// TypeOf returns the checked type of an expression, or nil.
func (p *Program) TypeOf(e syntax.Expr) Type { return p.types[e] }

// LetType returns the checked type of a let or var.
func (p *Program) LetType(s *syntax.LetStmt) Type { return p.lets[s] }

// Sorted returns the modules in a stable order, entry first.
func (p *Program) Sorted() []*Module {
	var ms []*Module
	for _, m := range p.Modules {
		if m != p.Entry {
			ms = append(ms, m)
		}
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].Name < ms[j].Name })
	return append([]*Module{p.Entry}, ms...)
}

// Reader reads a file by path.
type Reader func(path string) (string, error)

// Load parses the entry file and every file it imports with use.
// Imported modules live next to the entry file: use money.{x} loads
// money.glass from the same folder.
func Load(read Reader, entry string) (*Program, error) {
	pre, err := syntax.ParseFile("<prelude>", Prelude)
	if err != nil {
		panic(err)
	}
	prog := &Program{Modules: map[string]*Module{}, Prelude: &Module{Name: "<prelude>", File: pre}}
	dir := path.Dir(entry)
	var load func(p string, from *syntax.UseDecl, fromFile string) (*Module, error)
	load = func(p string, from *syntax.UseDecl, fromFile string) (*Module, error) {
		name := trimExt(path.Base(p))
		if m, ok := prog.Modules[name]; ok {
			return m, nil
		}
		src, err := read(p)
		if err != nil {
			if from != nil {
				return nil, &syntax.Error{File: fromFile, Pos: from.Start,
					Msg:  fmt.Sprintf("cannot find module %q", from.Module),
					Hint: fmt.Sprintf("expected a file named %s next to this one", path.Base(p))}
			}
			return nil, err
		}
		f, err := syntax.ParseFile(p, src)
		if err != nil {
			return nil, err
		}
		m := &Module{Name: name, Path: p, File: f}
		prog.Modules[name] = m
		for _, d := range f.Decls {
			if u, ok := d.(*syntax.UseDecl); ok {
				if _, err := load(path.Join(dir, u.Module+".glass"), u, p); err != nil {
					return nil, err
				}
			}
		}
		return m, nil
	}
	m, err := load(entry, nil, "")
	if err != nil {
		return nil, err
	}
	prog.Entry = m
	return prog, nil
}

// LoadSource loads a program from a single in-memory file.
func LoadSource(name, src string) (*Program, error) {
	return Load(func(p string) (string, error) {
		if p == name {
			return src, nil
		}
		return "", fmt.Errorf("no file %s", p)
	}, name)
}

func trimExt(s string) string {
	if ext := path.Ext(s); ext != "" {
		return s[:len(s)-len(ext)]
	}
	return s
}
