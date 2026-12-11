// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// onlyTables is a reader that has one decision and one version and fails the test at any other read.
type onlyTables struct {
	t                 *testing.T
	decision, version map[string]any
}

func (r onlyTables) Get(resource, id string) (map[string]any, bool, error) {
	switch {
	case resource == "decision" && id == r.decision["id"]:
		return r.decision, true, nil
	case resource == "decision_version" && id == r.version["id"]:
		return r.version, true, nil
	}
	r.t.Errorf("read of %s %s: a version that is not in force reads no data", resource, id)
	return nil, false, errors.New("no data")
}

func (r onlyTables) List(resource string, _ int, _ ...z0.Filter) ([]map[string]any, error) {
	r.t.Errorf("list of %s: a version that is not in force reads no data", resource)
	return nil, errors.New("no data")
}

// A version that is not in force is computed from the body alone: aggregates, values and path included; an input the body lacks is
// undetermined, never computed.
func TestEvaluateDraftReadsNothing(t *testing.T) {
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}, Folder{}})
	if err != nil {
		t.Fatal(err)
	}
	app, j, err := assemble(schemas, append(opts, pgFor(t, schemas, opts...))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	mine := `{"field":"refund_id","eq":{"ref":"$record.id"}}`
	table := permTable(`[
		{"name":"approvals","value":{"count":{"resource":"refund_approval","where":`+mine+`}}},
		{"name":"last","value":{"ref":"$record.created_at"}},
		{"name":"approved","value":{"values":{"resource":"refund_approval","field":"refund_id","where":`+mine+`}}},
		{"name":"above","value":{"path":{"resource":"folder","edge":"parent_id","from":{"ref":"$actor.id"}}}}]`,
		row("frozen", "deny", `{"field":"id","in":{"ref":"$input.above"}}`)+","+
			row("stale", "deny", `{"field":"$input.last","lt":{"now":"-72h"}}`)+","+
			row("twice", "allow", `{"all":[{"field":"$input.approvals","gte":2},{"field":"id","in":{"ref":"$input.approved"}},{"field":"amount","lte":500}]}`))
	var doc any
	if err := json.Unmarshal([]byte(table), &doc); err != nil {
		t.Fatal(err)
	}
	rd := onlyTables{t, map[string]any{"id": "d1", "name": "refunds", "resource": "refund"},
		map[string]any{"id": "v1", "decision_id": "d1", "status": versionlife.StatusDraft, "table": doc}}
	const id, other = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	run := func(inputs string) (int, map[string]any) {
		t.Helper()
		var body decision.EvaluateBody
		d := json.NewDecoder(strings.NewReader(`{"version_id":"v1","action":"delete","record":{"id":"` + id + `","amount":100},"inputs":` + inputs + `}`))
		d.UseNumber()
		if err := d.Decode(&body); err != nil {
			t.Fatal(err)
		}
		status, answer, err := j.Evaluate(context.Background(), rd, z0.Request{Actor: "ann", At: time.Now()}, "d1", body)
		if err != nil {
			t.Fatal(err)
		}
		return status, answer
	}
	now := time.Now().UTC().Format(time.RFC3339)
	given := func(approvals, last, approved, above string) string {
		return `{"approvals":` + approvals + `,"last":"` + last + `","approved":[` + approved + `],"above":[` + above + `]}`
	}
	for _, c := range []struct {
		name, inputs, effect, row string
		status                    int
	}{
		{"allowed", given("2", now, `"`+id+`"`, ""), "allow", "twice", 200},
		{"the count given", given("1", now, `"`+id+`"`, ""), "deny", "default", 200},
		{"an empty values list", given("2", now, "", ""), "deny", "default", 200},
		{"the path given", given("2", now, `"`+id+`"`, `"`+id+`","`+other+`"`), "deny", "frozen", 200},
		{"the max given", given("2", "2020-01-01T00:00:00Z", `"`+id+`"`, ""), "deny", "stale", 200},
		{"no count", `{"last":"` + now + `","approved":[],"above":[]}`, "", "twice", 422},
		{"no path", `{"approvals":2,"last":"` + now + `","approved":[]}`, "", "frozen", 422},
		{"no input at all", `{}`, "", "twice", 422},
		{"not an input", `{"nope":1}`, "", "", 400},
		{"a wrong kind", given(`"two"`, now, "", ""), "", "", 400},
		{"a count that is not whole", given("4.5", now, `"`+id+`"`, ""), "", "", 400},
	} {
		status, got := run(c.inputs)
		effect, _ := got["effect"].(string)
		r, _ := got["row"].(string)
		if status != c.status || effect != c.effect || r != c.row {
			t.Errorf("%s: %d %v, want %d %q %q", c.name, status, got, c.status, c.effect, c.row)
		}
	}
}

