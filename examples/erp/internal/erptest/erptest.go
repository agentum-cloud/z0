// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package erptest runs the ERP in a test, one world per test: the app on a database of its own (made from a template of the app's DDL), real
// tokens from contrib/identity (a person's login, an agent's consent, a standing agent's client_credentials), the owner the deploy declares,
// and the helpers of a request, a flow and a table. A test package calls Main from its TestMain. A test package adds
// the helpers it needs to its own files.
package erptest

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"         //z0:database shared test fixture on a scratch database
	"github.com/jackc/pgx/v5/pgxpool" //z0:database shared test fixture on a scratch database

	"github.com/agentum-cloud/z0" //z0:database shared test fixture on a scratch database
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/examples/erp/z0/app"
	"github.com/agentum-cloud/z0/pgtest"
)

const (
	// Resource is the address of the app: the audience of its tokens and its issuer.
	Resource = "http://localhost:8080"
	// OwnerMail is the owner the deploy declares (Z0_OWNER): the owners author the tables and the flows.
	OwnerMail = "owner@example.com"
	// Password is the password of every person of a world.
	Password = "correct horse battery staple"
	// WebClient is the client of the staff, the one that the app brings (invitation only): a person joins by accepting an owner's invitation
	// through it, as case 7 hires them.
	WebClient   = "erp-web"
	assistantCB = "http://127.0.0.1:8765/agent"
	ddlEnv      = "ERP_DDL"
)

// kek is the key encryption key of every world: the signing keys and the mailed codes are sealed under it.
var kek = bytes.Repeat([]byte{0x5a}, 32)

// Main is the TestMain of a package of the ERP's tests: the binary run as `ddl` prints the app's DDL (a world's database is made from it, as a
// team makes theirs), else the ERP's tests are linted (Lint: a finding fails the package before any test runs) and the tests run, and
// pgtest's databases are dropped at the end.
func Main(m *testing.M) {
	_ = os.Setenv("Z0_OWNER", OwnerMail) // the environment of the deploy, set before any test runs
	if os.Getenv(ddlEnv) == "" {
		root, err := moduleRoot()
		var found []string
		if err == nil {
			found, err = Lint(root)
		}
		if err != nil || len(found) > 0 {
			fmt.Fprintln(os.Stderr, "erptest.Lint: every 403 an ERP test asserts names the row that refuses it (erptest.Refused):", err)
			fmt.Fprintln(os.Stderr, strings.Join(found, "\n"))
			os.Exit(1)
		}
	}
	if os.Getenv(ddlEnv) != "" {
		id, err := app.Identity(context.Background(), Resource)
		if err != nil {
			panic(err)
		}
		z0.Run(app.All, app.Plugins(id, func(context.Context, mail.Message) error { return nil })...) // exits
	}
	os.Exit(pgtest.Run(m))
}

// Refused says the answer is the 403 of the row: a refusal asserted by its status alone passes for any other refusal (a missing scope, another
// row, the default), so a row that stopped holding goes unseen. Every 403 an ERP test asserts goes
// through it, RefusedOrHidden or NoRule. Lint fails the tests that name a 403 anywhere else.
func Refused(code int, out map[string]any, row string) bool {
	return code == http.StatusForbidden && out["row"] == row
}

// NoRule checks the refusal of a resource with no table in force. No row made it.
func NoRule(code int, out map[string]any, resource string) bool {
	said, _ := out["detail"].(string)
	return code == http.StatusForbidden && out["row"] == nil &&
		strings.HasPrefix(said, "no rule is in force for "+resource+", so every request to it is refused")
}

// Waits is Refused by a row that the votes of others lift, which the 403 says ("approvable").
func Waits(code int, out map[string]any, row string) bool {
	return Refused(code, out, row) && out["approvable"] == true
}

// RefusedOrHidden is Refused, or the 404 of a record the caller may not read, which names no row.
func RefusedOrHidden(code int, out map[string]any, row string) bool {
	return code == http.StatusNotFound || Refused(code, out, row)
}

// Lint is the test lint over the Go files of the ERP's tests under root (each _test.go, and every file of a helper package whose name
// ends in "test", this file aside; testdata is skipped): each place that names a 403 (the literal 403, as a number or a string, and
// http.StatusForbidden), which an assert passes through Refused instead, and each `if` or `case` whose whole condition is a status of success
// (a 2xx, http.StatusOK and its kin, `< 300`, `>= 200 && < 300`, `/100 == 2`, an `||` of them, a case list on the status) and whose body fails the
// test, a refusal asserted by "not a success", which names no refusal at all. A finding is "file:line: what".
func Lint(root string) (found []string, err error) {
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != root && (d.Name() == "testdata" || d.Name() == "node_modules"):
			return filepath.SkipDir
		case d.IsDir() || !strings.HasSuffix(path, ".go"):
			return nil
		case !strings.HasSuffix(path, "_test.go") && (!strings.HasSuffix(filepath.Base(filepath.Dir(path)), "test") || d.Name() == "erptest.go"):
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		add := func(at token.Pos, what string) {
			p := fset.Position(at)
			found = append(found, fmt.Sprintf("%s:%d: %s", p.Filename, p.Line, what))
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Value == "403" || x.Value == `"403"` {
					add(x.Pos(), "a bare 403: assert erptest.Refused(code, out, row)")
				}
			case *ast.SelectorExpr:
				if x.Sel.Name == "StatusForbidden" {
					add(x.Pos(), "a bare http.StatusForbidden: assert erptest.Refused(code, out, row)")
				}
			case *ast.IfStmt:
				if success(x.Cond) && fails(x.Body) {
					add(x.Pos(), "a refusal asserted as no success: assert the refusal (erptest.Refused for a 403, with its row)")
				}
			case *ast.SwitchStmt: // a case on the status (switch c { case 200, 201: }) or a case of conditions (switch { case c == 200: })
				for _, s := range x.Body.List {
					c := s.(*ast.CaseClause)
					ok := func(e ast.Expr) bool {
						return x.Tag == nil && success(e) || x.Tag != nil && (twoXX(e) || hundreds(x.Tag) && isInt(e, "2"))
					}
					if len(c.List) > 0 && !slices.ContainsFunc(c.List, func(e ast.Expr) bool { return !ok(e) }) && fails(&ast.BlockStmt{List: c.Body}) {
						add(c.Pos(), "a refusal asserted as no success: assert the refusal (erptest.Refused for a 403, with its row)")
					}
				}
			}
			return true
		})
		return nil
	})
	return found, err
}

