// Package review explains what changed between two versions of a Glass
// program, ordered by how much attention each change needs.
package review

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/juanrgon/glass/internal/check"
	"github.com/juanrgon/glass/internal/compile"
	"github.com/juanrgon/glass/internal/format"
	"github.com/juanrgon/glass/internal/syntax"
)

// Item is one line in a report, with optional detail lines under it.
type Item struct {
	Where  string
	Text   string
	Detail []string
}

// Report is the result of comparing two versions.
type Report struct {
	Base, Head string
	Problems   []Item // the new version does not parse or check
	Reach      []Item // effects added or removed
	Signatures []Item
	Types      []Item
	Examples   []Item
	Behavior   []Item
	Safe       []Item
}

// Empty reports whether nothing changed.
func (r *Report) Empty() bool {
	return len(r.Problems)+len(r.Reach)+len(r.Signatures)+len(r.Types)+len(r.Examples)+len(r.Behavior)+len(r.Safe) == 0
}

func (r *Report) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "glass review %s..%s\n", r.Base, r.Head)
	if r.Empty() {
		sb.WriteString("\nNo changes to .glass files.\n")
		return sb.String()
	}
	section := func(title, note string, items []Item) {
		if len(items) == 0 {
			return
		}
		sb.WriteString("\n" + title)
		if note != "" {
			sb.WriteString("  (" + note + ")")
		}
		sb.WriteString("\n")
		width := 0
		for _, it := range items {
			if len(it.Where) > width {
				width = len(it.Where)
			}
		}
		for _, it := range items {
			if it.Where != "" {
				fmt.Fprintf(&sb, "  %-*s  %s\n", width, it.Where, it.Text)
			} else {
				fmt.Fprintf(&sb, "  %s\n", it.Text)
			}
			for _, d := range it.Detail {
				sb.WriteString("      " + d + "\n")
			}
		}
	}
	section("PROBLEMS", "the new version does not check", r.Problems)
	section("⚠ REACH", "what the code is allowed to touch", r.Reach)
	section("SIGNATURES", "callers may need to change", r.Signatures)
	section("TYPES", "", r.Types)
	section("EXAMPLES", "", r.Examples)
	section("BEHAVIOR", "read these closely", r.Behavior)
	section("SAFE", "no change in behavior", r.Safe)
	var parts []string
	add := func(n int, word string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, word))
		}
	}
	add(len(r.Problems), "problem"+plural(len(r.Problems)))
	add(len(r.Reach), "reach change"+plural(len(r.Reach)))
	add(len(r.Signatures), "signature change"+plural(len(r.Signatures)))
	add(len(r.Types), "type change"+plural(len(r.Types)))
	add(len(r.Examples), "example change"+plural(len(r.Examples)))
	add(len(r.Behavior), "behavior change"+plural(len(r.Behavior)))
	add(len(r.Safe), "safe change"+plural(len(r.Safe)))
	sb.WriteString("\nSummary: " + strings.Join(parts, ", ") + "\n")
	return sb.String()
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// Git compares two revisions of the repository in dir. An empty head
// means the working tree.
func Git(dir, base, head string) (*Report, error) {
	top, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("not a git repository: %s", strings.TrimSpace(err.Error()))
	}
	top = strings.TrimSpace(top)
	old, err := filesAt(top, base)
	if err != nil {
		return nil, err
	}
	var cur map[string]string
	headName := head
	if head == "" {
		headName = "working tree"
		cur, err = workingFiles(top)
	} else {
		cur, err = filesAt(top, head)
	}
	if err != nil {
		return nil, err
	}
	rep := Compare(old, cur)
	rep.Base, rep.Head = base, headName
	return rep, nil
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(ee.Stderr)))
		}
		return "", err
	}
	return string(out), nil
}

func filesAt(top, rev string) (map[string]string, error) {
	list, err := git(top, "ls-tree", "-r", "--name-only", rev)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, p := range strings.Split(strings.TrimSpace(list), "\n") {
		if !strings.HasSuffix(p, ".glass") {
			continue
		}
		src, err := git(top, "show", rev+":"+p)
		if err != nil {
			return nil, err
		}
		files[p] = src
	}
	return files, nil
}

