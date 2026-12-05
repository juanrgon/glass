# The Glass language

This guide covers the whole language. Every code sample here is copied
from [testdata/programs/tour.glass](../testdata/programs/tour.glass),
which runs as part of the test suite, so the samples stay correct.

## A program

A program is one `.glass` file with a `main` function. Run it with
`glass run file.glass`.

```glass
fn main()
    uses console
{
    let trip = 12km + 3km
    print("trip: {trip}")
    var books: List[Book] = []
    push(mut books, Book(title: "Dune", pages: 412, price: 9.99usd))
    push(mut books, Book(title: "Holes", pages: 233, price: 7.50usd))
    print(longest(books))
}
```

`main` prints, so it says `uses console`. More on that below.

`glass build file.glass` makes a native binary instead. Glass turns the
program into Go code and builds it, so it needs Go installed.

`main` can also take the program's arguments and return an exit code.
Both show in its signature:

```glass
fn main(args: List[Str]) -> Int
    uses console, env(GLASS_GREETING)
{
    let greeting = get_or(env("GLASS_GREETING"), "Hello")
    match flag(args, "--name") {
        Some(name) => {
            print("{greeting}, {name}!")
            0
        }
        None => {
            print("usage: greet --name NAME")
            2
        }
    }
}
```

`args` holds the words after the program name. The `Int` that `main`
returns is the exit code, from 0 to 255. `main` can also return `()`, or
either one with an error, like `Int or ParseError`: an error prints and
exits with 1. Reading an environment variable is an effect, `env`, and it
can be narrowed to one variable like `env(GLASS_GREETING)`.

## Values

```glass
    let n = 42
    let price = 19.99usd
    let name = "Ada"
    let ready = true
    let nums = [1, 2, 3]
```

The basic types are:

| Type   | Example          | Notes                                        |
| ------ | ---------------- | -------------------------------------------- |
| `Int`  | `42`, `1_000`    | whole numbers; overflow is an error          |
| `Dec`  | `0.10`, `19.99`  | exact decimals, never floats                 |
| `Str`  | `"hi {name}"`    | text; `{expr}` puts a value inside           |
| `Bool` | `true`, `false`  | the only thing `if` and `while` accept       |
| `List[T]` | `[1, 2, 3]`   | ordered values of one type                   |
| `Map[K, V]` | `["a": 1]`  | values found by key; see Maps below          |
| `(A, B)` | `(1, "a")`     | a few values together; see Tuples below      |
| `()`   |                  | "nothing", returned by functions with no result |

Glass has no floats and no `null`. Nothing converts on its own: use
`str(n)`, `dec(n)`, `round(d)` and `parse_int(s)` when you mean it.

`/` works on `Dec` but not on `Int`, because integer division hides
rounding. Use `div(a, b)` to round down on purpose, or `dec(a) / dec(b)`.

## Units

A unit is part of a number's type.

```glass
unit usd
unit km
```

`12km + 3km` is `15km`. `5usd + 3km` and `5usd + 3` are errors. Multiplying
by a plain number keeps the unit:

```glass
    expect price * 2.0 == 39.98usd
```

Write a unit in a type as `Int[km]` or `Dec[usd]`.

## Names that change and names that don't

`let` names never change. `var` names can.

A function that changes an argument marks the parameter `mut`. Every call
must say `mut` too, so a reader can see the change without opening the
function:

```glass
fn add_tax(mut prices: List[Dec[usd]], rate: Dec) {
    for i in 0..len(prices) {
        prices[i] = prices[i] + prices[i] * rate
    }
}
```

```glass
    var prices = [10.00usd, 20.00usd]
    add_tax(mut prices, 0.10)
```

A field of a variable can be passed as `mut` too:

```glass
    add_tax(mut order.prices, 0.10)
```

Two `mut` arguments in one call can't reach the same value, so
`f(mut order, mut order.prices)` is an error.

Records and lists are values. Assigning one to another name makes a copy,
so a change through one name never shows up through another.

A name can't be declared twice in places that can see each other. Inside
a function, a name means one thing.

## Constants

A `const` at the top of a file names a value that never changes:

```glass
const free_shipping = 25.00usd

fn ships_free(books: List[Book]) -> Bool {
    var total = 0.00usd
    for b in books {
        total = total + b.price
    }
    total >= free_shipping
}
```

A constant holds plain data: literals, other constants, operators, and
lists, maps, tuples, records and enum cases built from them. It can't call
a function or use `if`, so its value is always right there to read. No
local name can reuse a constant's name.

When a constant's value changes, `glass review` lists it under BEHAVIOR
with the old value, the new value and every function that reads it.

## Loops

`for x in xs` runs once for each item of a list, and `for i in 0..n`
counts from `0` up to but not including `n`. `while cond { ... }` runs
while `cond` is true.

