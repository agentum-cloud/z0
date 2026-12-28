// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package txonly reports a database call that runs outside a transaction of z0's own. Isolation is chosen per case: a write
// that decides by reading across rows is one SERIALIZABLE transaction, run again on 40001 and 40P01 (z0.Serializable, internal/postgres.Run);
// a write that decides by nothing it reads may run below it, in a case that is fenced by a test and named in allowedFuncs with the anomaly it
// rules out; a call on a pool or a connection (not on the pgx.Tx that fn of Serializable gets) is one statement in autocommit at the default
// level of the database, so the write it makes is not serialized with the others.
//
// Reported, in code that is not a test: Exec, SendBatch and CopyFrom, and Begin, on a *pgxpool.Pool, *pgxpool.Conn or *pgx.Conn; BeginTx
// and pgx.BeginTxFunc on one whose options are not a literal with IsoLevel Serializable (or RepeatableRead with AccessMode ReadOnly);
// pgx.BeginFunc (the default level); Query and QueryRow unless the statement is a plain read. A plain read is a statement that is
// constant (or starts with a constant) SELECT and names no write: one statement sees one snapshot and there is nothing to serialize, and
// the tokens and the sessions are read so, on every request, by design. The flag -reads reports those too.
//
// A plain read on a pool is allowed (one statement, one snapshot); the options of BeginTx and BeginTxFunc count only when they are a literal
// that sets IsoLevel, AccessMode and DeferrableMode and nothing else (BeginQuery is run in place of the level).
//
// What it does not see, each a way past it:
//   - the isolation level that is set inside the BEGIN string (the Run and View of internal/postgres write it so): a BeginQuery in
//     the options is refused, but the text of a BEGIN that a function sends itself is not read;
//   - a read on a pool, outside a transaction, whose result decides a write inside one (the read is allowed, the decision is unprotected);
//   - a call on an interface value (the db of internal/postgres is a pool or a transaction), also in a helper that takes the interface
//     and is called with a pool: a helper typed *pgxpool.Pool is reported, one typed by an interface is not;
//   - a method value (ex := pool.Exec), a call on c.PgConn(), a statement that is built at run time, and a plain SELECT that calls a
//     function that writes (SELECT f()).
//
// A function that is meant to run outside a transaction is in allowedFuncs, a package in allowedPkgs, each with its reason; one that
// matches nothing is reported. There is no suggested fix: where the transaction begins is the author's.
package txonly

