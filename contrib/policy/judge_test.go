// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0"
)

// ruledApp is an app of the decision tables under the real judge. While open is set every request is let through: the only way to put the first
// tables in force until the seed.
type ruledApp struct {
	decisionsAPI
	j    *judge
	open *atomic.Bool
}

func newJudged(t *testing.T) ruledApp { t.Helper(); return newJudgedBy(t, verify) }

func newJudgedBy(t *testing.T, tokens func(context.Context, string) (z0.Principal, error)) ruledApp {
	t.Helper()
	resetCatalogue()
	schemas, _, err := Decisions([]z0.Interface{Refund{}, RefundApproval{}})
	if err != nil {
		t.Fatal(err)
	}
	j, open := newJudge(schemas), &atomic.Bool{}
	app, err := z0.New(schemas, z0.InMemory(), z0.WithAuth(aud, tokens, "https://idp.test"), z0.WithMiddleware(j.routes), z0.WithRules(func(resource string) z0.Rule {
		rule := j.rules(resource)
		return func(ctx context.Context, rd z0.Reader, req z0.Request) (z0.Decision, error) {
			if open.Load() {
				return z0.Allow(), nil
			}
			return rule(ctx, rd, req)
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	t.Cleanup(resetCatalogue)
	return ruledApp{decisionsAPI{t, ts.URL}, j, open}
}

func row(key, effect, when string) string {
	return `{"key":"` + key + `","when":` + when + `,"then":{"effect":"` + effect + `"}}`
}

func actionIn(actions string) string { return `{"field":"$request.action","in":[` + actions + `]}` }

// The actions of every resource, and those of a version, which has moves besides.
const (
	crud           = `"get","list","create","update","patch","delete","restore"`
	versionActions = crud + `,"discard","activate"`
)

// draft creates a version of the table and returns its path.
func (a ruledApp) draft(decision, reason, table string) string {
	a.t.Helper()
	return "/decision_versions/" + a.want(201, "POST", "/decision_versions",
		`{"decision_id":"`+decision+`","reason":"`+reason+`","table":`+table+`}`)["id"].(string)
}

// inForce is the id of the version the decision names, read past the tables.
func (a ruledApp) inForce(decision string) string {
	a.t.Helper()
	was := a.open.Swap(true)
	defer a.open.Store(was)
	id, _ := a.want(200, "GET", "/decisions/"+decision, "")["active_version_id"].(string)
	return "/decision_versions/" + id
}

func (a ruledApp) status(version string) string {
	a.t.Helper()
	was := a.open.Swap(true)
	defer a.open.Store(was)
	s, _ := a.want(200, "GET", version, "")["status"].(string)
	return s
}

// govern puts in force a table for each of the three resources of the engine: those of decisions and approvals let everything, that of
// versions is versions. It returns the decision of versions.
func (a ruledApp) govern(versions string) string {
	a.t.Helper()
	a.open.Store(true)
	defer a.open.Store(false)
	all := permTable("", row("all", "allow", actionIn(crud)))
	for _, r := range []string{"decision", "decision_approval"} {
		a.want(200, "POST", a.draft(a.decision(r+"-access", r), "seed", all)+"/activate", "")
	}
	d := a.decision("tables-access", "decision_version")
	a.want(200, "POST", a.draft(d, "seed", versions)+"/activate", "")
	return d
}

// blessedOnly lets everything but an activation, which it lets for a version whose reason is "blessed".
var blessedOnly = permTable("", row("editors", "allow", actionIn(`"get","list","create","update","patch","delete","discard"`))+","+
	row("blessed", "allow", `{"all":[`+actionIn(`"activate"`)+`,{"field":"reason","eq":"blessed"}]}`)+","+
	row("never-the-cursed", "deny", `{"all":[`+actionIn(`"activate"`)+`,{"field":"reason","eq":"cursed"}]}`))

// activate_judged_by_active: an activation is judged by the table in force before it, never by the candidate.
func TestActivateJudgedByActive(t *testing.T) {
	a := newJudged(t)
	tables := a.govern(blessedOnly)
	seed := a.inForce(tables)

	// a draft of the table of versions that allows everything cannot activate itself
	allowAll := a.draft(tables, "mine", permTable("", row("all", "allow", actionIn(versionActions))))
	a.want(403, "POST", allowAll+"/activate", "", `"decision":"tables-access"`, `"row":"default"`, `"code":"forbidden"`)
	a.want(403, "PATCH", allowAll, `{"status":"active"}`, `"decision":"tables-access"`) // the raw patch is the same move
	cursed := a.draft(tables, "cursed", permTable("", row("all", "allow", actionIn(versionActions))))
	a.want(403, "POST", cursed+"/activate", "", `"row":"never-the-cursed"`)
	if got := a.inForce(tables); got != seed || a.status(allowAll) != StatusDraft {
		t.Fatalf("a refused activation changed what is in force: %s", got)
	}

	// the table of another resource is judged by it too, and then rules that resource
	refunds := a.decision("refunds-access", "refund")
	a.want(403, "GET", "/refunds", "") // a decision with no version in force is no table
	first := a.draft(refunds, "plain", permTable("", row("small", "allow", `{"all":[`+actionIn(`"create","get","list"`)+`,{"field":"amount","lte":100}]}`)))
	a.want(403, "POST", first+"/activate", "")
	a.want(200, "PATCH", first, `{"reason":"blessed"}`)
	a.want(200, "POST", first+"/activate", "", `"status":"active"`)
	if a.inForce(refunds) != first {
		t.Fatal("the decision does not name the version activated")
	}
	a.want(201, "POST", "/refunds", `{"amount":5}`)
	a.want(403, "POST", "/refunds", `{"amount":500}`)

	// the next one replaces it: the old one is retired, and may be activated again
	second := a.draft(refunds, "blessed", permTable("", row("none", "allow", actionIn(`"list"`))))
	a.want(200, "POST", second+"/activate", "")
	if a.inForce(refunds) != second || a.status(first) != StatusRetired {
		t.Fatalf("in force %s, the old one %s", a.inForce(refunds), a.status(first))
	}
	a.want(403, "POST", "/refunds", `{"amount":5}`, `"decision":"refunds-access"`, `"row":"default"`)
	a.want(200, "POST", first+"/activate", "")
	a.want(201, "POST", "/refunds", `{"amount":5}`)
	if a.status(second) != StatusRetired {
		t.Fatal("not retired")
	}

	// the steps of an activation are not a client's: neither the pointer nor the retirement
	a.want(422, "PATCH", "/decisions/"+refunds, `{"active_version_id":"`+strings.TrimPrefix(second, "/decision_versions/")+`"}`, "active_version_id")
	a.want(422, "POST", first+"/retire", "", "never by itself")

	// a new table of versions is judged by the current one, and rules the next activation only after it is in force
	next := a.draft(tables, "blessed", permTable("", row("editors", "allow", actionIn(`"get","list","create","patch"`))))
	a.want(200, "POST", next+"/activate", "")
	if a.inForce(tables) != next || a.status(seed) != StatusRetired {
		t.Fatal("the table of versions was not replaced")
	}
	a.want(403, "POST", a.draft(refunds, "blessed", permTable("", anyRow))+"/activate", "")
}

// A refusal of a write of a stored record names the row that refused, and one that cannot be judged says so.
func TestRefusedRowOfAStoredRecord(t *testing.T) {
	a := newJudged(t)
	tables := a.govern(permTable("", row("all", "allow", actionIn(versionActions))+","+
		row("frozen", "deny", `{"all":[`+actionIn(`"activate","create","patch","restore"`)+`,{"field":"reason","eq":"frozen"}]}`)))
	d := a.decision("level", "")
	a.open.Store(true)
	frozen := a.draft(d, "frozen", levelTable)
	a.open.Store(false)
	logged := captureLog(t)
	a.want(403, "PATCH", frozen, `{"reason":"thawed"}`, `"row":"frozen"`, `"code":"forbidden"`)
	if v := strings.TrimPrefix(a.inForce(tables), "/decision_versions/"); !strings.Contains(logged.String(), `version_id=`+v) && !strings.Contains(logged.String(), `"version_id":"`+v+`"`) {
		t.Errorf("the log names no version %s: %s", v, logged)
	}
	// refused by core against the scope, and the row is named all the same: a create, a new record, a restore
	a.want(403, "POST", "/decision_versions", `{"decision_id":"`+d+`","reason":"frozen","table":`+levelTable+`}`, `"row":"frozen"`, `"decision":"tables-access"`)
	a.want(403, "PATCH", a.draft(d, "warm", levelTable), `{"reason":"frozen"}`, `"row":"frozen"`)
	a.want(204, "DELETE", frozen, "")
	if code, body, _ := send(t, "ann", "POST", a.url+frozen+"/restore", "", "If-Match", `"2"`); code != 403 || !strings.Contains(body, `"row":"frozen"`) {
		t.Fatalf("a refused restore: %d %s", code, body)
	}
	a.want(403, "POST", "/decision_versions", versionOf(d, levelTable), `"row":"frozen"`, `"code":"undetermined"`)
	a.open.Store(true)
	none := "/decision_versions/" + a.want(201, "POST", "/decision_versions", versionOf(d, levelTable))["id"].(string)
	a.open.Store(false)
	a.want(403, "PATCH", none, `{"reason":"x"}`, `"row":"frozen"`, `"code":"undetermined"`) // the reason is NULL: the deny row cannot be judged
}

// no table, no operation: reads too, and whatever the Go Policy of a resource says.
func TestNoTableClosed(t *testing.T) {
	resetCatalogue()
	t.Cleanup(resetCatalogue)
	schemas, opts, err := Decisions([]z0.Interface{Refund{}, RefundApproval{}, openToAll{}})
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, append(opts, z0.InMemory(), z0.WithAuth(aud, verify, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	a := decisionsAPI{t, ts.URL}
	for r, body := range map[string]string{"/refunds": `{"amount":1}`, "/open_to_alls": `{}`, "/decisions": `{"name":"x"}`} {
		a.want(403, "GET", r, "")
		a.want(403, "POST", r, body)
	}
	a.want(403, "GET", "/decision_versions", "")
	a.want(403, "GET", "/decision_approvals", "")
}

type openToAll struct{ z0.Schema }

func (openToAll) Fields() []z0.Field { return []z0.Field{z0.String("note").Optional()} }

func (openToAll) Policy() z0.Rule {
	return func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }
}

// deploy takes a field out of the running catalogue, as a deploy that drops it would, and forgets what was compiled.
func (a ruledApp) deploy(resource, field string) {
	runningMu.Lock()
	defer runningMu.Unlock()
	fields := map[string]Field{}
	for name, f := range running[resource].Fields {
		if name != field {
			fields[name] = f
		}
	}
	r := running[resource]
	r.Fields = fields
	running[resource] = r
	a.j.mu.Lock()
	a.j.seen = nil
	a.j.mu.Unlock()
}

func captureLog(t *testing.T) *bytes.Buffer {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &logs
}

// stale_reference_closes: a table that names what the catalogue no longer has is not activated, and one in force closes its resource.
func TestStaleReferenceCloses(t *testing.T) {
	a := newJudged(t)
	a.govern(permTable("", row("all", "allow", actionIn(versionActions))))
	refunds := a.decision("refunds-access", "refund")
	table := permTable("", row("all", "allow", actionIn(crud))+","+row("large", "deny", `{"field":"amount","gt":100}`))
	inForce, waiting := a.draft(refunds, "one", table), a.draft(refunds, "two", table)
	a.want(200, "POST", inForce+"/activate", "")
	a.want(201, "POST", "/refunds", `{"amount":5}`)

	a.deploy("refund", "amount")
	logs := captureLog(t)
	// a dropped field never reads as NULL, which would lift the deny: the resource is closed
	a.want(403, "GET", "/refunds", "")
	a.want(403, "POST", "/refunds", `{"amount":500}`)
	if n := strings.Count(logs.String(), "closed, no rule: refund"); n != 1 {
		t.Fatalf("%d lines, want one: %s", n, logs)
	}
	a.want(422, "POST", waiting+"/activate", "", "amount")
	if a.inForce(refunds) != inForce || a.status(waiting) != StatusDraft {
		t.Fatal("a stale version was activated")
	}
}

// stale_reference_closes at start: a version in force the catalogue no longer reads is said before the first request, and closes.
func TestStaleReferenceClosesAtStart(t *testing.T) {
	db := emptyPG(t, "testdata/schema_decisions.sql")
	const id, v = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	table := permTable("", row("all", "allow", actionIn(versionActions))+","+row("old", "deny", `{"field":"dropped","ne":null}`))
	ctx := context.Background()
	if _, err := db.Exec(ctx, `INSERT INTO decisions (id, version, created_at, updated_at, name, resource, active_version_id) VALUES ($1, 1, now(), now(), 'tables-access', 'decision_version', $2)`, id, v); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO decision_versions (id, version, created_at, updated_at, "table", status, decision_id) VALUES ($1, 1, now(), now(), $2::jsonb, 'active', $3)`, v, table, id); err != nil {
		t.Fatal(err)
	}
	resetCatalogue()
	t.Cleanup(resetCatalogue)
	schemas, opts, err := Decisions(nil)
	if err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)
	app, err := z0.New(schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	said := func(when string) {
		if n := strings.Count(logs.String(), "closed, no rule: decision_version"); n != 1 {
			t.Fatalf("%s: %d lines, want one: %s", when, n, logs)
		}
	}
	said("at start")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1/decision_versions", nil))
	if rec.Code != 401 && rec.Code != 403 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	said("after a request")
}

// An app takes one engine: the decision tables and the policy document both give the rules of the app, and a second is refused.
func TestTwoEnginesRefused(t *testing.T) {
	resetCatalogue()
	t.Cleanup(resetCatalogue)
	schemas, opts, err := Decisions(nil)
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, append(append(opts, Options()...), z0.InMemory())...)
	if err == nil || !strings.Contains(err.Error(), "WithRules") {
		if err == nil {
			app.Close()
		}
		t.Fatalf("two engines in one app: %v", err)
	}
}
