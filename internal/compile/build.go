package compile

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/syntax"
)

//go:embed rt/*.go
var rtFS embed.FS

// ErrNoGo means the Go toolchain is not installed.
var ErrNoGo = errors.New("glass compiles programs with the Go toolchain, but the go command was not found\n" +
	"    hint: install Go 1.22 or newer from https://go.dev/dl/")

// Source returns the files of the Go module for a program.
func Source(prog *check.Program, mode Mode) (map[string]string, error) {
	src, needHTTP, err := Generate(prog, mode)
	if err != nil {
		return nil, err
	}
	files := map[string]string{
		"go.mod":  "module glassprog\n\ngo 1.22\n",
		"main.go": src,
	}
	entries, err := rtFS.ReadDir("rt")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasSuffix(name, "_test.go"):
			continue
		case name == "http.go" && !needHTTP:
			continue
		case name == "examples.go" && mode != Tests:
			continue
		}
		b, err := rtFS.ReadFile("rt/" + name)
		if err != nil {
			return nil, err
		}
		files["rt/"+name] = string(b)
	}
	return files, nil
}

func cacheDir() string {
	if d := os.Getenv("GLASS_CACHE"); d != "" {
		return d
	}
	d, err := os.UserCacheDir()
	if err != nil {
		d = os.TempDir()
	}
	return filepath.Join(d, "glass")
}

// Build compiles a checked program to a native binary and returns its
// path. Binaries are cached by the hash of their generated source, so
// building an unchanged program again is instant.
func Build(prog *check.Program, mode Mode) (string, error) {
	files, err := Source(prog, mode)
	if err != nil {
		return "", err
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		return "", ErrNoGo
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s %s %s\n", runtime.GOOS, runtime.GOARCH, goBin)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(h, "%s %d\n%s", n, len(files[n]), files[n])
	}
	sum := hex.EncodeToString(h.Sum(nil))[:24]
	exe := "prog"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	out := filepath.Join(cacheDir(), "bin", sum, exe)
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	work, err := os.MkdirTemp(cacheDir(), "build-")
	if err != nil {
		if err := os.MkdirAll(cacheDir(), 0o755); err != nil {
			return "", err
		}
		if work, err = os.MkdirTemp(cacheDir(), "build-"); err != nil {
			return "", err
		}
	}
	defer os.RemoveAll(work)
	for _, n := range names {
		p := filepath.Join(work, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, []byte(files[n]), 0o644); err != nil {
			return "", err
		}
	}
	tmpOut := filepath.Join(work, exe)
	cmd := exec.Command(goBin, "build", "-trimpath", "-o", tmpOut, ".")
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GO111MODULE=on", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	if msg, err := cmd.CombinedOutput(); err != nil {
		keep := filepath.Join(cacheDir(), "failed")
		os.RemoveAll(keep)
		os.Rename(work, keep)
		return "", fmt.Errorf("internal compiler error: the generated Go code did not build (kept in %s)\n%s", keep, msg)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(tmpOut, out); err != nil {
		return "", err
	}
	return out, nil
}

// ExampleResult is the outcome of one example block.
type ExampleResult struct {
	Module string
	Name   string
	Pos    syntax.Pos
	Pass   bool
	Errors []string
	Output string
}

// RunExamples compiles the examples in a program's entry file and runs
// them, each in a fresh sandbox.
func RunExamples(prog *check.Program) ([]ExampleResult, error) {
	bin, err := Build(prog, Tests)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	var out []ExampleResult
	sc := bufio.NewScanner(&stdout)
	sc.Buffer(make([]byte, 1<<20), 1<<30)
	for sc.Scan() {
		var r struct {
			Name   string   `json:"name"`
			Line   int      `json:"line"`
			Col    int      `json:"col"`
			Pass   bool     `json:"pass"`
			Errors []string `json:"errors"`
			Output string   `json:"output"`
		}
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("reading example results: %v", err)
		}
		out = append(out, ExampleResult{Module: prog.Entry.Name, Name: r.Name, Pos: syntax.Pos{Line: r.Line, Col: r.Col},
			Pass: r.Pass, Errors: r.Errors, Output: r.Output})
	}
	if runErr != nil {
		if ctx.Err() != nil {
			return out, fmt.Errorf("examples in %s did not finish within 10 minutes", prog.Entry.Path)
		}
		return out, fmt.Errorf("examples in %s crashed: %v\n%s", prog.Entry.Path, runErr, stderr.String())
	}
	return out, nil
}

// Run compiles a program and runs it with the given input and output. It
// returns the program's exit code.
func Run(prog *check.Program, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	bin, err := Build(prog, Program)
	if err != nil {
		return 1, err
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}