func workingFiles(top string) (map[string]string, error) {
	list, err := git(top, "ls-files", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, p := range strings.Split(strings.TrimSpace(list), "\n") {
		if !strings.HasSuffix(p, ".glass") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(top, p))
		if err != nil {
			continue // deleted but not staged
		}
		files[p] = string(b)
	}
	return files, nil
}

// version is one side of the comparison.
type version struct {
	files    map[string]string
	parsed   map[string]*syntax.File
	fns      map[string]fnAt // "path:name"
	examples map[string]exampleAt
}

type fnAt struct {
	path string
	decl *syntax.FnDecl
}

type exampleAt struct {
	path   string
	decl   *syntax.ExampleDecl
	result *compile.ExampleResult
}

func load(files map[string]string, rep *Report, reportProblems bool) *version {
	v := &version{files: files, parsed: map[string]*syntax.File{}, fns: map[string]fnAt{}, examples: map[string]exampleAt{}}
	for _, p := range sortedKeys(files) {
		f, err := syntax.ParseFile(p, files[p])
		if err != nil {
			if reportProblems {
				rep.Problems = append(rep.Problems, Item{Text: err.Error()})
			}
			continue
		}
		v.parsed[p] = f
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *syntax.FnDecl:
				v.fns[p+":"+d.Name] = fnAt{path: p, decl: d}
			case *syntax.ExampleDecl:
				v.examples[p+":"+d.Name] = exampleAt{path: p, decl: d}
			}
		}
	}
	read := func(p string) (string, error) {
		if s, ok := files[p]; ok {
			return s, nil
		}
		return "", fmt.Errorf("no file %s", p)
	}
	for _, p := range sortedKeys(v.parsed) {
		prog, err := check.Load(read, p)
		if err != nil {
			continue // parse errors are reported above
		}
		if errs := check.Check(prog); len(errs) > 0 {
			if reportProblems {
				for _, e := range errs {
					if e.File == p {
						rep.Problems = append(rep.Problems, Item{Text: e.Error()})
					}
				}
			}
			continue
		}
		results, err := compile.RunExamples(prog)
		if err != nil && reportProblems {
			rep.Problems = append(rep.Problems, Item{Text: err.Error()})
		}
		for _, r := range results {
			r := r
			key := p + ":" + r.Name
			ex := v.examples[key]
			ex.result = &r
			v.examples[key] = ex
		}
	}
	return v
}

func sortedKeys[T any](m map[string]T) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// Compare compares two sets of files, keyed by path.
func Compare(oldFiles, newFiles map[string]string) *Report {
	rep := &Report{}
	old := load(oldFiles, rep, false)
	cur := load(newFiles, rep, true)

	renames := findRenames(old, cur)
	compareFns(rep, old, cur, renames)
	compareTypes(rep, old, cur)
	compareConsts(rep, old, cur)
	compareExamples(rep, old, cur, renames)
	for _, items := range [][]Item{rep.Signatures, rep.Types, rep.Examples, rep.Behavior, rep.Safe} {
		sortItems(items)
	}
	return rep
}

func where(path string, d syntax.Decl) string {
	start, _ := d.Span()
	return fmt.Sprintf("%s:%d", path, start.Line)
}

func effectSet(d *syntax.FnDecl) map[string]bool {
	s := map[string]bool{}
	for _, e := range d.Uses {
		s[e.String()] = true
	}
	return s
}

// findRenames pairs functions removed from a file with functions added
// to it that have the same normalized code. It maps new names to old.
func findRenames(old, cur *version) map[string]string {
	ren := map[string]string{}
	var removed, added []fnAt
	for k, f := range old.fns {
		if _, ok := cur.fns[k]; !ok {
			removed = append(removed, f)
		}
	}
	for k, f := range cur.fns {
		if _, ok := old.fns[k]; !ok {
			added = append(added, f)
		}
	}
	sort.Slice(added, func(i, j int) bool { return added[i].decl.Name < added[j].decl.Name })
	used := map[string]bool{}
	for _, a := range added {
		an := normalize(a.decl, nil)
		for _, r := range removed {
			if r.path != a.path || used[r.decl.Name] {
				continue
			}
			if normalize(r.decl, nil) == an {
				ren[a.decl.Name] = r.decl.Name
				used[r.decl.Name] = true
				break
			}
		}
	}
	return ren
}

