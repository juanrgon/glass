package rt

import (
	"math"
	"math/big"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

func nowMillis() int64 { return time.Now().UnixMilli() }

// ---- Int ----

// AddI adds two Ints, failing on overflow.
func AddI(a, b int64, pos int32) int64 {
	r := a + b
	if (a > 0 && b > 0 && r < 0) || (a < 0 && b < 0 && r >= 0) {
		Fail(pos, nil, "Int overflow")
	}
	return r
}

// SubI subtracts two Ints, failing on overflow.
func SubI(a, b int64, pos int32) int64 {
	if b == math.MinInt64 {
		Fail(pos, nil, "Int overflow")
	}
	return AddI(a, -b, pos)
}

// MulI multiplies two Ints, failing on overflow.
func MulI(a, b int64, pos int32) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	r := a * b
	if r/b != a || (a == -1 && b == math.MinInt64) || (b == -1 && a == math.MinInt64) {
		Fail(pos, nil, "Int overflow")
	}
	return r
}

// NegI negates an Int.
func NegI(a int64, pos int32) int64 {
	if a == math.MinInt64 {
		Fail(pos, nil, "Int overflow")
	}
	return -a
}

// ModI is a % b, with the sign of b.
func ModI(a, b int64, pos int32) int64 {
	if b == 0 {
		Fail(pos, nil, "%% by zero")
	}
	r := a % b
	if r != 0 && (r < 0) != (b < 0) {
		r += b
	}
	return r
}

// DivI divides two Ints, rounding down.
func DivI(a, b int64, pos int32) int64 {
	if b == 0 {
		Fail(pos, nil, "div by zero")
	}
	if a == math.MinInt64 && b == -1 {
		Fail(pos, nil, "Int overflow")
	}
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// AbsI is the absolute value of an Int.
func AbsI(a int64, pos int32) int64 {
	if a < 0 {
		return NegI(a, pos)
	}
	return a
}

// PowI raises a to the power b.
func PowI(a, b int64, pos int32) int64 {
	if b < 0 {
		Fail(pos, nil, "pow needs an exponent of 0 or more, not %d", b)
	}
	r := int64(1)
	for ; b > 0; b-- {
		r = MulI(r, a, pos)
	}
	return r
}

// ReprInt prints an Int with its unit.
func ReprInt(n int64, unit string) string { return strconv.FormatInt(n, 10) + unit }

// ---- Dec ----

// Dec is an exact decimal. Values never change once made.
type Dec struct{ r *big.Rat }

var zeroRat = new(big.Rat)

func (d Dec) rat() *big.Rat {
	if d.r == nil {
		return zeroRat
	}
	return d.r
}

// DecLit parses a decimal literal.
func DecLit(s string) Dec {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		panic("bad decimal literal " + s)
	}
	return Dec{r}
}

// DecFromInt converts an Int to a Dec.
func DecFromInt(n int64) Dec { return Dec{new(big.Rat).SetInt64(n)} }

func AddD(a, b Dec) Dec { return Dec{new(big.Rat).Add(a.rat(), b.rat())} }
func SubD(a, b Dec) Dec { return Dec{new(big.Rat).Sub(a.rat(), b.rat())} }
func MulD(a, b Dec) Dec { return Dec{new(big.Rat).Mul(a.rat(), b.rat())} }
func NegD(a Dec) Dec    { return Dec{new(big.Rat).Neg(a.rat())} }
func AbsD(a Dec) Dec    { return Dec{new(big.Rat).Abs(a.rat())} }
func CmpD(a, b Dec) int { return a.rat().Cmp(b.rat()) }

// QuoD divides two Decs exactly.
func QuoD(a, b Dec, pos int32) Dec {
	if b.rat().Sign() == 0 {
		Fail(pos, nil, "division by zero")
	}
	return Dec{new(big.Rat).Quo(a.rat(), b.rat())}
}

// RoundD rounds to the nearest Int, halves away from zero. FloorD rounds
// down.
func RoundD(d Dec, unit string, pos int32) int64 { return toInt(d, false, "round", unit, pos) }
func FloorD(d Dec, unit string, pos int32) int64 { return toInt(d, true, "floor", unit, pos) }

func toInt(d Dec, floor bool, name, unit string, pos int32) int64 {
	num := new(big.Int).Set(d.rat().Num())
	den := d.rat().Denom()
	q := new(big.Int)
	if floor {
		q.Div(num, den) // Euclidean division rounds down for a positive divisor
	} else {
		abs := new(big.Int).Abs(num)
		r := new(big.Int)
		q.QuoRem(abs, den, r)
		if r.Mul(r, big.NewInt(2)).Cmp(den) >= 0 {
			q.Add(q, big.NewInt(1))
		}
		if num.Sign() < 0 {
			q.Neg(q)
		}
	}
	if !q.IsInt64() {
		Fail(pos, nil, "%s(%s) is too big for Int", name, ReprDec(d, unit))
	}
	return q.Int64()
}

// ReprDec prints a Dec with its unit.
func ReprDec(d Dec, unit string) string { return DecString(d.rat()) + unit }

// DecKey gives an exact string for a Dec, for use as a map key. Unlike
// DecString it never cuts digits, so 1/3 and 0.33333333333333333333 differ.
func DecKey(d Dec) string { return d.rat().RatString() }