import (
	"go/ast"
	"go/constant"
	"go/types"
	"regexp"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// Analyzer reports a database call on a pool or a connection that is not in a transaction of z0's own (z0.Serializable, the one runner).
var Analyzer = &analysis.Analyzer{
	Name: "txonly",
	Doc:  "report a database call (Exec, Query, QueryRow, Begin, BeginTx, ...) on a pool or a connection outside z0.Serializable, unless it is a plain read or an allowed exception",
	Run:  run,
}

var strictReads bool

func init() {
	Analyzer.Flags.BoolVar(&strictReads, "reads", false, "report a plain constant SELECT on a pool too")
}

const (
	z0Module = "github.com/agentum-cloud/z0"
	pgxPath  = "github.com/jackc/pgx/v5"
	poolPath = "github.com/jackc/pgx/v5/pgxpool"
)

// allowedFuncs are the functions that begin a transaction on a pool themselves, or are meant to run outside one, by "package.Type.Func"
// ("package.Func" for a function), with the reason.
//
// A test adds its own entry before it runs the analyzer and removes it after, and is serial (testhygiene:serial): no parallel test runs while
// the map changes. The parallel tests only read it, and TestTxonlyReads, the one parallel test that runs the analyzer, sets its -reads flag.
var allowedFuncs = map[string]string{
	z0Module + "/internal/postgres.Run":        "the one runner of z0's transactions (z0.Serializable): it begins the transaction at SERIALIZABLE, or at REPEATABLE READ READ ONLY or READ COMMITTED when its options say so, each case with its own test",
	z0Module + "/internal/postgres.Store.View": "the read of a request: one REPEATABLE READ READ ONLY transaction, one snapshot for every read of it, a write fails in the database; under postgres.WithSnapshot the reads of a context share the one the first began",
	// a table written below SERIALIZABLE that no SERIALIZABLE transaction reads is fenced by a test, as z0_outbox is (TestNoSerializableTransactionReadsTheOutbox)
	// the three writes of the throttle's table attempt, each its own constant statement at READ COMMITTED (no function takes a statement as an
	// argument, so no other write borrows the level): the insert reads nothing, so no read-then-write anomaly exists, and a SERIALIZABLE insert
	// there aborted unrelated writes as pivots; fenced by TestNoSerializableTransactionReadsTheAttempts and TestOnlyTheThrottleNamesTheAttempts
	z0Module + "/contrib/identity.throttle.insertAttempts":  "the throttle's insert of attempt rows, one constant statement at READ COMMITTED: it reads nothing",
	z0Module + "/contrib/identity.throttle.forgiveAttempts": "the throttle's delete of a success's own attempt rows by id, one constant statement at READ COMMITTED",
	z0Module + "/contrib/identity.throttle.pruneAttempts":   "the throttle's prune of attempt rows no window counts, one constant statement at READ COMMITTED",
}

// allowedPkgs are the packages that are not the library at run time, by path, with the reason.
//
// A test adds its own entry before it runs the analyzer and removes it after, and is serial (testhygiene:serial): no parallel test runs while
// the map changes. The parallel tests only read it, and TestTxonlyReads, the one parallel test that runs the analyzer, sets its -reads flag.
var allowedPkgs = map[string]string{
	z0Module + "/internal/decision/apptest":     "test support: makes and drops the database of a test, and lays its tables",
	z0Module + "/examples/erp/internal/erptest": "test support: what the owner of the tests put in force, as one script for the scratch database of the next world",
	z0Module + "/internal/testdb":               "test support: the tables of a scratch database",
	z0Module + "/pgtest":                        "test support: CREATE and DROP DATABASE run outside any transaction, then the DDL of a scratch database",
}

// plain is a statement that reads: it starts with SELECT, and nothing in the text that is known writes or locks.
var (
	startsSelect = regexp.MustCompile(`(?is)^\s*select\b`)
	writes       = regexp.MustCompile(`(?is)\b(insert|update|delete|merge|truncate|alter|drop|create|copy|call|set_config|nextval|setval)\b|\bfor\s+(no\s+key\s+)?(update|share)\b|pg_advisory`)
)

func run(pass *analysis.Pass) (any, error) {
	if _, ok := allowedPkgs[strings.TrimSuffix(pass.Pkg.Path(), "_test")]; ok {
		return nil, nil
	}
	stale(pass)
	for _, f := range pass.Files {
		if strings.HasSuffix(pass.Fset.File(f.Pos()).Name(), "_test.go") {
			continue
		}
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok {
				if _, ok := allowedFuncs[funcKey(pass, fd)]; ok {
					continue
				}
			}
			// a function, or a package-level var whose value is a function literal
			ast.Inspect(d, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					check(pass, call)
				}
				return true
			})
		}
	}
	return nil, nil
}

// splitKey splits the key of allowedFuncs ("path.Func" or "path.Type.Func") into the package path and "Func" or "Type.Func".
func splitKey(key string) (pkg, fn string) {
	i := strings.LastIndex(key, "/") + 1
	j := strings.Index(key[i:], ".")
	if j < 0 {
		return key, ""
	}
	return key[:i+j], key[i+j+1:]
}

// stale reports, at the package clause, each entry of allowedFuncs for this package that names no function or method of it: an exception
// that matches nothing (the function was renamed or deleted) would otherwise let a later call of the same name through unseen.
func stale(pass *analysis.Pass) {
	for key := range allowedFuncs {
		pkg, fn := splitKey(key)
		if pkg != pass.Pkg.Path() || len(pass.Files) == 0 {
			continue
		}
		var obj types.Object
		if typ, name, ok := strings.Cut(fn, "."); ok {
			if tn, ok := pass.Pkg.Scope().Lookup(typ).(*types.TypeName); ok {
				obj, _, _ = types.LookupFieldOrMethod(types.NewPointer(tn.Type()), true, pass.Pkg, name)
			}
		} else {
			obj = pass.Pkg.Scope().Lookup(fn)
		}
		if _, ok := obj.(*types.Func); !ok {
			pass.Reportf(pass.Files[0].Package, "allowedFuncs entry %q names no function of this package: it matches nothing, delete it or correct its name (%s)", key, allowedFuncs[key])
		}
	}
}

// funcKey is "package.Func" or "package.Type.Func".
func funcKey(pass *analysis.Pass, fd *ast.FuncDecl) string {
	key := pass.Pkg.Path() + "."
	if fd.Recv != nil && len(fd.Recv.List) == 1 {
		t := fd.Recv.List[0].Type
		if s, ok := t.(*ast.StarExpr); ok {
			t = s.X
		}
		if ix, ok := t.(*ast.IndexExpr); ok { // a generic type
			t = ix.X
		}
		if id, ok := t.(*ast.Ident); ok {
			key += id.Name + "."
		}
	}
	return key + fd.Name.Name
}

// onPool says whether t is a pool or a connection (or a pointer to one): a thing whose own calls are autocommit.
func onPool(t types.Type) bool {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return false
	}
	path, name := named.Obj().Pkg().Path(), named.Obj().Name()
	return (path == poolPath && (name == "Pool" || name == "Conn")) || (path == pgxPath && name == "Conn")
}

