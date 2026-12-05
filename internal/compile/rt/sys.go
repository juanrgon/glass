package rt

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"sort"
	"unicode"
	"unicode/utf8"
)

const noFiles = "files are not available here"

// ioKind sorts an error from the file system into an IoError variant.
func ioKind(err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "NotFound"
	case errors.Is(err, os.ErrPermission):
		return "Denied"
	}
	return "Failed"
}

// ListDir returns the names in a folder, sorted, or an error kind and
// message.
func ListDir(p string, pos int32) (names List[string], kind, msg string) {
	fp := path.Clean(p)
	Need("fs.read", fp, pos)
	if Sandbox {
		return List[string]{}, "Denied", noFiles
	}
	es, err := os.ReadDir(fp)
	if err != nil {
		return List[string]{}, ioKind(err), err.Error()
	}
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Name()
	}
	sort.Strings(out)
	return ListOf(out...), "", ""
}

// IsDir reports whether p is a folder.
func IsDir(p string, pos int32) bool {
	fp := path.Clean(p)
	Need("fs.read", fp, pos)
	if Sandbox {
		return false
	}
	st, err := os.Stat(fp)
	return err == nil && st.IsDir()
}

// MakeDir makes a folder and the folders above it.
func MakeDir(p string, pos int32) (kind, msg string) {
	fp := path.Clean(p)
	Need("fs.write", fp, pos)
	if Sandbox {
		return "Denied", noFiles
	}
	if err := os.MkdirAll(fp, 0o755); err != nil {
		return ioKind(err), err.Error()
	}
	return "", ""
}

// RemovePath removes a file, or a folder and everything in it.
func RemovePath(p string, pos int32) (kind, msg string) {
	fp := path.Clean(p)
	Need("fs.write", fp, pos)
	if Sandbox {
		return "Denied", noFiles
	}
	if err := os.RemoveAll(fp); err != nil {
		return ioKind(err), err.Error()
	}
	return "", ""
}

// RenamePath moves a file or folder.
func RenamePath(from, to string, pos int32) (kind, msg string) {
	f, t := path.Clean(from), path.Clean(to)
	Need("fs.write", f, pos)
	Need("fs.write", t, pos)
	if Sandbox {
		return "Denied", noFiles
	}
	if err := os.Rename(f, t); err != nil {
		return ioKind(err), err.Error()
	}
	return "", ""
}

// CopyFile copies a file. The copy can be run if the original can.
func CopyFile(from, to string, pos int32) (kind, msg string) {
	f, t := path.Clean(from), path.Clean(to)
	Need("fs.read", f, pos)
	Need("fs.write", t, pos)
	if Sandbox {
		return "Denied", noFiles
	}
	src, err := os.Open(f)
	if err != nil {
		return ioKind(err), err.Error()
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return ioKind(err), err.Error()
	}
	dst, err := os.OpenFile(t, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, st.Mode().Perm())
	if err != nil {
		return ioKind(err), err.Error()
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return ioKind(err), err.Error()
	}
	if err := dst.Close(); err != nil {
		return ioKind(err), err.Error()
	}
	return "", ""
}

// MakeTempDir makes a new empty folder inside p and returns its path.
func MakeTempDir(p string, pos int32) (dir, kind, msg string) {
	fp := path.Clean(p)
	Need("fs.write", fp, pos)
	if Sandbox {
		return "", "Denied", noFiles
	}
	if err := os.MkdirAll(fp, 0o755); err != nil {
		return "", ioKind(err), err.Error()
	}
	d, err := os.MkdirTemp(fp, "tmp-")
	if err != nil {
		return "", ioKind(err), err.Error()
	}
	return d, "", ""
}

func flushOut() {
	if f, ok := Out.(*bufio.Writer); ok {
		f.Flush()
	}
}

// Eprint writes a line to standard error. In examples it goes to the
// captured output, like print.
func Eprint(s string, pos int32) Unit {
	Need("console", "", pos)
	if Sandbox {
		io.WriteString(Out, s+"\n")
		return Unit{}
	}
	flushOut()
	io.WriteString(os.Stderr, s+"\n")
	return Unit{}
}

func command(cmd string, args List[string], pos int32) (*exec.Cmd, string, string) {
	Need("proc", cmd, pos)
	if Sandbox {
		return nil, "Denied", "programs cannot be run here"
	}
	bin, err := exec.LookPath(cmd)
	if err != nil {
		return nil, "NotFound", "cannot find the program " + cmd
	}
	return exec.Command(bin, args.Items()...), "", ""
}

// Exec runs a program with extra environment variables and waits for it.
// It returns the exit code and output, or an error kind and message when
// the program could not be started.
func Exec(cmd string, args List[string], env Map[string, string], pos int32) (code int64, stdout, stderr, kind, msg string) {
	c, kind, msg := command(cmd, args, pos)
	if c == nil {
		return 0, "", "", kind, msg
	}
	flushOut()
	c.Env = os.Environ()
	if env.p != nil {
		for i, k := range env.p.keys {
			if env.p.live[i] {
				c.Env = append(c.Env, k+"="+env.p.vals[i])
			}
		}
	}
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	return finish(c.Run(), out.String(), errb.String())
}

// ExecLive runs a program with this program's input and output and
// returns its exit code.
func ExecLive(cmd string, args List[string], pos int32) (code int64, kind, msg string) {
	c, kind, msg := command(cmd, args, pos)
	if c == nil {
		return 0, kind, msg
	}
	flushOut()
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	code, _, _, kind, msg = finish(c.Run(), "", "")
	return code, kind, msg
}

func finish(err error, stdout, stderr string) (int64, string, string, string, string) {
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return int64(ee.ExitCode()), stdout, stderr, "", ""
		}
		return 0, "", "", "Failed", err.Error()
	}
	return 0, stdout, stderr, "", ""
}

// Sha256 returns the SHA-256 hash of s in hex.
func Sha256(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func oneChar(c string, fname string, pos int32) rune {
	r, n := utf8.DecodeRuneInString(c)
	if n == 0 || n != len(c) {
		Fail(pos, nil, "%s needs a single character, not %q", fname, c)
	}
	return r
}

// CharCode returns the Unicode number of a single character.
func CharCode(c string, pos int32) int64 { return int64(oneChar(c, "char_code", pos)) }

// FromCharCode returns the character with Unicode number n.
func FromCharCode(n int64, pos int32) string {
	if n < 0 || n > unicode.MaxRune || (n >= 0xD800 && n <= 0xDFFF) {
		Fail(pos, nil, "%d is not a Unicode character number", n)
	}
	return string(rune(n))
}

// IsLetter reports whether a single character is a letter.
func IsLetter(c string, pos int32) bool { return unicode.IsLetter(oneChar(c, "is_letter", pos)) }

// IsDigit reports whether a single character is a digit.
func IsDigit(c string, pos int32) bool { return unicode.IsDigit(oneChar(c, "is_digit", pos)) }

// IsUpper reports whether a single character is an upper case letter.
func IsUpper(c string, pos int32) bool { return unicode.IsUpper(oneChar(c, "is_upper", pos)) }
