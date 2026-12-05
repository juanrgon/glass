// Package rt is the runtime library linked into every compiled Glass
// program. The compiler copies these files next to the generated code, so
// this package must only import the Go standard library.
package rt

import (
	"bufio"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path"
	"strings"
)

// Unit is the Glass value ().
type Unit struct{}

// Range is lo..hi, not including hi.
type Range struct{ Lo, Hi int64 }

// Pos is a place in a Glass source file.
type Pos struct {
	File      string
	Line, Col int32
}

func (p Pos) String() string { return fmt.Sprintf("%d:%d", p.Line, p.Col) }

// Effect is one entry in a uses clause.
type Effect struct{ Name, Arg string }

func (e Effect) String() string {
	if e.Arg == "" {
		return e.Name
	}
	return e.Name + "(" + e.Arg + ")"
}

// FnInfo describes a compiled function, for error messages and effect
// checks.
type FnInfo struct {
	Name string
	File string
	Uses []Effect
}

// Positions and Fns are filled in by the generated program.
var (
	Positions []Pos
	Fns       []FnInfo
)

// Init registers the tables a generated program uses.
func Init(positions []Pos, fns []FnInfo) {
	Positions, Fns = positions, fns
}

type frame struct {
	fn   int32 // index into Fns, or -1 for the base frame
	call int32 // position in the caller where this frame was called
}

var (
	stack    []frame
	baseName string
	baseFile string
	steps    int64

	// MaxSteps stops runaway loops. Zero means no limit.
	MaxSteps int64
	// Sandbox is set while examples run: files and network return errors,
	// the clock reads 0, random numbers are seeded, and the database
	// starts empty.
	Sandbox bool
	// Out receives printed text.
	Out io.Writer = io.Discard
	// In is standard input.
	In io.Reader

	stdin   *string
	rng     = rand.New(rand.NewSource(1))
	db      = map[string]map[string]string{}
	exitFns []func()
)

func reset(name, file string) {
	stack = append(stack[:0], frame{fn: -1})
	baseName, baseFile = name, file
	steps = 0
	stdin = nil
	rng = rand.New(rand.NewSource(1))
	db = map[string]map[string]string{}
}

func frameName(f frame) string {
	if f.fn < 0 {
		return baseName
	}
	return Fns[f.fn].Name
}

func frameFile(f frame) string {
	if f.fn < 0 {
		return baseFile
	}
	return Fns[f.fn].File
}

// Error is a runtime error that stops a program.
type Error struct {
	Msg    string
	File   string
	Pos    Pos
	Detail []string
	Stack  []string
}

func (e *Error) Error() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s:%s: %s", e.File, e.Pos, e.Msg)
	for _, d := range e.Detail {
		sb.WriteString("\n    " + d)
	}
	// Deep recursion repeats the same line thousands of times; show it
	// once with a count.
	for i := 0; i < len(e.Stack); {
		j := i + 1
		for j < len(e.Stack) && e.Stack[j] == e.Stack[i] {
			j++
		}
		sb.WriteString("\n    at " + e.Stack[i])
		if n := j - i - 1; n > 0 {
			fmt.Fprintf(&sb, "\n    ... the same line %d more time%s", n, plural(n))
		}
		i = j
	}
	return sb.String()
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func posAt(i int32) Pos {
	if i < 0 || int(i) >= len(Positions) {
		return Pos{}
	}
	return Positions[i]
}

// Fail stops the program with a runtime error at a position.
func Fail(pos int32, detail []string, format string, args ...any) {
	e := &Error{Msg: fmt.Sprintf(format, args...), Pos: posAt(pos), Detail: detail}
	if n := len(stack); n > 0 {
		e.File = frameFile(stack[n-1])
		for i := n - 1; i > 0; i-- {
			f, caller := stack[i], stack[i-1]
			if caller.fn < 0 && baseName == "<start>" {
				continue
			}
			e.Stack = append(e.Stack, fmt.Sprintf("%s, called from %s at %s:%s",
				frameName(f), frameName(caller), frameFile(caller), posAt(f.call)))
		}
	}
	panic(e)
}

// Step counts work so an endless loop in an example fails instead of
// hanging.
func Step(pos int32) {
	steps++
	if MaxSteps > 0 && steps > MaxSteps {
		Fail(pos, nil, "stopped after %d steps; this may be an endless loop", MaxSteps)
	}
}

// Enter enters a function. call is the position of the call.
func Enter(fn, call int32) {
	Step(call)
	if len(stack) > 10_000 {
		Fail(call, nil, "too many nested calls (over 10000); this may be endless recursion")
	}
	stack = append(stack, frame{fn: fn, call: call})
}

// Leave leaves a function.
func Leave() { stack = stack[:len(stack)-1] }

func covers(d, req Effect) bool {
	if d.Name != req.Name {
		return false
	}
	return d.Arg == "" || req.Arg == "*" || d.Arg == req.Arg ||
		((req.Name == "fs.read" || req.Name == "fs.write") && strings.HasPrefix(req.Arg, strings.TrimSuffix(d.Arg, "/")+"/"))
}

