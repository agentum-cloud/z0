// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package wrote reports a SQL statement of the code that INSERTs into, UPDATEs or DELETEs a table of a declared resource (core's own
// and the resources of contrib/identity) outside internal/postgres. A resource is written by core's engine (z0.Do with tx.Create, Update,
// Patch, Delete: the Hook, the judge, the scope, the moves, the writers and the outbox row of the write); a module's own SQL on its
// table skips every one of them (the api_keys, oauth_clients, oauth_grants and signing_keys of identity left no outbox row for a
// week). The table of a Private resource (z0.Schema's Private: identity's token, password, mfa, ...) is not read: the engine writes none of its
// records, so its module's SQL is its one writer and is never listed.
//
// A site is a constant string expression that is not a name (a literal, a concatenation, a constant declaration): it is reported where
// it is written, once, however many functions use a constant that holds it, and however far the constant is from its use (the type
// checker folds a constant of another package; no Fact is needed). The statement is found by its text: INSERT INTO, UPDATE or DELETE FROM,
// the optional schema public, then the table, anywhere in the text (also inside a WITH).
//
// What it does not see, each a way past it: a statement that is built at run time (fmt.Sprintf, a table name in a variable, the
// generic SQL of internal/postgres is not read at all), a write that a trigger or a function of the database makes (the migrations are
// SQL files; internal/repo fences every function and trigger into a module's one SQL file, TestNoFunctionOrTriggerOutsideAModulesSQLFile), and a
// table name that is quoted with its schema.
//
// A site that is not yet moved is in exceptions, "<directory>/<file>: <function>: <table>" ("(package)" for a package-level
// declaration), with the part of the identity module that moves it and the reason; one that matches nothing is reported at the package clause, so the table
// cannot keep a line that no code needs. Test files are not read.
package wrote

import (
	"go/ast"
	"go/constant"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/layerrule"
	"golang.org/x/tools/go/analysis"
)

// exception is a write of a resource that stays for now: Phase is the part of the identity module that moves it, "stays" for one that is kept for good.
type exception struct{ Phase, Why string }

// tables are the tables of the declared resources whose rows only the engine writes, with the module that declares each.
var tables = map[string]string{
	"users": "identity", "api_keys": "identity", "oauth_clients": "identity", "oauth_grants": "identity", "signing_keys": "identity", "client_metadata": "identity", "passkeys": "identity",
	"settings": "core", "flows": "core", "flow_versions": "core", "flow_runs": "core", "flow_steps": "core", "flow_waits": "core", "flow_scans": "core",
	"decisions": "core", "decision_versions": "core",
}

// exceptions are the writes that go round the engine today.
var exceptions = map[string]exception{
	"contrib/identity/tokens.go: (package): api_keys":  {"stays", "touchKey: the usage tracking of a key (last_used_at), one statement on the path of every request, not a write of a person's"},
	"contrib/identity/passkey.go: (package): passkeys": {"stays", "passkeyFlags and passkeyUsed: the Generated members of a passkey (backup_state, last_used_at) the authenticator reports at a ceremony, as touchKey's, not a write of a person's"},
	// the cache of the client metadata documents: the module's fetch, refresh and prune write it (a cache row is no record anybody edits; the API reads it and evicts one)
	"contrib/identity/cimd.go: refreshClient: client_metadata": {"stays", "the fetch stores a document (the upsert; an evicted row of the address comes back): a cache, written on the path of /authorize and /token, outside any transaction of a request's write"},
	"contrib/identity/cimd.go: staleOr: client_metadata":       {"stays", "the cache notes a failed fetch (failed_at): a cache, no record of a person's"},
	"contrib/identity/cimd.go: dropDocument: client_metadata":  {"stays", "the cache ends the use of a document that went bad: a cache, no record of a person's"},
	"contrib/identity/cimd.go: (package): client_metadata":     {"stays", "deadDocuments and oldestDocument: the cache's own deletes that make room (a row nothing stands on); the API's delete is an eviction, a soft one"},
}