`break` leaves the loop. `continue` skips to the next round:

```glass
fn first_long(books: List[Book]) -> Str {
    var title = "none"
    for b in books {
        if b.pages < 300 {
            continue
        }
        title = b.title
        break
    }
    title
}
```

Both work on the innermost loop. An anonymous function can't use them
to leave a loop around it.

## Records

```glass
type Book {
    title: Str
    pages: Int
    price: Dec[usd]
}
```

Build a record with field names, and make a changed copy with `with`:

```glass
    let book = Book(title: "Dune", pages: 412, price: 9.99usd)
    let sale = book with (price: 5.00usd)
```

`book` keeps its old price.

## Enums and match

An enum is a value that is one of several cases. A case can carry values.

```glass
enum Shape {
    Circle(Int)
    Rect(Int, Int)
    Dot
}
```

In code you name the enum, like `Shape.Rect(2, 3)`. In a `match`, you
write the case alone:

```glass
fn area(s: Shape) -> Int {
    match s {
        Circle(r) => 3 * r * r
        Rect(w, h) => w * h
        Dot => 0
    }
}
```

A `match` must handle every case. When someone adds a case to `Shape`,
every `match` that misses it stops compiling, so the reviewer sees each
place that needs a decision.

A catch-all `_` hides future cases, so it needs a reason:

```glass
        _ because "only dots get a name" => "a shape"
```

A pattern can look inside a record by field name. Fields you leave out
can hold anything. An arm can also add a guard with `if`: the arm only
runs when the pattern fits and the guard is true. Otherwise the next arm
gets a turn.

```glass
fn shelf_tag(b: Book) -> Str {
    match b {
        Book(pages: p) if p > 400 => "long read"
        Book(title: "Dune") => "classic"
        _ => "book"
    }
}
```

The compiler can't know when a guard is true, so a guarded arm never
counts toward handling every case. Keep an arm without a guard for each
case.

## Functions

```glass
fn longest(books: List[Book]) -> List[Str] {
    let big = filter(books, fn(b: Book) -> Bool { b.pages > 300 })
    map(big, fn(b: Book) -> Str { b.title })
}
```

The last expression in a block is its value. `return` leaves early.