// success says e is a status of success and nothing else: `x == 2xx` (twoXX), `x < 300` (or `<= 299`), one of those beside `x >= 200` (or `> 199`),
// `x/100 == 2`, or an `||` of them, a comparison written either way round.
func success(e ast.Expr) bool {
	b, ok := ast.Unparen(e).(*ast.BinaryExpr)
	if !ok {
		return false
	}
	switch b.Op {
	case token.LOR:
		return success(b.X) && success(b.Y)
	case token.LAND:
		return from200(b.X) && success(b.Y) || success(b.X) && from200(b.Y)
	}
	x, op, y := constantRight(b)
	switch op {
	case token.LSS:
		return isInt(y, "300") || isStatus(y, "StatusMultipleChoices")
	case token.LEQ:
		return isInt(y, "299")
	case token.EQL:
		return twoXX(y) || hundreds(x) && isInt(y, "2")
	}
	return false
}

// from200 says e is the lower bound of a success: `x >= 200` or `x > 199`.
func from200(e ast.Expr) bool {
	b, ok := ast.Unparen(e).(*ast.BinaryExpr)
	if !ok {
		return false
	}
	_, op, y := constantRight(b)
	return op == token.GEQ && (isInt(y, "200") || isStatus(y, "StatusOK")) || op == token.GTR && isInt(y, "199")
}

// constantRight is the comparison b with its constant (a literal or a status of net/http) on the right: `300 > x` is `x < 300`.
func constantRight(b *ast.BinaryExpr) (x ast.Expr, op token.Token, y ast.Expr) {
	turned := map[token.Token]token.Token{token.EQL: token.EQL, token.LSS: token.GTR, token.GTR: token.LSS, token.LEQ: token.GEQ, token.GEQ: token.LEQ}
	_, literal := ast.Unparen(b.X).(*ast.BasicLit)
	if op, ok := turned[b.Op]; ok && (literal || twoXX(b.X) || isStatus(b.X, "StatusMultipleChoices")) {
		return b.Y, op, b.X
	}
	return b.X, b.Op, b.Y
}

// hundreds says e is the class of a status, x/100.
func hundreds(e ast.Expr) bool {
	q, ok := ast.Unparen(e).(*ast.BinaryExpr)
	return ok && q.Op == token.QUO && isInt(q.Y, "100")
}

// isStatus says e is one of the names of net/http's statuses.
func isStatus(e ast.Expr, names ...string) bool {
	s, ok := ast.Unparen(e).(*ast.SelectorExpr)
	return ok && slices.Contains(names, s.Sel.Name)
}

// statusOK are the names of net/http's statuses of success.
var statusOK = []string{"StatusOK", "StatusCreated", "StatusAccepted", "StatusNonAuthoritativeInfo", "StatusNoContent", "StatusResetContent",
	"StatusPartialContent", "StatusMultiStatus", "StatusAlreadyReported", "StatusIMUsed"}

// twoXX says e is a status of success: an int literal 2xx, or http.StatusOK and the others of statusOK.
func twoXX(e ast.Expr) bool {
	l, ok := ast.Unparen(e).(*ast.BasicLit)
	return ok && l.Kind == token.INT && len(l.Value) == 3 && l.Value[0] == '2' || isStatus(e, statusOK...)
}

// isInt says e is the int literal v.
func isInt(e ast.Expr, v string) bool {
	l, ok := ast.Unparen(e).(*ast.BasicLit)
	return ok && l.Kind == token.INT && l.Value == v
}

// fails says the block calls a method that fails a test: Error, Errorf, Fatal or Fatalf.
func fails(b *ast.BlockStmt) (found bool) {
	ast.Inspect(b, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if s, ok := c.Fun.(*ast.SelectorExpr); ok && slices.Contains([]string{"Error", "Errorf", "Fatal", "Fatalf"}, s.Sel.Name) {
				found = true
			}
		}
		return !found
	})
	return found
}

// moduleRoot is the directory of the go.mod above the working directory of the test: the ERP's module.
func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	for err == nil {
		if _, e := os.Stat(filepath.Join(dir, "go.mod")); e == nil {
			return dir, nil
		}
		if up := filepath.Dir(dir); up != dir {
			dir = up
			continue
		}
		err = errors.New("no go.mod above the working directory")
	}
	return "", err
}