// evaluated posts an evaluation and returns the status and the body.
func (a ruledApp) evaluated(tok, decision, body string) (int, map[string]any) {
	a.t.Helper()
	status, text, _ := send(a.t, tok, "POST", a.url+"/decisions/"+decision+"/evaluate", body)
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		a.t.Fatalf("evaluate %s: %d %s", body, status, text)
	}
	return status, m
}

// put makes a version of the table and puts it in force, past the tables.
func (a ruledApp) put(decision, reason, table string) string {
	a.t.Helper()
	was := a.open.Swap(true)
	defer a.open.Store(was)
	v := a.draft(decision, reason, table)
	a.want(200, "POST", v+"/activate", "")
	return strings.TrimPrefix(v, "/decision_versions/")
}

func (a ruledApp) opened(f func()) {
	a.open.Store(true)
	defer a.open.Store(false)
	f()
}

// engineTables puts the tables of the engine in force: everything but what the versions table says, and evaluate for whoever is a person.
func (a ruledApp) engineTables(versions string) (decisions, tables string) {
	a.t.Helper()
	a.opened(func() {
		decisions = a.decision("decision-access", "decision")
		tables = a.decision("tables-access", "decision_version")
	})
	a.put(decisions, "seed", permTable("", row("all", "allow", actionIn(crud))+","+
		row("evaluators", "allow", `{"all":[`+actionIn(`"evaluate"`)+`,{"field":"$request.kind","eq":"person"}]}`)))
	a.put(tables, "seed", versions)
	return decisions, tables
}

