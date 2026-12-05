# Glass

Glass is a small programming language designed to make code easy to review.

Reviewing code is hard. In most languages, you can't tell from a diff
whether a new line talks to the network, changes a value somewhere else,
or can fail. You have to go read the code it calls, then the code that
code calls. Now that AI writes a lot of code, reading has become the slow
part.

Glass makes the code say those things out loud, and the compiler checks
that it tells the truth. Then a review tool can tell you what a change
*does* before you read the text.

## What it looks like

```glass
// charge records the payment and returns the paid order.
fn charge(order: Order) -> Order or ChargeError
    uses db.write(orders)
    needs order.id != ""
    gives ok(paid) => paid.status == Status.Paid
{
    if len(order.items) == 0 {
        return err(ChargeError.EmptyOrder)
    }
    if order.status == Status.Paid {
        return err(ChargeError.AlreadyPaid)
    }
    let total = subtotal(order) + tax(subtotal(order))
    db_put("orders", order.id, "paid {total}")
    ok(order with (status: Status.Paid))
}
```

Reading only the first five lines, you know that `charge`:

- can fail, and how (`Order or ChargeError`)
- writes to the `orders` table and touches nothing else: no network, no
  files, no clock (`uses`)
- must be given an order with an id (`needs`)
- promises that a successful result is marked paid (`gives`)

Examples sit next to the code and run as tests:

```glass
example "an empty order cannot be charged" {
    let empty = sample() with (items: [])
    expect charge(empty) == err(ChargeError.EmptyOrder)
}
```

The full program is [examples/checkout.glass](examples/checkout.glass).

## What a review looks like

`glass review` compares two git revisions. It sorts changes by how much
attention they need: first what the code can now reach, then signatures,
types, tests and behavior. Changes it can prove are safe, like renames and
formatting, go last.

<!-- output: glass review main feature -->
```text
glass review main..feature

⚠ REACH  (what the code is allowed to touch)
  + net(api.trackly.io)   network host
      first used by notify (shop.glass:41)
      passed up through main

SIGNATURES  (callers may need to change)
  shop.glass:41  new function notify
      fn notify(order: Order) -> Str or NetError

TYPES
  shop.glass:25  enum ChargeError
      + variant Declined   every match on ChargeError must handle it, so none can miss it

EXAMPLES
  shop.glass:104  ✗ "tax is exact, with no float rounding" → fails
      expect failed: tax(100.00usd) == 8.25usd
        tax(100.00usd) is 9usd
      the example did not change, so the code under it did

BEHAVIOR  (read these closely)
  shop.glass:35  fn tax
      body changed: +1 -1 lines
  shop.glass:84  fn main
      body changed: +5 -1 lines

SAFE  (no change in behavior)
  shop.glass:31  fn subtotal
      local names changed: item → line
  shop.glass:65  fn describe → status_label
      renamed, same code

Summary: 1 reach change, 1 signature change, 1 type change, 1 example change, 2 behavior changes, 2 safe changes
```

The two versions behind this output are in
[testdata/review](testdata/review).

## The rules

The checker rejects code that would be hard to review. Every error says
what to do instead.

<!-- output: glass check testdata/readme/rules.glass -->
```text
testdata/readme/rules.glass:11:13: notify calls http_get, which uses net(api.trackly.io), but notify does not list it
    hint: add it to the signature: uses net(api.trackly.io)
testdata/readme/rules.glass:17:9: a catch-all arm on Status needs a reason, so a new case cannot slip by unnoticed
    hint: list the cases, or give a reason: _ because "why" => ...
testdata/readme/rules.glass:22:17: cannot use + on Int[usd] and Int[eur]
    hint: usd and eur are different units, and units never convert on their own
testdata/readme/rules.glass:26:10: sort can change its argument xs, so the call must say mut
    hint: write mut before it, like sort(mut xs), so readers can see it changes
testdata/readme/rules.glass:27:11: if needs Bool, not Int
    hint: Glass has no truthiness; compare explicitly, like x != 0

5 errors
```

Here is the full list.

**What code can reach**

- Every function lists its effects with `uses`: `console`, `clock`,
  `random`, `fs.read`, `fs.write`, `net`, `db.read`, `db.write`, `env`,
  `proc`. Most can be narrowed, like `net(api.stripe.com)`,
  `fs.read(data/)` or `proc(go)`.
- `main` takes the program's arguments as a parameter,
  `fn main(args: List[Str])`, so reading them shows in its signature.
- The list must be exact. A missing effect is an error, and so is an
  extra one, so the list can be trusted both ways.
- Calling a function means you also use its effects. Adding a network
  call deep inside the code changes every signature on the way up, and a
  reviewer sees it.