// ddl is the tables of the app and the triggers of its trail, as README.md has a team make them.
var ddl = sync.OnceValues(func() (string, error) {
	trail, err := audit.SQL(app.Audited())
	if err != nil {
		return "", err
	}
	cmd := exec.Command(os.Args[0], "ddl") // #nosec G204 -- the test binary runs itself, with a fixed argument
	cmd.Env = append(os.Environ(), ddlEnv+"=1")
	out, err := cmd.Output()
	return string(out) + trail, err
})

// Option changes the world a test starts.
type Option func(*config)

type config struct {
	closed bool
	extra  []func(*World) z0.Option
	at     string
}

// At is the address of the app in place of Resource: for a world that a browser opens.
func At(resource string) Option { return func(c *config) { c.at = resource } }

// Closed starts the app as a stranger finds it: a new database, and no rule, flow or client that an owner made.
func Closed() Option { return func(c *config) { c.closed = true } }

// With adds an option the world makes (a plugin with a test double of an outside party).
func With(f func(*World) z0.Option) Option { return func(c *config) { c.extra = append(c.extra, f) } }

// World is the app of one test on a database of its own.
type World struct {
	T    *testing.T
	App  *z0.App
	Pool *pgxpool.Pool
	ID   *identity.Identity
	Mail *Mailbox
	// Shop is the client of the customers (sign-up open), and Assistant one of ceiling agent that a person consents to (a code grant: its tokens are the
	// person, Via the client). The owner made both, so each has an id of its own; "" in a world that starts closed.
	Shop, Assistant string

	at    string // the address of the app
	mu    sync.Mutex
	tok   map[string]string // person -> access token of their login
	uid   map[string]string // person -> user id
	owner string            // the owner's login, made at its first use

	hiring   sync.Once // the owner's rows on users, invitations and staff members (Person, Standing)
	machines sync.Once // the owner's rows on machine clients and their secrets (Standing)
}

// New starts the app on a database of its own, on which its owner has put the rules and the flows of the twenty cases in force (ownersWork) but with Closed.
func New(t *testing.T, opts ...Option) *World {
	t.Helper()
	if !testing.Testing() {
		panic("erptest.New needs a test")
	}
	var c config
	for _, o := range opts {
		o(&c)
	}
	d, err := ddl()
	if err != nil {
		t.Fatalf("the ddl of the app: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	pool, err := pgxpool.New(ctx, pgtest.FromDDL(t, d))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // after the app is closed
	if !c.closed {
		if _, err := pool.Exec(ctx, ownersWork(t)); err != nil {
			t.Fatalf("the rules of the owner: %v", err)
		}
	}
	w := &World{T: t, Pool: pool, Mail: &Mailbox{}, at: cmp.Or(c.at, Resource), tok: map[string]string{}, uid: map[string]string{}}
	if w.ID, err = app.Identity(ctx, w.at); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.ID.Close)
	all := slices.Concat(app.Plugins(w.ID, w.Mail.send), []z0.Option{z0.WithPool(pool), z0.WithAuth(w.at, w.ID.Verify, w.ID.Issuer()), z0.WithKeyEncryptionKey(kek)})
	for _, f := range c.extra {
		all = append(all, f(w))
	}
	if w.App, err = z0.New(app.All, all...); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.App.Close)
	if !c.closed {
		w.Shop, w.Assistant = w.client("ERP shop"), w.client("ERP assistant")
	}
	return w
}

// client is the client_id of the client of the name.
func (w *World) client(name string) (id string) {
	w.T.Helper()
	if err := w.Pool.QueryRow(context.Background(), `SELECT client_id FROM oauth_clients WHERE name = $1`, name).Scan(&id); err != nil {
		w.T.Fatalf("the client %s: %v", name, err)
	}
	return id
}

// rules are what the owner of the tests puts in force: a table of permissions for each resource of the app, the rows that the ERP needs on the tables of
// identity ("extend"), the flows, and two clients.
//
//go:embed rules/*.json
var rules embed.FS

// work is what ownersWork made, for each Z0_OWNER.
var work = struct {
	sync.Mutex
	sql map[string]string
}{sql: map[string]string{}}

// ownersWork is every row of a database on which the owner has put the rules in force, as SQL for another one: the owner's requests are sent once for
// each test binary, to an app that started closed.
func ownersWork(t *testing.T) string {
	t.Helper()
	work.Lock()
	defer work.Unlock()
	owners := os.Getenv("Z0_OWNER")
	if work.sql[owners] == "" {
		w := New(t, Closed())
		w.putRules()
		w.Eventually("what is due in the outbox is delivered", func() bool { // the scans of the dates and the schedules are due later
			return w.Count(`SELECT count(*) FROM z0_outbox WHERE status IN ('pending', 'claimed') AND due_at <= now()`) == 0
		})
		w.App.Close()
		work.sql[owners] = w.dump()
	}
	return work.sql[owners]
}

