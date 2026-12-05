package syntax

// File is one parsed .glass file.
type File struct {
	Name     string
	Decls    []Decl
	Comments []Comment
}

// Decl is a top-level declaration.
type Decl interface {
	declNode()
	Span() (Pos, Pos)
}

// Span holds the first and last line of a node, used by the formatter
// to keep blank lines and comments in place.
type span struct {
	Start Pos
	End   Pos
}

func (s span) Span() (Pos, Pos) { return s.Start, s.End }

// UseDecl imports names from another file: use money.{fmt_usd, Cents}
type UseDecl struct {
	span
	Module string
	Names  []string
	Wild   bool
}

// UnitDecl declares a unit of measure: unit usd
type UnitDecl struct {
	span
	Name string
}

// Field is a named, typed field in a record type.
type Field struct {
	Name string
	Type *TypeExpr
	Pos  Pos
}

// TypeParam is a type parameter of a generic declaration, like T in
// fn first[T](xs: List[T]) -> T.
type TypeParam struct {
	Name string
	Pos  Pos
}

// TypeDecl declares a record type.
type TypeDecl struct {
	span
	Name       string
	TypeParams []TypeParam
	Fields     []Field
}

// Variant is one case of an enum.
type Variant struct {
	Name    string
	Payload []*TypeExpr
	Pos     Pos
}

// EnumDecl declares an enum.
type EnumDecl struct {
	span
	Name       string
	TypeParams []TypeParam
	Variants   []Variant
}

// Param is a function parameter.
type Param struct {
	Name string
	Type *TypeExpr
	Mut  bool
	Pos  Pos
}

// Effect is one entry in a uses clause, like net(api.stripe.com) or
// db.write(orders). Arg is empty when the effect is unrestricted.
type Effect struct {
	Name string // net, console, clock, random, fs.read, fs.write, db.read, db.write
	Arg  string
	Pos  Pos
}

func (e Effect) String() string {
	if e.Arg == "" {
		return e.Name
	}
	return e.Name + "(" + e.Arg + ")"
}

// Gives is a postcondition. When Pat is set, Cond is only checked when
// the result matches Pat.
type Gives struct {
	Pat  Pattern
	Cond Expr
}

// FnDecl declares a function.
type FnDecl struct {
	span
	Name       string
	TypeParams []TypeParam
	Params     []Param
	Ret        *TypeExpr // nil means ()
	Err        *TypeExpr // set for "T or E" results
	Uses       []Effect
	Needs      []Expr
	Gives      []Gives
	Body       *Block
}

// ConstDecl names a fixed value: const max_pages = 400. The value is
// plain data, so a reader sees it right where it is declared.
type ConstDecl struct {
	span
	Name  string
	Type  *TypeExpr // optional
	Value Expr
}

// ExampleDecl is a named example that runs as a test.
type ExampleDecl struct {
	span
	Name string
	Body *Block
}

func (*UseDecl) declNode()     {}
func (*UnitDecl) declNode()    {}
func (*TypeDecl) declNode()    {}
func (*EnumDecl) declNode()    {}
func (*FnDecl) declNode()      {}
func (*ConstDecl) declNode()   {}
func (*ExampleDecl) declNode() {}

// TypeExpr is a type as written in source.
type TypeExpr struct {
	Name string      // Int, Str, List, Order, Fn, or "()"
	Args []*TypeExpr // List[Int], Int[usd]; for Fn, the params
	Ret  *TypeExpr   // for Fn
	Uses []Effect    // for Fn: what calling it may touch
	Pos  Pos
}

// Stmt is a statement in a block.
type Stmt interface {
	stmtNode()
	Span() (Pos, Pos)
}

// LetStmt is let or var. Pat is set instead of Name when the value is
// taken apart, as in let (q, r) = pair.
type LetStmt struct {
	span
	Name  string
	Pat   *TuplePat
	Var   bool
	Type  *TypeExpr
	Value Expr
}

// AssignStmt assigns to a var, a field of a var, or an element of a var list.
type AssignStmt struct {
	span
	Target Expr
	Value  Expr
}

// ReturnStmt returns from the function.
type ReturnStmt struct {
	span
	Value Expr // may be nil
}

// BreakStmt leaves the innermost loop.
type BreakStmt struct{ span }

// ContinueStmt starts the next round of the innermost loop.
type ContinueStmt struct{ span }

// ForStmt loops over a list or range. Pat is set instead of Name when
// each item is taken apart, as in for (k, v) in entries(m).
type ForStmt struct {
	span
	Name string
	Pat  *TuplePat
	Iter Expr
	Body *Block
}

// WhileStmt loops while a condition holds.
type WhileStmt struct {
	span
	Cond Expr
	Body *Block
}

// ExpectStmt checks a condition inside an example.
type ExpectStmt struct {
	span
	Cond Expr
	Src  string
}

// ExprStmt is an expression used as a statement.
type ExprStmt struct {
	span
	X Expr
}

func (*LetStmt) stmtNode()      {}
func (*AssignStmt) stmtNode()   {}
func (*ReturnStmt) stmtNode()   {}
func (*BreakStmt) stmtNode()    {}
func (*ContinueStmt) stmtNode() {}
func (*ForStmt) stmtNode()      {}
func (*WhileStmt) stmtNode()    {}
func (*ExpectStmt) stmtNode()   {}
func (*ExprStmt) stmtNode()     {}

