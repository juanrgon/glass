package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/review"
)

const root = "../../"

// fences returns the body of every fenced block with the given language
// tag, along with the line just before the fence.
func fences(t *testing.T, doc, lang string) (bodies, before []string) {
	t.Helper()
	lines := strings.Split(doc, "\n")
	for i := 0; i < len(lines); i++ {
		if lines[i] != "```"+lang {
			continue
		}
		start := i + 1
		for i++; i < len(lines) && lines[i] != "```"; i++ {
		}
		if i == len(lines) {
			t.Fatalf("unclosed ```%s block at line %d", lang, start)
		}
		prev := ""
		if start >= 2 {
			prev = lines[start-2]
		}
		bodies = append(bodies, strings.Join(lines[start:i], "\n")+"\n")
		before = append(before, prev)
	}
	return bodies, before
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(root + p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestDocSamplesAreReal checks that every Glass sample in the docs is
// copied from a program that is checked and tested.
func TestDocSamplesAreReal(t *testing.T) {
	var sources []string
	for _, pattern := range []string{"examples/*.glass", "testdata/programs/*.glass"} {
		paths, _ := filepath.Glob(root + pattern)
		for _, p := range paths {
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			sources = append(sources, string(b))
		}
	}
	for _, doc := range []string{"README.md", "docs/language.md"} {
		blocks, _ := fences(t, read(t, doc), "glass")
		if len(blocks) == 0 {
			t.Errorf("%s has no glass samples", doc)
		}
		for _, block := range blocks {
			found := false
			for _, src := range sources {
				if strings.Contains(src, block) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s: this sample is not in examples/ or testdata/programs/:\n%s", doc, block)
			}
		}
	}
}

// TestReadmeOutput checks that the command output shown in the README is
// what the commands print today.
func TestReadmeOutput(t *testing.T) {
	blocks, before := fences(t, read(t, "README.md"), "text")
	seen := 0
	for i, block := range blocks {
		cmd, ok := strings.CutPrefix(before[i], "<!-- output: ")
		if !ok {
			continue
		}
		cmd = strings.TrimSuffix(cmd, " -->")
		seen++
		var got string
		switch cmd {
		case "glass check testdata/readme/rules.glass":
			reader := func(p string) (string, error) { return readFile(root + p) }
			prog, err := check.Load(reader, "testdata/readme/rules.glass")
			if err == nil {
				err = check.Check(prog)
				if errs, ok := err.(check.Errors); ok && len(errs) == 0 {
					err = nil
				}
			}
			if err == nil {
				t.Fatal("rules.glass should not check")
			}
			got = errorText(err)
		case "glass review main feature":
			rep := review.Compare(
				map[string]string{"shop.glass": read(t, "testdata/review/base/shop.glass")},
				map[string]string{"shop.glass": read(t, "testdata/review/head/shop.glass")},
			)
			rep.Base, rep.Head = "main", "feature"
			got = rep.String()
		default:
			t.Errorf("README shows output for unknown command %q", cmd)
			continue
		}
		if got != block {
			t.Errorf("README output for %q is out of date.\nwant:\n%s\ngot:\n%s", cmd, block, got)
		}
	}
	if seen != 2 {
		t.Errorf("found %d output blocks in README, want 2", seen)
	}
}
