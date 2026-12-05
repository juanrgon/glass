package interp_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/interp"
)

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

// TestExamplesPass runs every example block in examples/ and
// testdata/programs/.
func TestExamplesPass(t *testing.T) {
	var files []string
	for _, pattern := range []string{"../../examples/*.glass", "../../testdata/programs/*.glass"} {
		m, _ := filepath.Glob(pattern)
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Fatal("no programs found")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			prog := mustLoad(t, f)
			for _, r := range interp.RunExamples(prog) {
				if !r.Pass {
					t.Errorf("example %q failed:\n%s", r.Name, strings.Join(r.Errors, "\n"))
				}
			}
		})
	}
}

func TestRuntimeBlocksUnlistedHost(t *testing.T) {
	prog := mustLoadSource(t, `
fn fetch(host: Str) -> Str or NetError
    uses net(api.good.com)
{
    http_get("https://{host}/data")
}

fn main()
    uses console, net(api.good.com)
{
    match fetch("api.good.com") {
        ok(body) => print(body)
        err(e) => print("error {e}")
    }
    match fetch("evil.com") {
        ok(body) => print(body)
        err(e) => print("error {e}")
    }
}
`)
	var out bytes.Buffer
	var asked []string
	err := interp.Run(prog, &interp.Runtime{Out: &out, HTTPGet: func(u string) (string, int, error) {
		asked = append(asked, u)
		return "hello", 200, nil
	}})
	if err == nil || !strings.Contains(err.Error(), "fetch tried to use net(evil.com), which its signature does not allow") {
		t.Fatalf("want a capability error, got %v", err)
	}
	if out.String() != "hello\n" {
		t.Errorf("output = %q", out.String())
	}
	if len(asked) != 1 || asked[0] != "https://api.good.com/data" {
		t.Errorf("requests = %q; the blocked one must never be sent", asked)
	}
}

func TestContractFailureShowsValues(t *testing.T) {
	prog := mustLoadSource(t, `
fn pct(n: Int) -> Int
    needs n >= 0 and n <= 100
{
    n
}

fn main()
    uses console
{
    print(pct(120))
}
`)
	err := interp.Run(prog, &interp.Runtime{})
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"pct was called with a broken needs condition: n >= 0 and n <= 100", "n is 120", "at pct, called from main"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestGivesFailure(t *testing.T) {
	prog := mustLoadSource(t, `
fn half(n: Int) -> Int
    gives result * 2 == n
{
    div(n, 2)
}

fn main()
    uses console
{
    print(half(7))
}
`)
	err := interp.Run(prog, &interp.Runtime{})
	if err == nil || !strings.Contains(err.Error(), "half broke its gives promise: result * 2 == n") {
		t.Fatalf("got %v", err)
	}
}

func TestOverflowStops(t *testing.T) {
	prog := mustLoadSource(t, `
example "overflow" {
    let big = 9223372036854775807
    expect big + 1 > 0
}
`)
	r := interp.RunExamples(prog)
	if len(r) != 1 || r[0].Pass || !strings.Contains(r[0].Errors[0], "Int overflow") {
		t.Fatalf("got %+v", r)
	}
}

func TestEndlessLoopStopsInExamples(t *testing.T) {
	old := interp.ExampleMaxSteps
	interp.ExampleMaxSteps = 100_000
	defer func() { interp.ExampleMaxSteps = old }()
	prog := mustLoadSource(t, `
example "forever" {
    var n = 0
    while true {
        n = n + 1
    }
}
`)
	r := interp.RunExamples(prog)
	if len(r) != 1 || r[0].Pass || !strings.Contains(r[0].Errors[0], "endless loop") {
		t.Fatalf("got %+v", r)
	}
}

func TestMainError(t *testing.T) {
	prog := mustLoadSource(t, `
enum Problem {
    Broken
}

fn main() -> () or Problem {
    err(Problem.Broken)
}
`)
	err := interp.Run(prog, &interp.Runtime{})
	if err == nil || !strings.Contains(err.Error(), "main returned an error: Problem.Broken") {
		t.Fatalf("got %v", err)
	}
}