// putRules sends what the owner sends: the flows first, for a table may name one, then the clients, the tables and at last the versions of the flows.
func (w *World) putRules() {
	w.T.Helper()
	o := w.Owner()
	type entry struct {
		Name, Title, Resource     string
		Table, Definition, Record json.RawMessage
		Extend                    bool
	}
	var all []entry
	files, _ := fs.Glob(rules, "rules/*.json")
	for _, name := range files {
		b, _ := rules.ReadFile(name)
		var es []entry
		if err := json.Unmarshal(b, &es); err != nil {
			w.T.Fatalf("%s: %v", name, err)
		}
		all = append(all, es...)
	}
	flows := map[string]string{}
	for _, e := range all {
		if e.Definition != nil {
			flows[e.Name] = w.Make(o, "/flows", fmt.Sprintf(`{"name":%q,"title":%q}`, e.Name, e.Title))
		}
	}
	// identity's own table lets an owner make no client for persons, as the shop is: the owner opens that for the two, and closes it again
	_, clients := w.table("oauth_client")
	before, _ := json.Marshal(clients)
	w.AddRows("oauth_client", ownerRow("owner-makes-clients-for-persons", w.OwnerID(), "create", "get"))
	named := map[string]string{} // the client_id that a client got, for the rows that name it
	for _, e := range all {
		if e.Record != nil {
			named[e.Name], _ = w.Get(o, "/oauth_clients/"+w.Make(o, "/oauth_clients", string(e.Record)))["client_id"].(string)
		}
	}
	w.Put("oauth_client", string(before))
	for _, e := range all {
		if e.Table == nil {
			continue
		}
		doc := string(e.Table)
		for name, id := range named {
			doc = strings.ReplaceAll(doc, `"`+name+`"`, `"`+id+`"`)
		}
		if e.Extend {
			var more map[string]any
			_ = json.Unmarshal([]byte(doc), &more)
			_, table := w.table(e.Resource)
			for _, k := range []string{"inputs", "rows"} {
				if more[k] != nil {
					table[k] = append(asList(table[k]), asList(more[k])...)
				}
			}
			b, _ := json.Marshal(table)
			doc = string(b)
		}
		w.Put(e.Resource, doc)
	}
	for _, e := range all {
		if e.Definition != nil {
			w.Activate(w.Make(o, "/flow_versions", `{"flow_id":"`+flows[e.Name]+`","definition":`+string(e.Definition)+`}`))
		}
	}
}

// dump is every row of the database and where its sequences stand, as SQL that gives them to a database of the same tables with no trigger run.
func (w *World) dump() string {
	w.T.Helper()
	ctx := context.Background()
	lines := func(q string, args ...any) []string {
		rows, _ := w.Pool.Query(ctx, q, args...)
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			w.T.Fatalf("the rows of the owner's database: %v", err)
		}
		return out
	}
	out := []string{"BEGIN; SET LOCAL session_replication_role = replica;"}
	for _, q := range lines(`SELECT format('SELECT format(''INSERT INTO %1$s (%2$s) OVERRIDING SYSTEM VALUE SELECT %2$s FROM json_populate_recordset(NULL::%1$s, %%L);'', json_agg(x.*)) FROM %1$s x HAVING count(*) > 0',
			c.oid::regclass, string_agg(quote_ident(a.attname), ', ' ORDER BY a.attnum))
		FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = ''
		WHERE c.relnamespace = 'public'::regnamespace AND c.relkind = 'r' GROUP BY c.oid`) {
		out = append(out, lines(q)...)
	}
	out = append(out, lines(`SELECT format('SELECT setval(%L, %s);', format('%I.%I', schemaname, sequencename), last_value) FROM pg_sequences WHERE last_value IS NOT NULL`)...)
	return strings.Join(append(out, "COMMIT;"), "\n")
}

// Mailbox keeps the mail the app sends, as a person reads their inbox.
type Mailbox struct {
	mu   sync.Mutex
	msgs []mail.Message
}

func (m *Mailbox) send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs = append(m.msgs, msg)
	return nil
}

// of are the mails of purpose to an address, in the order they came.
func (m *Mailbox) of(to, purpose string) []mail.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(m.msgs), func(x mail.Message) bool { return x.To != to || x.Purpose != purpose })
}

// Seen is how many mails of purpose to an address the box holds: read it before the request that sends one, and give it to Code.
func (m *Mailbox) Seen(to, purpose string) int { return len(m.of(to, purpose)) }

// Code waits for a mail of purpose to an address beyond the seen ones (the mail is sent after the commit, by the outbox) and answers the code
// of the first of them, the one the request after Seen sent: never a code of an earlier request.
func (m *Mailbox) Code(t *testing.T, to, purpose string, seen int) string {
	t.Helper()
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if got := m.of(to, purpose); len(got) > seen {
			return got[seen].Code
		}
	}
	t.Fatalf("no %s mail to %s beyond the %d seen", purpose, to, seen)
	return ""
}

// host is the host of the address of the app.
func (w *World) host() string {
	_, host, _ := strings.Cut(w.at, "://")
	return host
}