// write finds the statements: the verb, then the table, with the schema public or none.
var write = regexp.MustCompile(`(?is)\b(insert\s+into|update|delete\s+from)\s+(?:only\s+)?(?:public\.)?"?([a-z_][a-z0-9_]*)"?`)

// Analyzer reports a write of a table of a declared resource outside internal/postgres; its flag module is the root module of the layout.
var Analyzer = newAnalyzer(tables, exceptions)

func newAnalyzer(tables map[string]string, exc map[string]exception) *analysis.Analyzer {
	a := &analysis.Analyzer{
		Name: "wrote",
		Doc:  "report a SQL write (INSERT, UPDATE, DELETE) of a table of a declared resource outside internal/postgres, unless it is a named exception",
	}
	module := layerrule.Root
	a.Flags.StringVar(&module, "module", layerrule.Root, "the path of the root module, whose layout the rule is about")
	a.Run = func(pass *analysis.Pass) (any, error) {
		return nil, (&checker{pass: pass, module: module, tables: tables, exc: exc}).run()
	}
	return a
}

type checker struct {
	pass   *analysis.Pass
	module string
	tables map[string]string
	exc    map[string]exception
}

func (c *checker) run() error {
	p := c.pass.Pkg.Path()
	if (p != c.module && !strings.HasPrefix(p, c.module+"/")) || strings.HasSuffix(p, ".test") {
		return nil
	}
	rel := layerrule.Rel(c.module, p)
	if rel == "internal/postgres" { // the one writer of the tables: the generic SQL of the store
		return nil
	}
	var files []*ast.File
	for _, f := range c.pass.Files {
		if !strings.HasSuffix(c.pass.Fset.File(f.Pos()).Name(), "_test.go") {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil
	}
	used := map[string]bool{}
	for _, f := range files {
		file := path.Base(c.pass.Fset.File(f.Pos()).Name())
		if rel != "." {
			file = rel + "/" + file
		}
		for _, d := range f.Decls {
			where := "(package)"
			if fn, ok := d.(*ast.FuncDecl); ok {
				where = fn.Name.Name
			}
			ast.Inspect(d, func(n ast.Node) bool {
				e, ok := n.(ast.Expr)
				if !ok {
					return true
				}
				tv := c.pass.TypesInfo.Types[e]
				if tv.Value == nil || tv.Value.Kind() != constant.String {
					return true
				}
				switch e.(type) {
				case *ast.Ident, *ast.SelectorExpr: // the use of a constant: it is reported where it is declared
				default:
					c.site(e, constant.StringVal(tv.Value), file+": "+where+": ", used)
				}
				return false
			})
		}
	}
	for key := range c.exc {
		if i := strings.Index(key, ": "); i > 0 && path.Dir(key[:i]) == rel && !used[key] {
			c.pass.Reportf(files[0].Package, "the exception %q matches nothing: delete it from the table of internal/z0vet/wrote", key)
		}
	}
	return nil
}

// site reports the writes of the tables in the text of one constant expression, unless the table of exceptions names them.
func (c *checker) site(e ast.Expr, text, prefix string, used map[string]bool) {
	var seen []string
	for _, m := range write.FindAllStringSubmatch(text, -1) {
		table := strings.ToLower(m[2])
		if _, ok := c.tables[table]; !ok || slices.Contains(seen, table) {
			continue
		}
		seen = append(seen, table)
		key := prefix + table
		if _, ok := c.exc[key]; ok {
			used[key] = true
			continue
		}
		c.pass.Reportf(e.Pos(), "writes %s, the table of a declared resource of %s, with its own SQL: that skips the Hook, the judge, the scope and the outbox row; write it by z0.Do (tx.Create, Update, Patch, Delete) (or name %q in exceptions of internal/z0vet/wrote with its phase and reason)",
			table, c.tables[table], key)
	}
}