// DecString prints an exact decimal. Values like 1/3 that never end are
// cut after 20 digits and marked with "...".
func DecString(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	d := new(big.Int).Set(r.Denom())
	two, five, ten := big.NewInt(2), big.NewInt(5), big.NewInt(10)
	zero := new(big.Int)
	mod := new(big.Int)
	digits := 0
	for {
		if d.Cmp(big.NewInt(1)) == 0 {
			break
		}
		if mod.Mod(d, ten).Cmp(zero) == 0 {
			d.Div(d, ten)
		} else if mod.Mod(d, two).Cmp(zero) == 0 {
			d.Div(d, two)
		} else if mod.Mod(d, five).Cmp(zero) == 0 {
			d.Div(d, five)
		} else {
			digits = -1
			break
		}
		digits++
	}
	if digits >= 0 {
		s := r.FloatString(digits)
		if strings.Contains(s, ".") {
			s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		}
		return s
	}
	return strings.TrimRight(r.FloatString(20), "0") + "..."
}

// ---- Str ----

// ReprStr quotes text.
func ReprStr(s string) string { return strconv.Quote(s) }

// ReprBool prints true or false.
func ReprBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// ReprRange prints lo..hi.
func ReprRange(r Range) string {
	return strconv.FormatInt(r.Lo, 10) + ".." + strconv.FormatInt(r.Hi, 10)
}

// LenStr counts the characters in text.
func LenStr(s string) int64 { return int64(len([]rune(s))) }

// Split splits s at each sep.
func Split(s, sep string, pos int32) List[string] {
	if sep == "" {
		Fail(pos, nil, "split needs a separator; use chars(s) to get single characters")
	}
	return ListOf(strings.Split(s, sep)...)
}

// Lines splits text into lines.
func Lines(s string) List[string] {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return List[string]{}
	}
	return ListOf(strings.Split(s, "\n")...)
}

// Chars splits text into single characters.
func Chars(s string) List[string] {
	parts := make([]string, 0, len(s))
	for _, r := range s {
		parts = append(parts, string(r))
	}
	return ListOf(parts...)
}

// Join joins text with sep between items.
func Join(xs List[string], sep string) string { return strings.Join(xs.Items(), sep) }

// Repeat repeats text n times.
func Repeat(s string, n int64, pos int32) string {
	if n < 0 {
		Fail(pos, nil, "repeat needs a count of 0 or more, not %d", n)
	}
	return strings.Repeat(s, int(n))
}

// Slice returns the characters of s from lo up to but not including hi.
func Slice(s string, lo, hi int64, pos int32) string {
	rs := []rune(s)
	if lo < 0 || hi > int64(len(rs)) || lo > hi {
		Fail(pos, nil, "slice %d..%d is out of range for text of length %d", lo, hi, len(rs))
	}
	return string(rs[lo:hi])
}

// IndexOf returns the character position of the first sub in s.
func IndexOf(s, sub string) (int64, bool) {
	i := strings.Index(s, sub)
	if i < 0 {
		return 0, false
	}
	return int64(len([]rune(s[:i]))), true
}

// ParseInt reads an Int from text.
func ParseInt(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

var decPattern = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// ParseDec reads a Dec from text.
func ParseDec(s string) (Dec, bool) {
	if !decPattern.MatchString(s) {
		return Dec{}, false
	}
	return DecLit(s), true
}

// Host returns the host of a URL, or false when it is not a valid URL.
func Host(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false
	}
	return u.Hostname(), true
}

// Fetch fetches a URL. kind is "" on success, or the NetError variant.
func Fetch(raw string, pos int32) (body, kind, msg string, status int64) {
	host, ok := Host(raw)
	if !ok {
		return "", "Failed", "not a valid URL: " + raw, 0
	}
	Need("net", host, pos)
	if Sandbox || HTTPGet == nil {
		return "", "Offline", "", 0
	}
	b, st, err := HTTPGet(raw)
	if err != nil {
		return "", "Failed", err.Error(), 0
	}
	if st < 200 || st > 299 {
		return "", "Status", "", int64(st)
	}
	return b, "", "", 0
}

func sortStrings(xs []string) { sort.Strings(xs) }

// Cat joins text pieces.
func Cat(parts ...string) string { return strings.Join(parts, "") }

// ---- Result ----

// Result is "T or E".
type Result[T, E any] struct {
	Ok bool
	V  T
	E  E
}

// OK builds a success.
func OK[T, E any](v T) Result[T, E] { return Result[T, E]{Ok: true, V: v} }

// Err builds a failure.
func Err[T, E any](e E) Result[T, E] { return Result[T, E]{E: e} }

// ContainsStr reports whether s holds sub.
func ContainsStr(s, sub string) bool { return strings.Contains(s, sub) }

// StartsWith reports whether s begins with prefix.
func StartsWith(s, prefix string) bool { return strings.HasPrefix(s, prefix) }

// EndsWith reports whether s ends with suffix.
func EndsWith(s, suffix string) bool { return strings.HasSuffix(s, suffix) }

// Replace changes every old in s to new.
func Replace(s, old, new string, pos int32) string {
	if old == "" {
		Fail(pos, nil, "replace needs text to look for, but old is empty")
	}
	return strings.ReplaceAll(s, old, new)
}

// Pad adds spaces to s until it is width characters long.
func Pad(s string, width int64, left bool) string {
	n := width - LenStr(s)
	if n <= 0 {
		return s
	}
	if left {
		return strings.Repeat(" ", int(n)) + s
	}
	return s + strings.Repeat(" ", int(n))
}

// Trim removes spaces from both ends.
func Trim(s string) string { return strings.TrimSpace(s) }

// Upper is upper case.
func Upper(s string) string { return strings.ToUpper(s) }

// Lower is lower case.
func Lower(s string) string { return strings.ToLower(s) }
