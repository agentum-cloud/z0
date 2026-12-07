// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package wrote reports a SQL statement of the code that INSERTs into, UPDATEs or DELETEs a table of a declared resource (core's own
// and the resources of contrib/identity) outside internal/postgres. A resource is written by core's engine (z0.Do with tx.Create, Update,
// Patch, Delete: the Hook, the judge, the scope, the moves, the writers and the outbox row of the write); a module's own SQL on its
// table skips every one of them (the api_keys, oauth_clients, oauth_grants and signing_keys of identity left no outbox row for a
// week). A table of a module's own (identity.token, identity.password, ...) is not a resource and is not read.
//
// A site is a constant string expression that is not a name (a literal, a concatenation, a constant declaration): it is reported where
// it is written, once, however many functions use a constant that holds it, and however far the constant is from its use (the type
// checker folds a constant of another package; no Fact is needed). The statement is found by its text: INSERT INTO, UPDATE or DELETE FROM,
// the optional schema public, then the table, anywhere in the text (also inside a WITH).
//
// What it does not see, each a way past it: a statement that is built at run time (fmt.Sprintf, a table name in a variable, the
// generic SQL of internal/postgres is not read at all), a write that a trigger or a function of the database makes (the migrations are
// SQL files; the triggers on resource tables are listed in the story's notes), and a table name that is quoted with its schema.
//
// A site that is not yet moved is in exceptions, "<directory>/<file>: <function>: <table>" ("(package)" for a package-level
// declaration), with the phase that moves it and the reason; one that matches nothing is reported at the package clause, so the table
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

// exception is a write of a resource that stays for now: Phase is the story phase that moves it, "stays" for one that is kept for good.
type exception struct{ Phase, Why string }

// tables are the tables of the declared resources whose rows only the engine writes, with the module that declares each.
var tables = map[string]string{
	"users": "identity", "api_keys": "identity", "oauth_clients": "identity", "oauth_grants": "identity", "signing_keys": "identity",
	"settings": "core", "flows": "core", "flow_versions": "core", "flow_runs": "core", "flow_steps": "core", "flow_waits": "core",
	"decisions": "core", "decision_versions": "core", "decision_approvals": "core",
}

// exceptions are the writes that go round the engine today.
var exceptions = map[string]exception{
	"contrib/identity/connected.go: (package): oauth_grants":             {"P1", "withdrawGrant: the person withdraws a grant (DELETE /apps/{id}, /account/revoke); becomes tx.Delete of the grant"},
	"contrib/identity/authorize.go: writeGrant: oauth_grants":            {"M1", "the consent page inserts the grant; becomes tx.Create as the person"},
	"contrib/identity/cimd.go: revokeClient: oauth_grants":               {"M1", "a change of a CIMD document revokes the grants of the client; becomes the module's deletes"},
	"contrib/identity/register.go: evictUnused: oauth_clients":           {"M2", "dynamic registration deletes the oldest unused client (a hard DELETE); becomes the module's soft delete"},
	"contrib/identity/register.go: insertDynamic: oauth_clients":         {"M2", "dynamic registration inserts the client; becomes tx.Create as the visitor"},
	"contrib/identity/session.go: Prune: oauth_clients":                  {"M2", "Prune soft-deletes the unused dynamic clients; becomes the module's deletes"},
	"contrib/identity/session.go: (package): api_keys":                   {"M3", "softDeleteKeys: the soft delete of keys; becomes the module's deletes"},
	"contrib/identity/session.go: revokeToken: api_keys":                 {"M3", "the revoke of a key with its token (softDeleteKeys); becomes the module's delete"},
	"contrib/identity/session.go: revokeAllOf: api_keys":                 {"M3", "a password reset revokes every key of the user (softDeleteKeys); becomes one delete per key"},
	"contrib/identity/session.go: Prune: api_keys":                       {"M3", "Prune soft-deletes the keys of a gone user (softDeleteKeys); becomes the module's deletes"},
	"contrib/identity/signing.go: (package): signing_keys":               {"M4", "insertKey: the first key and the next one; becomes WithStart and tx.Create"},
	"contrib/identity/signing.go: Rotate: signing_keys":                  {"M4", "the rotate retires the active key and activates the next; becomes Move(rotate)"},
	"contrib/identity/kek.go: (package): signing_keys":                   {"M4", "the KEK rewrap of the sealed private keys; becomes tx.Patch, a version per sealed row"},
	"contrib/identity/users.go: (package): users":                        {"M5", "insertUser: CreateUser; becomes tx.CreateIfAbsent"},
	"contrib/identity/users.go: markVerified: users":                     {"M5", "the address verified (verify and reset); becomes tx.Patch"},
	"contrib/identity/otp.go: (package): users":                          {"M5", "signupSQL: the sign-up; becomes tx.CreateIfAbsent"},
	"contrib/identity/users_events.go: markFactor: users":                {"M5", "a second factor confirmed or removed; becomes tx.Patch"},
	"contrib/identity/verify.go: win: users":                             {"M5", "the change of address; becomes tx.Patch"},
	"contrib/identity/mfa.go: ResetSecondFactor: users":                  {"M5", "the operator resets the second factor; becomes tx.Patch as the module"},
	"contrib/identity/clientadmin.go: AddClient: oauth_clients":          {"M6", "the CLI registers a client; writes through App.Context"},
	"contrib/identity/clientadmin.go: RotateClientSecret: oauth_clients": {"M6", "the CLI sets the secret of a client; writes through App.Context"},
	"contrib/identity/clientadmin.go: SetClient: oauth_clients":          {"M6", "the CLI sets the PKCE rule and the trust of a client; writes through App.Context"},
	"contrib/identity/tokens.go: (package): api_keys":                    {"stays", "touchKey: the usage tracking of a key (last_used_at), one statement on the path of every request; a lead ruling in fix-core-idem, not a write of a person's"},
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
