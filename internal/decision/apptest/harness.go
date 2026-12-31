// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package apptest holds the tests of the decision tables that need an assembled app (z0.New, httptest) besides the engine's names: a
// test package above the root, so that internal/decision's own tests never import it. This file is the harness its tests and the
// property tests of apptest/prop share.
package apptest

import (
	"bytes"
	"context"
	_ "embed" // the fixture's DDL, read from any package's directory
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/decision/fixture"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

var assembling sync.Mutex

// assemble is z0.New of schemas and opts, with the judge the root built for the app (nil when it failed before).
func assemble(schemas []z0.Interface, opts ...z0.Option) (*z0.App, *decision.Judge, error) {
	return assembleAround(nil, schemas, opts...)
}

// assembleAround is assemble with around (nil for none) wrapped around the rule the judge gives each resource ([decision.Judge.Around]).
func assembleAround(around func(string, model.JudgeFunc) model.JudgeFunc, schemas []z0.Interface, opts ...z0.Option) (*z0.App, *decision.Judge, error) {
	return assembleOwned("", around, schemas, opts...)
}

// assembleOwned is assembleAround with Z0_OWNER set to owners (when not empty) while z0.New reads it. Owners come from the process env alone,
// and a parallel test cannot t.Setenv: the lock that builds one app at a time also gives each its own value, and the value is put back.
func assembleOwned(owners string, around func(string, model.JudgeFunc) model.JudgeFunc, schemas []z0.Interface, opts ...z0.Option) (*z0.App, *decision.Judge, error) {
	assembling.Lock() // decision.Assembled is one hook of the package: worlds of parallel tests are built one at a time
	defer assembling.Unlock()
	if owners != "" {
		old, had := os.LookupEnv("Z0_OWNER")
		_ = os.Setenv("Z0_OWNER", owners) //testhygiene:ok owners come from the env alone; the lock above serialises every reader of it in this package
		defer func() {
			if had {
				_ = os.Setenv("Z0_OWNER", old) //testhygiene:ok restores the value read above
			} else {
				_ = os.Unsetenv("Z0_OWNER") //testhygiene:ok restores the value read above
			}
		}()
	}
	var j *decision.Judge
	decision.Assembled = func(built *decision.Judge) { j, built.Around = built, around }
	defer func() { decision.Assembled = nil }()
	app, err := z0.New(schemas, append([]z0.Option{z0.WithKeyEncryptionKey(testKEK)}, opts...)...) // an app with a Secret field starts
	return app, j, err
}

// scopesOf is z0.Scopes behind the lock of assembleOwned: it assembles a judge too, which decision.Assembled would hand to the world that is being built.
func scopesOf(schemas []z0.Interface) ([]string, error) {
	assembling.Lock()
	defer assembling.Unlock()
	return z0.Scopes(schemas)
}

// testKEK is the key encryption key of every app the harness makes.
var testKEK = []byte("0123456789abcdef0123456789abcdef")

// appOf is the app a table of schemas is checked against, with the scopes a module declares: the resources z0.New makes of schemas,
// core's three decision resources among them. The judge is built before the store is opened, and the catalogue needs no store: z0.New is
// given a pool that answers nobody (never DATABASE_URL of the test, which may be set), its "the database does not answer" is dropped, and
// an error of the options (the scopes) stops before the judge, so it comes back.
func appOf(schemas []z0.Interface) (decision.App, error) {
	return catalogueOf(schemas)
}

// catalogueOf is the app of z0.New of schemas and opts as appOf says it (opts must not give a store).
func catalogueOf(schemas []z0.Interface, opts ...z0.Option) (decision.App, error) {
	j, err := judgeOf(schemas, opts...)
	if err != nil {
		return decision.App{}, err
	}
	return j.App(), nil
}

// judgeOf is the judge z0.New builds of schemas and opts, with no store behind it (opts must not give one): a test that runs the judge's
// Start or Force over a store of its own. The one error it drops is the nobody pool's "the database does not answer".
func judgeOf(schemas []z0.Interface, opts ...z0.Option) (*decision.Judge, error) {
	nobody, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1") // lazy: no connection is made here
	if err != nil {
		return nil, err
	}
	defer nobody.Close()
	app, j, err := assemble(schemas, append([]z0.Option{z0.WithPool(nobody)}, opts...)...)
	if app != nil {
		app.Close()
	}
	if j == nil {
		return nil, errors.Join(errors.New("z0.New built no judge"), err)
	}
	if err != nil && !strings.Contains(err.Error(), "the database does not answer") { // any other error is the test's to see
		return nil, err
	}
	return j, nil
}

// pgFor is the store of an app of schemas and opts: a scratch database with the tables of its resources (the catalogue says which),
// as z0.WithPool. The test fails when no PostgreSQL answers. Give it the options the app gets, and the app the option it returns.
func pgFor(t testing.TB, schemas []z0.Interface, opts ...z0.Option) z0.Option {
	t.Helper()
	cat, err := catalogueOf(schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	rs := slices.Collect(maps.Values(cat.Resources))
	slices.SortFunc(rs, func(a, b model.Resource) int { return strings.Compare(a.Name, b.Name) })
	return z0.WithPool(testdb.NewDB(t, rs...))
}

// TableJSON is one table of the format, as a version holds it; extra is the members it adds before the rows. A pseudo atom
// {"exists": "resource.ref", "where": [...]} in a row stands for the count of the related records, an input of the table, read with gte 1.
func TableJSON(extra string, rows ...string) string {
	var inputs []string
	lifted := liftExists(strings.Join(rows, ","), &inputs)
	if len(inputs) > 0 {
		extra += `"inputs":[` + strings.Join(inputs, ",") + `],`
	}
	return fmt.Sprintf(`{"hit":"PRIORITY",%s"outputs":%s,"rows":[%s]}`, extra, outputsJSON, lifted)
}

const outputsJSON = `[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}]`

func liftExists(rows string, inputs *[]string) string {
	for {
		at := strings.Index(rows, `{"exists":"`)
		if at < 0 {
			return rows
		}
		d := json.NewDecoder(strings.NewReader(rows[at:]))
		var x struct {
			Exists string
			Where  []json.RawMessage
		}
		if err := d.Decode(&x); err != nil {
			panic(err)
		}
		rel, ref, joined := strings.Cut(x.Exists, ".")
		if joined {
			x.Where = append([]json.RawMessage{json.RawMessage(`{"field":"` + ref + `","eq":{"ref":"$record.id"}}`)}, x.Where...)
		}
		where := x.Where[0]
		if len(x.Where) > 1 {
			where, _ = json.Marshal(map[string]any{"all": x.Where})
		}
		name := fmt.Sprintf("e%d", len(*inputs))
		*inputs = append(*inputs, fmt.Sprintf(`{"name":%q,"value":{"count":{"resource":%q,"where":%s}}}`, name, rel, where))
		rows = rows[:at] + fmt.Sprintf(`{"field":"$input.%s","gte":1}`, name) + rows[at+int(d.InputOffset()):]
	}
}

// RowJSON is a row: when is the atoms it asks all of (none: every request), extra the members of then beside the effect.
func RowJSON(key, effect, when string, extra ...string) string {
	if when != "" {
		when = `"when":{"all":[` + when + `]},`
	}
	e := ""
	for _, x := range extra {
		e += "," + x
	}
	return fmt.Sprintf(`{"key":%q,%s"then":{"effect":%q%s}}`, key, when, effect, e)
}

// VisitorRowJSON is [RowJSON] marked `"anonymous": true`: an allow row that admits a visitor.
func VisitorRowJSON(key, effect, when string, extra ...string) string {
	p := fmt.Sprintf(`{"key":%q,`, key)
	return p + `"anonymous":true,` + strings.TrimPrefix(RowJSON(key, effect, when, extra...), p)
}

// RandomRow is a random row of the one table of a trial, kept apart from its JSON so a trial can write the same rows in another order.
// marked says it carries `"anonymous": true`.
type RandomRow struct {
	effect, when string
	cells        []string // the conjuncts of when
	extra        []string
	marked       bool
}

// RenderDeMorgan is Render with the all[c1, c2, ...] of every row written as not any[not all[c1], not all[c2], ...]: Kleene's De Morgan
// (Kleene's De Morgan law), so the two tables answer alike on every request, NULLs included, and one tree is not the other's text.
func RenderDeMorgan(rows []RandomRow) string {
	var rs []string
	for j, r := range rows {
		when := ""
		if len(r.cells) > 0 {
			var nots []string
			for _, c := range r.cells {
				if json.Valid([]byte(c)) { // one atom; the amount cell may be two (a range), which an all holds
					nots = append(nots, `{"not":`+c+`}`)
				} else {
					nots = append(nots, `{"not":{"all":[`+c+`]}}`)
				}
			}
			when = `"when":{"not":{"any":[` + strings.Join(nots, ",") + `]}},`
		}
		e := ""
		for _, x := range r.extra {
			e += "," + x
		}
		anon := ""
		if r.marked {
			anon = `"anonymous":true,` // an allow row that admits a visitor, as Render writes it
		}
		rs = append(rs, fmt.Sprintf(`{"key":"r%d",%s%s"then":{"effect":%q%s}}`, j, anon, when, r.effect, e))
	}
	return TableJSON("", rs...)
}

func Render(rows []RandomRow) string {
	var rs []string
	for j, r := range rows {
		row := RowJSON
		if r.marked {
			row = VisitorRowJSON
		}
		rs = append(rs, row(fmt.Sprintf("r%d", j), r.effect, r.when, r.extra...))
	}
	return TableJSON("", rs...)
}

func quote(rng *rand.Rand, xs ...string) string { return fmt.Sprintf("%q", xs[rng.IntN(len(xs))]) }

func subset(rng *rand.Rand, most int, xs ...string) string {
	var out []string
	for _, i := range rng.Perm(len(xs))[:1+rng.IntN(min(most, len(xs)))] {
		out = append(out, fmt.Sprintf("%q", xs[i]))
	}
	return "[" + strings.Join(out, ",") + "]"
}

var drawnPeople = []string{"ann", "bob", "cat"}

// cell draws a cell of a column of the fixture's tables; a draw may make an invalid document (an empty complement): the trial is skipped.
func cell(rng *rand.Rand, col string) string {
	switch col {
	case "action":
		if rng.IntN(10) < 7 {
			return fmt.Sprintf(`{"field":"$request.action","in":%s}`, subset(rng, 2, "list", "get"))
		}
		acts := []string{"list", "get", "create", "update", "patch", "delete"}
		switch rng.IntN(3) {
		case 0:
			return fmt.Sprintf(`{"field":"$request.action","eq":%s}`, quote(rng, acts...))
		case 1:
			return fmt.Sprintf(`{"field":"$request.action","ne":%s}`, quote(rng, acts...))
		}
		return fmt.Sprintf(`{"field":"$request.action","not_in":%s}`, subset(rng, 3, acts...))
	case "kind":
		kinds := []string{"person", "agent", "service", "unknown"}
		switch rng.IntN(3) {
		case 0:
			return fmt.Sprintf(`{"field":"$request.kind","eq":%s}`, quote(rng, kinds...))
		case 1:
			return fmt.Sprintf(`{"field":"$request.kind","ne":%s}`, quote(rng, kinds...))
		}
		return fmt.Sprintf(`{"field":"$request.kind","in":%s}`, subset(rng, 3, kinds...))
	case "anon":
		return fmt.Sprintf(`{"field":"$request.anonymous","eq":%v}`, rng.IntN(2) == 0)
	case "actor":
		return fmt.Sprintf(`{"field":"$actor.id","eq":%s}`, quote(rng, "ann", "bob", "cat", "bot"))
	case "writers":
		return `{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}}`
	case "status":
		vals := []string{"new", "open", "closed"}
		switch rng.IntN(4) {
		case 0:
			return fmt.Sprintf(`{"field":"status","eq":%s}`, quote(rng, vals...))
		case 1:
			return fmt.Sprintf(`{"field":"status","ne":%s}`, quote(rng, vals...))
		case 2:
			return fmt.Sprintf(`{"field":"status","in":%s}`, subset(rng, 3, vals...))
		}
		return fmt.Sprintf(`{"field":"status","not_in":%s}`, subset(rng, 2, vals...))
	case "amount":
		n := rng.IntN(9) + 1
		switch rng.IntN(6) {
		case 0:
			return fmt.Sprintf(`{"field":"amount","eq":%d}`, n)
		case 1:
			return fmt.Sprintf(`{"field":"amount","lt":%d}`, n)
		case 2:
			return fmt.Sprintf(`{"field":"amount","lte":%d}`, n)
		case 3:
			return fmt.Sprintf(`{"field":"amount","gt":%d}`, n)
		case 4:
			return fmt.Sprintf(`{"field":"amount","gte":%d}`, n)
		}
		return fmt.Sprintf(`{"field":"amount","gte":%d},{"field":"amount","lte":%d}`, n, n+rng.IntN(5))
	case "flag":
		return fmt.Sprintf(`{"field":"flag",%q:%v}`, []string{"eq", "ne"}[rng.IntN(2)], rng.IntN(2) == 0)
	case "owner":
		if rng.IntN(2) == 0 {
			return `{"field":"owner","eq":{"ref":"$actor.id"}}`
		}
		return fmt.Sprintf(`{"field":"owner","eq":%s}`, quote(rng, drawnPeople...))
	}
	switch rng.IntN(3) { // by: created_by
	case 0:
		return `{"field":"created_by","eq":{"ref":"$actor.id"}}`
	case 1:
		return fmt.Sprintf(`{"field":"created_by","eq":%s}`, quote(rng, drawnPeople...))
	}
	return fmt.Sprintf(`{"field":"created_by","in":%s}`, subset(rng, 3, "ann", "bob", "cat", "bot"))
}

// RandomTable draws the 1 to 12 rows of one table (a resource has one).
func RandomTable(rng *rand.Rand) []RandomRow {
	cols := []string{"action", "action", "action", "kind", "anon", "actor", "status", "status", "amount", "flag", "owner", "by", "by", "writers"}
	var rows []RandomRow
	for range 1 + rng.IntN(12) {
		r := RandomRow{effect: "deny"}
		if rng.IntN(100) < 55 {
			r.effect = "allow"
		}
		var when, drawn []string
		want := rng.IntN(4)
		for _, i := range rng.Perm(len(cols)) { // a column once
			if len(when) == want {
				break
			}
			if c := cols[i]; !slices.Contains(drawn, c) {
				drawn = append(drawn, c)
				when = append(when, cell(rng, c))
			}
		}
		if slices.Contains(drawn, "writers") { // the writers cell is for writes
			when = slices.DeleteFunc(when, func(w string) bool { return strings.HasPrefix(w, `{"field":"$request.action"`) })
			when = append(when, fmt.Sprintf(`{"field":"$request.action","in":%s}`, subset(rng, 3, "patch", "delete", "submit", "update")))
		}
		r.when, r.cells = strings.Join(when, ","), when
		switch n := rng.IntN(100); {
		case n < 32 && r.effect == "allow":
			r.extra = []string{fmt.Sprintf(`"fields":[%q]`, []string{"label", "stage", "amount"}[rng.IntN(3)])}
		}
		r.marked = r.effect == "allow" && rng.IntN(2) == 0 // drawn apart from the anon cell
		rows = append(rows, r)
	}
	return rows
}

func RandomRecords(rng *rand.Rand, n int) (creators, bodies []string) {
	for i := range n {
		b := map[string]any{"label": fmt.Sprintf("r%d", i)}
		if rng.IntN(5) > 0 { // one in five is NULL
			b["status"] = []string{"new", "open", "closed"}[rng.IntN(3)]
		}
		if rng.IntN(5) > 0 {
			b["amount"] = rng.IntN(12)
		}
		if rng.IntN(5) > 0 {
			b["flag"] = rng.IntN(2) == 0
		}
		if rng.IntN(5) > 0 {
			b["owner"] = drawnPeople[rng.IntN(3)]
		}
		j, _ := json.Marshal(b)
		bodies = append(bodies, string(j))
		creators = append(creators, []string{"ann", "bob", "cat", "bot"}[rng.IntN(4)])
	}
	return
}

const itemAud = "https://items.test"

// itemVerify: ann, bob and cat are persons, bot an agent, svc a service; every one holds the scopes of items.
func itemVerify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Scopes: []string{"items:read", "items:list", "items:create", "items:update", "items:patch", "items:delete", "items:submit"}, Audience: []string{itemAud}}
	switch tok {
	case worldOwner:
		p.Scopes = append(p.Scopes, ownerScopes...)
	case "bob", "cat":
	case "bot":
		p.Kind = z0.KindAgent
	case "svc":
		p.Kind = z0.KindService
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

// World is an app of the fixture resource over one store, with the records the test seeded.
type World struct {
	T    *testing.T
	url  string
	Cat  decision.App
	Recs []map[string]any // the records as the store holds them (Record form)

	decisions map[string]string // the id of the decision of each resource a table was put for
	spies     *Spies
}

// Spies wrap the rule the judge gives a resource: a test asks the reference evaluator inside the transaction of each request, beside the
// compiled table (the judge's own rule, which the spy calls and answers with).
type Spies struct{ m sync.Map } // resource -> func(next model.JudgeFunc) model.JudgeFunc

// Around is the [decision.Judge.Around] of an app whose resources the spies wrap.
func (s *Spies) Around(resource string, rule model.JudgeFunc) model.JudgeFunc {
	return func(ctx context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
		if w, ok := s.m.Load(resource); ok {
			return w.(func(model.JudgeFunc) model.JudgeFunc)(rule)(ctx, rd, req)
		}
		return rule(ctx, rd, req)
	}
}

// Spy has wrap asked beside the rule of res from now on (nil: no more); wrap gets the judge's rule and returns the one that answers.
func (w *World) Spy(res string, wrap func(next model.JudgeFunc) model.JudgeFunc) {
	if wrap == nil {
		w.spies.m.Delete(res)
		return
	}
	w.spies.m.Store(res, wrap)
}

// serve is z0.New of schemas and opts served by httptest, with the spies of the world it returns; the catalogue is the app's.
func serve(t *testing.T, schemas []z0.Interface, opts ...z0.Option) *World {
	t.Helper()
	w := &World{T: t, spies: &Spies{}}
	app, _, err := assembleOwned(worldOwner, w.spies.Around, schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	if w.Cat, err = appOf(schemas); err != nil {
		t.Fatal(err)
	}
	w.url = ts.URL
	return w
}

// worldOwner owns the tables of a world: the token "ann" holds the scopes of the decision resources besides those of items.
const worldOwner = "ann"

// ownerScopes are the scopes the owner of a world's tables holds to put one in force: read the decision, create a version, activate it (the
// action of the decision, which moves its pointer).
var ownerScopes = []string{"decisions:read", "decisions:list", "decisions:update", "decisions:patch", "decisions:activate", "decisions:evaluate", "decision_versions:read", "decision_versions:list", "decision_versions:create"}

// seedAllow is the option that has every request of the resources res allowed when a world starts, and a decision for each, which Put finds.
func seedAllow(res ...string) z0.Option {
	var ts []map[string]any
	for _, r := range res {
		ts = append(ts, map[string]any{"name": "allow-" + r, "resource": r, "table": json.RawMessage(allowAllTable)})
	}
	b, _ := json.Marshal(ts)
	return platformtest.Fixture(b)
}

// NewWorld makes the app over PostgreSQL (the test fails when none answers).
func NewWorld(t *testing.T) *World { return newWorldWith(t, itemVerify) }

// newWorldWith is newWorld with a verifier of its own (the principals a test draws).
func newWorldWith(t *testing.T, verify z0.Verifier) *World {
	t.Helper()
	itemDB(t) // the app opens the pool itself, from DATABASE_URL: the default path
	return serve(t, []z0.Interface{fixture.Item{}}, worldOptions(verify)...)
}

func worldOptions(verify z0.Verifier) []z0.Option {
	return []z0.Option{z0.WithAuth(itemAud, verify, "https://idp.test"), z0.WithAnonymous(), seedAllow("item")}
}

// NewPooledWorld is NewWorld for a test that runs in parallel: the world has a database and a pool of its own (z0.WithPool), and sets no
// environment variable (t.Setenv forbids t.Parallel). The default way of opening the pool stays under the tests of NewWorld.
func NewPooledWorld(t *testing.T) *World { t.Helper(); return newPooledWorld(t, itemVerify) }

// NewPooledWorldMCP is NewPooledWorld whose tokens are accepted on /mcp too (its audience beside the API's): a test that sends one write by
// REST, MCP tools/call and /batch.
func NewPooledWorldMCP(t *testing.T) *World {
	t.Helper()
	return newPooledWorld(t, func(ctx context.Context, tok string) (z0.Principal, error) {
		p, err := itemVerify(ctx, tok)
		p.Audience = append(p.Audience, itemAud+"/mcp")
		return p, err
	})
}

func newPooledWorld(t *testing.T, verify z0.Verifier) *World {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(newItemDB(t, fixtureSQL))
	if err != nil {
		t.Fatal(err)
	}
	// not the default of max(4, NumCPU): the connections of the parallel worlds do not grow with the machine
	cfg.MaxConns = 4
	cfg.ConnConfig.BuildContextWatcherHandler = func(c *pgconn.PgConn) ctxwatch.Handler { // as the pool of z0 itself (internal/postgres.Config, a leaf)
		return &pgconn.CancelRequestContextWatcherHandler{Conn: c, DeadlineDelay: time.Second}
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // after the app closes, which leaves the pool open
	return serve(t, []z0.Interface{fixture.Item{}}, append(worldOptions(verify), z0.WithPool(pool))...)
}

//go:embed testdata/fixture.sql
var fixtureSQL string

// itemDB makes a database of its own with the table of the fixture and points DATABASE_URL at it.
func itemDB(t *testing.T) { t.Helper(); itemDBOf(t, fixtureSQL) }

// itemDBWith is itemDB with the DDL of another set of tables.
func itemDBWith(t *testing.T, ddlFile string) {
	t.Helper()
	ddl, err := os.ReadFile(ddlFile) // #nosec G304 -- a DDL file the calling test names, never user input
	if err != nil {
		t.Fatal(err)
	}
	itemDBOf(t, string(ddl))
}

// itemDBOf is itemDB with the DDL ddl.
func itemDBOf(t *testing.T, ddl string) {
	t.Helper()
	u := newItemDB(t, ddl)
	t.Setenv("DATABASE_URL", u)
}

// newItemDB lends a database of pgtest's pool with the DDL ddl (pgtest.FromDDL), reset when the test ends, and returns its URL.
func newItemDB(t *testing.T, ddl string) string { t.Helper(); return pgtest.FromDDL(t, ddl) }

func (w *World) Call(tok, method, path, body string, hdr ...string) (int, []byte) {
	w.T.Helper()
	code, out, _ := w.Do(tok, method, path, body, hdr...)
	return code, out
}

// Setup is Call for a write that prepares a test, or whose judgment the test compares: a write that loses its retries (409 contention, 503
// timeout) rolled back whole and was not judged, so it is sent again. A request has two seconds of retries (postgres.RetryBudget); a world has one client, and on
// the one PostgreSQL of a parallel gate its write can still be refused for longer (six sends in a row were lost once), so it is
// sent again for a minute, not a count of tries.
func (w *World) Setup(tok, method, path, body string, hdr ...string) (int, []byte) {
	w.T.Helper()
	code, out := w.Call(tok, method, path, body, hdr...)
	for end := time.Now().Add(time.Minute); LostRetries(code, out) && time.Now().Before(end); {
		code, out = w.Call(tok, method, path, body, hdr...)
	}
	return code, out
}

// LostRetries is the answer of a write that rolled back whole: 503 "timeout" or 409 "contention". A 503 "outcome_unknown" (the COMMIT was
// lost: the write may have happened) or any other answer is not, and is never sent again.
func LostRetries(status int, out []byte) bool {
	var p struct{ Code string }
	_ = json.Unmarshal(out, &p)
	return status == 503 && p.Code == "timeout" || status == 409 && p.Code == "contention"
}

// Do is Call with the headers of the answer too.
func (w *World) Do(tok, method, path, body string, hdr ...string) (int, []byte, http.Header) {
	w.T.Helper()
	r, _ := http.NewRequest(method, w.url+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		w.T.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return resp.StatusCode, b.Bytes(), resp.Header
}

// Seed stores the records (creators[i] is the token that makes bodies[i]) with every request allowed, then reads them back as the store
// holds them.
func (w *World) Seed(creators []string, bodies []string) {
	w.T.Helper()
	w.Put("item", allowAllTable)
	for i, b := range bodies {
		if code, out := w.Setup(creators[i], "POST", "/items", b); code != 201 {
			w.T.Fatalf("seed %s: %d %s", b, code, out)
		}
	}
	w.Recs = w.fetch("ann")
	if len(w.Recs) != len(bodies) {
		w.T.Fatalf("seeded %d, read back %d", len(bodies), len(w.Recs))
	}
}

// fetch lists every record the caller may see, as maps in the Record form (numbers are json.Number).
func (w *World) fetch(tok string) []map[string]any {
	w.T.Helper()
	code, out := w.Call(tok, "GET", "/items?limit=200", "")
	if code != 200 {
		w.T.Fatalf("list as %q: %d %s", tok, code, out)
	}
	var page struct {
		Items []map[string]any `json:"items"`
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	if err := dec.Decode(&page); err != nil {
		w.T.Fatalf("list body: %v %s", err, out)
	}
	return page.Items
}

// Install puts the table of the fixture resource in force the way an owner does: a new version of its decision, activated,
// through the app's own API. It returns the plan the table compiles to against the catalogue; a table the catalogue closes is put in force
// as the one row that denies every request, which is what a closed plan answers.
func (w *World) Install(doc string) *decision.Plan { return w.installIn(w.Cat, doc) }

// closedTable denies every request.
var closedTable = TableJSON("", RowJSON("closed", "deny", `{"field":"$request.action","ne":null}`))

// allowAllTable allows every request.
var allowAllTable = TableJSON("", RowJSON("all", "allow", `{"field":"$request.action","ne":null}`))

// installIn is Install against another catalogue than the running one (a release that changed or lost a field).
func (w *World) installIn(cat decision.App, doc string) *decision.Plan {
	w.T.Helper()
	c := decision.PlanOf(cat, "item", []byte(doc))
	if c.Closed != "" {
		doc = closedTable
	}
	w.Put("item", doc)
	return c
}

// Put makes the table doc of res the one in force: a version of the decision of res, activated, called as ann (the owner of the world's
// tables). A refusal of the save fails the test.
func (w *World) Put(res, doc string) {
	w.T.Helper()
	call := func(method, path, body, match string) map[string]any {
		w.T.Helper()
		hdr := []string{}
		if match != "" {
			hdr = append(hdr, "If-Match", match)
		}
		code, out := w.Setup("ann", method, path, body, hdr...)
		if code/100 != 2 {
			w.T.Fatalf("put %s: %s %s: %d %s\n%s", res, method, path, code, out, doc)
		}
		var m map[string]any
		_ = json.Unmarshal(out, &m)
		return m
	}
	if w.decisions == nil {
		w.decisions = map[string]string{}
	}
	id, ok := w.decisions[res]
	if !ok {
		items, _ := call("GET", "/decisions?resource="+res, "", "")["items"].([]any)
		if len(items) != 1 {
			w.T.Fatalf("the decision of %s: %v", res, items)
		}
		id, _ = items[0].(map[string]any)["id"].(string)
		w.decisions[res] = id
	}
	v, _ := call("POST", "/decision_versions", `{"decision_id":"`+id+`","table":`+doc+`}`, "")["id"].(string)
	_, _, h := w.Do("ann", "GET", "/decisions/"+id, "")
	call("POST", "/decisions/"+id+"/activate", `{"active_version_id":"`+v+`"}`, h.Get("ETag"))
}

// Checked is the table raw of res as the save check reads it; a fault fails the test.
func Checked(t *testing.T, cat decision.App, res, raw string) decision.Table {
	t.Helper()
	d, err := decision.CheckDecisionTable(cat, res, []byte(raw))
	if err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	return d.Table
}

// CheckOnly is the fault of the save check of the table raw of res, nil for none.
func CheckOnly(cat decision.App, res, raw string) error {
	_, err := decision.CheckDecisionTable(cat, res, []byte(raw))
	return err
}

// HealthOf is the health line of a plan: none when it is open.
func HealthOf(p *decision.Plan) []string {
	if p.Closed == "" {
		return nil
	}
	return []string{"closed: " + p.Closed}
}

// ListIDs are the ids a caller lists, all of them (a page with a next link fails the test); a refused list (403, or 401 for a visitor) is none.
func (w *World) ListIDs(tok string) []string {
	w.T.Helper()
	code, out, hdr := w.Do(tok, "GET", "/items?limit=200", "")
	if code == 403 || code == 401 && tok == "" {
		return nil
	}
	if code != 200 {
		w.T.Fatalf("list as %q: %d %s", tok, code, out)
	}
	if strings.Contains(hdr.Get("Link"), `rel="next"`) {
		w.T.Fatalf("list as %q: more than one page of 200 records, the ids below are not all of them", tok)
	}
	var page struct {
		Items []struct{ ID string } `json:"items"`
	}
	if err := json.Unmarshal(out, &page); err != nil {
		w.T.Fatal(err)
	}
	var ids []string
	for _, it := range page.Items {
		ids = append(ids, it.ID)
	}
	slices.Sort(ids)
	return ids
}

// visible is the labels of the records a caller lists, sorted; a refused list is ["403"].
func (w *World) visible(tok string) []string {
	w.T.Helper()
	code, out := w.Call(tok, "GET", "/items?limit=200", "")
	if code == 403 || code == 401 && tok == "" { // a visitor refused is told to log in
		return []string{"403"}
	}
	if code != 200 {
		w.T.Fatalf("list as %q: %d %s", tok, code, out)
	}
	var page struct {
		Items []struct{ ID, Label string } `json:"items"`
	}
	if err := json.Unmarshal(out, &page); err != nil {
		w.T.Fatal(err)
	}
	ls := []string{}
	for _, it := range page.Items {
		// a list shows the fields a get would (the field mask): a table that allows a list alone lists the records and no field of them, so
		// the record is named by the label the store holds
		if i := slices.IndexFunc(w.Recs, func(r map[string]any) bool { return r["id"] == it.ID }); it.Label == "" && i >= 0 {
			it.Label, _ = w.Recs[i]["label"].(string)
		}
		ls = append(ls, it.Label)
	}
	slices.Sort(ls)
	return ls
}

// stamp gives a request that has no instant the one of the test's clock. A request reaches the engine with its instant (the handler takes
// it once) and the engine refuses a zero one, so a test that builds a request by hand takes it here, at one place, and no test is judged
// by a hidden wall clock.
func stamp(req model.Request) model.Request {
	if req.At.IsZero() {
		req.At = time.Now()
	}
	return req
}

// onTable and onPlan are a table and a plan whose calls stamp the request first.
func onTable(d decision.Table) stampedTable { return stampedTable{d} }

func onPlan(p *decision.Plan) stampedPlan { return stampedPlan{p} }

type stampedTable struct{ d decision.Table }

type stampedPlan struct{ p *decision.Plan }

func (s stampedTable) Eval(cat decision.App, rd model.Reader, req model.Request, cr decision.Credential, rec map[string]any) (Verdict, error) {
	return Eval(s.d, cat, rd, stamp(req), cr, rec)
}

func (s stampedPlan) Scope(req model.Request, cr decision.Credential) (model.Cond, bool, bool, decision.Trace, error) {
	return s.p.Scope(stamp(req), cr)
}

func (s stampedPlan) Mask(req model.Request, cr decision.Credential) (map[string]model.Cond, error) {
	return s.p.Mask(stamp(req), cr)
}

func (s stampedPlan) Decide(req model.Request, cr decision.Credential) (decision.Answer, decision.Trace, error) {
	return s.p.Decide(stamp(req), cr)
}

func itemCatalogue(t testing.TB) decision.App {
	t.Helper()
	cat, err := appOf([]z0.Interface{fixture.Item{}})
	if err != nil {
		t.Fatal(err)
	}
	return cat
}