// Do is one request as the token tok ("" for none): the status, the decoded answer and the headers. A form body (a=b&c=d) is sent as a form.
func (w *World) Do(tok, method, path, body string, hdr ...string) (int, map[string]any, http.Header) {
	w.T.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = w.host()
	switch {
	case method == "PATCH":
		req.Header.Set("Content-Type", "application/merge-patch+json")
	case body != "" && body[0] != '{' && body[0] != '[':
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	default:
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	w.App.ServeHTTP(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m, rec.Header()
}

// Make creates a record as tok and answers its id; it fails the test when the create is refused.
func (w *World) Make(tok, path, body string) string {
	w.T.Helper()
	code, m, _ := w.Do(tok, "POST", path, body)
	id, _ := m["id"].(string)
	if code != 201 || id == "" {
		w.T.Fatalf("POST %s %s: %d %v", path, body, code, m)
	}
	return id
}

// Get is a record as tok; it fails the test on any answer but 200.
func (w *World) Get(tok, path string) map[string]any {
	w.T.Helper()
	code, m, _ := w.Do(tok, "GET", path, "")
	if code != 200 {
		w.T.Fatalf("GET %s: %d %v", path, code, m)
	}
	return m
}

// Items are the records of a list as tok.
func (w *World) Items(tok, path string) []map[string]any {
	w.T.Helper()
	var out []map[string]any
	for _, x := range asList(w.Get(tok, path)["items"]) {
		if r, ok := x.(map[string]any); ok {
			out = append(out, r)
		}
	}
	return out
}

func asList(v any) []any { l, _ := v.([]any); return l }

// etag is the ETag of the record at path as tok reads it now.
func (w *World) etag(tok, path string) string {
	_, _, h := w.Do(tok, "GET", path, "")
	return h.Get("ETag")
}

// Move makes the named action of the record at path as tok, with the version of the record now (body "" is {}); it answers the status.
func (w *World) Move(tok, path, action, body string) int {
	w.T.Helper()
	code, _ := w.MoveOut(tok, path, action, body)
	return code
}

// MoveOut is Move with the decoded answer: a refusal names its row there.
func (w *World) MoveOut(tok, path, action, body string) (int, map[string]any) {
	w.T.Helper()
	if body == "" {
		body = "{}"
	}
	code, out, _ := w.Do(tok, "POST", path+"/"+action, body, "If-Match", w.etag(tok, path))
	return code, out
}

// Patch merges body into the record at path as tok, with the version of the record now; it answers the status.
func (w *World) Patch(tok, path, body string) int {
	w.T.Helper()
	code, _ := w.PatchOut(tok, path, body)
	return code
}

// PatchOut is Patch with the decoded answer: a refusal names its row there.
func (w *World) PatchOut(tok, path, body string) (int, map[string]any) {
	w.T.Helper()
	code, out, _ := w.Do(tok, "PATCH", path, body, "If-Match", w.etag(tok, path))
	return code, out
}

// Eventually waits for f, up to pgtest.Patience.
func (w *World) Eventually(what string, f func() bool) {
	w.T.Helper()
	for end := time.Now().Add(pgtest.Patience); !f(); time.Sleep(25 * time.Millisecond) {
		if time.Now().After(end) {
			w.T.Fatalf("never: %s", what)
		}
	}
}

// Count is a count of the database (the test's look at a table the API does not show).
func (w *World) Count(q string, args ...any) int {
	w.T.Helper()
	var n int
	err := pgx.BeginTxFunc(context.Background(), w.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), q, args...).Scan(&n)
	})
	if err != nil {
		w.T.Fatal(err)
	}
	return n
}

// Mail is the address of the person name.
func Mail(name string) string { return name + "@example.com" }

// Person is the access token of the staff member name's login. The first call hires them as case 7 does: the owner invites the address, the
// person accepts through erp-web (invitation only), the owner makes their staff_member (what the master tables ask of staff), and the person
// sets Password with a mailed reset code, which logs them in. A name is one person: Person and Customer share the names of a world.
func (w *World) Person(name string) string {
	w.T.Helper()
	return w.join(name, func(email string) string {
		o := w.Owner()
		w.admin()
		seen := w.Mail.Seen(email, "invite")
		w.Make(o, "/invitations", `{"email":"`+email+`"}`)
		if c, out, _ := w.Do("", "POST", "/auth/invitations/accept", `{"token":"`+w.Mail.Code(w.T, email, "invite", seen)+`","client_id":"`+WebClient+`"}`); c != http.StatusNoContent {
			w.T.Fatalf("the accept of %s: %d %v", email, c, out)
		}
		w.Make(o, "/staff_members", `{"user_id":"`+w.userOf(email)+`"}`)
		return w.otp(email, "reset", "/auth/otp", fmt.Sprintf(`{"email":%q,"purpose":"reset"}`, email))
	})
}

// Customer is the access token of the customer name's login: the first call signs them up through the shop's client (open) and proves the address with
// the mailed code, which logs them in. A customer has no staff_member.
func (w *World) Customer(name string) string {
	w.T.Helper()
	return w.join(name, func(email string) string {
		return w.otp(email, "verify", "/auth/signup", fmt.Sprintf(`{"email":%q,"password":%q,"client_id":%q}`, email, Password, w.Shop))
	})
}

// join is the token of name, made by enrol on the first call and kept with the user id.
func (w *World) join(name string, enrol func(email string) string) string {
	w.T.Helper()
	w.mu.Lock()
	tok := w.tok[name]
	w.mu.Unlock()
	if tok != "" {
		return tok
	}
	email := Mail(name)
	tok = enrol(email)
	id := w.userOf(email)
	w.mu.Lock()
	w.tok[name], w.uid[name] = tok, id
	w.mu.Unlock()
	return tok
}

// admin puts in force, once a world, the owner's rows that are no rule of the ERP: get a user (an edge to a user, staff_member.user_id or
// oauth_client.actor_id, is read as the writer), invite, and make a staff member. They are the test's, not the app's (README, "Measures").
func (w *World) admin() {
	w.hiring.Do(func() {
		id := w.OwnerID()
		w.AddRows("user", ownerRow("world-owner-reads-users", id, "get"))
		w.AddRows("invitation", ownerRow("world-owner-invites", id, "create", "get"))
		w.AddRows("staff_member", ownerRow("world-owner-hires", id, "create", "get"))
	})
}

