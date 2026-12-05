package check_test

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/syntax"
)

var wantRe = regexp.MustCompile(`// ERROR "((?:[^"\\]|\\.)*)"`)

// TestErrors checks every file in testdata/errors. Each line marked with
// // ERROR "text" must get exactly one error containing that text, and no
// other line may get an error.
func TestErrors(t *testing.T) {
	files, err := filepath.Glob("../../testdata/errors/*.glass")
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files: %v", err)
	}
	for _, path := range files {
		t.Run(filepath.Base(path), func(t *testing.T) {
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
			got := map[int][]string{}
			prog, err := check.LoadSource(path, string(src))
			if err != nil {
				var se *syntax.Error
				if !errors.As(err, &se) {
					t.Fatal(err)
				}
				got[se.Pos.Line] = append(got[se.Pos.Line], se.Msg+" "+se.Hint)
			} else {
				for _, e := range check.Check(prog) {
					got[e.Pos.Line] = append(got[e.Pos.Line], e.Msg+" "+e.Hint)
				}
			}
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
	src := `
unit usd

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
`
	prog, err := check.LoadSource("ok.glass", src)
	if err != nil {
		t.Fatal(err)
	}
	if errs := check.Check(prog); len(errs) > 0 {
		t.Fatal(errs)
	}
}