// normalize prints a function with local names replaced by placeholders
// in the order they are defined, and with renamed functions mapped back
// to their old names.
func normalize(d *syntax.FnDecl, fnRenames map[string]string) string {
	return format.Normalized(d, renameMap(localDefs(d.Params, d.Gives, d.Body), fnRenames))
}

// normalizeExample does the same for an example block.
func normalizeExample(d *syntax.ExampleDecl, fnRenames map[string]string) string {
	return format.DeclRenamed(d, renameMap(localDefs(nil, nil, d.Body), fnRenames))
}

func renameMap(defs []string, fnRenames map[string]string) map[string]string {
	ren := map[string]string{}
	for k, v := range fnRenames {
		ren[k] = v
	}
	locals := map[string]bool{}
	for _, name := range defs {
		if name == "_" || locals[name] {
			continue
		}
		locals[name] = true
		ren[name] = fmt.Sprintf("v%d", len(locals))
	}
	return ren
}

// localDefs lists every local name a function defines, in source order:
// parameters, let and var, for, lambda parameters and pattern names.
func localDefs(params []syntax.Param, gives []syntax.Gives, body *syntax.Block) []string {
	type def struct {
		name string
		pos  syntax.Pos
	}
	var defs []def
	for _, p := range params {
		defs = append(defs, def{p.Name, p.Pos})
	}
	var addPat func(p syntax.Pattern)
	addPat = func(p syntax.Pattern) {
		switch p := p.(type) {
		case *syntax.BindPat:
			defs = append(defs, def{p.Name, p.P})
		case *syntax.VariantPat:
			for _, a := range p.Args {
				addPat(a)
			}
		case *syntax.TuplePat:
			for _, a := range p.Elems {
				addPat(a)
			}
		case *syntax.RecordPat:
			for _, f := range p.Fields {
				addPat(f.Pat)
			}
		}
	}
	for _, g := range gives {
		if g.Pat != nil {
			addPat(g.Pat)
		}
	}
	syntax.InspectAll(body, func(e syntax.Expr) bool {
		switch e := e.(type) {
		case *syntax.Lambda:
			for _, p := range e.Params {
				defs = append(defs, def{p.Name, p.Pos})
			}
		case *syntax.Match:
			for _, a := range e.Arms {
				addPat(a.Pat)
			}
		}
		return true
	}, func(s syntax.Stmt) {
		switch s := s.(type) {
		case *syntax.LetStmt:
			if s.Pat != nil {
				addPat(s.Pat)
			} else {
				defs = append(defs, def{s.Name, s.Start})
			}
		case *syntax.ForStmt:
			if s.Pat != nil {
				addPat(s.Pat)
			} else {
				defs = append(defs, def{s.Name, s.Start})
			}
		}
	})
	sort.SliceStable(defs, func(i, j int) bool {
		a, b := defs[i].pos, defs[j].pos
		return a.Line < b.Line || (a.Line == b.Line && a.Col < b.Col)
	})
	var out []string
	for _, df := range defs {
		out = append(out, df.name)
	}
	return out
}

// localRenames lists local names that differ between two versions of a
// function with the same shape.
func localRenames(a, b *syntax.FnDecl) []string {
	na, nb := names(a), names(b)
	var out []string
	for i := range na {
		if i < len(nb) && na[i] != nb[i] {
			out = append(out, na[i]+" → "+nb[i])
		}
	}
	return out
}

func names(d *syntax.FnDecl) []string { return localDefs(d.Params, d.Gives, d.Body) }