// evaluate_is_request: on the version in force the answer is the one the request itself gets, effect and row; a record the caller cannot
// get is 404; a deny is 200.
func TestEvaluateActiveIsRequest(t *testing.T) {
	a := newJudged(t)
	versions := permTable("", row("editors", "allow", actionIn(`"get","list","create","discard","activate"`))+","+
		row("not-twice", "deny", `{"all":[`+actionIn(`"activate"`)+`,{"field":"status","eq":"active"},{"field":"reason","eq":"judged-as-left"}]}`)+","+
		row("never-the-cursed", "deny", `{"all":[`+actionIn(`"activate"`)+`,{"field":"reason","eq":"cursed"}]}`))
	_, tables := a.engineTables(versions)
	var refunds string
	a.opened(func() { refunds = a.decision("refunds-access", "refund") })
	mine := `[{"name":"approvals","value":{"count":{"resource":"refund_approval","where":{"field":"refund_id","eq":{"ref":"$record.id"}}}}}]`
	a.put(refunds, "seed", permTable(mine,
		row("make", "allow", actionIn(`"create","list"`))+","+
			row("see", "allow", `{"all":[`+actionIn(`"get"`)+`,{"field":"amount","lt":900}]}`)+","+
			row("small", "allow", `{"all":[`+actionIn(`"patch"`)+`,{"field":"amount","lte":100}]}`)+","+
			row("approved", "allow", `{"all":[`+actionIn(`"patch"`)+`,{"field":"$input.approvals","gte":1}]}`)+","+
			row("never-the-large", "deny", `{"all":[`+actionIn(`"patch"`)+`,{"field":"amount","gt":500}]}`)))
	refund := func(amount string, approvals int) (id string) {
		id = a.want(201, "POST", "/refunds", `{"amount":`+amount+`}`)["id"].(string)
		a.opened(func() {
			for range approvals {
				a.want(201, "POST", "/refund_approvals", `{"refund_id":"`+id+`","refund_version":1}`)
			}
		})
		return id
	}
	for _, c := range []struct {
		amount      string
		approvals   int
		effect, row string
	}{
		{"50", 0, "allow", "small"},
		{"200", 0, "deny", "default"},
		{"200", 1, "allow", "approved"},
		{"600", 1, "deny", "never-the-large"},
	} {
		id := refund(c.amount, c.approvals)
		status, got := a.evaluated("ann", refunds, `{"record_id":"`+id+`","action":"patch"}`)
		if status != 200 || got["effect"] != c.effect || got["row"] != c.row || got["version_id"] == "" || len(got) != 3 {
			t.Errorf("%s with %d: %d %v, want %s %s", c.amount, c.approvals, status, got, c.effect, c.row)
		}
		a.same(t, "PATCH", "/refunds/"+id, c.effect, c.row)
	}

	unseen := refund("1000", 0)
	if status, got := a.evaluated("ann", refunds, `{"record_id":"`+unseen+`","action":"patch"}`); status != 404 || got["effect"] != nil || got["row"] != nil {
		t.Errorf("a record the caller cannot get: %d %v", status, got)
	}
	for name, c := range map[string]struct {
		tok, decision, body string
		status              int
	}{
		"no token":                  {"", refunds, `{}`, 401},
		"may not evaluate":          {"bot", refunds, `{"record_id":"` + unseen + `","action":"get"}`, 403},
		"may not, and a bad body":   {"bot", refunds, `{}`, 403},
		"no such decision":          {"ann", "nope", `{"record_id":"x","action":"get"}`, 404},
		"no such record":            {"ann", refunds, `{"record_id":"33333333-3333-4333-8333-333333333333","action":"get"}`, 404},
		"inputs on records":         {"ann", refunds, `{"record_id":"` + unseen + `","action":"get","inputs":{}}`, 400},
		"no action":                 {"ann", refunds, `{"record_id":"` + unseen + `"}`, 400},
		"a create has no record":    {"ann", refunds, `{"record_id":"` + unseen + `","action":"create"}`, 400},
		"not an action":             {"ann", refunds, `{"record_id":"` + unseen + `","action":"fly"}`, 400},
		"an unknown member":         {"ann", refunds, `{"actor":"bob"}`, 400},
		"a record with a version":   {"ann", refunds, `{"version_id":"x","record_id":"y","action":"get"}`, 400},
		"a version not of this":     {"ann", refunds, `{"version_id":"44444444-4444-4444-8444-444444444444","action":"get"}`, 404},
		"a field the app has not":   {"ann", refunds, `{"version_id":"` + a.versionOf(refunds) + `","action":"get","record":{"amout":1}}`, 400},
		"a value of the wrong kind": {"ann", refunds, `{"version_id":"` + a.versionOf(refunds) + `","action":"get","record":{"amount":"x"},"inputs":{"approvals":0}}`, 400},
	} {
		if status, got := a.evaluated(c.tok, c.decision, c.body); status != c.status {
			t.Errorf("%s: %d %v, want %d", name, status, got, c.status)
		}
	}

	// a move is judged on the record it leaves, as the request is
	for _, c := range []struct{ reason, effect, row string }{
		{"fine", "allow", "editors"},
		{"cursed", "deny", "never-the-cursed"},
		{"judged-as-left", "deny", "not-twice"},
	} {
		var d string
		var v string
		a.opened(func() {
			d = a.decision("d-"+c.reason, "")
			v = a.draft(d, c.reason, `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"rows":[]}`)
		})
		status, got := a.evaluated("ann", tables, `{"record_id":"`+strings.TrimPrefix(v, "/decision_versions/")+`","action":"activate"}`)
		if status != 200 || got["effect"] != c.effect || got["row"] != c.row {
			t.Errorf("activate %s: %d %v, want %s %s", c.reason, status, got, c.effect, c.row)
		}
		a.same(t, "POST", v+"/activate", c.effect, c.row)
	}
}

// versionOf is the id of the version in force of the decision.
func (a ruledApp) versionOf(decision string) string {
	return strings.TrimPrefix(a.inForce(decision), "/decision_versions/")
}

// same sends the real request and demands what evaluate said: done, or a 403 that names the row.
func (a ruledApp) same(t *testing.T, method, path, effect, row string) {
	t.Helper()
	record := strings.Join(strings.Split(path, "/")[:3], "/")
	var etag string
	a.opened(func() {
		_, _, h := send(t, "ann", "GET", a.url+record, "")
		etag = h.Get("ETag")
	})
	status, text, _ := send(t, "ann", method, a.url+path, `{}`, "If-Match", etag)
	var got map[string]any
	_ = json.Unmarshal([]byte(text), &got)
	switch {
	case effect == "allow" && status >= 300:
		t.Errorf("%s %s: %d %s, evaluate said allow", method, path, status, text)
	case effect == "deny" && (status != 403 || got["row"] != row):
		t.Errorf("%s %s: %d %s, evaluate said deny by %s", method, path, status, text, row)
	}
}

