// Command glass checks, runs, tests, formats and reviews Glass programs.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/format"
	"github.com/juanrgon/glass/internal/interp"
	"github.com/juanrgon/glass/internal/review"
)

// version is set at build time with -ldflags.
var version = "0.1.0-dev"

const usage = `Glass is a programming language designed to be easy to review.

Usage:
  glass run <file.glass>          check a program and run its main function
  glass check <files or folders>  check types, effects and rules without running
  glass test <files or folders>   run every example block
  glass fmt [-w] [-check] <files> print code in the standard layout
  glass review [base] [head]      explain what changed between two git revisions
  glass builtins                  list the built-in functions
  glass version                   print the version

Run "glass review -h" for review options.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var code int
	switch cmd {
	case "run":
		code = runCmd(args)
	case "check":
		code = checkCmd(args)
	case "test":
		code = testCmd(args)
	case "fmt":
		code = fmtCmd(args)
	case "review":
		code = reviewCmd(args)
	case "builtins":
		for _, line := range check.BuiltinDocs() {
			fmt.Println(line)
		}
	case "version", "-v", "--version":
		fmt.Println("glass", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "glass: unknown command %q\n\n%s", cmd, usage)
		code = 2
	}
	os.Exit(code)
}

func readFile(p string) (string, error) {
	b, err := os.ReadFile(p)
	return string(b), err
}

// load loads and checks one entry file.
func load(path string) (*check.Program, error) {
	prog, err := check.Load(readFile, filepath.ToSlash(path))
	if err != nil {
		return nil, err
	}
	if errs := check.Check(prog); len(errs) > 0 {
		return nil, errs
	}
	return prog, nil
}

// glassFiles expands folders into the .glass files inside them.
func glassFiles(args []string) ([]string, error) {
	if len(args) == 0 {
		args = []string{"."}
	}
	var out []string
	for _, a := range args {
		info, err := os.Stat(a)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			out = append(out, a)
			continue
		}
		err = filepath.WalkDir(a, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && p != a && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			if !d.IsDir() && strings.HasSuffix(p, ".glass") {
				out = append(out, p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(out)
	return out, nil
}

func report(err error) { fmt.Fprint(os.Stderr, errorText(err)) }

// errorText formats load and check errors the way glass check prints them.
func errorText(err error) string {
	var errs check.Errors
	if errors.As(err, &errs) {
		var sb strings.Builder
		for _, e := range errs {
			sb.WriteString(e.Error() + "\n")
		}
		n := len(errs)
		fmt.Fprintf(&sb, "\n%d error%s\n", n, plural(n))
		return sb.String()
	}
	return err.Error() + "\n"
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func runCmd(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: glass run <file.glass>")
		return 2
	}
	prog, err := load(args[0])
	if err != nil {
		report(err)
		return 1
	}
	client := &http.Client{Timeout: 15 * time.Second}
	rt := &interp.Runtime{
		Out: os.Stdout,
		In:  os.Stdin,
		HTTPGet: func(url string) (string, int, error) {
			resp, err := client.Get(url)
			if err != nil {
				return "", 0, err
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
			return string(b), resp.StatusCode, err
		},
		ReadFile:  readFile,
		WriteFile: func(p, s string) error { return os.WriteFile(p, []byte(s), 0o644) },
		Now:       func() int64 { return time.Now().UnixMilli() },
	}
	if err := interp.Run(prog, rt); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func checkCmd(args []string) int {
	files, err := glassFiles(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	failed := false
	for _, f := range files {
		if _, err := load(f); err != nil {
			report(err)
			failed = true
		}
	}
	if failed {
		return 1
	}
	fmt.Printf("ok: %d file%s checked\n", len(files), plural(len(files)))
	return 0
}

func testCmd(args []string) int {
	files, err := glassFiles(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	pass, fail := 0, 0
	for _, f := range files {
		prog, err := load(f)
		if err != nil {
			report(err)
			fail++
			continue
		}
		for _, r := range interp.RunExamples(prog) {
			if r.Pass {
				pass++
				fmt.Printf("PASS  %s: %s\n", f, r.Name)
				continue
			}
			fail++
			fmt.Printf("FAIL  %s: %s\n", f, r.Name)
			for _, e := range r.Errors {
				fmt.Println(indent(e, "      "))
			}
			if r.Output != "" {
				fmt.Println("      output:")
				fmt.Println(indent(strings.TrimRight(r.Output, "\n"), "        "))
			}
		}
	}
	fmt.Printf("\n%d passed, %d failed\n", pass, fail)
	if fail > 0 {
		return 1
	}
	return 0
}

func indent(s, prefix string) string {
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}

func fmtCmd(args []string) int {
	fs := flag.NewFlagSet("fmt", flag.ExitOnError)
	write := fs.Bool("w", false, "write the result back to each file")
	checkOnly := fs.Bool("check", false, "list files that are not formatted, and fail if there are any")
	fs.Parse(args)
	files, err := glassFiles(fs.Args())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	code := 0
	for _, f := range files {
		src, err := readFile(f)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
			continue
		}
		out, err := format.Source(f, src)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
			continue
		}
		switch {
		case *checkOnly:
			if out != src {
				fmt.Println(f)
				code = 1
			}
		case *write:
			if out != src {
				if err := os.WriteFile(f, []byte(out), 0o644); err != nil {
					fmt.Fprintln(os.Stderr, err)
					code = 1
				}
			}
		default:
			fmt.Print(out)
		}
	}
	return code
}

func reviewCmd(args []string) int {
	fs := flag.NewFlagSet("review", flag.ExitOnError)
	dir := fs.String("C", ".", "run in this folder")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, `Usage: glass review [base] [head]

Explains what changed between two git revisions of the .glass files in a
repository, starting with changes in what the code can reach.

  base  the revision to compare from (default: HEAD)
  head  the revision to compare to (default: the working tree)

Examples:
  glass review                 compare HEAD to your uncommitted changes
  glass review main            compare main to the working tree
  glass review main feature    compare two branches
`)
		fs.PrintDefaults()
	}
	fs.Parse(args)
	base, head := "HEAD", ""
	switch fs.NArg() {
	case 0:
	case 1:
		base = fs.Arg(0)
	case 2:
		base, head = fs.Arg(0), fs.Arg(1)
	default:
		fs.Usage()
		return 2
	}
	if strings.Contains(base, "..") && head == "" {
		base, head, _ = strings.Cut(base, "..")
	}
	rep, err := review.Git(*dir, base, head)
	if err != nil {
		fmt.Fprintln(os.Stderr, "glass review:", err)
		return 1
	}
	fmt.Print(rep.String())
	return 0
}
