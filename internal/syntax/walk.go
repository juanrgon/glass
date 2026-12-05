package syntax

// Inspect calls f for e and every expression inside it, including
// expressions inside nested blocks. If f returns false, Inspect does not
// look inside that expression.
func Inspect(e Expr, f func(Expr) bool) { inspect(e, f, nil) }

// InspectAll is like Inspect but also calls fs for every statement in
// every nested block, before looking inside it.
func InspectAll(e Expr, f func(Expr) bool, fs func(Stmt)) { inspect(e, f, fs) }

func inspect(e Expr, f func(Expr) bool, fs func(Stmt)) {
	if e == nil || !f(e) {
		return
	}
	Inspect := func(x Expr, f func(Expr) bool) { inspect(x, f, fs) }
	InspectStmt := func(s Stmt, f func(Expr) bool) {
		if fs != nil {
			fs(s)
		}
		inspectStmt(s, f, fs)
	}
	switch e := e.(type) {
	case *StrLit:
		for _, x := range e.Exprs {
			Inspect(x, f)
		}
	case *ListLit:
		for _, x := range e.Elems {
			Inspect(x, f)
		}
	case *TupleLit:
		for _, x := range e.Elems {
			Inspect(x, f)
		}
	case *MapLit:
		for i := range e.Keys {
			Inspect(e.Keys[i], f)
			Inspect(e.Vals[i], f)
		}
	case *Call:
		Inspect(e.Fn, f)
		for _, a := range e.Args {
			Inspect(a.Value, f)
		}
	case *FieldExpr:
		Inspect(e.X, f)
	case *Index:
		Inspect(e.X, f)
		Inspect(e.Index, f)
	case *Unary:
		Inspect(e.X, f)
	case *Binary:
		Inspect(e.X, f)
		Inspect(e.Y, f)
	case *If:
		Inspect(e.Cond, f)
		Inspect(e.Then, f)
		if e.Else != nil {
			Inspect(e.Else, f)
		}
	case *Match:
		Inspect(e.X, f)
		for _, a := range e.Arms {
			inspectPat(a.Pat, f)
			if a.Guard != nil {
				Inspect(a.Guard, f)
			}
			Inspect(a.Body, f)
		}
	case *Block:
		for _, s := range e.Stmts {
			InspectStmt(s, f)
		}
	case *Lambda:
		Inspect(e.Body, f)
	case *Try:
		Inspect(e.X, f)
		if e.Else != nil {
			Inspect(e.Else, f)
		}
	case *With:
		Inspect(e.X, f)
		for _, a := range e.Args {
			Inspect(a.Value, f)
		}
	case *OkExpr:
		Inspect(e.X, f)
	case *ErrExpr:
		Inspect(e.X, f)
	}
}

func inspectPat(p Pattern, f func(Expr) bool) {
	switch p := p.(type) {
	case *LitPat:
		Inspect(p.Lit, f)
	case *VariantPat:
		for _, a := range p.Args {
			inspectPat(a, f)
		}
	case *TuplePat:
		for _, a := range p.Elems {
			inspectPat(a, f)
		}
	case *RecordPat:
		for _, fp := range p.Fields {
			inspectPat(fp.Pat, f)
		}
	}
}

// PatNames lists the names a pattern binds, in order.
func PatNames(p Pattern) []string {
	var out []string
	var walk func(Pattern)
	walk = func(p Pattern) {
		switch p := p.(type) {
		case *BindPat:
			out = append(out, p.Name)
		case *VariantPat:
			for _, a := range p.Args {
				walk(a)
			}
		case *TuplePat:
			for _, a := range p.Elems {
				walk(a)
			}
		case *RecordPat:
			for _, fp := range p.Fields {
				walk(fp.Pat)
			}
		}
	}
	walk(p)
	return out
}

// InspectStmt calls Inspect on every expression in a statement.
func InspectStmt(s Stmt, f func(Expr) bool) { inspectStmt(s, f, nil) }

func inspectStmt(s Stmt, f func(Expr) bool, fs func(Stmt)) {
	Inspect := func(x Expr, f func(Expr) bool) { inspect(x, f, fs) }
	switch s := s.(type) {
	case *LetStmt:
		Inspect(s.Value, f)
	case *AssignStmt:
		Inspect(s.Target, f)
		Inspect(s.Value, f)
	case *ReturnStmt:
		if s.Value != nil {
			Inspect(s.Value, f)
		}
	case *ForStmt:
		Inspect(s.Iter, f)
		Inspect(s.Body, f)
	case *WhileStmt:
		Inspect(s.Cond, f)
		Inspect(s.Body, f)
	case *ExpectStmt:
		Inspect(s.Cond, f)
	case *ExprStmt:
		Inspect(s.X, f)
	}
}