// callsRenamed lists renamed functions that body calls, as "old → new".
func callsRenamed(body *syntax.Block, renames map[string]string) []string {
	seen := map[string]bool{}
	var out []string
	note := func(name string) {
		if old, ok := renames[name]; ok && !seen[name] {
			seen[name] = true
			out = append(out, old+" → "+name)
		}
	}
	syntax.Inspect(body, func(e syntax.Expr) bool {
		switch e := e.(type) {
		case *syntax.Name:
			note(e.Name)
		case *syntax.Call:
			if fe, ok := e.Fn.(*syntax.FieldExpr); ok {
				note(fe.Name) // x.f(a)
			}
		}
		return true
	})
	sort.Strings(out)
	return out
}

// sortItems orders items by file, then line.
func sortItems(items []Item) {
	key := func(w string) (string, int) {
		file, line, _ := strings.Cut(w, ":")
		n := 0
		fmt.Sscanf(line, "%d", &n)
		return file, n
	}
	sort.SliceStable(items, func(i, j int) bool {
		fi, li := key(items[i].Where)
		fj, lj := key(items[j].Where)
		if fi != fj {
			return fi < fj
		}
		return li < lj
	})
}

func signature(d *syntax.FnDecl) string {
	cp := *d
	cp.Uses, cp.Needs, cp.Gives = nil, nil, nil
	return format.Signature(&cp)
}

// shape is a signature without parameter names, so renaming a parameter
// is not reported as a signature change.
func shape(d *syntax.FnDecl) string {
	cp := *d
	cp.Name = "_"
	cp.Uses, cp.Needs, cp.Gives = nil, nil, nil
	cp.Params = nil
	for _, p := range d.Params {
		p.Name = "_"
		cp.Params = append(cp.Params, p)
	}
	return format.Signature(&cp)
}

func contracts(d *syntax.FnDecl) []string {
	var out []string
	for _, n := range d.Needs {
		out = append(out, "needs "+format.Expr(n))
	}
	for _, g := range d.Gives {
		s := "gives "
		if g.Pat != nil {
			s += patternString(g.Pat) + " => "
		}
		out = append(out, s+format.Expr(g.Cond))
	}
	return out
}

func patternString(p syntax.Pattern) string {
	f := &syntax.FnDecl{Name: "x", Body: &syntax.Block{}, Gives: []syntax.Gives{{Pat: p, Cond: &syntax.BoolLit{}}}}
	sig := format.Signature(f)
	i := strings.Index(sig, "gives ")
	j := strings.LastIndex(sig, " => ")
	if i < 0 || j < 0 {
		return "?"
	}
	return sig[i+6 : j]
}

