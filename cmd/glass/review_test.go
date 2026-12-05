package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=commit.gpgsign", "GIT_CONFIG_VALUE_0=false")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// repo makes a git repository with old committed and cur in the working
// tree.
func repo(t *testing.T, old, cur map[string]string) string {
	t.Helper()
	needGit(t)
	dir := writeTemp(t, old)
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "add", ".")
	gitRun(t, dir, "commit", "-qm", "base", "--allow-empty")
	for name := range old {
		if _, ok := cur[name]; !ok {
			os.Remove(filepath.Join(dir, name))
		}
	}
	for name, src := range cur {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// compare reviews the change from old to cur and gives the report.
func compare(t *testing.T, old, cur map[string]string) string {
	t.Helper()
	dir := repo(t, old, cur)
	r := glass(t, dir, "", nil, "review")
	if r.code != 0 {
		t.Fatalf("glass review failed:\n%s", r.stderr)
	}
	return r.stdout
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

// count is how many items a report section lists.
func count(out, title string) int {
	n := 0
	for _, l := range strings.Split(section(out, title), "\n")[1:] {
		if len(l) > 2 && strings.HasPrefix(l, "  ") && l[2] != ' ' {
			n++
		}
	}
	return n
}

// TestGitReview builds a repository with two commits and checks that the
// review explains each kind of change in the right section.
func TestGitReview(t *testing.T) {
	needGit(t)
	base, err := os.ReadFile(root + "testdata/review/base/shop.glass")
	if err != nil {
		t.Fatal(err)
	}
	head, err := os.ReadFile(root + "testdata/review/head/shop.glass")
	if err != nil {
		t.Fatal(err)
	}
	dir := repo(t, map[string]string{"shop.glass": string(base)}, map[string]string{"shop.glass": string(head)})

	// Working tree mode, before committing.
	r := glass(t, dir, "", nil, "review")
	if !strings.HasPrefix(r.stdout, "glass review HEAD..working tree\n") || section(r.stdout, "⚠ REACH") == "" {
		t.Fatalf("working tree review missed changes:\n%s%s", r.stdout, r.stderr)
	}

	gitRun(t, dir, "commit", "-qam", "head")
	r = glass(t, t.TempDir(), "", nil, "review", "-C", dir, "HEAD~1", "HEAD")
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	out := r.stdout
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

func TestFormattingOnly(t *testing.T) {
	out := compare(t,
		map[string]string{"a.glass": "fn add(a: Int, b: Int) -> Int {\n    a + b\n}\n"},
		map[string]string{"a.glass": "// Adds two numbers.\nfn add(a: Int,b: Int)->Int {\n  a+b\n}\n"})
	if count(out, "BEHAVIOR") != 0 || count(out, "SAFE") != 1 || !strings.Contains(out, "formatting or comments only") {
		t.Fatalf("got:\n%s", out)
	}
}

func TestParamRenameIsSafe(t *testing.T) {
	out := compare(t,
		map[string]string{"a.glass": "fn add(a: Int, b: Int) -> Int {\n    a + b\n}\n"},
		map[string]string{"a.glass": "fn add(x: Int, y: Int) -> Int {\n    x + y\n}\n"})
	if count(out, "BEHAVIOR") != 0 || count(out, "SIGNATURES") != 0 || !strings.Contains(out, "a → x, b → y") {
		t.Fatalf("got:\n%s", out)
	}
}

func TestSwappedOperandsIsBehavior(t *testing.T) {
	out := compare(t,
		map[string]string{"a.glass": "fn sub(a: Int, b: Int) -> Int {\n    a - b\n}\n"},
		map[string]string{"a.glass": "fn sub(a: Int, b: Int) -> Int {\n    b - a\n}\n"})
	if count(out, "BEHAVIOR") != 1 {
		t.Fatalf("got:\n%s", out)
	}
}

func TestChangedConstantShowsReaders(t *testing.T) {
	lib := "const limit = 3\n\nfn can_add(n: Int) -> Bool {\n    n < limit\n}\n\nfn other() -> Int {\n    1\n}\n"
	app := "use lib.{limit}\n\nfn twice() -> Int {\n    limit * 2\n}\n"
	out := compare(t,
		map[string]string{"lib.glass": lib, "app.glass": app},
		map[string]string{"lib.glass": strings.Replace(lib, "= 3", "= 5", 1), "app.glass": app})
	if count(out, "BEHAVIOR") != 1 || !strings.Contains(out, "before: const limit = 3") ||
		!strings.Contains(out, "after:  const limit = 5") ||
		!strings.Contains(out, "read by can_add, twice (app.glass)") {
		t.Fatalf("got:\n%s", out)
	}
}

func TestRemovedEffect(t *testing.T) {
	out := compare(t,
		map[string]string{"a.glass": "fn hi()\n    uses console\n{\n    print(\"hi\")\n}\n"},
		map[string]string{"a.glass": "fn hi() {\n}\n"})
	if !strings.Contains(out, "- console") {
		t.Fatalf("got:\n%s", out)
	}
}

func TestBrokenHead(t *testing.T) {
	out := compare(t,
		map[string]string{"a.glass": "fn one() -> Int {\n    1\n}\n"},
		map[string]string{"a.glass": "fn one() -> Int {\n    \"1\"\n}\n"})
	if count(out, "PROBLEMS") != 1 {
		t.Fatalf("got:\n%s", out)
	}
}

func TestNoChanges(t *testing.T) {
	files := map[string]string{"a.glass": "fn one() -> Int {\n    1\n}\n"}
	out := compare(t, files, files)
	if !strings.Contains(out, "No changes") {
		t.Fatalf("got:\n%s", out)
	}
}