func check(pass *analysis.Pass, call *ast.CallExpr) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	if fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == pgxPath && fn.Type().(*types.Signature).Recv() == nil {
		switch fn.Name() {
		case "BeginTxFunc": // (ctx, db, opts, fn)
			if len(call.Args) == 4 && onPool(pass.TypesInfo.TypeOf(call.Args[1])) && !serializable(pass, call.Args[2]) {
				pass.Reportf(call.Pos(), "pgx.BeginTxFunc on a pool with options that are not a literal with IsoLevel Serializable (or RepeatableRead and ReadOnly): run the write in z0.Serializable, or list the function in allowedFuncs of txonly with its reason")
			}
		case "BeginFunc": // (ctx, db, fn): the default level
			if len(call.Args) == 3 && onPool(pass.TypesInfo.TypeOf(call.Args[1])) {
				pass.Reportf(call.Pos(), "pgx.BeginFunc on a pool begins at the default level of the database: run the write in z0.Serializable (its options choose the level), or list the function in allowedFuncs of txonly with its reason")
			}
		}
		return
	}
	if !onPool(pass.TypesInfo.TypeOf(sel.X)) {
		return
	}
	switch sel.Sel.Name {
	case "Exec", "SendBatch", "CopyFrom", "Begin":
		pass.Reportf(call.Pos(), "%s on a pool or a connection runs outside a transaction, in autocommit at the default level of the database: run it in z0.Serializable (SERIALIZABLE unless its options say otherwise, run again on 40001), or list the function in allowedFuncs of txonly with its reason", sel.Sel.Name)
	case "BeginTx": // (ctx, opts)
		if len(call.Args) != 2 || !serializable(pass, call.Args[1]) {
			pass.Reportf(call.Pos(), "BeginTx on a pool with options that are not a literal with IsoLevel Serializable (or RepeatableRead and ReadOnly): run the write in z0.Serializable, or list the function in allowedFuncs of txonly with its reason")
		}
	case "Query", "QueryRow": // (ctx, sql, args...)
		if len(call.Args) >= 2 && plainRead(pass, call.Args[1]) {
			if strictReads {
				pass.Reportf(call.Pos(), "%s of a plain SELECT on a pool or a connection: one statement at READ COMMITTED, outside any transaction (reported because of -reads)", sel.Sel.Name)
			}
			return
		}
		pass.Reportf(call.Pos(), "%s on a pool or a connection runs outside a transaction and is not a plain SELECT: a write must run in z0.Serializable", sel.Sel.Name)
	}
}

// serializable says whether e is a pgx.TxOptions literal whose IsoLevel is Serializable, or RepeatableRead with AccessMode ReadOnly, and
// that sets no other field than IsoLevel, AccessMode and DeferrableMode.
func serializable(pass *analysis.Pass, e ast.Expr) bool {
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		return false
	}
	var iso, mode string
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return false
		}
		key, _ := kv.Key.(*ast.Ident)
		if key == nil {
			return false
		}
		tv := pass.TypesInfo.Types[kv.Value]
		switch key.Name {
		case "IsoLevel", "AccessMode":
			if tv.Value == nil || tv.Value.Kind() != constant.String {
				continue
			}
			if key.Name == "IsoLevel" {
				iso = constant.StringVal(tv.Value)
			} else {
				mode = constant.StringVal(tv.Value)
			}
		case "DeferrableMode":
		default: // BeginQuery above all: pgx runs it in place of the level, so the level named here may not be the one that runs
			return false
		}
	}
	return iso == "serializable" || (iso == "repeatable read" && mode == "read only")
}

// plainRead says whether the statement e starts with a constant SELECT and its known text names no write or lock. The parts of a
// concatenation that are not constants are unknown and not looked at.
func plainRead(pass *analysis.Pass, e ast.Expr) bool {
	text := knownText(pass, e)
	return startsSelect.MatchString(text) && !writes.MatchString(text)
}

// knownText is the constant parts of e, joined: all of it for a constant, the constant parts of a sum whose start is constant, "" for
// anything else (a statement that starts with something unknown may be anything).
func knownText(pass *analysis.Pass, e ast.Expr) string {
	if tv := pass.TypesInfo.Types[e]; tv.Value != nil && tv.Value.Kind() == constant.String {
		return constant.StringVal(tv.Value)
	}
	switch x := e.(type) {
	case *ast.ParenExpr:
		return knownText(pass, x.X)
	case *ast.BinaryExpr:
		if head := knownText(pass, x.X); head != "" {
			return head + " " + knownText(pass, x.Y)
		}
	}
	return ""
}