func compareFns(rep *Report, old, cur *version, renames map[string]string) {
	reversed := map[string]string{}
	for n, o := range renames {
		reversed[o] = n
	}
	// Effects gained or lost, grouped by effect.
	type reachChange struct {
		fns []fnAt
	}
	gained := map[string]*reachChange{}
	lost := map[string]*reachChange{}

	for _, k := range sortedKeys(cur.fns) {
		nf := cur.fns[k]
		oldKey := k
		if o, ok := renames[nf.decl.Name]; ok {
			oldKey = nf.path + ":" + o
		}
		of, existed := old.fns[oldKey]
		var oldEff map[string]bool
		if existed {
			oldEff = effectSet(of.decl)
		}
		for _, e := range nf.decl.Uses {
			if !oldEff[e.String()] {
				rc := gained[e.String()]
				if rc == nil {
					rc = &reachChange{}
					gained[e.String()] = rc
				}
				rc.fns = append(rc.fns, nf)
			}
		}
		if !existed {
			text := "new function " + nf.decl.Name
			rep.Signatures = append(rep.Signatures, Item{Where: where(nf.path, nf.decl), Text: text, Detail: []string{signature(nf.decl)}})
			continue
		}
		newEff := effectSet(nf.decl)
		for _, e := range of.decl.Uses {
			if !newEff[e.String()] {
				rc := lost[e.String()]
				if rc == nil {
					rc = &reachChange{}
					lost[e.String()] = rc
				}
				rc.fns = append(rc.fns, nf)
			}
		}
		w := where(nf.path, nf.decl)
		label := "fn " + nf.decl.Name
		if oldKey != k {
			label = fmt.Sprintf("fn %s → %s", of.decl.Name, nf.decl.Name)
		}
		if shape(of.decl) != shape(nf.decl) {
			rep.Signatures = append(rep.Signatures, Item{Where: w, Text: label,
				Detail: []string{"before: " + signature(of.decl), "after:  " + signature(nf.decl)}})
		}
		oc, nc := contracts(of.decl), contracts(nf.decl)
		if strings.Join(oc, "\n") != strings.Join(nc, "\n") {
			var detail []string
			for _, c := range diffLines(oc, nc) {
				detail = append(detail, c)
			}
			rep.Signatures = append(rep.Signatures, Item{Where: w, Text: label + " changed its contract", Detail: detail})
		}
		oldText, newText := format.Body(of.decl), format.Body(nf.decl)
		sameShape := normalize(of.decl, nil) == normalize(nf.decl, renames)
		switch {
		case oldKey != k && sameShape:
			rep.Safe = append(rep.Safe, Item{Where: w, Text: label, Detail: []string{"renamed, same code"}})
		case format.Decl(of.decl) == format.Decl(nf.decl):
			if declSource(old, of) != declSource(cur, nf) {
				rep.Safe = append(rep.Safe, Item{Where: w, Text: label, Detail: []string{"formatting or comments only"}})
			}
		case oldText == newText:
			// Only the signature or contract changed; reported above.
		case sameShape:
			detail := localRenames(of.decl, nf.decl)
			var parts []string
			if len(detail) > 0 {
				parts = append(parts, "local names changed: "+strings.Join(detail, ", "))
			}
			if called := callsRenamed(nf.decl.Body, renames); len(called) > 0 {
				parts = append(parts, "now calls "+strings.Join(called, ", "))
			}
			if len(parts) == 0 {
				parts = []string{"only names changed"}
			}
			rep.Safe = append(rep.Safe, Item{Where: w, Text: label, Detail: parts})
		default:
			add, del := lineDiff(strings.Split(oldText, "\n"), strings.Split(newText, "\n"))
			rep.Behavior = append(rep.Behavior, Item{Where: w, Text: label, Detail: []string{fmt.Sprintf("body changed: +%d -%d lines", add, del)}})
		}
	}
	for _, k := range sortedKeys(old.fns) {
		of := old.fns[k]
		if _, ok := cur.fns[k]; ok {
			continue
		}
		if _, ok := reversed[of.decl.Name]; ok {
			continue
		}
		rep.Signatures = append(rep.Signatures, Item{Where: of.path, Text: "removed function " + of.decl.Name})
		for _, e := range of.decl.Uses {
			rc := lost[e.String()]
			if rc == nil {
				rc = &reachChange{}
				lost[e.String()] = rc
			}
			rc.fns = append(rc.fns, of)
		}
	}

	callsInto := func(f fnAt, others []fnAt) bool {
		called := map[string]bool{}
		syntax.Inspect(f.decl.Body, func(e syntax.Expr) bool {
			if c, ok := e.(*syntax.Call); ok {
				switch fn := c.Fn.(type) {
				case *syntax.Name:
					called[fn.Name] = true
				case *syntax.FieldExpr:
					called[fn.Name] = true // x.f(a) may call f
				}
			}
			return true
		})
		for _, o := range others {
			if o.decl != f.decl && called[o.decl.Name] {
				return true
			}
		}
		return false
	}
	for _, eff := range sortedKeys(gained) {
		rc := gained[eff]
		var sources, passed []string
		for _, f := range rc.fns {
			if callsInto(f, rc.fns) {
				passed = append(passed, f.decl.Name)
			} else {
				sources = append(sources, fmt.Sprintf("%s (%s)", f.decl.Name, where(f.path, f.decl)))
			}
		}
		it := Item{Text: "+ " + eff + kindNote(eff)}
		if len(sources) > 0 {
			it.Detail = append(it.Detail, "first used by "+strings.Join(sources, ", "))
		}
		if len(passed) > 0 {
			it.Detail = append(it.Detail, "passed up through "+strings.Join(passed, ", "))
		}
		rep.Reach = append(rep.Reach, it)
	}
	for _, eff := range sortedKeys(lost) {
		rc := lost[eff]
		var fns []string
		for _, f := range rc.fns {
			fns = append(fns, f.decl.Name)
		}
		rep.Reach = append(rep.Reach, Item{Text: "- " + eff, Detail: []string{"no longer used by " + strings.Join(fns, ", ")}})
	}
}

