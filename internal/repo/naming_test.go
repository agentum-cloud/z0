// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// An action is named by a verb (approve) and a value of an Enum by the state it says (approved), so a name in a policy, a flow or a log says
// which of the two it is; and an Enum is called status, never state. This gate reads every resource declared in Go by core, contrib and the
// examples: it fails on an action that has the name of a value of an Enum of its resource, and on an Enum called state.
//
// What it resolves: the calls of z0.Enum, its Values, and z0.Act, by go/types, whatever the alias of the import; a name is any constant
// expression, a constant of another package of the repository too (its source is checked with it). A name or a value it cannot read is a
// finding, never skipped. The known ceiling: the values of an Enum are read in the method Fields of the resource alone (a helper that makes
// a field for it is not followed), and the activate and regenerate that core adds to a resource with a Digest are not declared, so not seen.

// pendingNames are the findings a story still renames. An entry that no longer applies fails the test: take it out with the rename.
var pendingNames = []string{
	"contrib/identity.Invitation: the Enum state is to be called status",
	"contrib/mail.Mail: the Enum state is to be called status",
	"examples/erp/z0/app/ops.PaymentIntent: the action sent has the name of a value of status",
	"examples/erp/z0/app/ops.Shipment: the action sent has the name of a value of status",
	"examples/erp/z0/app/ops.SignatureRequest: the action sent has the name of a value of status",
	"examples/erp/z0/app/people.OnboardingTask: the action done has the name of a value of status",
	"examples/saas/z0/schema.Member: the Enum state is to be called status",
}

// sourceImporter checks the packages of the repository from their source, each once, and answers any other import with an empty package: the
// constants and the builders of z0 are all the gate reads.
type sourceImporter struct {
	fset *token.FileSet
	srcs map[string][]string // the files of each import path of the repository
	done map[string]*types.Package
	info *types.Info
	asts map[string][]*ast.File
}

func (s *sourceImporter) Import(path string) (*types.Package, error) {
	if p := s.done[path]; p != nil {
		return p, nil
	}
	if s.srcs[path] == nil {
		p := types.NewPackage(path, filepath.Base(path))
		p.MarkComplete()
		s.done[path] = p
		return p, nil
	}
	for _, name := range s.srcs[path] {
		f, err := parser.ParseFile(s.fset, name, nil, 0)
		if err != nil {
			return nil, err
		}
		s.asts[path] = append(s.asts[path], f)
	}
	conf := types.Config{Importer: s, Error: func(error) {}, FakeImportC: true} // the faults of the packages left out are no matter
	p, _ := conf.Check(path, s.fset, s.asts[path], s.info)
	s.done[path] = p
	return p, nil
}

