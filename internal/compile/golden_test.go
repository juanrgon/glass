package compile_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/compile"
)

var update = flag.Bool("update", false, "rewrite the golden files from the current compiler")

func readFile(p string) (string, error) {
	b, err := os.ReadFile(p)
	return string(b), err
}

func mustLoad(t *testing.T, path string) *check.Program {
	t.Helper()
	prog, err := check.Load(readFile, filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if errs := check.Check(prog); len(errs) > 0 {
		t.Fatal(errs)
	}
	return prog
}

type exampleOutcome struct {
	Name   string   `json:"name"`
	Pass   bool     `json:"pass"`
	Errors []string `json:"errors,omitempty"`
	Output string   `json:"output,omitempty"`
}

type outcome struct {
	Examples []exampleOutcome `json:"examples"`
	Main     *mainOutcome     `json:"main,omitempty"`
}

type mainOutcome struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr,omitempty"`
	ExitCode int    `json:"exit_code"`
}

// goldenInput is what every program with a main reads from stdin.
const goldenInput = "the cat and the hat\nthe end\n"

// goldenArgs are the arguments every program with a main is given, and
// goldenEnv is an environment variable set for it.
var goldenArgs = []string{"--name", "Ada"}

const goldenEnv = "GLASS_GOLDEN_GREETING"

// TestGolden compiles every sample program, runs its examples and main,
// and compares what happened with the saved results in testdata/golden.
// Run "go test ./internal/compile -update" to save new results, then
// read the diff.
func TestGolden(t *testing.T) {
	var files []string
	for _, pattern := range []string{"../../examples/*.glass", "../../testdata/programs/*.glass", "testdata/cases/*.glass"} {
		m, _ := filepath.Glob(pattern)
		files = append(files, m...)
	}
	seen := map[string]bool{}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".glass")
		if seen[name] {
			t.Fatalf("two sample programs are named %s", name)
		}
		seen[name] = true
		t.Run(name, func(t *testing.T) {
			got := run(t, mustLoad(t, f))
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			enc.SetIndent("", "  ")
			if err := enc.Encode(got); err != nil {
				t.Fatal(err)
			}
			b := buf.Bytes()
			path := filepath.Join("testdata", "golden", name+".json")
			if *update {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, b, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if !bytes.Equal(want, b) {
				t.Errorf("results differ from %s:\ngot:\n%s\nwant:\n%s", path, b, want)
			}
		})
	}
}

func run(t *testing.T, prog *check.Program) outcome {
	t.Helper()
	results, err := compile.RunExamples(prog)
	if err != nil {
		t.Fatal(err)
	}
	out := outcome{Examples: []exampleOutcome{}}
	for _, r := range results {
		out.Examples = append(out.Examples, exampleOutcome{Name: r.Name, Pass: r.Pass, Errors: r.Errors, Output: r.Output})
	}
	if prog.Entry.Fn("main") == nil {
		return out
	}
	var stdout, stderr bytes.Buffer
	t.Setenv(goldenEnv, "hello")
	code, err := compile.Run(prog, goldenArgs, strings.NewReader(goldenInput), &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	out.Main = &mainOutcome{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: code}
	return out
}

func mustLoadSource(t *testing.T, src string) *check.Program {
	t.Helper()
	prog, err := check.LoadSource("test.glass", src)
	if err != nil {
		t.Fatal(err)
	}
	if errs := check.Check(prog); len(errs) > 0 {
		t.Fatal(errs)
	}
	return prog
}

func TestEndlessLoop(t *testing.T) {
	old := compile.ExampleMaxSteps
	compile.ExampleMaxSteps = 100_000
	defer func() { compile.ExampleMaxSteps = old }()
	prog := mustLoadSource(t, `
fn spin(n: Int) -> Int {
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
`)
	results, err := compile.RunExamples(prog)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d results", len(results))
	}
	for _, r := range results {
		if r.Pass || len(r.Errors) != 1 {
			t.Fatalf("%s: want one error, got %+v", r.Name, r)
		}
	}
	if !strings.Contains(results[0].Errors[0], "endless loop") {
		t.Errorf("forever: %s", results[0].Errors[0])
	}
	deep := results[1].Errors[0]
	if !strings.Contains(deep, "too many nested calls") && !strings.Contains(deep, "endless loop") {
		t.Errorf("deep: %s", deep)
	}
	if strings.Count(deep, "\n") > 10 || !strings.Contains(deep, "... the same line") {
		t.Errorf("deep recursion should fold repeated stack lines:\n%s", deep)
	}
}

func TestEndlessGenericVersions(t *testing.T) {
	prog := mustLoadSource(t, `
fn grow[T](x: T, n: Int) -> Int {
    if n == 0 {
        0
    } else {
        grow([x], n - 1)
    }
}

example "grow" {
    expect grow(1, 3) == 0
}
`)
	_, err := compile.RunExamples(prog)
	if err == nil || !strings.Contains(err.Error(), "grow needs more than") {
		t.Fatalf("want an error about too many versions, got %v", err)
	}
}

func TestRuntimeEffects(t *testing.T) {
	prog := mustLoadSource(t, `
fn fetch(host: Str) -> Str or NetError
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
`)
	var out, errOut bytes.Buffer
	code, err := compile.Run(prog, nil, strings.NewReader(""), &out, &errOut)
	if err != nil {
		t.Fatal(err)
	}
	if code == 0 || !strings.Contains(errOut.String(), "fetch tried to use net(evil.example.com), which its signature does not allow") {
		t.Fatalf("want a capability error, got code %d: %s", code, errOut.String())
	}
	if out.String() != "error\n" {
		t.Errorf("output = %q", out.String())
	}
}
