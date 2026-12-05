package compile_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/compile"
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

// TestParityWithInterpreter checks that compiled examples and programs
// behave exactly like the interpreter.
func TestParityWithInterpreter(t *testing.T) {
	var files []string
	for _, pattern := range []string{"../../examples/*.glass", "../../testdata/programs/*.glass"} {
		m, _ := filepath.Glob(pattern)
		files = append(files, m...)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			prog := mustLoad(t, f)
			want := interp.RunExamples(prog)
			got, err := compile.RunExamples(prog)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(want) {
				t.Fatalf("got %d examples, want %d", len(got), len(want))
			}
			for i := range want {
				w, g := want[i], got[i]
				if w.Name != g.Name || w.Pass != g.Pass || w.Output != g.Output || !reflect.DeepEqual(w.Errors, g.Errors) {
					t.Errorf("example %q differs:\ninterp:  %+v\ncompile: %+v", w.Name, w, g)
				}
			}
			if prog.Entry.Fn("main") == nil {
				return
			}
			input := "the cat and the hat\nthe end\n"
			var wantOut bytes.Buffer
			werr := interp.Run(prog, &interp.Runtime{Out: &wantOut, In: strings.NewReader(input)})
			var gotOut, gotErr bytes.Buffer
			code, err := compile.Run(prog, nil, strings.NewReader(input), &gotOut, &gotErr)
			if err != nil {
				t.Fatal(err)
			}
			if gotOut.String() != wantOut.String() {
				t.Errorf("output differs:\ninterp:\n%s\ncompile:\n%s", wantOut.String(), gotOut.String())
			}
			if (werr != nil) != (code != 0) {
				t.Errorf("interp error %v, compiled exit code %d, stderr %s", werr, code, gotErr.String())
			}
			if werr != nil && strings.TrimSpace(gotErr.String()) != werr.Error() {
				t.Errorf("error differs:\ninterp:  %s\ncompile: %s", werr, gotErr.String())
			}
		})
	}
}
