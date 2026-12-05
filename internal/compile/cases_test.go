package compile_test

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/compile"
	"github.com/juanrgon/glass/internal/interp"
)

func mustLoadSource(t *testing.T, src string) *check.Program {
	t.Helper()
	prog, err := check.LoadSource("test.glass", src)
	if err != nil {
		t.Fatal(err)
	}
	if errs := check.Check(prog); len(errs) > 0 {
		t.Fatal(errs)
	}
	return prog
}

// sameAsInterpreter runs a program's examples and main both ways and
// fails on any difference.
func sameAsInterpreter(t *testing.T, src string) {
	t.Helper()
	prog := mustLoadSource(t, src)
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
			t.Errorf("example %q differs:\ninterp:  %#v\ncompile: %#v", w.Name, w, g)
		}
	}
	if prog.Entry.Fn("main") == nil {
		return
	}
	var wantOut bytes.Buffer
	werr := interp.Run(prog, &interp.Runtime{Out: &wantOut})
	var gotOut, gotErr bytes.Buffer
	code, err := compile.Run(prog, nil, strings.NewReader(""), &gotOut, &gotErr)
	if err != nil {
		t.Fatal(err)
	}
	if gotOut.String() != wantOut.String() {
		t.Errorf("output differs:\ninterp:\n%s\ncompile:\n%s", wantOut.String(), gotOut.String())
	}
	switch {
	case werr == nil && code != 0:
		t.Errorf("compiled program failed: %s", gotErr.String())
	case werr != nil && strings.TrimSpace(gotErr.String()) != werr.Error():
		t.Errorf("error differs:\ninterp:  %s\ncompile: %s", werr, gotErr.String())
	}
}

func TestContractFailure(t *testing.T) {
	sameAsInterpreter(t, `
fn pct(n: Int) -> Int
    needs n >= 0 and n <= 100
{
    n
}

fn show(n: Int) -> Str {
    "{pct(n)}%"
}

fn main()
    uses console
{
    print(show(120))
}
`)
}

func TestGivesFailure(t *testing.T) {
	sameAsInterpreter(t, `
fn half(n: Int) -> Int
    gives result * 2 == n
{
    div(n, 2)
}

fn main()
    uses console
{
    print(half(7))
}
`)
}

func TestMainError(t *testing.T) {
	sameAsInterpreter(t, `
enum Problem {
    Broken(Str)
}

fn main() -> () or Problem
    uses console
{
    print("before")
    err(Problem.Broken("disk"))
}
`)
}

func TestFailingExamples(t *testing.T) {
	sameAsInterpreter(t, `
fn add(a: Int, b: Int) -> Int {
    a + b
}

example "overflow" {
    let big = 9223372036854775807
    expect big + 1 > 0
}

example "wrong answers keep going" {
    print("start")
    expect add(1, 2) == 4
    expect add(2, 2) == 4 and add(1, 1) == 3
    expect [1, 2] == [1, 2, 3]
    print("end")
}

example "index out of range" {
    let xs = [1, 2, 3]
    expect xs[5] == 0
}

example "panic" {
    panic("stop here")
}
`)
}

func TestEndlessLoop(t *testing.T) {
	old := compile.ExampleMaxSteps
	compile.ExampleMaxSteps = 100_000
	defer func() { compile.ExampleMaxSteps = old }()
	oldI := interp.ExampleMaxSteps
	interp.ExampleMaxSteps = 100_000
	defer func() { interp.ExampleMaxSteps = oldI }()
	sameAsInterpreter(t, `
fn spin(n: Int) -> Int {
    spin(n + 1)
}

example "forever" {
    var n = 0
    while true {
        n = n + 1
    }
}

example "deep" {
    expect spin(0) == 0
}
`)
}

func TestListsAreValues(t *testing.T) {
	sameAsInterpreter(t, `
type Bag {
    name: Str
    items: List[Int]
}

fn add_one(mut xs: List[Int]) {
    push(mut xs, 1)
    xs[0] = 100
}

fn keep(xs: List[Int]) -> List[Int] {
    xs
}

example "copies never change" {
    var a = [1, 2, 3]
    let b = a
    a[0] = 9
    expect b == [1, 2, 3]
    expect a == [9, 2, 3]
    var grid = [[1, 2], [3, 4]]
    let row = grid[0]
    grid[0][1] = 7
    expect row == [1, 2]
    expect grid == [[1, 7], [3, 4]]
    var g2 = grid
    g2[1][0] = 5
    expect grid == [[1, 7], [3, 4]]
    expect g2 == [[1, 7], [5, 4]]
}

example "records hold copies" {
    var bag = Bag(name: "a", items: [1, 2])
    let before = bag
    bag.items[0] = 50
    expect before.items == [1, 2]
    expect bag.items == [50, 2]
    let other = bag with (name: "b")
    bag.items[1] = 0
    expect other.items == [50, 2]
    expect bag.items == [50, 0]
}

example "mut params change only the caller's variable" {
    var xs = [5, 6]
    let copy = xs
    add_one(mut xs)
    expect xs == [100, 6, 1]
    expect copy == [5, 6]
    var ys = keep(xs)
    ys[0] = 1
    expect xs == [100, 6, 1]
}

example "push in a loop" {
    var xs: List[Int] = []
    for i in 0..1000 {
        push(mut xs, i)
    }
    expect len(xs) == 1000
    expect sum(xs) == 499500
    var seen: List[List[Int]] = []
    var cur: List[Int] = []
    for i in 0..3 {
        push(mut cur, i)
        push(mut seen, cur)
    }
    expect seen == [[0], [0, 1], [0, 1, 2]]
}

example "loops see the list as it was" {
    var xs = [1, 2, 3]
    for x in xs {
        push(mut xs, x * 10)
    }
    expect xs == [1, 2, 3, 10, 20, 30]
}

example "sort makes its own copy" {
    var xs = [3, 1, 2]
    let before = xs
    sort(mut xs)
    expect xs == [1, 2, 3]
    expect before == [3, 1, 2]
}
`)
}