// Expr is an expression.
type Expr interface {
	exprNode()
	At() Pos
}

type at struct{ P Pos }

func (a at) At() Pos { return a.P }

// IntLit is an integer literal, maybe with a unit.
type IntLit struct {
	at
	Text string
	Unit string
}

// DecLit is an exact decimal literal, maybe with a unit.
type DecLit struct {
	at
	Text string
	Unit string
}

// StrLit is a string literal with optional {interpolation}.
type StrLit struct {
	at
	Parts []StrPart
	Exprs []Expr // parsed expressions, one per IsExpr part, in order
}

// BoolLit is true or false.
type BoolLit struct {
	at
	Value bool
}

// UnitLit is the empty value ().
type UnitLit struct{ at }

// Name refers to a variable, function or type.
type Name struct {
	at
	Name string
}

// ListLit is [a, b, c].
type ListLit struct {
	at
	Elems []Expr
}

// TupleLit is (a, b), with at least two items.
type TupleLit struct {
	at
	Elems []Expr
}

// MapLit is ["a": 1, "b": 2], or [:] for an empty map.
type MapLit struct {
	at
	Keys []Expr
	Vals []Expr
}

// Arg is a call argument. Name is set for named arguments. Mut marks a
// mutable argument: push(mut xs, 1).
type Arg struct {
	Name  string
	Mut   bool
	Value Expr
}

// Call is f(args).
type Call struct {
	at
	Fn   Expr
	Args []Arg
}

// Field is x.name. It is also used for qualified names like Status.Paid.
type FieldExpr struct {
	at
	X    Expr
	Name string
}

// Index is xs[i].
type Index struct {
	at
	X     Expr
	Index Expr
}

// Unary is -x or not x.
type Unary struct {
	at
	Op string
	X  Expr
}

// Binary is x op y.
type Binary struct {
	at
	Op   string
	X, Y Expr
}

// If is an if expression.
type If struct {
	at
	Cond Expr
	Then *Block
	Else Expr // *Block, *If, or nil
}

// MatchArm is one arm of a match.
type MatchArm struct {
	Pat     Pattern
	Guard   Expr   // optional: the arm fits only when this is true
	Because string // reason given for a catch-all arm
	Body    Expr
	Pos     Pos
}

// Match is a match expression.
type Match struct {
	at
	X    Expr
	Arms []MatchArm
	End  Pos
}

// Block is { stmts }. Its value is the last statement when that is an
// expression.
type Block struct {
	at
	Stmts []Stmt
	End   Pos
}

// Lambda is fn(x: Int) -> Int { ... }. Like a named function, it lists
// the effects it uses: fn(s: Str) -> () uses console { print(s) }.
type Lambda struct {
	at
	Params []Param
	Ret    *TypeExpr
	Uses   []Effect
	Body   *Block
}

// Try is try x, which unwraps an ok value or returns the error.
type Try struct {
	at
	X    Expr
	Else Expr // optional error mapping: try x else MyErr.Net
}

// With is record with (field: value).
type With struct {
	at
	X    Expr
	Args []Arg
}

// OkExpr is ok(x) and ErrExpr is err(x).
type OkExpr struct {
	at
	X Expr
}

// ErrExpr builds an error result.
type ErrExpr struct {
	at
	X Expr
}

func (*IntLit) exprNode()    {}
func (*DecLit) exprNode()    {}
func (*StrLit) exprNode()    {}
func (*BoolLit) exprNode()   {}
func (*UnitLit) exprNode()   {}
func (*Name) exprNode()      {}
func (*ListLit) exprNode()   {}
func (*MapLit) exprNode()    {}
func (*TupleLit) exprNode()  {}
func (*Call) exprNode()      {}
func (*FieldExpr) exprNode() {}
func (*Index) exprNode()     {}
func (*Unary) exprNode()     {}
func (*Binary) exprNode()    {}
func (*If) exprNode()        {}
func (*Match) exprNode()     {}
func (*Block) exprNode()     {}
func (*Lambda) exprNode()    {}
func (*Try) exprNode()       {}
func (*With) exprNode()      {}
func (*OkExpr) exprNode()    {}
func (*ErrExpr) exprNode()   {}

// Pattern is a match pattern.
type Pattern interface {
	patNode()
	At() Pos
}

// WildPat is _.
type WildPat struct{ at }

// BindPat binds a name: x.
type BindPat struct {
	at
	Name string
}

// LitPat matches a literal.
type LitPat struct {
	at
	Lit Expr
}

// VariantPat matches an enum variant, ok(..) or err(..).
type VariantPat struct {
	at
	Enum string // optional qualifier: Status.Paid
	Name string
	Args []Pattern
}

// TuplePat takes a tuple apart: (a, _).
type TuplePat struct {
	at
	Elems []Pattern
}

// RecordPat looks inside a record by field name: Book(pages: p). Fields
// it does not name can hold anything.
type RecordPat struct {
	at
	Name   string
	Fields []FieldPat
}

// FieldPat is one field: pattern pair in a RecordPat.
type FieldPat struct {
	Name string
	Pat  Pattern
	Pos  Pos
}

func (*RecordPat) patNode()  {}
func (*TuplePat) patNode()   {}
func (*WildPat) patNode()    {}
func (*BindPat) patNode()    {}
func (*LitPat) patNode()     {}
func (*VariantPat) patNode() {}
