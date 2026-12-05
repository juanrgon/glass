// Command glass checks, runs, tests, formats and reviews Glass programs.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/compile"
	"github.com/juanrgon/glass/internal/format"
	"github.com/juanrgon/glass/internal/review"
	"github.com/juanrgon/glass/internal/syntax"
)

// version is set at build time with -ldflags.
var version = "0.1.0-dev"

const usage = `Glass is a programming language designed to be easy to review.

Glass compiles to native binaries through Go, so building and running
programs needs Go 1.22 or newer.

Usage:
  glass run <file.glass> [args]   compile a program and run its main function
  glass build [-o name] <file>    compile a program to a native binary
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
	case "build":
		code = buildCmd(args)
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
		fmt.Fprintf(os.Stderr, "glass: unknown command %s\n\n%s", syntax.Quote(cmd), usage)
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
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: glass run <file.glass> [args...]")
		return 2
	}
	prog, err := load(args[0])
	if err != nil {
		report(err)
		return 1
	}
	code, err := compile.Run(prog, args[1:], os.Stdin, os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return code
}

func buildCmd(args []string) int {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	out := fs.String("o", "", "write the binary here (default: the file name without .glass)")
	goDir := fs.String("go", "", "also write the generated Go module to this folder")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, "Usage: glass build [-o name] [-go folder] <file.glass>\n\nCompiles a program to a native binary. Needs Go 1.22 or newer.\n\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	file := fs.Arg(0)
	prog, err := load(file)
	if err != nil {
		report(err)
		return 1
	}
	if *goDir != "" {
		files, err := compile.Source(prog, compile.Program)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		for name, src := range files {
			p := filepath.Join(*goDir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
	}
	bin, err := compile.Build(prog, compile.Program)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	dest := *out
	if dest == "" {
		dest = strings.TrimSuffix(filepath.Base(file), ".glass")
		if runtime.GOOS == "windows" {
			dest += ".exe"
		}
	}
	if err := copyFile(bin, dest); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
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
		results, err := compile.RunExamples(prog)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			fail++
		}
		for _, r := range results {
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