// Need checks at runtime that the running function listed an effect. The
// checker already proved the effect kind is listed; this catches values
// only known at runtime, like a host built from a string.
func Need(name, arg string, pos int32) {
	if Sandbox || len(stack) == 0 {
		return
	}
	f := stack[len(stack)-1]
	var uses []Effect
	if f.fn >= 0 {
		uses = Fns[f.fn].Uses
	}
	eff := Effect{Name: name, Arg: arg}
	var allowed []string
	for _, d := range uses {
		if covers(d, eff) {
			return
		}
		if d.Name == name {
			allowed = append(allowed, d.String())
		}
	}
	Fail(pos, []string{"its signature allows: " + strings.Join(allowed, ", ")},
		"%s tried to use %s, which its signature does not allow", frameName(f), eff)
}

// Catch runs f and returns the Glass runtime error it stopped with, if any.
func Catch(f func()) (err *Error) {
	depth := len(stack)
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*Error); ok {
				err = e
				stack = stack[:depth]
				return
			}
			panic(r)
		}
	}()
	f()
	return nil
}

// Show adds "src is value" to out, unless computing the value fails.
func Show(out *[]string, src string, value func() string) {
	var s string
	if Catch(func() { s = value() }) == nil {
		*out = append(*out, src+" is "+s)
	}
}

// TryBool evaluates a condition, treating a runtime error as true. It is
// used to decide which side of an "and" to explain.
func TryBool(f func() bool) bool {
	v := true
	Catch(func() { v = f() })
	return v
}

// RunMain runs a compiled program's main function and returns the exit
// code. main returns a message when it ends with an error.
func RunMain(entry string, main func() (string, int)) int {
	w := bufio.NewWriterSize(os.Stdout, 64<<10)
	Out, In = w, os.Stdin
	reset("<start>", entry)
	code := 0
	err := Catch(func() {
		msg, c := main()
		if msg != "" {
			w.Flush()
			fmt.Fprintln(os.Stderr, msg)
			c = 1
		}
		code = c
	})
	w.Flush()
	for _, f := range exitFns {
		f()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return code
}

// Print writes a line of text.
func Print(s string, pos int32) Unit {
	Need("console", "", pos)
	io.WriteString(Out, s)
	io.WriteString(Out, "\n")
	return Unit{}
}

// Stdin returns all of standard input.
func Stdin(pos int32) string {
	Need("console", "", pos)
	if Sandbox || In == nil {
		return ""
	}
	if stdin == nil {
		if f, ok := Out.(*bufio.Writer); ok {
			f.Flush()
		}
		b, _ := io.ReadAll(In)
		s := string(b)
		stdin = &s
	}
	return *stdin
}

// ExitCode checks the Int that main returned and gives it as an exit code.
func ExitCode(n int64, pos int32) int {
	if n < 0 || n > 255 {
		Fail(pos, nil, "main returned %d, but an exit code must be from 0 to 255", n)
	}
	return int(n)
}

// Env reads an environment variable. In examples nothing is set, so they
// give the same result on every machine.
func Env(name string, pos int32) (string, bool) {
	Need("env", name, pos)
	if Sandbox {
		return "", false
	}
	return os.LookupEnv(name)
}

// Now returns milliseconds since 1970.
func Now(pos int32) int64 {
	Need("clock", "", pos)
	if Sandbox {
		return 0
	}
	return nowMillis()
}

// Random returns a number from lo up to but not including hi.
func Random(lo, hi int64, pos int32) int64 {
	Need("random", "", pos)
	if hi <= lo {
		Fail(pos, nil, "random needs lo < hi, but got %d and %d", lo, hi)
	}
	return lo + rng.Int63n(hi-lo)
}

// Panic stops the program with a message.
func Panic(msg string, pos int32) {
	Fail(pos, nil, "panic: %s", msg)
}

// CleanPath tidies a file path the way the checker does.
func CleanPath(p string) string { return path.Clean(p) }

// ReadFile reads a file. It returns the text, or an error kind (NotFound
// or Denied) and message.
func ReadFile(p string, pos int32) (text, kind, msg string) {
	fp := path.Clean(p)
	Need("fs.read", fp, pos)
	if Sandbox {
		return "", "Denied", "files are not available here"
	}
	b, err := os.ReadFile(fp)
	if err != nil {
		return "", "NotFound", err.Error()
	}
	return string(b), "", ""
}

// WriteFile writes a file. It returns an error kind and message on failure.
func WriteFile(p, text string, pos int32) (kind, msg string) {
	fp := path.Clean(p)
	Need("fs.write", fp, pos)
	if Sandbox {
		return "Denied", "files are not available here"
	}
	if err := os.WriteFile(fp, []byte(text), 0o644); err != nil {
		return "Failed", err.Error()
	}
	return "", ""
}

// DbGet reads a value from the in-memory database.
func DbGet(table, key string, pos int32) (string, bool) {
	Need("db.read", table, pos)
	v, ok := db[table][key]
	return v, ok
}

// DbPut stores a value in the in-memory database.
func DbPut(table, key, value string, pos int32) Unit {
	Need("db.write", table, pos)
	if db[table] == nil {
		db[table] = map[string]string{}
	}
	db[table][key] = value
	return Unit{}
}

// DbKeys lists the keys of a table, sorted.
func DbKeys(table string, pos int32) List[string] {
	Need("db.read", table, pos)
	keys := make([]string, 0, len(db[table]))
	for k := range db[table] {
		keys = append(keys, k)
	}
	sortStrings(keys)
	return ListOf(keys...)
}

// HTTPGet fetches a URL. It is set by http.go when a program uses the
// network, so programs that don't never link the HTTP client.
var HTTPGet func(url string) (body string, status int, err error)
