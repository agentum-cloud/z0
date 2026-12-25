// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package clock reports an instant of Go's clock written into a column that the database compares with its own clock (18.18 M1: the first
// signing key proposed not_before = req.At, the trigger took greatest(not_before, clock_timestamp()) and the rotate compared it with now(); a
// host clock ahead of PostgreSQL's left the first key unpublished). Two clocks on one column order its instants by the skew between them.
//
// A column is the database's when the SQL of the package compares it with the database's clock: `col < now()`, `now() >= t.col`,
// `greatest(NEW.col, clock_timestamp())` (now, clock_timestamp, statement_timestamp, transaction_timestamp, current_timestamp; any of < <=
// > >=), in a constant string of the package or in a .sql file of the migrations directory beside its files. An instant of Go's clock is
// time.Now(), z0.At(ctx), model.AtFrom(ctx), the At of a Request, a variable one of them is assigned to, and what a method of time.Time or a
// function makes of one (req.At.Add(d), stamp(t), t.UTC().Format(...)). A write is a map element (rec["col"] = v), a map literal's member
// ({"col": v}) or a call that names the column and then the value (z0.Gt("col", v)).
//
// A use by design carries `//z0vet:clock <reason>` on its line or the line above. Test files are not read. What it does not see: an instant
// passed as a $n argument of a statement (the SQL is not parsed), a column named in a variable, and a table that shares a column name with
// another (a column is known by its name alone: the comparison on one table marks the name in the package).
package clock

import (
	"go/ast"
	"go/constant"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/agentum-cloud/z0/internal/layerrule"
	"golang.org/x/tools/go/analysis"
)

// Analyzer reports an instant of Go's clock written into a column that the SQL of the package compares with the database's clock.
var Analyzer = newAnalyzer()

func newAnalyzer() *analysis.Analyzer {
	a := &analysis.Analyzer{
		Name: "clock",
		Doc:  "report an instant of Go's clock (time.Now, z0.At, a Request's At) written into a column that the package's SQL compares with the database's clock",
	}
	module := layerrule.Root
	a.Flags.StringVar(&module, "module", layerrule.Root, "the path of the root module, whose z0.At and model.AtFrom are Go's clock")
	a.Run = func(pass *analysis.Pass) (any, error) {
		return nil, (&checker{pass: pass, module: module}).run()
	}
	return a
}

const dbClock = `(?:now\(\)|clock_timestamp\(\)|statement_timestamp\(\)|transaction_timestamp\(\)|current_timestamp\b)`

// compared finds the columns compared with the database's clock, by either side and through greatest or least.
var compared = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(?:\b[a-z_][a-z0-9_]*\.)?\b([a-z_][a-z0-9_]*)\s*(?:<=|>=|<|>)\s*` + dbClock),
	regexp.MustCompile(`(?i)` + dbClock + `\s*(?:<=|>=|<|>)\s*(?:[a-z_][a-z0-9_]*\.)?([a-z_][a-z0-9_]*)`),
	regexp.MustCompile(`(?i)\b(?:greatest|least)\(\s*(?:[a-z_][a-z0-9_]*\.)?([a-z_][a-z0-9_]*)\s*,\s*` + dbClock),
	regexp.MustCompile(`(?i)\b(?:greatest|least)\(\s*` + dbClock + `\s*,\s*(?:[a-z_][a-z0-9_]*\.)?([a-z_][a-z0-9_]*)`),
}

type checker struct {
	pass   *analysis.Pass
	module string
	files  []*ast.File
	cols   map[string]bool
	marked map[string]map[int]bool // file name -> the lines a //z0vet:clock mark covers
}

func (c *checker) run() error {
	p := c.pass.Pkg.Path()
	if (p != c.module && !strings.HasPrefix(p, c.module+"/")) || strings.HasSuffix(p, ".test") {
		return nil
	}
	for _, f := range c.pass.Files {
		if !strings.HasSuffix(c.pass.Fset.File(f.Pos()).Name(), "_test.go") {
			c.files = append(c.files, f)
		}
	}
	if len(c.files) == 0 {
		return nil
	}
	c.cols, c.marked = map[string]bool{}, map[string]map[int]bool{}
	for _, f := range c.files {
		ast.Inspect(f, func(n ast.Node) bool {
			if e, ok := n.(ast.Expr); ok {
				if tv := c.pass.TypesInfo.Types[e]; tv.Value != nil && tv.Value.Kind() == constant.String {
					c.columns(constant.StringVal(tv.Value))
					return false
				}
			}
			return true
		})
	}
	sqls, _ := filepath.Glob(filepath.Join(filepath.Dir(c.pass.Fset.File(c.files[0].Pos()).Name()), "migrations", "*.sql"))
	for _, s := range sqls {
		if b, err := os.ReadFile(s); err == nil { // #nosec G304 -- a migration of the package being vetted
			c.columns(string(b))
		}
	}
	if len(c.cols) == 0 {
		return nil
	}
	for _, f := range c.files {
		c.marks(f)
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				c.function(fn)
			}
		}
	}
	return nil
}

func (c *checker) columns(sql string) {
	for _, rx := range compared {
		for _, m := range rx.FindAllStringSubmatch(sql, -1) {
			c.cols[strings.ToLower(m[1])] = true
		}
	}
}

// marks notes the lines of f that a `//z0vet:clock <reason>` covers: its own and the next.
func (c *checker) marks(f *ast.File) {
	name := c.pass.Fset.File(f.Pos()).Name()
	for _, g := range f.Comments {
		for _, cm := range g.List {
			if r, ok := strings.CutPrefix(cm.Text, "//z0vet:clock"); ok {
				if strings.TrimSpace(r) == "" {
					c.pass.Reportf(cm.Pos(), "//z0vet:clock needs its reason")
					continue
				}
				if c.marked[name] == nil {
					c.marked[name] = map[int]bool{}
				}
				l := c.pass.Fset.Position(cm.Pos()).Line
				c.marked[name][l], c.marked[name][l+1] = true, true
			}
		}
	}
}

// function reports the writes of fn: the variables assigned an instant of Go's clock are found first (to a fixed point, so a variable
// assigned from another counts).
func (c *checker) function(fn *ast.FuncDecl) {
	goVars := map[*types.Var]bool{}
	for changed := true; changed; {
		changed = false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Lhs) != len(as.Rhs) {
				return true
			}
			for i, l := range as.Lhs {
				id, ok := l.(*ast.Ident)
				if !ok {
					continue
				}
				v, _ := c.pass.TypesInfo.ObjectOf(id).(*types.Var)
				if v != nil && !goVars[v] && c.goClock(as.Rhs[i], goVars) {
					goVars[v], changed = true, true
				}
			}
			return true
		})
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			for i, l := range x.Lhs {
				if ix, ok := l.(*ast.IndexExpr); ok && i < len(x.Rhs) && len(x.Lhs) == len(x.Rhs) {
					if _, isMap := c.pass.TypesInfo.TypeOf(ix.X).Underlying().(*types.Map); isMap {
						c.write(ix.Index, x.Rhs[i], goVars)
					}
				}
			}
		case *ast.CompositeLit:
			if t := c.pass.TypesInfo.TypeOf(x); t != nil {
				if _, isMap := t.Underlying().(*types.Map); isMap {
					for _, e := range x.Elts {
						if kv, ok := e.(*ast.KeyValueExpr); ok {
							c.write(kv.Key, kv.Value, goVars)
						}
					}
				}
			}
		case *ast.CallExpr:
			for i := 0; i+1 < len(x.Args); i++ {
				c.write(x.Args[i], x.Args[i+1], goVars)
			}
		}
		return true
	})
}