- Effects are checked again while the program runs. If a function lists
  `net(api.good.com)` and builds a URL to another host at runtime, the
  program stops before the request is sent.
- A function type lists its effects too: `Fn(Str) -> () uses console`.
  Calling a function value uses its effects, the same as a direct call.
  Anonymous functions list theirs like named ones do.
- `map`, `filter`, `fold`, `sort_by`, `any`, `all` and `find` only take
  functions without effects, so an effect can't hide inside them.

**What can fail**

- A function that can fail returns `T or E`. There are no exceptions.
- `try` marks every place a function can return early.
- Ignoring a result that can fail is an error.

**What changes**

- `let` values never change. `var` values can.
- `const` values sit at the top of a file and hold plain data, so the
  value is always right there to read.
- A function that changes its argument says `mut` in its signature, and
  every call says it too: `sort(mut xs)`.
- Records and lists are values. Changing a copy never changes the
  original.
- No shadowing: a name means one thing inside a function.

**What every case does**

- `match` must handle every case. Adding a variant to an enum breaks
  every `match` that doesn't handle it.
- A catch-all `_` on an enum needs a reason: `_ because "why" => ...`
- An arm with a guard (`n if n > 0 => ...`) never counts toward handling
  every case, since the compiler can't know when the guard is true.

**What a value means**

- No truthiness. `if` takes a `Bool`, never a number, list or text.
- Nothing converts on its own: no `5 + "3"`, no `Int + Dec`.
- No floats. `Dec` is an exact decimal, so `0.1 + 0.2 == 0.3`.
- `/` on `Int` is not allowed, because it hides rounding. Use `div(a, b)`
  or `dec(a) / dec(b)`.
- Units are part of the type. `5usd + 3eur` is an error, and so is
  `5usd + 3`.
- Records are built with field names: `Item(name: "Tea", price: 3usd)`.
- No `null`. Use an enum or `T or E`.

**Where names come from**

- Imports list every name: `use money.{usd, cents}`. `use money.*` is
  an error.

**What code promises**

- `needs` and `gives` are checked every time the function runs. When one
  fails, the error shows the values involved.
- `example` blocks run as tests in a sandbox: network and files return
  errors, the clock reads 0, random numbers are the same every run, the
  database starts empty, no environment variables are set, and other
  programs can't be run.

**How code looks**

- `glass fmt` prints every file in one standard layout. This is also how
  `glass review` knows a change is only formatting.

## Install

Glass compiles to native binaries. It turns your program into Go code
and builds that with the Go toolchain, so you need
[Go](https://go.dev/dl/) 1.22 or newer to install Glass and to build
programs with it.

```bash
go install github.com/juanrgon/glass/cmd/glass@latest
```

## Commands

```text
glass run <file.glass> [args]   compile a program and run its main function
glass build [-o name] <file>    compile a program to a native binary
glass check <files or folders>  check types, effects and rules without running
glass test <files or folders>   run every example block
glass fmt [-w] [-check] <files> print code in the standard layout
glass review [base] [head]      explain what changed between two git revisions
glass builtins                  list the built-in functions
glass version                   print the version
```

Try it from a clone of this repository:

```bash
git clone https://github.com/juanrgon/glass.git
cd glass
glass run examples/checkout.glass
glass build -o checkout examples/checkout.glass
glass test examples
echo "the cat and the hat" | glass run examples/wordcount.glass
```

## Learn more

- [docs/language.md](docs/language.md) is a short guide to the whole
  language.
- [examples](examples) has complete programs.
- [testdata/errors](testdata/errors) shows every rule with the error it
  gives.
- [compiler](compiler) is the Glass compiler. It is written in Glass.

## Working on the compiler

The compiler in [compiler](compiler) is a Glass program, and
`compiler/glass.glass` is its entry file. [cmd/glass/main.go](cmd/glass/main.go)
is the same compiler compiled to Go. It is committed so that `go install`
works without Glass, and you should not edit it by hand.

After changing `compiler/*.glass` or the Go runtime in
[internal/compile/rt](internal/compile/rt), regenerate the Go files and
run the tests:

```bash
scripts/seed.sh
go test ./...
```

`scripts/seed.sh` builds the compiler with itself until the Go it writes
stops changing. CI checks that the committed files match.

## Status

Glass is an early experiment. It works, and its tests pass, but expect
changes. Things that do not exist yet:

- Modules outside the entry file's folder, and packages.
- A real database. `db_get` and `db_put` keep data in memory while the
  program runs.
- Native code generation. Glass compiles to Go, so it needs Go installed
  to build programs.
- Editor support and syntax highlighting.
- Proof of contracts. `needs` and `gives` are checked at runtime, not
  proven ahead of time.
- In `glass review`, a function moved to another file shows up as removed
  and added.

## License

[MIT](LICENSE)