func kindNote(eff string) string {
	switch {
	case strings.HasPrefix(eff, "net"):
		if eff == "net" {
			return "   any host"
		}
		return "   network host"
	case strings.HasPrefix(eff, "fs.write"):
		return "   writes files"
	case strings.HasPrefix(eff, "fs.read"):
		return "   reads files"
	case strings.HasPrefix(eff, "db.write"):
		return "   writes data"
	}
	return ""
}

func declSource(v *version, f fnAt) string {
	start, end := f.decl.Span()
	lines := strings.Split(v.files[f.path], "\n")
	if start.Line < 1 || end.Line > len(lines) {
		return ""
	}
	return strings.Join(lines[start.Line-1:end.Line], "\n")
}

func compareTypes(rep *Report, old, cur *version) {
	type typeAt struct {
		path string
		decl syntax.Decl
	}
	collect := func(v *version) map[string]typeAt {
		out := map[string]typeAt{}
		for p, f := range v.parsed {
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *syntax.TypeDecl:
					out[p+":type "+d.Name] = typeAt{p, d}
				case *syntax.EnumDecl:
					out[p+":enum "+d.Name] = typeAt{p, d}
				case *syntax.UnitDecl:
					out[p+":unit "+d.Name] = typeAt{p, d}
				}
			}
		}
		return out
	}
	ot, nt := collect(old), collect(cur)
	label := func(k string) string { return k[strings.Index(k, ":")+1:] }
	for _, k := range sortedKeys(nt) {
		n := nt[k]
		o, existed := ot[k]
		if !existed {
			rep.Types = append(rep.Types, Item{Where: where(n.path, n.decl), Text: "new " + label(k)})
			continue
		}
		if format.Decl(o.decl) == format.Decl(n.decl) {
			continue
		}
		var detail []string
		switch nd := n.decl.(type) {
		case *syntax.TypeDecl:
			od := o.decl.(*syntax.TypeDecl)
			of := map[string]string{}
			for _, f := range od.Fields {
				of[f.Name] = format.Type(f.Type)
			}
			nf := map[string]bool{}
			for _, f := range nd.Fields {
				nf[f.Name] = true
				t := format.Type(f.Type)
				if ot, ok := of[f.Name]; !ok {
					detail = append(detail, fmt.Sprintf("+ field %s: %s", f.Name, t))
				} else if ot != t {
					detail = append(detail, fmt.Sprintf("~ field %s: %s → %s", f.Name, ot, t))
				}
			}
			for _, f := range od.Fields {
				if !nf[f.Name] {
					detail = append(detail, "- field "+f.Name)
				}
			}
		case *syntax.EnumDecl:
			od := o.decl.(*syntax.EnumDecl)
			ov := map[string]bool{}
			for _, v := range od.Variants {
				ov[v.Name] = true
			}
			nv := map[string]bool{}
			for _, v := range nd.Variants {
				nv[v.Name] = true
				if !ov[v.Name] {
					note := fmt.Sprintf("every match on %s must handle it, so none can miss it", nd.Name)
					if n := countVariantArms(cur, v.Name); n > 0 {
						note = fmt.Sprintf("handled by name in %d match arm%s; %s", n, plural(n), note)
					}
					detail = append(detail, fmt.Sprintf("+ variant %s   %s", v.Name, note))
				}
			}
			for _, v := range od.Variants {
				if !nv[v.Name] {
					detail = append(detail, "- variant "+v.Name)
				}
			}
		}
		if len(detail) == 0 {
			detail = []string{"formatting or comments only"}
		}
		rep.Types = append(rep.Types, Item{Where: where(n.path, n.decl), Text: label(k), Detail: detail})
	}
	for _, k := range sortedKeys(ot) {
		if _, ok := nt[k]; !ok {
			rep.Types = append(rep.Types, Item{Where: ot[k].path, Text: "removed " + label(k)})
		}
	}
}