`fn(...) -> T { ... }` makes an anonymous function. Anonymous functions
can read names around them but can't change them. They list their
effects with `uses`, like named functions (see
[Functions as values](#functions-as-values)).

## Built-in functions

Glass comes with functions for lists, text, maps and numbers:

```glass
    let pages = [412, 180, 320]
    expect any(pages, fn(p: Int) -> Bool { p > 400 })
    expect find(pages, fn(p: Int) -> Bool { p < 200 }) == Option.Some(180)
    expect index_of(pages, 320) == Option.Some(2)
    expect slice(pages, 0, 2) == [412, 180]
    expect unique([1, 1, 2]) == [1, 2]
    expect "dune.txt".ends_with(".txt")
    expect replace("a-b", "-", " ") == "a b"
    expect pad_left("7", 3) == "  7"
```

- Lists: `len`, `push`, `pop`, `insert`, `remove_at`, `slice`, `reverse`,
  `sort`, `sort_by`, `map`, `filter`, `fold`, `any`, `all`, `find`,
  `index_of`, `contains`, `sum`, `unique`, `flatten`, `fill`,
  `enumerate` and `zip`.
- Text: `split`, `join`, `lines`, `chars`, `trim`, `upper`, `lower`,
  `starts_with`, `ends_with`, `replace`, `repeat`, `pad_left`,
  `pad_right`, `slice`, `index_of`, `contains`, `str`, `char_code`,
  `from_char_code`, `is_letter`, `is_digit`, `is_upper` and `sha256`.
- Numbers: `abs`, `min`, `max`, `div`, `pow`, `dec`, `round`, `floor`,
  `parse_int` and `parse_dec`.
- Maps: `get`, `keys`, `values`, `entries`, `remove` and `contains`.
- Options: `get_or`, `is_some` and `is_none`.
- The outside world, each with an effect: `print`, `eprint`, `stdin`,
  `read_file`, `write_file`, `list_dir`, `is_dir`, `make_dir`,
  `make_temp_dir`, `rename_path`, `copy_file`, `remove_path`, `exec`, `exec_live`,
  `env`, `now`, `random` and `http_get`.

A function that can come up empty, like `find`, `index_of` or `pop`,
gives an `Option`, never a made-up value like `-1`. A function that
changes a list, like `pop` or `insert`, takes it as `mut`. Places in text
count characters, not bytes. A built-in's name can't be used for
anything else, so there is never doubt about which `find` a call means.

Run `glass builtins` to see every built-in with a one-line description.

## Dot calls

`x.f(a)` is another way to write `f(x, a)`. It reads well when calls
chain:

```glass
    expect "  dune ".trim().upper() == "DUNE"
```

```glass
    expect books.longest() == longest(books)
```

A function that changes its first argument can't be called with a dot.
You write `push(mut xs, 1)`, never `xs.push(1)`, so every change still
shows `mut` at the call.

When a record has a field that holds a function, `r.f(x)` calls that
field.

## Generics

A function, record or enum can take type parameters in square brackets.
Here `T` stands for whatever type the caller uses:

```glass
fn last[T](xs: List[T]) -> T
    needs len(xs) > 0
{
    xs[len(xs) - 1]
}
```

```glass
type Shelf[T] {
    label: Str
    items: List[T]
}
```

You never write the type at the call. Glass works it out from the
values, so `last([1, 2, 3])` gives an `Int` and `last(["a", "b"])` gives
a `Str`. When the values don't say, give the name a type:

```glass
    let empty: Shelf[Book] = Shelf(label: "new", items: [])
```

Generic code can't know what `T` is, so it can only pass `T` values
around, store them, print them and compare them with `==` and `!=`. A
type argument can't be a function type.

A generic function can't be passed around as a value. Wrap it in an
anonymous function with the types you need.

Generic code is compiled once for each set of types it is used with, so
it runs as fast as code written for one type.

## Option

Glass has no null. A value that may be missing is an `Option[T]`, which
is either `Option.Some(x)` or `Option.None`:

```glass
fn find_book(books: List[Book], title: Str) -> Option[Book] {
    for b in books {
        if b.title == title {
            return Option.Some(b)
        }
    }
    Option.None
}
```

To use the value, `match` on it. The compiler makes sure the missing case
is handled:

```glass
    match find_book(books, title) {
        Some(b) => "{b.price}"
        None => "not in stock"
    }
```

When a fallback value is enough, `get_or` is shorter than a `match`:

```glass
    expect get_or(nothing, 5) == 5
```

## Maps

A `Map[K, V]` finds a value by its key. Write one with `key: value`
pairs, or `[:]` for an empty map:

```glass
    let ages = ["Ada": 36, "Alan": 41]
```

`m[k]` reads a value and `m[k] = v` adds or replaces one:

```glass
fn count_titles(books: List[Book]) -> Map[Str, Int] {
    var counts: Map[Str, Int] = [:]
    for b in books {
        if contains(counts, b.title) {
            counts[b.title] = counts[b.title] + 1
        } else {
            counts[b.title] = 1
        }
    }
    counts
}
```

Reading a key that isn't there stops the program. When a key may be
missing, `get(m, k)` gives an `Option` instead:

```glass
    expect get(ages, "Grace") == Option.None
```

The other map functions are `len(m)`, `contains(m, k)`, `keys(m)`,
`values(m)` and `remove(mut m, k)`.

A map keeps its keys in the order they were added, so `keys(m)` and
printing give the same answer every run. `for` can't loop over a map
directly: loop over `keys(m)` or `values(m)`, so the reader can see
which one you mean.

Maps are values, like lists. You can't change a value inside a map in
place, like `m[k].count = 1`. Copy it out, change it, and put it back
with `m[k] = v`, so every change to a map is a line that says `m[...] =`.

A key can be any type that can be compared with `==`, which leaves out
functions.

## Tuples

A tuple holds a few values of different types, like `(Int, Str)`. It is
handy for returning two things at once:

```glass
fn cheapest(books: List[Book]) -> (Str, Dec[usd])
    needs len(books) > 0
{
    var best = books[0]
    for b in books {
        if b.price < best.price {
            best = b
        }
    }
    (best.title, best.price)
}
```

Glass has no `.0` or `.1`. You take a tuple apart and name each part,
so the reader sees what each one means:

```glass
    let (title, price) = cheapest(books)
```

`for` can take items apart too. `entries(m)` gives a map's
`(key, value)` pairs, `enumerate(xs)` gives `(index, item)` pairs, and
`zip(xs, ys)` pairs up two lists of the same length:

```glass
    for (name, n) in entries(count_titles(books)) {
        push(mut report, "{name}: {n}")
    }
```

`match` can look inside tuples, like `(true, _) => ...`. When the values
need names that last, use a record instead.

## Errors

A function that can fail returns `T or E`. `ok(x)` is success and
`err(e)` is failure.

```glass
enum LoadError {
    Missing(Str)
    BadNumber(Str)
}
```

```glass
fn first_word(text: Str) -> Str or LoadError {
    let words = split(trim(text), " ")
    if words[0] == "" {
        return err(LoadError.Missing("no words"))
    }
    ok(words[0])
}
```

`try` unwraps a success or returns the error right away. `try ... else`
turns one kind of error into another:

```glass
fn read_count(text: Str) -> Int or LoadError {
    let word = try first_word(text)
    let n = try parse_int(word) else LoadError.BadNumber(word)
    ok(n)
}
```

Every `try` is a place the function can return early, and you can see
each one. A result that can fail can't be ignored: use it, `try` it, or
`match` on it.

The built-in errors are `IoError`, `NetError`, `ParseError` and
`DbError`. Use `T or E` when you need to say why something failed, and
`Option[T]` when "nothing" is a normal answer.

## Effects

A function lists what it can touch outside itself with `uses`:

```glass
fn read_config() -> Str or IoError
    uses fs.read(config/)
{
    read_file("config/app.txt")
}
```

The effects are:

| Effect       | Allows                        | Narrow it like        |
| ------------ | ----------------------------- | --------------------- |
| `console`    | printing and reading input    |                       |
| `clock`      | reading the time              |                       |
| `random`     | random numbers                |                       |
| `fs.read`    | reading files                 | `fs.read(config/)`    |
| `fs.write`   | writing files                 | `fs.write(out/)`      |
| `net`        | network requests              | `net(api.stripe.com)` |
| `db.read`    | reading the database          | `db.read(orders)`     |
| `db.write`   | writing the database          | `db.write(orders)`    |
| `env`        | reading environment variables | `env(HOME)`           |
| `proc`       | running other programs        | `proc(go)`            |

The rules:

- The list must be exact. A missing effect is an error, and so is one
  that isn't used.
- Calling a function uses its effects too, so they show up in every
  caller's signature, all the way up to `main`.
- Narrowed effects are checked again at runtime. If `read_config` built
  a path outside `config/`, the program would stop before reading it.
- `needs` and `gives` can't use effects. Examples can, but they run in a
  sandbox (see below).

### Functions as values

A function type lists its effects too, so they never hide behind a
value:

```glass
fn each_line(texts: List[Str], show: Fn(Str) -> () uses console)
    uses console
{
    for line in texts {
        show(line)
    }
}
```

Calling `show` uses `console`, so `each_line` must list it. An anonymous
function lists its effects the same way a named one does:

```glass
    each_line(["a", "b"], fn(s: Str) -> () uses console { print(s) })
```

A function with fewer effects fits where more are allowed, so a pure
function can be passed to `each_line`. The reverse is an error. A `mut`
argument must match its parameter's type exactly, effects included, so a
function can't slip a function with effects back into a pure variable.

`map`, `filter`, `fold`, `sort_by`, `any`, `all` and `find` only take
functions without effects. They run the function out of sight, so an effect there would not
show up where it happens. Use a `for` loop instead.

## Contracts

`needs` says what must be true when a function is called. `gives` says
what the function promises about its result, which is named `result`.

```glass
fn percent(part: Int, whole: Int) -> Dec
    needs whole > 0
    gives result >= 0.0
{
    dec(part) * 100.0 / dec(whole)
}
```

Both are checked on every call. When one fails, the error shows the
values involved, like `whole is 0`.

For a function that returns `T or E`, `gives` can match the result:
`gives ok(paid) => paid.status == Status.Paid`.

## Examples

An `example` is a test that sits next to the code.

```glass
example "errors are values" {
    expect read_count("12 apples") == ok(12)
    expect read_count("   ") == err(LoadError.Missing("no words"))
    expect read_count("many apples") == err(LoadError.BadNumber("many"))
}
```

`glass test` runs them. When an `expect` fails, it shows both sides.

Examples run in a sandbox, so they give the same answer every time:

- network calls return `NetError.Offline`
- file calls return `IoError.Denied`
- the clock reads 0
- random numbers come from a fixed seed
- the database starts empty
- no environment variables are set
- running another program returns `ProcError.Denied`

```glass
example "files are not available in examples" {
    match read_config() {
        ok(text) => panic("expected an error, got {text}")
        err(e) => {
            expect e == IoError.Denied("files are not available here")
        }
    }
}
```

## Modules

Other `.glass` files in the same folder are modules. Import names one by
one:

```text
use money.{usd, cents}
```

`use money.*` is an error, so you can always tell where a name came
from.

## Formatting

`glass fmt` prints code in one standard layout: 4-space indents, long
argument lists split one per line, comments kept. Because of this,
`glass review` can tell when a change is only formatting.

## Review

`glass review base head` compares two git revisions and reports, in
order:

1. **Problems**: code that no longer checks.
2. **Reach**: effects that were added or removed.
3. **Signatures**: functions added, removed, or with new parameter or
   return types.
4. **Types**: records and enums that changed.
5. **Examples**: examples that changed or now fail.
6. **Behavior**: function bodies that changed. Read these closely.
7. **Safe**: changes that can't change behavior, like renamed local
   names, renamed functions with the same code, and formatting.

See the [README](../README.md#what-a-review-looks-like) for sample
output.
