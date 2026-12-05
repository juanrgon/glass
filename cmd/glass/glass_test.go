package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files from the current compiler")

// glassBin is the glass command these tests run. TestMain builds it from
// the Glass source in compiler/, using the Go seed in this folder, so the
// tests always cover the current compiler.
var glassBin string

func TestMain(m *testing.M) {
	flag.Parse()
	dir, err := os.MkdirTemp("", "glass-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := 1
	if err := buildGlass(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
	} else {
		code = m.Run()
	}
	os.RemoveAll(dir)
	os.Exit(code)
}

func buildGlass(dir string) error {
	seed := filepath.Join(dir, "seed")
	cmd := exec.Command("go", "build", "-o", seed, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("building the seed: %v\n%s", err, out)
	}
	glassBin = filepath.Join(dir, "glass")
	cmd = exec.Command(seed, "build", "-o", glassBin, "compiler/glass.glass")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("building compiler/glass.glass: %v\n%s", err, out)
	}
	return nil
}

// result is what one run of the glass command did.
type result struct {
	stdout, stderr string
	code           int
}

// glass runs the glass command in dir with the given input and extra
// environment variables.
func glass(t *testing.T, dir, stdin string, env []string, args ...string) result {
	t.Helper()
	cmd := exec.Command(glassBin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("glass %s: %v", strings.Join(args, " "), err)
		}
		code = ee.ExitCode()
	}
	return result{out.String(), errOut.String(), code}
}

// writeTemp writes files into a new temporary folder and returns it.
func writeTemp(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, src := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// ---- programs and examples ----

// goldenInput is what every program with a main reads from stdin.
const goldenInput = "the cat and the hat\nthe end\n"

// goldenEnv is an environment variable set for every program with a main.
const goldenEnv = "GLASS_GOLDEN_GREETING"

var mainRe = regexp.MustCompile(`(?m)^fn main\(`)

func writeRun(b *strings.Builder, cmd string, r result) {
	fmt.Fprintf(b, "$ %s\n", cmd)
	if r.stdout != "" {
		b.WriteString("--- stdout\n" + r.stdout)
		if !strings.HasSuffix(r.stdout, "\n") {
			b.WriteString("\n[no newline at the end]\n")
		}
	}
	if r.stderr != "" {
		b.WriteString("--- stderr\n" + r.stderr)
		if !strings.HasSuffix(r.stderr, "\n") {
			b.WriteString("\n[no newline at the end]\n")
		}
	}
	fmt.Fprintf(b, "--- exit code %d\n", r.code)
}

// TestGolden runs the examples and main of every sample program and
// compares what happened with the saved results in testdata/golden. Run
// "go test ./cmd/glass -run TestGolden -update" to save new results, then
// read the diff.
func TestGolden(t *testing.T) {
	var files []string
	for _, pattern := range []string{"examples/*.glass", "testdata/programs/*.glass", "testdata/cases/*.glass"} {
		m, _ := filepath.Glob(root + pattern)
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Fatal("no sample programs")
	}
	seen := map[string]bool{}
	for _, f := range files {
		rel := strings.TrimPrefix(filepath.ToSlash(f), root)
		name := strings.TrimSuffix(filepath.Base(f), ".glass")
		if seen[name] {
			t.Fatalf("two sample programs are named %s", name)
		}
		seen[name] = true
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var b strings.Builder
			writeRun(&b, "glass test "+rel, glass(t, root, "", nil, "test", rel))
			if mainRe.Match(src) {
				r := glass(t, root, goldenInput, []string{goldenEnv + "=hello"}, "run", rel, "--name", "Ada")
				b.WriteString("\n")
				writeRun(&b, "glass run "+rel+" --name Ada", r)
			}
			got := b.String()
			path := filepath.Join(root, "testdata", "golden", name+".txt")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if string(want) != got {
				t.Errorf("results differ from %s:\ngot:\n%s\nwant:\n%s", path, got, want)
			}
		})
	}
}

// failure gives the error lines under one failed example in glass test
// output.
func failure(out, file, name string) string {
	head := "FAIL  " + file + ": " + name + "\n"
	i := strings.Index(out, head)
	if i < 0 {
		return ""
	}
	var lines []string
	for _, l := range strings.Split(out[i+len(head):], "\n") {
		if !strings.HasPrefix(l, "      ") {
			break
		}
		lines = append(lines, strings.TrimPrefix(l, "      "))
	}
	return strings.Join(lines, "\n")
}