func TestEvaluateValueTable(t *testing.T) {
	a := newJudged(t)
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))))
	var d string
	a.opened(func() { d = a.decision("level", "") })
	rows := func(hit, outputs, def, rows string) string {
		return `{"hit":"` + hit + `","inputs":[{"name":"amount","type":"decimal"},{"name":"region","type":"string"},
			{"name":"asked","value":{"count":{"resource":"refund","where":{"field":"amount","eq":{"ref":"$input.amount"}}}}}],
			"outputs":[` + outputs + `]` + def + `,"rows":[` + rows + `]}`
	}
	level := func(key, when, n string) string {
		return `{"key":"` + key + `","when":` + when + `,"then":{"level":` + n + `}}`
	}
	rowsFirst := level("large", `{"field":"$input.amount","gt":1000}`, "3") + "," +
		level("repeat", `{"field":"$input.asked","gte":1}`, "2") + "," +
		level("north", `{"field":"$input.region","eq":"north"}`, "2")
	first := a.put(d, "first", rows("FIRST", `{"name":"level","type":"int"}`, `,"default":{"level":1}`, rowsFirst))
	a.opened(func() { a.want(201, "POST", "/refunds", `{"amount":7}`) })
	check := func(name, body string, status int, row string, level any) {
		t.Helper()
		got, m := a.evaluated("ann", d, body)
		var out any
		if o, ok := m["outputs"].(map[string]any); ok {
			out = o["level"]
		}
		if got != status || status != 400 && m["row"] != row || !reflect.DeepEqual(out, level) {
			t.Errorf("%s: %d %v, want %d %s %v", name, got, m, status, row, level)
		}
	}
	check("the first row", `{"inputs":{"amount":2000,"region":"north"}}`, 200, "large", 3.0)
	check("a computed input reads data", `{"inputs":{"amount":7,"region":"north"}}`, 200, "repeat", 2.0)
	check("a later row", `{"inputs":{"amount":8,"region":"north"}}`, 200, "north", 2.0)
	check("the default", `{"inputs":{"amount":8,"region":"south"}}`, 200, "default", 1.0)
	check("an input missing", `{"inputs":{"amount":8}}`, 400, "", nil)
	check("a computed input given", `{"inputs":{"amount":8,"region":"x","asked":1}}`, 400, "", nil)
	check("a wrong type", `{"inputs":{"amount":"8","region":"x"}}`, 400, "", nil)
	check("an old version, from the body", `{"version_id":"`+first+`","inputs":{"amount":8,"region":"south","asked":4}}`, 200, "repeat", 2.0)
	check("a null input cannot be judged", `{"version_id":"`+first+`","inputs":{"amount":8,"region":"south","asked":null}}`, 422, "repeat", nil)

	ranked := `{"name":"level","values":["high","mid","low"]}`
	value := func(key, when, v string) string {
		return `{"key":"` + key + `","when":` + when + `,"then":{"level":"` + v + `"}}`
	}
	a.put(d, "priority", rows("PRIORITY", ranked, "", value("small", `{"field":"$input.amount","lt":10}`, "low")+","+
		value("north", `{"field":"$input.region","eq":"north"}`, "high")+","+
		value("repeat", `{"field":"$input.asked","gte":1}`, "mid")))
	check("the value that ranks first", `{"inputs":{"amount":7,"region":"north"}}`, 200, "north", "high")
	check("no row, no default", `{"inputs":{"amount":80,"region":"south"}}`, 422, "default", nil)
	v := a.versionOf(d)
	check("an unjudged row that would rank first", `{"version_id":"`+v+`","inputs":{"amount":8,"region":"south","asked":null}}`, 422, "repeat", nil)
	check("an unjudged row that would not", `{"version_id":"`+v+`","inputs":{"amount":8,"region":"north","asked":null}}`, 200, "north", "high")
}

// A version_id is computed only for a caller who may get that version: one hidden from them answers as one that is not there.

func TestEvaluateAVersionTheCallerCannotGet(t *testing.T) {
	a := newJudged(t)
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))+","+
		row("hidden", "deny", `{"all":[`+actionIn(`"get"`)+`,{"field":"reason","eq":"hidden"}]}`)))
	var d, shown, hidden string
	a.opened(func() {
		d = a.decision("level", "")
		table := `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":7},"rows":[]}`
		shown = strings.TrimPrefix(a.draft(d, "shown", table), "/decision_versions/")
		hidden = strings.TrimPrefix(a.draft(d, "hidden", table), "/decision_versions/")
	})
	if status, got := a.evaluated("ann", d, `{"version_id":"`+shown+`"}`); status != 200 {
		t.Fatalf("a version the caller may get: %d %v", status, got)
	}
	status, got := a.evaluated("ann", d, `{"version_id":"`+hidden+`"}`)
	none, missing := a.evaluated("ann", d, `{"version_id":"44444444-4444-4444-8444-444444444444"}`)
	if status != 404 || none != 404 || !reflect.DeepEqual(got, missing) {
		t.Errorf("a version the caller cannot get: %d %v, one that is not there: %d %v", status, got, none, missing)
	}
}