// otp asks a code of purpose for the address by POST path body (a sign-up, or /auth/otp), sends the mailed code back (a reset sets Password)
// and answers the access token of the login it makes.
func (w *World) otp(email, purpose, path, body string) string {
	w.T.Helper()
	seen := w.Mail.Seen(email, purpose)
	code, out, _ := w.Do("", "POST", path, body)
	if code != http.StatusAccepted {
		w.T.Fatalf("%s for %s: %d %v", path, email, code, out)
	}
	password := ""
	if purpose == "reset" {
		password = fmt.Sprintf(`,"password":%q`, Password)
	}
	body = fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":%q,"code":%q%s}`, out["challenge"], email, purpose, w.Mail.Code(w.T, email, purpose, seen), password)
	code, out, _ = w.Do("", "POST", "/auth/otp/verify", body)
	tok, _ := out["access_token"].(string)
	if code != http.StatusOK || tok == "" {
		w.T.Fatalf("the %s code of %s: %d %v", purpose, email, code, out)
	}
	return tok
}

// userOf is the user id of the address (a read; the API lists no user to the owner).
func (w *World) userOf(email string) string {
	w.T.Helper()
	var id string
	if err := w.Pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email = $1`, email).Scan(&id); err != nil {
		w.T.Fatal(err)
	}
	return id
}

// UserID is the user id of the name: a standing agent's or a customer's when Standing or Customer was called first, else the person's (hired by
// Person).
func (w *World) UserID(name string) string {
	w.T.Helper()
	w.mu.Lock()
	id := w.uid[name]
	w.mu.Unlock()
	if id != "" {
		return id
	}
	w.Person(name)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.uid[name]
}

// Owner is the access token of the owner's login: the deploy made the owner at the first start, unverified and with no password, and the
// owner sets Password with a mailed code, which proves the address.
func (w *World) Owner() string {
	w.T.Helper()
	w.mu.Lock()
	tok := w.owner
	w.mu.Unlock()
	if tok != "" {
		return tok
	}
	tok = w.otp(OwnerMail, "reset", "/auth/otp", fmt.Sprintf(`{"email":%q,"purpose":"reset"}`, OwnerMail))
	w.mu.Lock()
	w.owner = tok
	w.mu.Unlock()
	return tok
}

// OwnerID is the user id of the owner.
func (w *World) OwnerID() string {
	w.T.Helper()
	return w.userOf(OwnerMail)
}

// consentShown are the hidden fields of the consent page that name the kind it shows and what the client was then; the form posts them back.
var consentShown = regexp.MustCompile(`name="kind" value="([^"]*)"><input type="hidden" name="mark" value="([^"]*)"`)

// Consent is an access token of the assistant's client for the person name, by the code grant a browser walks: the person logs in at the pages,
// approves the consent, and the client redeems the code with its PKCE verifier. The token is the person, Via the client, of kind agent, held
// to the scopes asked (separated by spaces; "" asks every scope the client may have).
func (w *World) Consent(name, scopes string) string {
	w.T.Helper()
	w.Person(name)
	var raw [32]byte
	_, _ = rand.Read(raw[:])
	verifier := base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {w.Assistant}, "redirect_uri": {assistantCB}, "state": {"s"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	if scopes != "" {
		q.Set("scope", scopes)
	}
	b := &browser{w: w, cookies: map[string]string{}}
	res := b.do("GET", "/authorize?"+q.Encode(), nil)
	code := ""
	for range 6 {
		loc := res.Header().Get("Location")
		u, err := url.Parse(loc)
		if err != nil || loc == "" {
			w.T.Fatalf("the consent of %s: %d %s", name, res.Code, res.Body)
		}
		switch {
		case strings.HasPrefix(loc, "/login"):
			b.do("GET", loc, nil)
			res = b.do("POST", "/login", url.Values{"request": {u.Query().Get("request")}, "csrf": {b.cookies["__Host-z0_csrf"]}, "username": {Mail(name)}, "password": {Password}})
		case strings.HasPrefix(loc, "/consent"):
			page := b.do("GET", loc, nil)
			shown := consentShown.FindStringSubmatch(page.Body.String())
			if page.Code != 200 || shown == nil {
				w.T.Fatalf("the consent page of %s: %d %s", name, page.Code, page.Body)
			}
			res = b.do("POST", "/consent", url.Values{"request": {u.Query().Get("request")}, "csrf": {b.cookies["__Host-z0_csrf"]}, "decision": {"approve"}, "kind": {shown[1]}, "mark": {shown[2]}})
		case strings.HasPrefix(loc, "/"):
			res = b.do("GET", loc, nil)
		default:
			code = u.Query().Get("code")
		}
		if code != "" {
			break
		}
	}
	if code == "" {
		w.T.Fatalf("no code for %s's consent: %d %s", name, res.Code, res.Body)
	}
	return w.token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {assistantCB}, "code_verifier": {verifier}, "client_id": {w.Assistant}})
}

// token is the access token /token answers to the form.
func (w *World) token(form url.Values) string {
	w.T.Helper()
	code, out, _ := w.Do("", "POST", "/token", form.Encode())
	tok, _ := out["access_token"].(string)
	if code != 200 || tok == "" {
		w.T.Fatalf("/token %s: %d %v", form.Get("grant_type"), code, out)
	}
	return tok
}

// browser keeps the cookies of the pages.
type browser struct {
	w       *World
	cookies map[string]string
}

func (b *browser) do(method, target string, form url.Values) *httptest.ResponseRecorder {
	body := ""
	if form != nil {
		body = form.Encode()
	}
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = b.w.host()
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v}) // #nosec G124 -- a cookie a request carries back: Secure, HttpOnly and SameSite are the server's, on its answer
	}
	res := httptest.NewRecorder()
	b.w.App.ServeHTTP(res, req)
	for _, c := range res.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return res
}

// Standing is an access token of a standing agent: a machine client of ceiling agent whose actor is the user name, by client_credentials. That
// user is no person: the first call makes it with identity's CreateNonPerson, with no staff_member, so no row of staff admits it, and it never
// holds a person's login (identity.can_login: a reset to its address answers as one to an address no account has). The token is that
// user with no Via, of kind agent, held to scopes (separated by spaces). The owner makes the client and its secret through the API, as an admin
// would, under rows the world adds at the first call.
func (w *World) Standing(name, scopes string) string {
	w.T.Helper()
	actor, o := w.agentUser(name), w.Owner()
	w.admin() // the edge actor_id is read as the writer
	w.machines.Do(func() {
		w.AddRows("oauth_client", ownerRow("world-owner-makes-machines", w.OwnerID(), "create", "get"))
		w.AddRows("oauth_client_secret", ownerRow("world-owner-makes-secrets", w.OwnerID(), "create", "activate", "get")) // a Digest create is judged as its activate too
	})
	c, out, _ := w.Do(o, "POST", "/oauth_clients", `{"name":"`+name+`","allowed_scopes":"`+scopes+`","kind_ceiling":"agent","token_endpoint_auth_method":"client_secret_post","signup_mode":"closed","redirect_uris":[],"actor_id":"`+actor+`"}`)
	if c != http.StatusCreated {
		w.T.Fatalf("the machine client of %s: %d %v", name, c, out)
	}
	cid, _ := out["client_id"].(string)
	id, _ := out["id"].(string)
	if c, out, _ = w.Do(o, "POST", "/oauth_client_secrets", `{"oauth_client_id":"`+id+`"}`); c != http.StatusCreated {
		w.T.Fatalf("the secret of the machine client of %s: %d %v", name, c, out)
	}
	secret, _ := out["secret"].(string)
	return w.token(url.Values{"grant_type": {"client_credentials"}, "client_id": {cid}, "client_secret": {secret}})
}

// agentUser is the user of the standing agent name, made on the first call by identity's CreateNonPerson and kept with the names of the world.
func (w *World) agentUser(name string) string {
	w.T.Helper()
	w.mu.Lock()
	id := w.uid[name]
	w.mu.Unlock()
	if id != "" {
		return id
	}
	a, err := w.ID.CreateNonPerson(w.App.Context(context.Background()), Mail(name))
	if err != nil {
		w.T.Fatalf("the user of the agent %s: %v", name, err)
	}
	w.mu.Lock()
	w.uid[name] = a.ID
	w.mu.Unlock()
	return a.ID
}

// ownerRow lets the actor id do the actions on a resource (the world's owner, in a test).
func ownerRow(key, id string, actions ...string) string {
	return `{"key":"` + key + `","when":{"all":[{"field":"$actor.id","eq":"` + id + `"},{"field":"$request.action","in":["` + strings.Join(actions, `","`) + `"]}]},"then":{"effect":"allow"}}`
}

// table is the decision of the resource's permission table, its id and the table in force; "" and nil for a resource with none.
func (w *World) table(resource string) (id string, table map[string]any) {
	w.T.Helper()
	ds := w.Items(w.Owner(), "/decisions?resource="+resource)
	if len(ds) == 0 {
		return "", nil
	}
	if len(ds) != 1 {
		w.T.Fatalf("the decision of %s: %v", resource, ds)
	}
	id, _ = ds[0]["id"].(string)
	vid, _ := ds[0]["active_version_id"].(string)
	table, _ = w.Get(w.Owner(), "/decision_versions/"+vid)["table"].(map[string]any)
	return id, table
}

// Put puts the table (a permission table, JSON) in force on the resource, as a new version by the owner; a resource with no table gets its
// decision first.
func (w *World) Put(resource, table string) {
	w.T.Helper()
	d, _ := w.table(resource)
	if d == "" {
		d = w.Make(w.Owner(), "/decisions", `{"name":"`+resource+`","resource":"`+resource+`"}`)
	}
	v := w.Make(w.Owner(), "/decision_versions", `{"decision_id":"`+d+`","table":`+table+`}`)
	if code := w.activateOn("decisions", d, v); code != 200 {
		w.T.Fatalf("activate the table of %s: %d", resource, code)
	}
}

// AddRows puts in force the table of the resource with the rows (JSON objects) added after its own, as a new version by the owner; a resource
// with no table (closed) gets one that denies by default, holding the rows. A row may name a flow as {"flow": "<name>"}. In a case it is for a
// test actor's admin rows only: a rule of the business is one of rules/*.json.
func (w *World) AddRows(resource string, rows ...string) {
	w.T.Helper()
	_, table := w.table(resource)
	if table == nil {
		_ = json.Unmarshal([]byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"}}`), &table)
	}
	for _, r := range rows {
		var row any
		if err := json.Unmarshal([]byte(r), &row); err != nil {
			w.T.Fatalf("a row of %s: %v", resource, err)
		}
		table["rows"] = append(asList(table["rows"]), row)
	}
	b, _ := json.Marshal(table)
	w.Put(resource, string(b))
}

