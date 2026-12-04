// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// FlowVersion and FlowTask are fixtures of the resources of contrib/flow (a module of contrib/ may not import another, tests included): the fields
// the engine's rows read and the moves the meta rows judge. The module's own checks are tested in the module; the policy under test is the engine's.
type FlowVersion struct{ z0.Schema }

func (FlowVersion) Fields() []z0.Field {
	return []z0.Field{
		z0.String("definition").MaxLen(200).Optional(),
		z0.String("digest").MaxLen(64).Optional(),
		z0.Enum("status").Values("draft", "published", "active", "retired", "discarded").Default("draft").Strict().Filter(),
		z0.Enum("renewal").Values("none", "a", "b").Default("none").Strict(),
		z0.Enum("adoption").Values("none", "a", "b").Default("none").Strict(),
		z0.String("published_by").MaxLen(255).Optional(),
		z0.JSON("allow_list").Optional(),
		z0.JSON("scopes").Optional(),
		z0.JSON("adopted_from_authors").Optional(), // who wrote the content before an adopter copied it: the module's, here set by the body
		z0.Time("authority_expires_at").Optional(),
		z0.Bool("high_impact").Optional().Filter(),
	}
}

func (FlowVersion) Moves() []z0.Move {
	return []z0.Move{
		z0.MoveTo("publish", "status", "published").From("draft"),
		z0.MoveTo("activate", "status", "active").From("published", "retired").HighImpact(),
		z0.MoveTo("retire", "status", "retired").From("active"),
		z0.MoveTo("discard", "status", "discarded").From("draft"),
		z0.MoveAny("renew", "renewal"),
		z0.MoveAny("adopt", "adoption"),
	}
}

// Writers keeps everyone who wrote the version, as the module's does.
func (FlowVersion) Writers() bool { return true }

// Hook is the part of the module's the engine meets: an activation retires the version that was active through the Writer (its own write of the request, which the engine judges as the move retire).
func (FlowVersion) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Move == "activate" && req.Outer == nil {
			rows, err := z0.ReaderFrom(ctx).List("flow_version", 10, z0.Eq("status", "active"))
			if err != nil {
				return err
			}
			for _, r := range rows {
				if err := z0.WriterFrom(ctx).Patch("flow_version", str(r, "id"), map[string]any{"status": "retired"}); err != nil {
					return err
				}
			}
		}
		return nil
	}
}

type FlowTask struct{ z0.Schema }

func (FlowTask) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("status").Values("open", "resolved").Default("open").Strict().Filter(),
		z0.Enum("kind").Values("stuck", "parked", "expired").Filter(),
		z0.JSON("detail").Optional(),
		z0.String("resolved_by").MaxLen(255).Optional(),
		z0.Time("resolved_at").Optional(),
	}
}

func (FlowTask) Moves() []z0.Move {
	return []z0.Move{z0.MoveTo("resolve", "status", "resolved").From("open")}
}

var flowMoves = []string{"flow.publish", "flow.activate", "flow.retire", "flow.discard", "flow.adopt", "flow.renew", "flow.resolve"}

// fwMoves is a meta rows' list of moves: the policy's own (so the lock-out of the activation is not what is tested) and these.
func fwMoves(extra ...string) string {
	b, _ := json.Marshal(append([]string{"policy.approve", "policy.activate", "policy.acknowledge"}, extra...))
	return string(b)
}

// fwMeta is meta rows whose four classes list these moves; widens needs `need` confirmers, apart or not.
func fwMeta(need int, apart bool, moves ...string) string {
	return fwMetaBy(fwMoves(moves...), fwMoves(moves...), fwMoves(moves...), need, apart)
}

// fwMetaBy lists the moves of ordinary, narrows and widens (the meta class lists the widening's).
func fwMetaBy(ordinary, narrows, widens string, need int, apart bool) string {
	return fmt.Sprintf(`{"classes":{"ordinary":{"need":1,"apart":false,"moves":%s},"narrows":{"need":1,"apart":false,"moves":%s},"widens":{"need":%d,"apart":%t,"moves":%s},"meta":{"need":1,"apart":false,"moves":%s}}}`,
		ordinary, narrows, need, apart, widens, widens)
}

// fwWithout is the moves of flowMoves but one.
func fwWithout(move string) []string {
	var out []string
	for _, m := range flowMoves {
		if m != move {
			out = append(out, m)
		}
	}
	return out
}