func TestEndlessLoop(t *testing.T) {
	dir := writeTemp(t, map[string]string{"loop.glass": `fn spin(n: Int) -> Int {
    spin(n + 1)
}

example "forever" {
    var n = 0
    while true {
        n = n + 1
    }
}

example "deep" {
    expect spin(0) == 0
}
`})
	r := glass(t, dir, "", []string{"GLASS_EXAMPLE_MAX_STEPS=100000"}, "test", "loop.glass")
	if r.code != 1 || !strings.Contains(r.stdout, "0 passed, 2 failed") {
		t.Fatalf("want two failures, got:\n%s%s", r.stdout, r.stderr)
	}
	if forever := failure(r.stdout, "loop.glass", "forever"); !strings.Contains(forever, "endless loop") {
		t.Errorf("forever: %s", forever)
	}
	deep := failure(r.stdout, "loop.glass", "deep")
	if !strings.Contains(deep, "too many nested calls") && !strings.Contains(deep, "endless loop") {
		t.Errorf("deep: %s", deep)
	}
	if strings.Count(deep, "\n") > 10 || !strings.Contains(deep, "... the same line") {
		t.Errorf("deep recursion should fold repeated stack lines:\n%s", deep)
	}
}

func TestEndlessGenericVersions(t *testing.T) {
	dir := writeTemp(t, map[string]string{"grow.glass": `fn grow[T](x: T, n: Int) -> Int {
    if n == 0 {
        0
    } else {
        grow([x], n - 1)
    }
}

example "grow" {
    expect grow(1, 3) == 0
}
`})
	r := glass(t, dir, "", nil, "test", "grow.glass")
	if r.code != 1 || !strings.Contains(r.stderr, "grow needs more than") {
		t.Fatalf("want an error about too many versions, got:\n%s%s", r.stdout, r.stderr)
	}
}

func TestRuntimeEffects(t *testing.T) {
	dir := writeTemp(t, map[string]string{"fetch.glass": `fn fetch(host: Str) -> Str or NetError
    uses net(127.0.0.1)
{
    http_get("http://{host}/data")
}

fn main()
    uses console, net(127.0.0.1)
{
    match fetch("127.0.0.1:1") {
        ok(body) => print(body)
        err(e) => print("error")
    }
    match fetch("evil.example.com") {
        ok(body) => print(body)
        err(e) => print("error {e}")
    }
}
`})
	r := glass(t, dir, "", nil, "run", "fetch.glass")
	if r.code == 0 || !strings.Contains(r.stderr, "fetch tried to use net(evil.example.com), which its signature does not allow") {
		t.Fatalf("want a capability error, got code %d: %s", r.code, r.stderr)
	}
	if r.stdout != "error\n" {
		t.Errorf("output = %q", r.stdout)
	}
}

