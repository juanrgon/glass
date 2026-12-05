package format_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanrgon/glass/internal/format"
	"github.com/juanrgon/glass/internal/syntax"
)

func glassFiles(t *testing.T) []string {
	var files []string
	for _, pattern := range []string{"../../examples/*.glass", "../../testdata/programs/*.glass", "../../testdata/format/*.glass"} {
		m, _ := filepath.Glob(pattern)
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Fatal("no files")
	}
	return files
}

// TestCommittedFilesAreFormatted keeps examples in the standard layout.
func TestCommittedFilesAreFormatted(t *testing.T) {
	for _, f := range glassFiles(t) {
		if strings.Contains(f, "testdata/format") {
			continue
		}
		src, _ := os.ReadFile(f)
		out, err := format.Source(f, string(src))
		if err != nil {
			t.Fatal(err)
		}
		if out != string(src) {
			t.Errorf("%s is not formatted; run glass fmt -w %s", f, f)
		}
	}
}

// TestIdempotent formats twice and expects the same text.
func TestIdempotent(t *testing.T) {
	for _, f := range glassFiles(t) {
		src, _ := os.ReadFile(f)
		once, err := format.Source(f, string(src))
		if err != nil {
			t.Fatal(err)
		}
		twice, err := format.Source(f, once)
		if err != nil {
			t.Fatalf("%s: formatted code does not parse: %v\n%s", f, err, once)
		}
		if once != twice {
			t.Errorf("%s: formatting is not stable", f)
		}
	}
}

// TestKeepsComments makes sure no comment is lost.
func TestKeepsComments(t *testing.T) {
	for _, f := range glassFiles(t) {
		src, _ := os.ReadFile(f)
		file, err := syntax.ParseFile(f, string(src))
		if err != nil {
			t.Fatal(err)
		}
		out := format.File(file)
		for _, c := range file.Comments {
			if !strings.Contains(out, c.Text) {
				t.Errorf("%s: lost comment %q", f, c.Text)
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
	got, err := format.Source("messy.glass", in)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestExprParens(t *testing.T) {
	for in, want := range map[string]string{
		"(a + b) * c":       "(a + b) * c",
		"a + (b * c)":       "a + b * c",
		"a - (b - c)":       "a - (b - c)",
		"(a - b) - c":       "a - b - c",
		"not (a and b)":     "not (a and b)",
		"(not a) and b":     "not a and b",
		"-(a + b)":          "-(a + b)",
		"f(x)[0].name":      "f(x)[0].name",
		"try (f(x))":        "try f(x)",
		"1000000":           "1_000_000",
		`"a{x + 1}\n"`:      `"a{x + 1}\n"`,
		"p with (x: 1)":     "p with (x: 1)",
		"a == (b == c)":     "a == (b == c)",
		"xs[i + 1]":         "xs[i + 1]",
		"ok(())":            "ok()",
		"[1,2,  3]":         "[1, 2, 3]",
		"f(mut xs, by : 2)": "f(mut xs, by: 2)",
	} {
		e, err := syntax.ParseExpr(in)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if got := format.Expr(e); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}