// Department puts tables of the resources in force that ask for a member of the team (a group_member, as the rows of people do) where those of the ERP ask
// for any of the staff, and seats the users of ids in it, as the owner. Nobody is given the whole list of who is in which team.
func (w *World) Department(team string, resources []string, ids ...string) {
	w.T.Helper()
	w.admin() // the edge user_id is read as the writer
	w.AddRows("group_member", ownerRow("world-owner-seats", w.OwnerID(), "create", "get"))
	for _, id := range ids {
		w.Make(w.Owner(), "/group_members", `{"user_id":"`+id+`","team":"`+team+`"}`)
	}
	for _, r := range resources {
		_, table := w.table(r)
		seated := false
		for _, in := range asList(table["inputs"]) {
			if in, _ := in.(map[string]any); in["name"] == "staff" {
				seated = true
				in["value"] = json.RawMessage(`{"count":{"resource":"group_member","where":{"all":[{"field":"user_id","eq":{"ref":"$actor.id"}},{"field":"team","eq":"` + team + `"}]}}}`)
			}
		}
		if !seated {
			w.T.Fatalf("the table of %s asks for no staff", r)
		}
		b, _ := json.Marshal(table)
		w.Put(r, string(b))
	}
}

// activateOn puts the version vid in force on its parent (in plural: "decisions", "flows") as the owner; it answers the status.
func (w *World) activateOn(plural, pid, vid string) int {
	w.T.Helper()
	path := "/" + plural + "/" + pid
	code, _, _ := w.Do(w.Owner(), "POST", path+"/activate", `{"active_version_id":"`+vid+`"}`, "If-Match", w.etag(w.Owner(), path))
	return code
}