// compareConsts reports constants whose value changed, with the code that
// reads them, since every reader now behaves differently.
func compareConsts(rep *Report, old, cur *version) {
	type constAt struct {
		path string
		decl *syntax.ConstDecl
	}
	collect := func(v *version) map[string]constAt {
		out := map[string]constAt{}
		for p, f := range v.parsed {
			for _, d := range f.Decls {
				if cd, ok := d.(*syntax.ConstDecl); ok {
					out[p+":"+cd.Name] = constAt{p, cd}
				}
			}
		}
		return out
	}
	text := func(d *syntax.ConstDecl) string { return strings.TrimSpace(format.Decl(d)) }
	oc, nc := collect(old), collect(cur)
	for _, k := range sortedKeys(nc) {
		n := nc[k]
		o, existed := oc[k]
		w := where(n.path, n.decl)
		switch {
		case !existed:
			rep.Signatures = append(rep.Signatures, Item{Where: w, Text: "new constant " + n.decl.Name, Detail: []string{text(n.decl)}})
		case text(o.decl) != text(n.decl):
			detail := []string{"before: " + text(o.decl), "after:  " + text(n.decl)}
			if rs := constReaders(cur, n.path, n.decl.Name); len(rs) > 0 {
				detail = append(detail, "read by "+strings.Join(rs, ", "))
			}
			rep.Behavior = append(rep.Behavior, Item{Where: w, Text: "const " + n.decl.Name, Detail: detail})
		}
	}
	for _, k := range sortedKeys(oc) {
		if _, ok := nc[k]; !ok {
			rep.Signatures = append(rep.Signatures, Item{Where: oc[k].path, Text: "removed constant " + oc[k].decl.Name})
		}
	}
}

// constReaders lists the functions, examples and constants that read the
// constant name declared in path. Glass forbids reusing a constant's name
// for a local, so every use of the name in a file that can see it is a
// read.
func constReaders(v *version, file, name string) []string {
	var out []string
	paths := []string{file}
	for _, p := range sortedKeys(v.parsed) {
		if p != file {
			paths = append(paths, p)
		}
	}
	for _, p := range paths {
		f := v.parsed[p]
		if f == nil {
			continue
		}
		visible := p == file
		for _, d := range f.Decls {
			if u, ok := d.(*syntax.UseDecl); ok && path.Join(path.Dir(p), u.Module+".glass") == file {
				for _, n := range u.Names {
					if n == name {
						visible = true
					}
				}
			}
		}
		if !visible {
			continue
		}
		for _, d := range f.Decls {
			var exprs []syntax.Expr
			var label string
			switch d := d.(type) {
			case *syntax.FnDecl:
				label = d.Name
				exprs = append(exprs, d.Needs...)
				for _, g := range d.Gives {
					exprs = append(exprs, g.Cond)
				}
				exprs = append(exprs, d.Body)
			case *syntax.ExampleDecl:
				label = "example " + syntax.Quote(d.Name)
				exprs = append(exprs, d.Body)
			case *syntax.ConstDecl:
				label = "const " + d.Name
				exprs = append(exprs, d.Value)
			default:
				continue
			}
			found := false
			for _, e := range exprs {
				syntax.Inspect(e, func(x syntax.Expr) bool {
					if n, ok := x.(*syntax.Name); ok && n.Name == name {
						found = true
					}
					return !found
				})
			}
			if found {
				if p != file {
					label += " (" + p + ")"
				}
				out = append(out, label)
			}
		}
	}
	return out
}

func countVariantArms(v *version, variant string) int {
	n := 0
	for _, f := range v.parsed {
		for _, d := range f.Decls {
			var body *syntax.Block
			switch d := d.(type) {
			case *syntax.FnDecl:
				body = d.Body
			case *syntax.ExampleDecl:
				body = d.Body
			default:
				continue
			}
			syntax.Inspect(body, func(e syntax.Expr) bool {
				if m, ok := e.(*syntax.Match); ok {
					for _, a := range m.Arms {
						if vp, ok := a.Pat.(*syntax.VariantPat); ok && vp.Name == variant {
							n++
						}
					}
				}
				return true
			})
		}
	}
	return n
}