// write reports value written under the column key, when key names a column of the database's clock and value is an instant of Go's.
func (c *checker) write(key, value ast.Expr, goVars map[*types.Var]bool) {
	tv := c.pass.TypesInfo.Types[key]
	if tv.Value == nil || tv.Value.Kind() != constant.String {
		return
	}
	col := constant.StringVal(tv.Value)
	if !c.cols[col] || !c.goClock(value, goVars) {
		return
	}
	pos := c.pass.Fset.Position(value.Pos())
	if c.marked[pos.Filename][pos.Line] {
		return
	}
	c.pass.Reportf(value.Pos(), "writes an instant of Go's clock into %s, which the SQL of this package compares with the database's clock: two clocks order it by their skew (18.18 M1); let the database stamp it (now(), clock_timestamp()), or mark a use by design //z0vet:clock <reason>", col)
}

// goClock says e is an instant of Go's clock, or a value made of one.
func (c *checker) goClock(e ast.Expr, goVars map[*types.Var]bool) bool {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		v, _ := c.pass.TypesInfo.ObjectOf(x).(*types.Var)
		return v != nil && goVars[v]
	case *ast.SelectorExpr:
		if sel := c.pass.TypesInfo.Selections[x]; sel != nil && sel.Kind() == types.FieldVal && x.Sel.Name == "At" && isTime(sel.Type()) {
			n, _ := types.Unalias(derefType(sel.Recv())).(*types.Named)
			return n != nil && n.Obj().Name() == "Request"
		}
	case *ast.CallExpr:
		if fn := typeFunc(c.pass.TypesInfo, x.Fun); fn != nil && fn.Pkg() != nil && fn.Type().(*types.Signature).Recv() == nil {
			switch path, name := fn.Pkg().Path(), fn.Name(); {
			case path == "time" && name == "Now", path == c.module && name == "At", path == c.module+"/internal/model" && name == "AtFrom":
				return true
			}
		}
		if t := c.pass.TypesInfo.TypeOf(x); t == nil || !isTime(t) && !isString(t) { // a duration or a bool made of an instant is no instant
			return false
		}
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok { // a method of time.Time: t.Add(d), t.UTC(), t.Format(layout)
			if s := c.pass.TypesInfo.Selections[sel]; s != nil && s.Kind() == types.MethodVal && isTime(s.Recv()) {
				return c.goClock(sel.X, goVars)
			}
		}
		for _, a := range x.Args { // stamp(t), a conversion: made of its arguments
			if c.goClock(a, goVars) {
				return true
			}
		}
	}
	return false
}

func typeFunc(info *types.Info, fun ast.Expr) *types.Func {
	switch f := ast.Unparen(fun).(type) {
	case *ast.Ident:
		fn, _ := info.Uses[f].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		fn, _ := info.Uses[f.Sel].(*types.Func)
		return fn
	}
	return nil
}

func derefType(t types.Type) types.Type {
	if p, ok := t.(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

func isTime(t types.Type) bool {
	n, ok := types.Unalias(derefType(t)).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "time" && n.Obj().Name() == "Time"
}

func isString(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsString != 0
}
