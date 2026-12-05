package review_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanrgon/glass/internal/review"
)

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=commit.gpgsign", "GIT_CONFIG_VALUE_0=false")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestGitReview builds a repository with two commits and checks that the
// review explains each kind of change in the right section.
func TestGitReview(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run(t, dir, "git", "init", "-q")
	copyFile(t, "../../testdata/review/base/shop.glass", filepath.Join(dir, "shop.glass"))
	run(t, dir, "git", "add", ".")
	run(t, dir, "git", "commit", "-qm", "base")
	copyFile(t, "../../testdata/review/head/shop.glass", filepath.Join(dir, "shop.glass"))

	// Working tree mode, before committing.
	rep, err := review.Git(dir, "HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Head != "working tree" || len(rep.Reach) == 0 {
		t.Fatalf("working tree review missed changes:\n%s", rep)
	}

	run(t, dir, "git", "commit", "-qam", "head")
	rep, err = review.Git(dir, "HEAD~1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	out := rep.String()
	t.Log("\n" + out)

	sections := map[string][]string{
		"⚠ REACH": {
			"+ net(api.trackly.io)",
			"first used by notify (shop.glass:41)",
			"passed up through main",
		},
		"SIGNATURES": {"new function notify"},
		"TYPES":      {"+ variant Declined"},
		"EXAMPLES": {
			`✗ "tax is exact, with no float rounding" → fails`,
			"tax(100.00usd) is 9usd",
			"the example did not change, so the code under it did",
		},
		"BEHAVIOR": {"fn tax", "fn main"},
		"SAFE": {
			"local names changed: item → line",
			"fn describe → status_label",
			"renamed, same code",
		},
	}
	for title, wants := range sections {
		body := section(out, title)
		if body == "" {
			t.Errorf("missing section %s", title)
			continue
		}
		for _, w := range wants {
			if !strings.Contains(body, w) {
				t.Errorf("section %s does not mention %q:\n%s", title, w, body)
			}
		}
	}
	// The renamed function's edited example only changed the call name.
	if strings.Contains(out, "charging marks the order paid") {
		t.Errorf("an example that only follows a rename should not be reported:\n%s", out)
	}
	// Behavior must not list the renamed or reformatted functions.
	if b := section(out, "BEHAVIOR"); strings.Contains(b, "subtotal") || strings.Contains(b, "status_label") {
		t.Errorf("safe changes leaked into BEHAVIOR:\n%s", b)
	}
}

// section returns the text of one report section.
func section(out, title string) string {
	i := strings.Index(out, "\n"+title)
	if i < 0 {
		return ""
	}
	rest := out[i+1:]
	if j := strings.Index(rest, "\n\n"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func TestFormattingOnly(t *testing.T) {
	old := map[string]string{"a.glass": "fn add(a: Int, b: Int) -> Int {\n    a + b\n}\n"}
	cur := map[string]string{"a.glass": "// Adds two numbers.\nfn add(a: Int,b: Int)->Int {\n  a+b\n}\n"}
	rep := review.Compare(old, cur)
	if len(rep.Behavior) != 0 || len(rep.Safe) != 1 || !strings.Contains(rep.String(), "formatting or comments only") {
		t.Fatalf("got:\n%s", rep)
	}
}

func TestParamRenameIsSafe(t *testing.T) {
	old := map[string]string{"a.glass": "fn add(a: Int, b: Int) -> Int {\n    a + b\n}\n"}
	cur := map[string]string{"a.glass": "fn add(x: Int, y: Int) -> Int {\n    x + y\n}\n"}
	rep := review.Compare(old, cur)
	if len(rep.Behavior) != 0 || len(rep.Signatures) != 0 || !strings.Contains(rep.String(), "a → x, b → y") {
		t.Fatalf("got:\n%s", rep)
	}
}

func TestSwappedOperandsIsBehavior(t *testing.T) {
	old := map[string]string{"a.glass": "fn sub(a: Int, b: Int) -> Int {\n    a - b\n}\n"}
	cur := map[string]string{"a.glass": "fn sub(a: Int, b: Int) -> Int {\n    b - a\n}\n"}
	rep := review.Compare(old, cur)
	if len(rep.Behavior) != 1 {
		t.Fatalf("got:\n%s", rep)
	}
}

func TestChangedConstantShowsReaders(t *testing.T) {
	lib := "const limit = 3\n\nfn can_add(n: Int) -> Bool {\n    n < limit\n}\n\nfn other() -> Int {\n    1\n}\n"
	app := "use lib.{limit}\n\nfn twice() -> Int {\n    limit * 2\n}\n"
	old := map[string]string{"lib.glass": lib, "app.glass": app}
	cur := map[string]string{"lib.glass": strings.Replace(lib, "= 3", "= 5", 1), "app.glass": app}
	rep := review.Compare(old, cur)
	out := rep.String()
	if len(rep.Behavior) != 1 || !strings.Contains(out, "before: const limit = 3") ||
		!strings.Contains(out, "after:  const limit = 5") ||
		!strings.Contains(out, "read by can_add, twice (app.glass)") {
		t.Fatalf("got:\n%s", out)
	}
}

func TestRemovedEffect(t *testing.T) {
	old := map[string]string{"a.glass": "fn hi()\n    uses console\n{\n    print(\"hi\")\n}\n"}
	cur := map[string]string{"a.glass": "fn hi() {\n}\n"}
	rep := review.Compare(old, cur)
	if !strings.Contains(rep.String(), "- console") {
		t.Fatalf("got:\n%s", rep)
	}
}

func TestBrokenHead(t *testing.T) {
	old := map[string]string{"a.glass": "fn one() -> Int {\n    1\n}\n"}
	cur := map[string]string{"a.glass": "fn one() -> Int {\n    \"1\"\n}\n"}
	rep := review.Compare(old, cur)
	if len(rep.Problems) != 1 {
		t.Fatalf("got:\n%s", rep)
	}
}

func TestNoChanges(t *testing.T) {
	files := map[string]string{"a.glass": "fn one() -> Int {\n    1\n}\n"}
	rep := review.Compare(files, files)
	if !rep.Empty() || !strings.Contains(rep.String(), "No changes") {
		t.Fatalf("got:\n%s", rep)
	}
}
