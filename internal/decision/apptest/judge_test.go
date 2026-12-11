// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// ruledApp is an app of the decision tables under the real judge. While open is set every request is let through: the only way to put the first
// tables in force until the seed.
type ruledApp struct {
	decisionsAPI
	j    *decision.Judge
	open *atomic.Bool
	ask  *atomic.Pointer[func(context.Context)] // run by GET /ask inside the app: where a test asks z0.Allowed
}

func newJudged(t *testing.T) ruledApp { t.Helper(); return newJudgedBy(t, verify) }

// newJudgedBy is the app of Refund, RefundApproval and more under the judge the root builds, its rule behind the open switch.
func newJudgedBy(t *testing.T, tokens func(context.Context, string) (z0.Principal, error), more ...z0.Interface) ruledApp {
	t.Helper()
	schemas, opts, err := decisions(append([]z0.Interface{Refund{}, RefundApproval{}}, more...))
	if err != nil {
		t.Fatal(err)
	}
	open, ask := &atomic.Bool{}, &atomic.Pointer[func(context.Context)]{}
	asking := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if f := ask.Load(); f != nil && r.URL.Path == "/ask" {
				(*f)(r.Context())
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	around := func(_ string, rule model.Rule) model.Rule {
		return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
			if open.Load() {
				return model.Allow(), nil
			}
			return rule(ctx, rd, req)
		}
	}
	opts = append(opts, z0.WithAuth(aud, tokens, "https://idp.test"), z0.WithMiddleware(asking))
	app, j, err := assembleAround(around, schemas, append(opts, pgFor(t, schemas, opts...))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return ruledApp{decisionsAPI{t, ts.URL}, j, open, ask}
}

func row(key, effect, when string) string {
	return `{"key":"` + key + `","when":` + when + `,"then":{"effect":"` + effect + `"}}`
}

func actionIn(actions string) string { return `{"field":"$request.action","in":[` + actions + `]}` }

// The actions of every resource, and those of a version, which has moves besides.
const (
	crud            = `"get","list","create","update","patch","delete","restore"`
	versionActions  = crud + `,"discard","activate"`
	approvalActions = `"get","list","create","delete"` // an approval is Immutable: no update, patch or restore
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
	for _, r := range []struct{ name, actions string }{{"decision", crud}, {"decision_approval", approvalActions}} {
		all := permTable("", row("all", "allow", actionIn(r.actions)))
		a.want(200, "POST", a.draft(a.decision(r.name+"-access", r.name), "seed", all)+"/activate", "")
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
	if got := a.inForce(tables); got != seed || a.status(allowAll) != versionlife.StatusDraft {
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
	if a.inForce(refunds) != second || a.status(first) != versionlife.StatusRetired {
		t.Fatalf("in force %s, the old one %s", a.inForce(refunds), a.status(first))
	}
	a.want(403, "POST", "/refunds", `{"amount":5}`, `"decision":"refunds-access"`, `"row":"default"`)
	a.want(200, "POST", first+"/activate", "")
	a.want(201, "POST", "/refunds", `{"amount":5}`)
	if a.status(second) != versionlife.StatusRetired {
		t.Fatal("not retired")
	}

	// the steps of an activation are not a client's: neither the pointer nor the retirement
	a.want(422, "PATCH", "/decisions/"+refunds, `{"active_version_id":"`+strings.TrimPrefix(second, "/decision_versions/")+`"}`, "active_version_id")
	a.want(422, "POST", first+"/retire", "", "never by itself")

	// a new table of versions is judged by the current one, and rules the next activation only after it is in force
	next := a.draft(tables, "blessed", permTable("", row("editors", "allow", actionIn(`"get","list","create","patch"`))))
	a.want(200, "POST", next+"/activate", "")
	if a.inForce(tables) != next || a.status(seed) != versionlife.StatusRetired {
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

// A patch whose stored record and new record both fall outside the scope is refused with the row of the NEW record, which the caller sent
// (18.13: the new record is tested first), never the row the stored one fell to.
func TestRefusedRowOfAPatchWithBothRecordsOutside(t *testing.T) {
	a := newJudged(t)
	deny := func(key string) string {
		return row(key, "deny", `{"all":[`+actionIn(`"activate","create","patch","restore"`)+`,{"field":"reason","eq":"`+key+`"}]}`)
	}
	a.govern(permTable("", row("all", "allow", actionIn(versionActions))+","+deny("frozen")+","+deny("locked")))
	d := a.decision("level", "")
	a.open.Store(true)
	frozen := a.draft(d, "frozen", levelTable)
	a.open.Store(false)
	a.want(403, "PATCH", frozen, `{"reason":"locked"}`, `"row":"locked"`)
}

// A record that is not stored is core's to judge by the rows, a stored one is judged as stored: what the caller says of it (Old, Writers) is not tested, neither to widen nor to narrow.
func TestAllowedOfARecordNotStored(t *testing.T) {
	a := newJudged(t)
	a.govern(permTable("", row("all", "allow", actionIn(versionActions))))
	table := permTable("", row("see", "allow", `{"all":[`+actionIn(`"get","list"`)+`,{"field":"amount","lt":1000}]}`)+","+
		row("small", "allow", `{"all":[`+actionIn(`"create","update","patch","delete"`)+`,{"field":"amount","lt":100}]}`))
	a.open.Store(true)
	a.want(200, "POST", a.draft(a.decision("refund-access", "refund"), "seed", table)+"/activate", "")
	made := func(amount string) string {
		return a.want(201, "POST", "/refunds", `{"amount":`+amount+`}`)["id"].(string)
	}
	small, big, gone := made("5"), made("500"), made("5")
	a.want(204, "DELETE", "/refunds/"+gone, "")
	a.open.Store(false)

	const absent = "6f1c2c1e-9c0b-4a8e-9a43-0d6b3f7a1b2c"
	rec := func(id string, amount int) map[string]any {
		return map[string]any{"id": id, "amount": json.Number(strconv.Itoa(amount))}
	}
	cases := []struct {
		name string
		req  z0.Request
		yes  bool
	}{
		{"delete, not stored, inside the row", z0.Request{Op: z0.OpDelete, Old: rec(absent, 5)}, true},
		{"delete, not stored, outside the row", z0.Request{Op: z0.OpDelete, Old: rec(absent, 500)}, false},
		{"delete, not stored, without the field", z0.Request{Op: z0.OpDelete, Old: map[string]any{"id": absent}}, false},
		{"update, not stored, inside", z0.Request{Op: z0.OpUpdate, Old: rec(absent, 5), New: rec(absent, 6)}, true},
		{"update, not stored, leaving the row", z0.Request{Op: z0.OpUpdate, Old: rec(absent, 5), New: rec(absent, 500)}, false},
		{"delete, stored inside", z0.Request{Op: z0.OpDelete, Old: rec(small, 5)}, true},
		{"delete, stored outside, claimed inside", z0.Request{Op: z0.OpDelete, Old: rec(big, 5)}, false},
		{"delete, stored inside, claimed outside", z0.Request{Op: z0.OpDelete, Old: rec(small, 500)}, true},
		{"delete, deleted, claimed inside", z0.Request{Op: z0.OpDelete, Old: rec(gone, 5)}, false},
		{"update, deleted", z0.Request{Op: z0.OpUpdate, Old: rec(gone, 5), New: rec(gone, 6)}, false},
		{"get with the deleted ones, deleted, in scope", z0.Request{Op: z0.OpGet, IncludeDeleted: true, Old: rec(gone, 5)}, true},
		{"get with the deleted ones, deleted, claimed outside", z0.Request{Op: z0.OpGet, IncludeDeleted: true, Old: rec(gone, 5000)}, true},
		{"get, deleted, no IncludeDeleted", z0.Request{Op: z0.OpGet, Old: rec(gone, 5)}, false},
	}
	ask := func(ctx context.Context) {
		for _, c := range cases {
			c.req.Resource = "refund"
			err := z0.Allowed(ctx, c.req, z0.Principal{Actor: "ann", Kind: z0.KindPerson})
			if err != nil && !errors.Is(err, z0.ErrForbidden) || (err == nil) != c.yes {
				t.Errorf("%s: %v, want yes=%v", c.name, err, c.yes)
			}
		}
	}
	a.ask.Store(&ask)
	if code, body, _ := send(t, "ann", "GET", a.url+"/ask", ""); code != 200 {
		t.Fatalf("ask: %d %s", code, body)
	}
	for _, id := range []string{absent, gone} {
		if code, body, _ := send(t, "ann", "DELETE", a.url+"/refunds/"+id, "", "If-Match", `"1"`); code != 404 {
			t.Errorf("a write of %s: %d %s", id, code, body)
		}
	}
	a.want(403, "DELETE", "/refunds/"+big, "", `"row":"default"`)
}

// no table, no operation: reads too.
func TestNoTableClosed(t *testing.T) {
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}, openToAll{}})
	if err != nil {
		t.Fatal(err)
	}
	opts = append(opts, z0.WithAuth(aud, verify, "https://idp.test"))
	app, err := z0.New(schemas, append(opts, pgFor(t, schemas, opts...))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	a := decisionsAPI{t, ts.URL}
	for r, body := range map[string]string{"/refunds": `{"amount":1}`, "/decisions": `{"name":"x"}`} {
		a.want(403, "GET", r, "")
		a.want(403, "POST", r, body)
	}
	// a resource with no table in force is closed
	a.want(403, "GET", "/open_to_alls", "")
	a.want(403, "POST", "/open_to_alls", `{}`)
	a.want(403, "GET", "/decision_versions", "")
	a.want(403, "GET", "/decision_approvals", "")
}

// a decision whose version is in force is not deleted (409): its version names it and is never deleted while in force, so a delete
// cannot leave its resource with no table.
func TestActiveDecisionNotDeleted(t *testing.T) {
	a := newJudged(t)
	a.govern(permTable("", row("all", "allow", actionIn(versionActions))))
	refunds := a.decision("refunds-access", "refund")
	a.want(200, "POST", a.draft(refunds, "one", permTable("", row("all", "allow", actionIn(crud))))+"/activate", "")
	a.want(409, "DELETE", "/decisions/"+refunds, "", `"code":"referenced"`)
	a.want(422, "DELETE", a.inForce(refunds), "")
	a.want(200, "GET", "/refunds", "")
}

type openToAll struct{ z0.Schema }

func (openToAll) Fields() []z0.Field { return []z0.Field{z0.String("note").Optional()} }

// deploy takes a field out of the running catalogue, as a deploy that drops it would, and forgets what was compiled.
func (a ruledApp) deploy(resource, field string) {
	r := a.j.App().Resources[resource]
	r.Fields = slices.Clone(r.Fields)
	without(&r, field)
	a.j.Deploy(r)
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
	if a.inForce(refunds) != inForce || a.status(waiting) != versionlife.StatusDraft {
		t.Fatal("a stale version was activated")
	}
}

// stale_reference_closes at start: a version in force the catalogue no longer reads is said before the first request, and closes.
func TestStaleReferenceClosesAtStart(t *testing.T) {
	db, pool := emptyPG(t, "testdata/schema_decisions.sql")
	const id, v = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	table := permTable("", row("all", "allow", actionIn(versionActions))+","+row("old", "deny", `{"field":"dropped","ne":null}`))
	ctx := context.Background()
	if _, err := db.Exec(ctx, `INSERT INTO decisions (id, version, created_at, updated_at, name, resource, active_version_id) VALUES ($1, 1, now(), now(), 'tables-access', 'decision_version', $2)`, id, v); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO decision_versions (id, version, created_at, updated_at, "table", status, decision_id) VALUES ($1, 1, now(), now(), $2::jsonb, 'active', $3)`, v, table, id); err != nil {
		t.Fatal(err)
	}
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}}) // an app has a schema of its own
	if err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)
	app, err := z0.New(schemas, append(opts, z0.WithPool(pool))...)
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