// TestGoQuote checks that the Go code glass writes quotes text the way
// Go itself does.
func TestGoQuote(t *testing.T) {
	texts := []string{
		"plain", `say "hi"`, `back\slash`, "tab\tnew\nline\r", "bell\a\x00\x7f",
		"café", "naïve", "日本語", "emoji 🎉", "\u0085", "\u2028", "\ufeff",
	}
	var b strings.Builder
	b.WriteString("fn main()\n    uses console\n{\n")
	for _, s := range texts {
		b.WriteString("    print(\"")
		for _, c := range s {
			switch c {
			case '"', '\\', '{', '}':
				b.WriteString(`\` + string(c))
			case '\n':
				b.WriteString(`\n`)
			case '\t':
				b.WriteString(`\t`)
			default:
				if c < 0x20 || c == 0x7f || c == 0x85 || c == 0x2028 || c == 0xfeff {
					fmt.Fprintf(&b, "{from_char_code(%d)}", c)
				} else {
					b.WriteRune(c)
				}
			}
		}
		b.WriteString("\")\n")
	}
	b.WriteString("}\n")
	dir := writeTemp(t, map[string]string{"quote.glass": b.String()})
	r := glass(t, dir, "", nil, "build", "-go", "out", "-o", "quote", "quote.glass")
	if r.code != 0 {
		t.Fatalf("build failed:\n%s", r.stderr)
	}
	gen, err := os.ReadFile(filepath.Join(dir, "out", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range texts {
		if strings.ContainsAny(s, "\x00\a\r\x7f\u0085\u2028\ufeff") {
			continue // written with from_char_code, so not one literal
		}
		if q := strconv.Quote(s); !strings.Contains(string(gen), q) {
			t.Errorf("generated code does not contain %s", q)
		}
	}
	run := glass(t, dir, "", nil, "run", "quote.glass")
	if want := strings.Join(texts, "\n") + "\n"; run.stdout != want {
		t.Errorf("printed %q, want %q", run.stdout, want)
	}
}

// ---- checking ----

var wantRe = regexp.MustCompile(`// ERROR "((?:[^"\\]|\\.)*)"`)

// checkErrors runs glass check on one file and gives its errors by line,
// each as the message and hint.
func checkErrors(t *testing.T, dir, file string) map[int][]string {
	t.Helper()
	r := glass(t, dir, "", nil, "check", file)
	headRe := regexp.MustCompile(`^` + regexp.QuoteMeta(file) + `:(\d+):(\d+): (.*)$`)
	got := map[int][]string{}
	line := 0
	for _, l := range strings.Split(r.stderr, "\n") {
		if m := headRe.FindStringSubmatch(l); m != nil {
			line, _ = strconv.Atoi(m[1])
			got[line] = append(got[line], m[3])
			continue
		}
		if hint, ok := strings.CutPrefix(l, "    hint: "); ok && line > 0 {
			msgs := got[line]
			msgs[len(msgs)-1] += " " + hint
		}
	}
	if r.code == 0 && len(got) > 0 || r.code != 0 && len(got) == 0 {
		t.Fatalf("glass check %s: exit code %d with output:\n%s%s", file, r.code, r.stdout, r.stderr)
	}
	return got
}

// TestErrors checks every file in testdata/errors. Each line marked with
// // ERROR "text" must get exactly one error containing that text, and no
// other line may get an error.
func TestErrors(t *testing.T) {
	files, err := filepath.Glob(root + "testdata/errors/*.glass")
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files: %v", err)
	}
	for _, path := range files {
		rel := strings.TrimPrefix(filepath.ToSlash(path), root)
		t.Run(filepath.Base(path), func(t *testing.T) {
			t.Parallel()
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]string{}
			for i, line := range strings.Split(string(src), "\n") {
				if m := wantRe.FindStringSubmatch(line); m != nil {
					want[i+1] = strings.ReplaceAll(m[1], `\"`, `"`)
				}
			}
			got := checkErrors(t, root, rel)
			for line, text := range want {
				msgs := got[line]
				if len(msgs) != 1 || !strings.Contains(msgs[0], text) {
					t.Errorf("line %d: want one error containing %q, got %q", line, text, msgs)
				}
			}
			for line, msgs := range got {
				if _, ok := want[line]; !ok {
					t.Errorf("line %d: unexpected error(s): %q", line, msgs)
				}
			}
		})
	}
}

func TestValidProgramsCheck(t *testing.T) {
	dir := writeTemp(t, map[string]string{"ok.glass": `unit usd

type Item {
    name: Str
    price: Dec[usd]
}

enum Size {
    Small
    Large(Int)
}

fn total(items: List[Item]) -> Dec[usd] {
    sum(map(items, fn(i: Item) -> Dec[usd] { i.price }))
}

fn size_name(s: Size) -> Str {
    match s {
        Small => "small"
        Large(n) => "large {n}"
    }
}

fn first(xs: List[Int]) -> Int or Str {
    if len(xs) == 0 {
        return err("empty")
    }
    ok(xs[0])
}

fn twice(xs: List[Int]) -> Int or Str {
    let a = try first(xs)
    ok(a * 2)
}
`})
	if r := glass(t, dir, "", nil, "check", "ok.glass"); r.code != 0 || r.stdout != "ok: 1 file checked\n" {
		t.Fatalf("got code %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
}

// ---- formatting ----

func formatFiles(t *testing.T) []string {
	var files []string
	for _, pattern := range []string{"examples/*.glass", "testdata/programs/*.glass", "testdata/format/*.glass", "compiler/*.glass"} {
		m, _ := filepath.Glob(root + pattern)
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Fatal("no files")
	}
	return files
}

// TestCommittedFilesAreFormatted keeps examples and the compiler in the
// standard layout.
func TestCommittedFilesAreFormatted(t *testing.T) {
	r := glass(t, root, "", nil, "fmt", "-check", "examples", "testdata/programs", "testdata/cases", "compiler")
	if r.code != 0 {
		t.Errorf("these files are not formatted; run glass fmt -w on them:\n%s%s", r.stdout, r.stderr)
	}
}

// TestIdempotent formats twice and expects the same text, and makes sure
// no comment is lost.
func TestIdempotent(t *testing.T) {
	dir := t.TempDir()
	for i, f := range formatFiles(t) {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		once := glass(t, root, "", nil, "fmt", strings.TrimPrefix(filepath.ToSlash(f), root))
		if once.code != 0 {
			t.Fatalf("%s: %s", f, once.stderr)
		}
		tmp := filepath.Join(dir, fmt.Sprintf("f%d.glass", i))
		if err := os.WriteFile(tmp, []byte(once.stdout), 0o644); err != nil {
			t.Fatal(err)
		}
		twice := glass(t, dir, "", nil, "fmt", filepath.Base(tmp))
		if twice.code != 0 {
			t.Fatalf("%s: formatted code does not parse: %s\n%s", f, twice.stderr, once.stdout)
		}
		if once.stdout != twice.stdout {
			t.Errorf("%s: formatting is not stable", f)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if i := strings.Index(line, "//"); i >= 0 {
				if c := strings.TrimSpace(line[i:]); !strings.Contains(once.stdout, c) {
					t.Errorf("%s: lost comment %q", f, c)
				}
			}
		}
	}
}

func TestMessyInput(t *testing.T) {
	in := `unit usd
fn   total( xs:List[Int[usd]] )->Int[usd]
  needs len(xs)>0   // at least one
{
  let t=sum(xs)   // add them
  if t>100usd {   return 100usd }
  t
}
`
	want := `unit usd

fn total(xs: List[Int[usd]]) -> Int[usd]
    needs len(xs) > 0  // at least one
{
    let t = sum(xs)  // add them
    if t > 100usd {
        return 100usd
    }
    t
}
`
	dir := writeTemp(t, map[string]string{"messy.glass": in})
	if r := glass(t, dir, "", nil, "fmt", "messy.glass"); r.stdout != want {
		t.Errorf("got:\n%s%s\nwant:\n%s", r.stdout, r.stderr, want)
	}
}

func TestExprParens(t *testing.T) {
	cases := [][2]string{
		{"(a + b) * c", "(a + b) * c"},
		{"a + (b * c)", "a + b * c"},
		{"a - (b - c)", "a - (b - c)"},
		{"(a - b) - c", "a - b - c"},
		{"not (a and b)", "not (a and b)"},
		{"(not a) and b", "not a and b"},
		{"-(a + b)", "-(a + b)"},
		{"f(x)[0].name", "f(x)[0].name"},
		{"try (f(x))", "try f(x)"},
		{"1000000", "1_000_000"},
		{`"a{x + 1}\n"`, `"a{x + 1}\n"`},
		{"p with (x: 1)", "p with (x: 1)"},
		{"a == (b == c)", "a == (b == c)"},
		{"xs[i + 1]", "xs[i + 1]"},
		{"ok(())", "ok()"},
		{"[1,2,  3]", "[1, 2, 3]"},
		{"f(mut xs, by : 2)", "f(mut xs, by: 2)"},
	}
	var in, want strings.Builder
	in.WriteString("fn f() {\n")
	want.WriteString("fn f() {\n")
	for _, c := range cases {
		in.WriteString("    let _ = " + c[0] + "\n")
		want.WriteString("    let _ = " + c[1] + "\n")
	}
	in.WriteString("}\n")
	want.WriteString("}\n")
	dir := writeTemp(t, map[string]string{"parens.glass": in.String()})
	r := glass(t, dir, "", nil, "fmt", "parens.glass")
	if r.stdout != want.String() {
		t.Errorf("got:\n%s%s\nwant:\n%s", r.stdout, r.stderr, want.String())
	}
}