// badNames is the findings of the packages whose files are given by import path, as "path.Type: what is wrong".
func badNames(srcs map[string][]string) ([]string, error) {
	s := &sourceImporter{token.NewFileSet(), srcs, map[string]*types.Package{}, &types.Info{Uses: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}}, map[string][]*ast.File{}}
	var out []string
	for _, path := range slices.Sorted(maps.Keys(srcs)) {
		if _, err := s.Import(path); err != nil {
			return nil, err
		}
		values, actions := map[string]map[string]string{}, map[string][]string{} // of each type: the field of each value, and the actions
		add := func(where, format string, args ...any) {
			out = append(out, strings.TrimPrefix(path, z0Path+"/")+"."+where+": "+fmt.Sprintf(format, args...))
		}
		for _, f := range s.asts[path] {
			for _, d := range f.Decls {
				recv, method := "", ""
				if fn, ok := d.(*ast.FuncDecl); ok {
					if method = fn.Name.Name; fn.Recv != nil {
						recv = strings.TrimPrefix(types.ExprString(fn.Recv.List[0].Type), "*")
					}
				}
				where := recv
				if where == "" {
					where = method
				}
				ast.Inspect(d, func(n ast.Node) bool {
					c, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					if s.builds(c, "Act") {
						name, ok := s.text(c.Args[0])
						switch {
						case !ok:
							add(where, "the name of an action is no constant")
						case recv == "" || method != "Actions":
							add(where, "the action %s is made outside the method Actions of its resource", name)
						default:
							actions[recv] = append(actions[recv], name)
						}
						return true
					}
					if s.builds(c, "Enum") {
						if name, ok := s.text(c.Args[0]); !ok {
							add(where, "the name of an Enum is no constant")
						} else if name == "state" {
							add(where, "the Enum state is to be called status")
						}
						return true
					}
					field := s.enumOf(c)
					if field == "" || recv == "" || method != "Fields" {
						return true
					}
					if values[recv] == nil {
						values[recv] = map[string]string{}
					}
					for _, a := range c.Args {
						v, ok := s.text(a)
						if !ok {
							v = "?" // no constant: a finding where the resource has actions, below
						}
						values[recv][v] = field
					}
					return true
				})
			}
		}
		for typ, names := range actions {
			if field := values[typ]["?"]; field != "" {
				add(typ, "a value of %s is no constant", field)
			}
			for _, name := range names {
				if field := values[typ][name]; field != "" {
					add(typ, "the action %s has the name of a value of %s", name, field)
				}
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// builds says c is the call of the function name of z0 with an argument.
func (s *sourceImporter) builds(c *ast.CallExpr, name string) bool {
	var id *ast.Ident
	switch fun := ast.Unparen(c.Fun).(type) {
	case *ast.Ident:
		id = fun
	case *ast.SelectorExpr:
		id = fun.Sel
	default:
		return false
	}
	fn, ok := s.info.Uses[id].(*types.Func)
	return ok && len(c.Args) > 0 && fn.Name() == name && fn.Signature().Recv() == nil && fn.Pkg() != nil && fn.Pkg().Path() == z0Path
}

// enumOf is the name of the Enum whose chain c calls Values on, "" for any other call.
func (s *sourceImporter) enumOf(c *ast.CallExpr) string {
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Values" {
		return ""
	}
	for {
		recv, ok := ast.Unparen(sel.X).(*ast.CallExpr)
		if !ok {
			return ""
		}
		if s.builds(recv, "Enum") {
			name, _ := s.text(recv.Args[0])
			return name
		}
		if sel, ok = recv.Fun.(*ast.SelectorExpr); !ok {
			return ""
		}
	}
}

// text is the value of a constant string expression.
func (s *sourceImporter) text(e ast.Expr) (string, bool) {
	v := s.info.Types[e].Value
	if v == nil || v.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(v), true
}

// goSources is the Go files of every module of the repository, tests left out, by import path.
func goSources(t *testing.T) map[string][]string {
	t.Helper()
	srcs := map[string][]string{}
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && slices.Contains([]string{"testdata", ".git", "node_modules", "dist"}, d.Name()) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		dir, err := filepath.Rel("../..", filepath.Dir(path)) // the path of every module is its directory under z0
		pkg := z0Path
		if dir != "." {
			pkg += "/" + filepath.ToSlash(dir)
		}
		srcs[pkg] = append(srcs[pkg], path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return srcs
}

func TestAnActionIsNoValueAndNoEnumIsCalledState(t *testing.T) {
	t.Parallel()
	found, err := badNames(goSources(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		if !slices.Contains(pendingNames, f) {
			t.Error(f)
		}
	}
	for _, p := range pendingNames {
		if !slices.Contains(found, p) {
			t.Errorf("no longer found, take it out of pendingNames: %s", p)
		}
	}
}

// The gate reads a name through an alias of the import, a constant of another package, a concatenation and any order of the chain; each
// resource below but the last is one fault, and the last has none.
func TestTheNamingGateFindsEachFault(t *testing.T) {
	t.Parallel()
	srcs, dir := goSources(t), t.TempDir()
	for name, src := range map[string]string{
		"names": "package names\n\nconst Sent = \"sent\"\n",
		"probe": `package probe

import (
	"os"

	zz "github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/probe/names"
)

type A struct{ zz.Schema }

func (A) Fields() []zz.Field { return []zz.Field{zz.Enum("status").Values("draft", names.Sent).Default("draft")} }
func (*A) Actions() []zz.Action { return []zz.Action{zz.Act("submit"), zz.Act("se" + "nt").Sets("status", "sent")} }

type B struct{ zz.Schema }

func (B) Fields() []zz.Field { return []zz.Field{(zz.Enum)("sta" + "te").Optional().Values("open")} }

type C struct{ zz.Schema }

func (C) Fields() []zz.Field { return []zz.Field{zz.Enum("way").Optional().Values("up"), zz.Enum("mood").Values(os.Args...)} }
func (C) Actions() []zz.Action { return []zz.Action{zz.Act("up")} }

type D struct{ zz.Schema }

func (D) Actions() []zz.Action { return []zz.Action{zz.Act(os.Args[0])} }
func (D) more() zz.Action { return zz.Act("lift") }

func field() zz.Field { return zz.Enum(os.Args[1]).Values("x") }

type E struct{ zz.Schema }

func (E) Fields() []zz.Field { return []zz.Field{zz.Enum("status").Values("approved"), zz.String("state")} }
func (E) Actions() []zz.Action { return []zz.Action{zz.Act("approve")} }
`,
	} {
		file := filepath.Join(dir, name+".go")
		if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		srcs[z0Path+"/"+strings.TrimSuffix("probe/"+name, "/probe")] = []string{file}
	}
	found, err := badNames(srcs)
	if err != nil {
		t.Fatal(err)
	}
	found = slices.DeleteFunc(found, func(f string) bool { return !strings.HasPrefix(f, "probe.") })
	want := []string{
		"probe.A: the action sent has the name of a value of status",
		"probe.B: the Enum state is to be called status",
		"probe.C: a value of mood is no constant",
		"probe.C: the action up has the name of a value of way",
		"probe.D: the action lift is made outside the method Actions of its resource",
		"probe.D: the name of an action is no constant",
		"probe.field: the name of an Enum is no constant",
	}
	if !slices.Equal(found, want) {
		t.Errorf("found\n%s\nwant\n%s", strings.Join(found, "\n"), strings.Join(want, "\n"))
	}
}