func compareExamples(rep *Report, old, cur *version, renames map[string]string) {
	status := func(r *compile.ExampleResult) string {
		switch {
		case r == nil:
			return "did not run"
		case r.Pass:
			return "passes"
		}
		return "fails"
	}
	for _, k := range sortedKeys(cur.examples) {
		n := cur.examples[k]
		o, existed := old.examples[k]
		w := where(n.path, n.decl)
		name := syntax.Quote(n.decl.Name)
		if !existed {
			rep.Examples = append(rep.Examples, Item{Where: w, Text: "+ " + name + " " + status(n.result)})
			continue
		}
		changed := normalizeExample(o.decl, nil) != normalizeExample(n.decl, renames)
		oldStatus, newStatus := status(o.result), status(n.result)
		switch {
		case oldStatus != newStatus:
			it := Item{Where: w, Text: fmt.Sprintf("%s %s → %s", mark(newStatus), name, newStatus)}
			if n.result != nil && !n.result.Pass {
				for _, e := range n.result.Errors {
					it.Detail = append(it.Detail, errorLines(e, 3)...)
				}
			}
			if changed {
				it.Detail = append(it.Detail, "the example itself was also edited")
			} else {
				it.Detail = append(it.Detail, "the example did not change, so the code under it did")
			}
			rep.Examples = append(rep.Examples, it)
		case changed:
			detail := diffLines(expects(o.decl), expects(n.decl))
			if len(detail) == 0 {
				detail = []string{"its setup changed; its expect lines did not"}
			}
			rep.Examples = append(rep.Examples, Item{Where: w, Text: fmt.Sprintf("~ %s was edited (still %s)", name, newStatus), Detail: detail})
		}
	}
	for _, k := range sortedKeys(old.examples) {
		if _, ok := cur.examples[k]; !ok {
			o := old.examples[k]
			rep.Examples = append(rep.Examples, Item{Where: o.path, Text: "- " + syntax.Quote(o.decl.Name) + " removed"})
		}
	}
}

func mark(status string) string {
	if status == "passes" {
		return "✓"
	}
	return "✗"
}

// errorLines returns the first max lines of an error, without the
// file position prefix on the first line.
func errorLines(s string, max int) []string {
	lines := strings.Split(s, "\n")
	if i := strings.Index(lines[0], ": "); i >= 0 && strings.Contains(lines[0][:i], ".glass") {
		lines[0] = lines[0][i+2:]
	}
	if len(lines) > max {
		lines = lines[:max]
	}
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
		if i > 0 {
			lines[i] = "  " + lines[i]
		}
	}
	return lines
}

// expects lists every expect line in an example, nested ones included.
func expects(d *syntax.ExampleDecl) []string {
	var out []string
	syntax.InspectAll(d.Body, func(syntax.Expr) bool { return true }, func(s syntax.Stmt) {
		if e, ok := s.(*syntax.ExpectStmt); ok {
			out = append(out, "expect "+format.Expr(e.Cond))
		}
	})
	return out
}

// diffLines shows lines removed from a and added in b.
func diffLines(a, b []string) []string {
	inB := map[string]bool{}
	for _, s := range b {
		inB[s] = true
	}
	inA := map[string]bool{}
	for _, s := range a {
		inA[s] = true
	}
	var out []string
	for _, s := range a {
		if !inB[s] {
			out = append(out, "- "+s)
		}
	}
	for _, s := range b {
		if !inA[s] {
			out = append(out, "+ "+s)
		}
	}
	return out
}

// lineDiff counts added and removed lines using the longest common
// subsequence.
func lineDiff(a, b []string) (added, removed int) {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if strings.TrimSpace(a[i]) == strings.TrimSpace(b[j]) {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	common := dp[0][0]
	return m - common, n - common
}