// 15.7 S05: evaluate is a row of core: the same answer on its route and as an op of /batch, and a control of the decision, which /mcp
// runs; a refusal is core's 403.
func TestEvaluateOnBatchAndMCP(t *testing.T) {
	a := newJudged(t)
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))))
	var d, v string
	a.opened(func() {
		d = a.decision("level", "")
		v = strings.TrimPrefix(a.draft(d, "shown", `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":7},"rows":[]}`), "/decision_versions/")
	})
	body := `{"version_id":"` + v + `"}`
	status, want := a.evaluated("ann", d, body)
	if status != 200 || want["row"] != "default" {
		t.Fatalf("the route: %d %v", status, want)
	}
	status, text, _ := send(t, "ann", "POST", a.url+"/batch", `{"operations":[{"resource":"decisions","op":"evaluate","id":"`+d+`","body":`+body+`}]}`)
	var got struct {
		Results []struct {
			Status int
			Record map[string]any
		}
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil || status != 200 || len(got.Results) != 1 || got.Results[0].Status != 200 || !reflect.DeepEqual(got.Results[0].Record, want) {
		t.Errorf("/batch: %d %s, want %v", status, text, want)
	}
	status, text, _ = send(t, "ann", "GET", a.url+"/decisions/"+d, "", "Accept", "application/vnd.z0+json")
	if status != 200 || !strings.Contains(text, `"evaluate":{"href":`) || !strings.Contains(text, "/decisions/"+d+`/evaluate"`) {
		t.Errorf("no control evaluate: %d %s", status, text)
	}
	status, _, _ = send(t, "bot", "POST", a.url+"/batch", `{"operations":[{"resource":"decisions","op":"evaluate","id":"`+d+`","body":`+body+`}]}`)
	if status != 403 {
		t.Errorf("/batch of who may not evaluate: %d", status)
	}
}

// The 403 of who may not evaluate says what every refusal of a table says: the table of decision and its row.
func TestEvaluateRefusalNamesTheRow(t *testing.T) {
	a := newJudged(t)
	access, _ := a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))))
	refused := func(row string) {
		t.Helper()
		status, got := a.evaluated("bot", access, `{}`)
		if status != 403 || got["code"] != "forbidden" || got["decision"] != "decision-access" || got["row"] != row || got["version_id"] != nil {
			t.Errorf("%d %v, want a 403 of decision-access, row %s", status, got, row)
		}
	}
	refused("default")
	a.put(access, "no bots", permTable("", row("all", "allow", actionIn(crud+`,"evaluate"`))+","+
		row("no-bots", "deny", `{"all":[`+actionIn(`"evaluate"`)+`,{"field":"$request.kind","eq":"agent"}]}`)))
	refused("no-bots")
}

// The owner of an app gets the endpoint from its /openapi.json: both request bodies and the answer, behind the token.
func TestEvaluateIsInTheOpenAPI(t *testing.T) {
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}}) // the options of an app, as it wires them
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, append(opts, pgFor(t, schemas, opts...), z0.WithAuth(aud, verify, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	status, text, _ := send(t, "ann", "GET", ts.URL+"/openapi.json", "")
	var doc struct {
		Security   json.RawMessage                       `json:"security"` // core's one requirement covers every operation, evaluate's too
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil || status != 200 {
		t.Fatalf("/openapi.json: %d %v", status, err)
	}
	op := string(doc.Security) + string(doc.Paths["/decisions/{id}/evaluate"]["post"])
	for _, want := range []string{`"bearer"`, "decision_evaluate_in_force", "decision_evaluate_version", "decision_evaluation"} {
		if !strings.Contains(op, want) {
			t.Errorf("the operation lacks %s: %s", want, op)
		}
	}
	// the schemas name every member the route reads, and no other
	var named []string
	for _, n := range []string{"decision_evaluate_in_force", "decision_evaluate_version"} {
		var s struct {
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(doc.Components.Schemas[n], &s); err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		named = append(named, slices.Collect(maps.Keys(s.Properties))...)
	}
	slices.Sort(named)
	var read []string
	for f := range reflect.TypeFor[decision.EvaluateBody]().Fields() {
		read = append(read, f.Tag.Get("json"))
	}
	slices.Sort(read)
	if got := slices.Compact(named); !slices.Equal(got, read) {
		t.Errorf("the schemas name %v, the route reads %v", got, read)
	}
}