// Flow makes the flow of the definition as the owner and answers its id and the id of its version, not in force: write the rows that name it,
// then Activate.
func (w *World) Flow(name, def string) (fid, vid string) {
	w.T.Helper()
	fid = w.Make(w.Owner(), "/flows", `{"name":"`+name+`"}`)
	return fid, w.Make(w.Owner(), "/flow_versions", `{"flow_id":"`+fid+`","definition":`+def+`}`)
}

// Activate puts the version of a flow in force.
func (w *World) Activate(vid string) {
	w.T.Helper()
	fid, _ := w.Get(w.Owner(), "/flow_versions/"+vid)["flow_id"].(string)
	if code := w.activateOn("flows", fid, vid); code != 200 {
		w.T.Fatalf("activate the version %s: %d", vid, code)
	}
}

// FlowID is the id of the flow of the name (one of the ERP's).
func (w *World) FlowID(name string) string {
	w.T.Helper()
	for _, f := range w.Items(w.Owner(), "/flows") {
		if f["name"] == name {
			id, _ := f["id"].(string)
			return id
		}
	}
	w.T.Fatalf("no flow %s", name)
	return ""
}

// Start starts a run of the flow by hand on the record, as the owner, and answers the run's id.
func (w *World) Start(fid, record string) string {
	w.T.Helper()
	return w.Make(w.Owner(), "/flow_runs", `{"flow_id":"`+fid+`","record_id":"`+record+`"}`)
}

// Runs are the runs of a flow.
func (w *World) Runs(fid string) []map[string]any {
	return w.Items(w.Owner(), "/flow_runs?flow_id="+fid)
}

// RunOn waits for the run of the flow that the record started, and answers it.
func (w *World) RunOn(fid, record string) string {
	w.T.Helper()
	var id string
	w.Eventually("the run of "+record, func() bool {
		for _, r := range w.Runs(fid) {
			if r["record_id"] == record {
				id, _ = r["id"].(string)
				return true
			}
		}
		return false
	})
	return id
}

// Ends waits for the run to leave running and answers its status.
func (w *World) Ends(run string) string {
	w.T.Helper()
	var s string
	w.Eventually("the end of the run "+run, func() bool {
		s, _ = w.Get(w.Owner(), "/flow_runs/"+run)["status"].(string)
		return s != "running"
	})
	return s
}

// Steps are the step rows of a run by node (the latest try of each).
func (w *World) Steps(run string) map[string]map[string]any {
	w.T.Helper()
	out := map[string]map[string]any{}
	for _, s := range w.Items(w.Owner(), "/flow_steps?flow_run_id="+run) {
		n, _ := s["node"].(string)
		out[n] = s
	}
	return out
}

// Code is the refusal code a step row kept ("" for none).
func Code(step map[string]any) string {
	o, _ := step["outcome"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	c, _ := no["code"].(string)
	return c
}

// Row is the key of the row of the target's table that refused a step's call ("" for none).
func Row(step map[string]any) string {
	o, _ := step["outcome"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	r, _ := no["row"].(string)
	return r
}

// WaitStatus is the status of the one wait of the run ("" for none).
func (w *World) WaitStatus(run string) string {
	w.T.Helper()
	ws := w.Items(w.Owner(), "/flow_waits?flow_run_id="+run)
	if len(ws) != 1 {
		return ""
	}
	s, _ := ws[0]["status"].(string)
	return s
}