// fwSeed is a document whose tables are the rows of the flow-approval example for the version and the task (the other resources of the example are
// not in the fixture's catalogue), and whose meta rows are meta.
func fwSeed(t *testing.T, meta string) string {
	t.Helper()
	_, b := exampleDoc(t, "flow-approval", "person-only")
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	var tables []any
	for _, tb := range m["tables"].([]any) {
		if r := tb.(map[string]any)["resource"]; r == "flow_version" || r == "flow_task" {
			tables = append(tables, tb)
		}
	}
	m["tables"], m["meta"] = tables, json.RawMessage(meta)
	out, _ := json.Marshal(m)
	return string(out)
}

// fwCreateOnly is a document whose table for the version lets a person create and an agent read, nothing else (no person reads, no move): the
// agent keeps the seed from being the lock-out the check finds when no one present can see a version.
func fwCreateOnly(meta string) string {
	return `{"schema":1,"tables":[{"key":"v","resource":"flow_version","hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"rows":[{"key":"c","when":{"all":[{"field":"$request.action","in":["create"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}},` +
		`{"key":"r","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"agent"}]},"then":{"effect":"allow"}}]}],"meta":` + meta + `}`
}

func verifyFlow(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Audience: []string{aud, aud + "/mcp"}}
	switch tok {
	case "ann", "bob", "cat", "dan":
	case "viaann":
		p.Actor, p.Via = "ann", "bot"
	case "dviabot": // dan, tied to the authors only through the agent
		p.Actor, p.Via = "dan", "bot"
	case "viabob":
		p.Actor, p.Via = "bob", "bot"
	case "bot":
		p.Kind = z0.KindAgent
	case "unk":
		p.Kind = z0.KindUnknown
	case "sys":
		p.Kind = z0.KindSystem
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

type fwApp struct {
	t   *testing.T
	url string
	db  *pgx.Conn
}

func newFlowApp(t *testing.T, seed string) *fwApp {
	t.Helper()
	a, err := tryFlowApp(t, seed)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	return a
}

// tryFlowApp starts the app with the seed in force and answers the refusal of the seed.
func tryFlowApp(t *testing.T, seed string) (*fwApp, error) {
	t.Helper()
	db := newPG(t)
	ddl, err := os.ReadFile("testdata/schema_flow.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(context.Background(), string(ddl)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("Z0_SCHEMA_CHECK", "warn")
	resetCatalogue()
	theEngine = newEngine(WithPopulation(func(context.Context) ([]lifecycle.Present, error) { return people() }))
	schemas, err := Schemas([]z0.Interface{FlowVersion{}, FlowTask{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	if err := Seed(seedCtx(ctx), tx, []byte(seed), "the first policy"); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := z0.New(schemas, append(theEngine.options(), z0.WithAuth(aud, verifyFlow, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)
	return &fwApp{t: t, url: ts.URL, db: db}, nil
}

// call is one request as tok; a write to a record, and a move, send the ETag the record has in the store (read there, so a principal that may
// not read the record can still be tried).
func (a *fwApp) call(tok, method, path, body string) (int, map[string]any) {
	a.t.Helper()
	var hdr []string
	if method == "PATCH" || (method == "POST" && strings.Count(path, "/") == 3) {
		id := strings.Split(path, "/")[2]
		table := "flow_versions"
		if strings.HasPrefix(path, "/flow_tasks") {
			table = "flow_tasks"
		}
		var v int64
		if err := a.db.QueryRow(context.Background(), `SELECT version FROM `+table+` WHERE id = $1`, id).Scan(&v); err != nil {
			a.t.Fatal(err)
		}
		hdr = []string{"If-Match", fmt.Sprintf(`"%d"`, v)}
	}
	code, out, _ := send(a.t, tok, method, a.url+path, body, hdr...)
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	return code, m
}

// draft has ann write a draft (high is "true", "false" or "" for NULL) and answers its path.
func (a *fwApp) draft(high string) string {
	a.t.Helper()
	body := `{"definition":"d","scopes":["a","b"]`
	if high != "" {
		body += `,"high_impact":` + high
	}
	code, m := a.call("ann", "POST", "/flow_versions", body+`}`)
	if code != 201 {
		a.t.Fatalf("draft: %d %v", code, m)
	}
	return "/flow_versions/" + m["id"].(string)
}

// at is a draft in this status (set in the store: the moves under test are the ones sent over HTTP).
func (a *fwApp) at(high, status string) string {
	a.t.Helper()
	path := a.draft(high)
	if _, err := a.db.Exec(context.Background(), `UPDATE flow_versions SET status = $2 WHERE id = $1`, strings.TrimPrefix(path, "/flow_versions/"), status); err != nil {
		a.t.Fatal(err)
	}
	return path
}

func (a *fwApp) status(path string) string {
	a.t.Helper()
	var s string
	if err := a.db.QueryRow(context.Background(), `SELECT status FROM flow_versions WHERE id = $1`, strings.TrimPrefix(path, "/flow_versions/")).Scan(&s); err != nil {
		a.t.Fatal(err)
	}
	return s
}

func (a *fwApp) move(tok, path, move, body string) int {
	a.t.Helper()
	code, _ := a.call(tok, "POST", path+"/"+move, body)
	return code
}

func (a *fwApp) task() string {
	a.t.Helper()
	var id string
	if err := a.db.QueryRow(context.Background(), `INSERT INTO flow_tasks (id, version, created_at, updated_at, status, kind) VALUES (gen_random_uuid(), 1, now(), now(), 'open', 'stuck') RETURNING id::text`).Scan(&id); err != nil {
		a.t.Fatal(err)
	}
	return "/flow_tasks/" + id
}

// The one row that decides a high-impact activation is the deny rows of the flow-approval example: an agent, a person through an agent and a request
// with no actor are refused, the same person directly is allowed; an ordinary version is activated by an agent; a version whose high_impact is
// NULL (impossible after a publish, by hand in the store) is refused to whoever the row cannot show to be a person who acts for themselves.
func TestEngineFlowHighImpactActivationNeedsAPersonWhoActsForThemselves(t *testing.T) {
	a := newFlowApp(t, fwSeed(t, fwMeta(1, false, flowMoves...)))
	for _, c := range []struct {
		high, tok string
		want      int
	}{
		{"true", "bot", 403}, {"true", "viaann", 403}, {"true", "viabob", 403}, {"true", "ann", 200},
		{"false", "bot", 200}, {"false", "viaann", 200}, {"false", "ann", 200},
		{"", "bot", 403}, {"", "viaann", 403}, {"", "ann", 200},
	} {
		path := a.at(c.high, "published")
		if got := a.move(c.tok, path, "activate", `{}`); got != c.want {
			t.Errorf("high_impact %q: %s activates: %d, want %d", c.high, c.tok, got, c.want)
		}
		if want := map[int]string{200: "active", 403: "published"}[c.want]; a.status(path) != want {
			t.Errorf("high_impact %q: %s activates: the version is %s, want %s", c.high, c.tok, a.status(path), want)
		}
	}
	// the same rows judge adopt and renew: the refused callers first (nothing changes), then the person who acts for themselves
	for _, c := range []struct{ move, body string }{{"adopt", `{"adoption":"a"}`}, {"renew", `{"renewal":"a"}`}} {
		high := a.at("true", "active")
		for _, tok := range []string{"bot", "viaann", "ann"} {
			want := map[string]int{"bot": 403, "viaann": 403, "ann": 200}[tok]
			if got := a.move(tok, high, c.move, c.body); got != want {
				t.Errorf("a high-impact version: %s makes %s: %d, want %d", tok, c.move, got, want)
			}
		}
	}
}

// The floor: a principal of kind unknown or system, and a request with no principal, publish and activate nothing, whatever the rows say.
func TestEngineFlowTheFloorRefusesUnknownSystemAndNoPrincipal(t *testing.T) {
	a := newFlowApp(t, fwSeed(t, fwMeta(1, false, flowMoves...)))
	draft, published := a.at("false", "draft"), a.at("false", "published")
	for _, tok := range []string{"unk", "sys", ""} {
		if c := a.move(tok, draft, "publish", `{}`); c != 401 && c != 403 && c != 404 { // 404: the table shows such a caller nothing
			t.Errorf("%q publishes: %d", tok, c)
		}
		if c := a.move(tok, published, "activate", `{}`); c != 401 && c != 403 && c != 404 {
			t.Errorf("%q activates: %d", tok, c)
		}
	}
	if a.status(draft) != "draft" || a.status(published) != "published" {
		t.Fatalf("a version moved: %s %s", a.status(draft), a.status(published))
	}
}

// Every decision move of the module is the meta rows': a document whose rows lack the move refuses it to a person the table lets read, and the
// same document with the move allows it.
func TestEngineFlowEveryMoveIsJudgedByTheMetaRows(t *testing.T) {
	for _, c := range []struct{ move, from, body string }{
		{"publish", "draft", `{}`}, {"activate", "published", `{}`}, {"retire", "active", `{}`}, {"discard", "draft", `{}`},
		{"renew", "active", `{"renewal":"a"}`}, {"adopt", "published", `{"adoption":"a"}`}, {"resolve", "", `{}`},
	} {
		for _, lacking := range []bool{true, false} {
			moves := flowMoves
			if lacking {
				moves = fwWithout("flow." + c.move)
				if c.move == "retire" { // a document that lets activate but not retire is flagged at the seed: see the test of the check
					moves = fwWithout("flow.activate")
					moves = slices.DeleteFunc(slices.Clone(moves), func(m string) bool { return m == "flow.retire" })
				}
			}
			a := newFlowApp(t, fwSeed(t, fwMeta(1, false, moves...)))
			path, resource := "", "flow_versions"
			if c.move == "resolve" {
				path = a.task()
			} else {
				path = a.at("false", c.from)
			}
			got := a.move("ann", path, c.move, c.body)
			if want := map[bool]int{true: 403, false: 200}[lacking]; got != want {
				t.Errorf("%s (%s) with the move lacking: %v: %d, want %d", c.move, resource, lacking, got, want)
			}
		}
	}
}

// The class of a move is what it does: publish, activate and adopt widen; retire, discard and renew narrow (a renewal keeps within what the
// version held: the module cuts its scopes, so it is judged as the narrowing it is).
func TestEngineFlowTheClassOfAMoveIsWhatItDoes(t *testing.T) {
	only := func(moves ...string) string { return fwMoves(moves...) }
	meta := fwMetaBy(only(), only("flow.retire", "flow.discard", "flow.renew"), only("flow.publish", "flow.activate", "flow.adopt"), 1, false)
	a := newFlowApp(t, fwSeed(t, meta))
	for _, c := range []struct{ move, from, body string }{
		{"publish", "draft", `{}`}, {"activate", "published", `{}`}, {"adopt", "published", `{"adoption":"a"}`},
		{"retire", "active", `{}`}, {"discard", "draft", `{}`}, {"renew", "active", `{"renewal":"a"}`},
	} {
		if got := a.move("ann", a.at("false", c.from), c.move, c.body); got != 200 {
			t.Errorf("%s: %d, want 200", c.move, got)
		}
	}
	// and the other way: rows that list retire and renew for a widening only do not let them: they are narrowings
	b := newFlowApp(t, fwSeed(t, fwMetaBy(only(), only(), only("flow.retire", "flow.renew"), 1, false)))
	for _, c := range []struct{ move, from, body string }{{"retire", "active", `{}`}, {"renew", "active", `{"renewal":"a"}`}} {
		if got := b.move("ann", b.at("false", c.from), c.move, c.body); got != 403 {
			t.Errorf("%s under rows that list it for a widening only: %d, want 403", c.move, got)
		}
	}
}

// Apart: under widens apart the writers of the version (who wrote the draft, who published it) never activate it; another person can.
func TestEngineFlowTheWriterOfAVersionCannotActivateItWhenTheRowsSayApart(t *testing.T) {
	a := newFlowApp(t, fwSeed(t, fwMeta(1, true, flowMoves...)))
	path := a.draft("false")
	if c := a.move("ann", path, "publish", `{}`); c != 200 {
		t.Fatalf("the writer publishes: %d", c)
	}
	for _, c := range []struct {
		tok  string
		want int
	}{{"ann", 403}, {"viaann", 403}, {"bob", 200}} { // in this order: the refused callers change nothing, then another person activates
		if got := a.move(c.tok, path, "activate", `{}`); got != c.want {
			t.Errorf("%s activates a version ann wrote: %d, want %d", c.tok, got, c.want)
		}
	}
}

// Need above one is refused whatever is sent, for every move of the class it is asked of: one confirmation never stands for two, and a move that
// gathers none is not let through because it is not an activation. The classes that ask one (retire, discard, renew narrow) are untouched.
func TestEngineFlowAMoveThatNeedsTwoConfirmersIsRefused(t *testing.T) {
	a := newFlowApp(t, fwSeed(t, fwMeta(2, true, flowMoves...)))
	for _, c := range []struct {
		move, from, body string
		want             int
	}{
		{"publish", "draft", `{}`, 403}, {"activate", "published", `{}`, 403}, {"adopt", "published", `{"adoption":"a"}`, 403},
		{"retire", "active", `{}`, 200}, {"discard", "draft", `{}`, 200}, {"renew", "active", `{"renewal":"a"}`, 200},
	} {
		for _, tok := range []string{"ann", "bob"} {
			path := a.at("false", c.from)
			if got := a.move(tok, path, c.move, c.body); got != c.want {
				t.Errorf("%s makes %s under need 2 on widens: %d, want %d", tok, c.move, got, c.want)
			}
			if c.want == 403 && a.status(path) != c.from {
				t.Errorf("%s made %s with one confirmation: the version is %s", tok, c.move, a.status(path))
			}
		}
	}
	one := newFlowApp(t, fwSeed(t, fwMeta(1, false, flowMoves...)))
	for _, m := range []struct{ move, from, body string }{{"publish", "draft", `{}`}, {"adopt", "published", `{"adoption":"a"}`}, {"activate", "published", `{}`}} {
		if got := one.move("ann", one.at("false", m.from), m.move, m.body); got != 200 {
			t.Errorf("%s under need 1: %d", m.move, got)
		}
	}
	// the task's class is ordinary: need 2 there refuses resolve too
	all := fwMoves(flowMoves...)
	ordinaryTwo := `{"classes":{"ordinary":{"need":2,"apart":false,"moves":` + all + `},"narrows":{"need":1,"apart":false,"moves":` + all +
		`},"widens":{"need":1,"apart":false,"moves":` + all + `},"meta":{"need":1,"apart":false,"moves":` + all + `}}}`
	two := newFlowApp(t, fwSeed(t, ordinaryTwo))
	if got := two.move("ann", two.task(), "resolve", `{}`); got != 403 {
		t.Errorf("resolve under need 2 on ordinary: %d", got)
	}
}

// Adopt takes a version over: a principal the table shows no version to cannot, a document without flow.adopt refuses it, and the deny rows hold.
func TestEngineFlowAdoptNeedsTheTableToShowTheVersionAndTheMetaRowsToNameIt(t *testing.T) {
	a := newFlowApp(t, fwCreateOnly(fwMeta(1, false, flowMoves...)))
	if c := a.move("bob", a.at("false", "published"), "adopt", `{"adoption":"a"}`); c != 403 && c != 404 {
		t.Errorf("an actor with only create rights adopts: %d", c)
	}
	b := newFlowApp(t, fwSeed(t, fwMeta(1, false, fwWithout("flow.adopt")...)))
	if c := b.move("bob", b.at("false", "published"), "adopt", `{"adoption":"a"}`); c != 403 {
		t.Errorf("a document without flow.adopt: %d", c)
	}
	c := newFlowApp(t, fwSeed(t, fwMeta(1, false, flowMoves...)))
	if got := c.move("bob", c.at("false", "published"), "adopt", `{"adoption":"a"}`); got != 200 {
		t.Errorf("a row naming flow.adopt: %d", got)
	}
}

// A task is resolved by a person who acts for themselves: the deny rows of the flow-approval example say it again where the meta rows list the move for all.
func TestEngineFlowATaskIsResolvedByAPersonWhoActsForThemselves(t *testing.T) {
	a := newFlowApp(t, fwSeed(t, fwMeta(1, false, flowMoves...)))
	for tok, want := range map[string]int{"bot": 403, "viaann": 403, "ann": 200} {
		if got := a.move(tok, a.task(), "resolve", `{}`); got != want {
			t.Errorf("%s resolves a task: %d, want %d", tok, got, want)
		}
	}
}

// The token kind run is a kind of $request.token: a row that tests it validates, and a token of that kind is not NULL.
func TestTokenKindRunIsATokenKind(t *testing.T) {
	doc := `{"schema":1,"tables":[{"key":"t","resource":"item","hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],` +
		`"rows":[{"key":"r","when":{"all":[{"field":"$request.token","eq":"run"}]},"then":{"effect":"allow"}}]}],"meta":` + metaOne + `}`
	d, err := ParseDocument([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	cat := exampleCatalogue()
	if err := d.Validate(cat); err != nil {
		t.Fatal(err)
	}
	req := z0.Request{Resource: "item", Op: z0.OpGet, Actor: "ann", Kind: z0.KindPerson}
	for kind, want := range map[string]bool{"run": true, "session": false, "other": false, "": false} {
		a, err := d.EvalWith(cat, nil, req, Credential{Held: true, Kind: kind}, map[string]any{})
		if err != nil || a.Closed != "" || a.Allow != want {
			t.Errorf("a token of kind %q: allow %v closed %q err %v, want %v", kind, a.Allow, a.Closed, err, want)
		}
	}
}

// An activation retires the version that was active through the Writer, and the engine judges that write as the move retire: under rows that list
// it the head moves; rows that list activate without it are flagged by the check, so the seed is refused.
func TestEngineFlowAnActivationRetiresThePreviousVersionUnderTheMoveRetire(t *testing.T) {
	a := newFlowApp(t, fwSeed(t, fwMeta(1, false, flowMoves...)))
	old, next := a.at("false", "active"), a.at("false", "published")
	if got := a.move("ann", next, "activate", `{}`); got != 200 || a.status(old) != "retired" || a.status(next) != "active" {
		t.Errorf("under rows that list flow.retire: %d, old %s, next %s", got, a.status(old), a.status(next))
	}
	if _, err := tryFlowApp(t, fwSeed(t, fwMeta(1, false, fwWithout("flow.retire")...))); err == nil || !strings.Contains(err.Error(), "retire") {
		t.Errorf("rows that list activate without retire were seeded: %v", err)
	}
}

// A meta document that lists flow.activate but not flow.retire refuses every activation over a head (the activation retires it as the move retire):
// the check says so, as a finding that blocks until a person acknowledges it; with both moves, or with no flow.activate at all, it says nothing.
func TestCheckRunAnActivationThatCannotRetireTheHeadIsFlagged(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{FlowVersion{}, FlowTask{}})
	if err != nil {
		t.Fatal(err)
	}
	without := func(moves []string, drop ...string) []string {
		var out []string
		for _, m := range moves {
			if !slices.Contains(drop, m) {
				out = append(out, m)
			}
		}
		return out
	}
	present, _ := people()
	for name, c := range map[string]struct {
		moves []string
		want  []string
	}{
		"every flow move":         {flowMoves, nil},
		"activate without retire": {without(flowMoves, "flow.retire"), []string{"may_lock_out"}},
		"neither":                 {without(flowMoves, "flow.retire", "flow.activate"), nil},
	} {
		d, err := ParseDocument([]byte(fwSeed(t, fwMeta(1, false, c.moves...))))
		if err != nil {
			t.Fatal(err)
		}
		got := denyLockOut(cat, d, present)
		if !reflect.DeepEqual(codesOf(got), c.want) || (len(got) == 1 && (got[0].Severity != sevBlocks || got[0].Resource != "flow_version" || got[0].Pointer != "/meta")) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Authorship follows an adoption: the copy an adopter makes lists only the adopter as its writer, so the authors of the content it was copied from
// are kept in a list of the copy, and the activation is apart from them too: the author of the content cannot activate the adopter's copy, a third
// person can, and the adopter cannot.
func TestEngineFlowAnAdoptedCopyIsActivatedApartFromTheAuthorsOfItsSource(t *testing.T) {
	a := newFlowApp(t, fwSeed(t, fwMeta(1, true, flowMoves...)))
	// bob adopted what ann (and her agent bot) wrote; the copy is bob's draft that carries the authors of the source; it is low impact, so an agent may act on it
	body := `{"definition":"d","high_impact":false,"adopted_from_authors":[{"actor":"ann"},{"actor":"cat","via":"bot"}]}`
	code, m := a.call("bob", "POST", "/flow_versions", body)
	if code != 201 {
		t.Fatalf("the copy: %d %v", code, m)
	}
	path := "/flow_versions/" + m["id"].(string)
	if c := a.move("bob", path, "publish", `{}`); c != 200 {
		t.Fatalf("the adopter publishes: %d", c)
	}
	for _, c := range []struct {
		tok  string
		want int
	}{{"ann", 403}, {"viaann", 403}, {"bob", 403}, {"viabob", 403}, {"cat", 403}, {"dviabot", 403}, {"dan", 200}} { // cat acted through bot: a writer; dan is a third person
		if got := a.move(c.tok, path, "activate", `{}`); got != c.want {
			t.Errorf("%s activates the copy: %d, want %d", c.tok, got, c.want)
		}
	}
}