func TestExpressionsInOrder(t *testing.T) {
	sameAsInterpreter(t, `
enum Shape {
    Circle(Int)
    Square(Int)
    Dot
}

enum Oops {
    Bad(Str)
}

fn say(s: Str, n: Int) -> Int
    uses console
{
    print(s)
    n
}

fn pick(s: Shape) -> Int {
    let base = match s {
        Circle(r) => {
            if r > 10 {
                return 0
            }
            r * 3
        }
        Square(w) => w * w
        Dot => 1
    }
    base + 1
}

fn parse_both(a: Str, b: Str) -> Int or Oops {
    let x = try parse_int(a) else Oops.Bad(a)
    let y = if x > 0 {
        try parse_int(b) else Oops.Bad(b)
    } else {
        0
    }
    ok(x + y)
}

fn first_big(xs: List[Int]) -> Int {
    for x in xs {
        if x > 5 {
            return x
        }
    }
    -1
}

example "order of side effects" {
    let n = say("a", 1) + if say("b", 2) > 1 { say("c", 3) } else { say("d", 4) } + say("e", 5)
    expect n == 9
    let short = say("left", 0) > 1 and say("right", 1) > 0
    expect not short
    let long = say("left", 0) > 1 or { say("block", 1) > 0 }
    expect long
}

example "match and early return" {
    expect pick(Shape.Circle(2)) == 7
    expect pick(Shape.Circle(20)) == 1
    expect pick(Shape.Square(3)) == 10
    expect pick(Shape.Dot) == 2
    expect first_big([1, 9, 3]) == 9
    expect first_big([1]) == -1
}

example "try inside if" {
    expect parse_both("2", "3") == ok(5)
    expect parse_both("0", "x") == ok(0)
    expect parse_both("2", "x") == err(Oops.Bad("x"))
    expect parse_both("q", "3") == err(Oops.Bad("q"))
}

example "lambdas read the latest value" {
    var total = 1
    let f = fn(x: Int) -> Int { x + total }
    total = 10
    expect f(1) == 11
    expect map([1, 2], f) == [11, 12]
    expect fold([1, 2, 3], 0, fn(acc: Int, x: Int) -> Int { acc + x }) == 6
    let sq = fn(s: Shape) -> Int {
        match s {
            Square(w) => w * w
            _ because "only squares count" => 0
        }
    }
    expect sq(Shape.Square(4)) == 16
    let make = Shape.Circle
    expect make(3) == Shape.Circle(3)
}

example "decimals and units" {
    let price = 19.99
    expect price * 3.0 == 59.97
    expect round(2.5) == 3
    expect floor(-2.5) == -3
    expect 1.0 / 3.0 > 0.33
    print("{1.0 / 3.0} {round(-2.5)} {div(-7, 2)} {-7 % 3}")
}
`)
}

func TestRuntimeEffects(t *testing.T) {
	prog := mustLoadSource(t, `
fn fetch(host: Str) -> Str or NetError
    uses net(127.0.0.1)
{
    http_get("http://{host}/data")
}

fn main()
    uses console, net(127.0.0.1)
{
    match fetch("127.0.0.1:1") {
        ok(body) => print(body)
        err(e) => print("error")
    }
    match fetch("evil.example.com") {
        ok(body) => print(body)
        err(e) => print("error {e}")
    }
}
`)
	var out, errOut bytes.Buffer
	code, err := compile.Run(prog, nil, strings.NewReader(""), &out, &errOut)
	if err != nil {
		t.Fatal(err)
	}
	if code == 0 || !strings.Contains(errOut.String(), "fetch tried to use net(evil.example.com), which its signature does not allow") {
		t.Fatalf("want a capability error, got code %d: %s", code, errOut.String())
	}
	if out.String() != "error\n" {
		t.Errorf("output = %q", out.String())
	}
}
