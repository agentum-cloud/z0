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
	t.Parallel()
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
		map[string]any{"id": "v1", "decision_id": "d1", "status": "draft", "table": doc}}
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
	a.activate(200, v)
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
	a.put(decisions, "seed", permTable("", row("all", "allow", actionIn(decisionActions))+","+
		row("evaluators", "allow", `{"all":[`+actionIn(`"evaluate"`)+`,{"field":"$request.kind","eq":"person"}]}`)))
	a.put(tables, "seed", versions)
	return decisions, tables
}

// evaluate_is_request: on the version in force the answer is the one the request itself gets, effect and row; a record the caller cannot
// get is 404; a deny is 200.
func TestEvaluateActiveIsRequest(t *testing.T) {
	t.Parallel()
	a := newJudged(t)
	versions := permTable("", row("editors", "allow", actionIn(versionActions))+","+
		row("never-the-cursed", "deny", `{"all":[`+actionIn(`"delete"`)+`,{"field":"reason","eq":"cursed"}]}`))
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
		if status != 200 || got["effect"] != c.effect || got["row"] != c.row || got["version_id"] != a.versionOf(refunds) || len(got) != 3 {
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

	// a delete is judged on the record it removes, as the request is
	for _, c := range []struct{ reason, effect, row string }{
		{"fine", "allow", "editors"},
		{"cursed", "deny", "never-the-cursed"},
	} {
		var d string
		var v string
		a.opened(func() {
			d = a.decision("d-"+c.reason, "")
			v = a.draft(d, c.reason, `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"rows":[]}`)
		})
		status, got := a.evaluated("ann", tables, `{"record_id":"`+strings.TrimPrefix(v, "/decision_versions/")+`","action":"delete"}`)
		if status != 200 || got["effect"] != c.effect || got["row"] != c.row {
			t.Errorf("delete %s: %d %v, want %s %s", c.reason, status, got, c.effect, c.row)
		}
		a.same(t, "DELETE", v, c.effect, c.row)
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
	t.Parallel()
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
	t.Parallel()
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

// evaluate is a row of core: the same answer on its route and as an op of /batch, and a control of the decision, which /mcp
// runs; a refusal is core's 403.
func TestEvaluateOnBatchAndMCP(t *testing.T) {
	t.Parallel()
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
	if status != 200 || !strings.Contains(text, `"evaluate":{"description":`) || !strings.Contains(text, "/decisions/"+d+`/evaluate"`) {
		t.Errorf("no control evaluate: %d %s", status, text)
	}
	status, _, _ = send(t, "bot", "POST", a.url+"/batch", `{"operations":[{"resource":"decisions","op":"evaluate","id":"`+d+`","body":`+body+`}]}`)
	if status != 403 {
		t.Errorf("/batch of who may not evaluate: %d", status)
	}
}

// The 403 of who may not evaluate says what every refusal of a table says: the table of decision and its row.
func TestEvaluateRefusalNamesTheRow(t *testing.T) {
	t.Parallel()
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
//
//testhygiene:serial z0.New outside the lock of assembleOwned: it reads Z0_OWNER and decision.Assembled, which the worlds of parallel tests set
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

// bodiesIn are the JSON objects that stand in a sentence, in order: what a caller who knows nothing but the sentence would send.
func bodiesIn(text string) (out []map[string]any) {
	for i := strings.Index(text, "{"); i >= 0; {
		var body map[string]any
		d := json.NewDecoder(strings.NewReader(text[i:]))
		if d.Decode(&body) != nil {
			return out
		}
		out = append(out, body)
		text = text[i+int(d.InputOffset()):]
		i = strings.Index(text, "{")
	}
	return out
}

// tryOut is a decision of refunds with a version in force and one that is not, whose rows ask who is there: an AI that works for ann, who owns nothing here, tries
// them for bob.
func tryOut(t *testing.T) (a ruledApp, refunds, version, refund string) {
	t.Helper()
	a = newJudged(t)
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))))
	a.opened(func() { refunds = a.decision("refunds-access", "refund") })
	a.put(refunds, "seed", permTable("", row("all", "allow", actionIn(`"get","list","create","approve"`))))
	approves := func(more string) string { return `{"all":[{"field":"$request.action","eq":"approve"},` + more + `]}` }
	draft := permTable(`[{"name":"approvals","value":{"count":{"resource":"refund_approval","where":{"field":"refund_id","eq":{"ref":"$record.id"}}}}}]`,
		row("only-an-owner-or-bob", "deny", approves(`{"field":"$actor.owner","eq":false},{"field":"$actor.id","ne":"bob"}`))+","+
			row("a-person-decides", "deny", approves(`{"field":"$request.kind","ne":"person"}`))+","+
			row("over-100-only-an-owner", "deny", approves(`{"field":"$actor.owner","eq":false},{"field":"$old.amount","gt":100}`))+","+
			row("owners", "allow", `{"field":"$actor.owner","eq":true}`)+","+
			row("bob-with-a-yes", "allow", approves(`{"field":"$actor.id","eq":"bob"},{"field":"$input.approvals","gte":1}`)))
	a.opened(func() {
		version = strings.TrimPrefix(a.draft(refunds, "bob approves up to 100", draft), "/decision_versions/")
		refund = a.want(201, "POST", "/refunds", `{"amount":80}`)["id"].(string)
	})
	return a, refunds, version, refund
}

// An AI that knows nothing of z0 tries a rule before it saves it: each step is made of what the answer before it said, for a stored record, and for a version that is
// not in force and somebody else who asks.
func TestEvaluateIsLearntFromTheWordsAlone(t *testing.T) {
	t.Parallel()
	a, refunds, version, refund := tryOut(t)
	say := func(body map[string]any) (int, map[string]any, string) {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		status, got := a.evaluated("ann", refunds, string(b))
		detail, _ := got["detail"].(string)
		return status, got, detail
	}
	// the document of the decision: its control says both bodies
	_, text, _ := send(t, "ann", "GET", a.url+"/decisions/"+refunds, "", "Accept", "application/vnd.z0+json")
	var doc struct {
		Controls map[string]struct{ Description string } `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	said := doc.Controls["evaluate"].Description
	if len(said) > 2000 { // more is cut by the server of MCP
		t.Errorf("the description has %d characters", len(said))
	}
	find := func(where, text, member string) map[string]any {
		t.Helper()
		for _, body := range bodiesIn(text) {
			if _, has := body[member]; has {
				return body
			}
		}
		t.Fatalf("%s has no body with %s: %q", where, member, text)
		return nil
	}
	stored := find("the document", said, "record_id")
	stored["record_id"], stored["action"] = refund, "approve"
	if status, got, _ := say(stored); status != 200 || got["effect"] != "allow" {
		t.Errorf("the body of the document for a stored record: %d %v", status, got)
	}
	find("the document", said, "version_id")
	// a list of decisions has it on none: it would be most of the page
	_, text, _ = send(t, "ann", "GET", a.url+"/decisions", "", "Accept", "application/vnd.z0+json")
	if !strings.Contains(text, `"evaluate":{`) || strings.Contains(text, "Says what the table answers") {
		t.Errorf("the list of the decisions says how each is asked: %.400s", text)
	}

	// with no body, and with one of another shape, the refusal says the body too
	_, _, detail := say(map[string]any{})
	stored = find("the refusal of no body", detail, "record_id")
	stored["record_id"], stored["action"] = refund, "approve"
	if status, got, _ := say(stored); status != 200 {
		t.Errorf("the body of the refusal: %d %v", status, got)
	}
	_, _, detail = say(map[string]any{"version_id": version, "input": map[string]any{"amount": 80}})
	if !strings.Contains(detail, `"input"`) {
		t.Errorf("a member that is none is not named: %q", detail)
	}
	find("the refusal of a member that is none", detail, "version_id")
	_, _, detail = say(map[string]any{"version_id": version, "record_id": refund, "action": "approve"})
	body := find("the refusal of a version with a record", detail, "version_id")
	if _, has := body["facts"]; !has {
		t.Errorf("the body of a version does not say who asks: %v", body)
	}

	// who asks is put where the inputs are, as an AI did: the refusal says where it goes, and what the table reads of it
	body = map[string]any{"version_id": version, "action": "approve", "record": map[string]any{"amount": 80, "status": "approved"},
		"inputs": map[string]any{"$actor.id": "bob", "$actor.owner": false, "$request.kind": "person"}}
	status, _, detail := say(body)
	if status != 400 {
		t.Errorf("facts among the inputs: %d %s", status, detail)
	}
	facts, _ := find("the refusal of a fact among the inputs", detail, "facts")["facts"].(map[string]any)
	if got := slices.Sorted(maps.Keys(facts)); !slices.Equal(got, []string{"$actor.id", "$actor.owner", "$request.kind"}) {
		t.Fatalf("the facts that the table reads: %v", got)
	}
	delete(body, "inputs")
	facts["$actor.id"], facts["$actor.owner"], facts["$request.kind"] = "bob", false, "person"
	body["facts"] = facts
	// one thing is missing after the other, and each is named
	record := map[string]any{"amount": 80, "status": "pending"}
	for _, missing := range []struct {
		says string
		add  func()
	}{
		{"inputs/approvals", func() { body["inputs"] = map[string]any{"approvals": 1} }},
		{"old/amount", func() { body["old"] = record }},
	} {
		if status, _, detail = say(body); status != 422 || !strings.Contains(detail, missing.says) {
			t.Fatalf("%d %q, want a 422 that names %s", status, detail, missing.says)
		}
		missing.add()
	}
	for _, c := range []struct {
		name, effect, row string
		set               func()
	}{
		{"bob, 80", "allow", "bob-with-a-yes", func() {}},
		{"bob, 150", "deny", "over-100-only-an-owner", func() { record["amount"] = 150 }},
		{"an owner, 150", "allow", "owners", func() { facts["$actor.owner"] = true }},
		{"an AI of the owner", "deny", "a-person-decides", func() { facts["$request.kind"] = "agent" }},
		{"cal", "deny", "only-an-owner-or-bob", func() { facts["$actor.id"], facts["$actor.owner"], facts["$request.kind"] = "cal", false, "person" }},
	} {
		c.set()
		if status, got, _ := say(body); status != 200 || got["effect"] != c.effect || got["row"] != c.row || got["version_id"] != version {
			t.Errorf("%s: %d %v, want %s by %s", c.name, status, got, c.effect, c.row)
		}
	}
}

// The facts of a body are whole: one that the table reads and the body leaves out is asked for, so that nothing is answered of bob with what the caller is. They are
// of a version that a version_id names alone; with none given, the caller asks.
func TestTheFactsOfAnEvaluateAreWhole(t *testing.T) {
	t.Parallel()
	a, refunds, version, refund := tryOut(t)
	given := func(facts string) string {
		return `{"version_id":"` + version + `","action":"approve","record":{"amount":80},"old":{"amount":80},"inputs":{"approvals":1}` + facts + `}`
	}
	const bob = `"$actor.id":"bob","$actor.owner":false,"$request.kind":"person"`
	for name, c := range map[string]struct {
		body, says string
		status     int
	}{
		"whole":                      {given(`,"facts":{` + bob + `}`), "", 200},
		"the caller":                 {given(""), "", 200},
		"whether an owner":           {given(`,"facts":{"$actor.id":"bob","$request.kind":"person"}`), "$actor.owner", 400},
		"nobody named":               {given(`,"facts":{"$actor.owner":true,"$request.kind":"person"}`), "$actor.id", 400},
		"an empty object":            {given(`,"facts":{}`), "$request.kind", 400},
		"a fact there is not":        {given(`,"facts":{` + bob + `,"$actor.role":"boss"}`), "$actor.role", 400},
		"a kind there is not":        {given(`,"facts":{"$actor.id":"bob","$actor.owner":false,"$request.kind":"human"}`), "person", 400},
		"an owner in words":          {given(`,"facts":{"$actor.id":"bob","$actor.owner":"no","$request.kind":"person"}`), "true or false", 400},
		"the action":                 {given(`,"facts":{` + bob + `,"$request.action":"get"}`), "action", 400},
		"through whom, in one text":  {given(`,"facts":{` + bob + `,"$actor.via":"bot"}`), "list", 400},
		"how long ago, below nought": {given(`,"facts":{` + bob + `,"$request.auth_age":-1}`), "seconds", 400},
		"more than the table reads": {given(`,"facts":{` + bob + `,"$actor.via":["bot"],"$request.token":"oauth","$request.scopes":["refunds:read"],"$request.amr":["pwd"],` +
			`"$request.auth_age":60,"$request.anonymous":false,"$request.handler":"","$request.approval_request":null,"$request.writers":["cal"]}`), "", 200},
		"no object":                   {given(`,"facts":null`), "facts", 400},
		"a kind of nobody knows what": {given(`,"facts":{"$actor.id":"bob","$actor.owner":false,"$request.kind":null}`), "person, agent", 400},
		"bob as a visitor":            {given(`,"facts":{` + bob + `,"$request.anonymous":true}`), "$request.anonymous", 400},
		"a text for an object":        {`{"version_id":"` + version + `","action":"approve","record":"x"}`, `"record" is an object, and a text was sent`, 400},
		"a number for a text":         {`{"record_id":5,"action":"approve"}`, `"record_id" is a text, and a number was sent`, 400},
		"the version in force":        {`{"record_id":"` + refund + `","action":"approve","facts":{` + bob + `}}`, "version_id", 400},
	} {
		status, got := a.evaluated("ann", refunds, c.body)
		detail, _ := got["detail"].(string)
		if status != c.status || !strings.Contains(detail, c.says) {
			t.Errorf("%s: %d %v, want %d with %q", name, status, got, c.status, c.says)
		}
		want := "bob-with-a-yes"
		if name == "the caller" { // ann, who is no owner
			want = "only-an-owner-or-bob"
		}
		if status == 200 && got["row"] != want {
			t.Errorf("%s: %v, want the row %s", name, got, want)
		}
	}
	// who it is is asked for where no row reads it, and a table of values that is asked with no version_id takes no facts either
	var level, owners string
	a.opened(func() {
		level = a.decision("level", "")
		a.put(level, "limits", `{"hit":"FIRST","inputs":[{"name":"score","type":"int"}],"outputs":[{"name":"n","type":"int"}],"default":{"n":1},"rows":[{"key":"high","when":{"field":"$input.score","gt":5},"then":{"n":2}}]}`)
		owners = strings.TrimPrefix(a.draft(refunds, "owners alone", permTable("", row("owners", "allow", `{"field":"$actor.owner","eq":true}`))), "/decision_versions/")
	})
	for name, c := range map[string]struct {
		decision, body, says string
		status               int
	}{
		"an owner, and not who":        {refunds, `{"version_id":"` + owners + `","action":"get","record":{},"facts":{"$actor.owner":true}}`, "$actor.id", 400},
		"an owner, and who":            {refunds, `{"version_id":"` + owners + `","action":"get","record":{},"facts":{"$actor.id":"bob","$actor.owner":true}}`, "", 200},
		"values in force, with facts":  {level, `{"inputs":{"score":9},"facts":{` + bob + `}}`, "facts", 400},
		"values in force, and no more": {level, `{"inputs":{"score":9}}`, "", 200},
	} {
		status, got := a.evaluated("ann", c.decision, c.body)
		if detail, _ := got["detail"].(string); status != c.status || !strings.Contains(detail, c.says) {
			t.Errorf("%s: %d %v, want %d with %q", name, status, got, c.status, c.says)
		}
	}
}

// Every fact that a body gives is the one its rows read, and nothing else of who asks is read: not the owners of the app either.
func TestAFactOfAnEvaluateIsWhatTheRowReads(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Refund{}, RefundApproval{}})
	if err != nil {
		t.Fatal(err)
	}
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}})
	if err != nil {
		t.Fatal(err)
	}
	app, j, err := assemble(schemas, append(opts, pgFor(t, schemas, opts...))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	for when, facts := range map[string][2]string{ // each condition with the fact that makes it true, and one that does not
		`{"field":"$actor.id","eq":"bob"}`:                     {`"$actor.id":"bob"`, `"$actor.id":"cal"`},
		`{"field":"$actor.id","eq":null}`:                      {`"$actor.id":null`, `"$actor.id":"cal"`},
		`{"field":"$actor.present","eq":true}`:                 {`"$actor.id":"bob"`, `"$actor.id":null`},
		`{"field":"$actor.owner","eq":true}`:                   {`"$actor.id":"bob","$actor.owner":true`, `"$actor.id":"bob","$actor.owner":false`},
		`{"field":"$actor.via","has":"bot"}`:                   {`"$actor.id":"bob","$actor.via":["bot","flow"]`, `"$actor.id":"bob","$actor.via":[]`},
		`{"field":"$request.kind","eq":"agent"}`:               {`"$actor.id":"bob","$request.kind":"agent"`, `"$actor.id":"bob","$request.kind":"person"`},
		`{"field":"$request.token","eq":"key"}`:                {`"$actor.id":"bob","$request.token":"key"`, `"$actor.id":"bob","$request.token":null`},
		`{"field":"$request.scopes","has":"refunds:read"}`:     {`"$actor.id":"bob","$request.scopes":["refunds:read"]`, `"$actor.id":"bob","$request.scopes":[]`},
		`{"field":"$request.amr","has":"pwd"}`:                 {`"$actor.id":"bob","$request.amr":["pwd"]`, `"$actor.id":"bob","$request.amr":[]`},
		`{"field":"$request.auth_age","lte":300}`:              {`"$actor.id":"bob","$request.auth_age":300`, `"$actor.id":"bob","$request.auth_age":301`},
		`{"field":"$request.handler","eq":"mail"}`:             {`"$actor.id":"bob","$request.handler":"mail"`, `"$actor.id":"bob","$request.handler":""`},
		`{"field":"$request.approval_request","ne":null}`:      {`"$actor.id":"bob","$request.approval_request":"11111111-1111-4111-8111-111111111111"`, `"$actor.id":"bob","$request.approval_request":null`},
		`{"not":{"field":"$request.anonymous","eq":true}}`:     {`"$actor.id":"bob","$request.anonymous":false`, `"$actor.id":null,"$request.anonymous":true`},
		`{"field":"$input.asker","eq":{"ref":"$actor.id"}}`:    {`"$actor.id":"bob"`, `"$actor.id":"cal"`},
		`{"field":"$request.action","in":["approve","patch"]}`: {`"$actor.id":"bob"`, ``},
		// (a module that writes as itself has no id, and is no visitor)
		`{"all":[{"field":"$request.action","in":["approve"]},{"field":"$request.handler","eq":"mail"}]}`: {`"$actor.id":null,"$request.handler":"mail"`, `"$actor.id":null,"$request.handler":""`},
		// (one that asks as a visitor is both)
		`{"all":[{"field":"$request.handler","eq":"mail"},{"field":"$request.anonymous","eq":true}]}`: {`"$actor.id":null,"$request.handler":"mail","$request.anonymous":true`, `"$actor.id":null,"$request.handler":"mail","$request.anonymous":false`},
		`{"field":"$request.at","gt":{"now":"-1h"}}`:                                                  {`"$actor.id":null`, ``},
		`{"all":[{"field":"status","eq":"pending"}]}`:                                                 {`"$actor.id":"bob"`, ``},
		`{"any":[{"field":"$actor.owner","eq":true},{"field":"amount","gt":5}]}`:                      {`"$actor.id":"bob","$actor.owner":null`, ``},
	} {
		table := `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":0},"rows":[{"key":"asked","when":` + when + `,"then":{"n":1}}]}`
		decisionOf := map[string]any{"id": "d1", "name": "asks"}
		inputs := `{}`
		if strings.Contains(when, "$input.") {
			table = strings.Replace(table, `"rows"`, `"inputs":[{"name":"asker","value":{"ref":"$actor.id"}}],"rows"`, 1)
			inputs = `{"asker":"bob"}`
		}
		perm := strings.Contains(when, "$request.action") || strings.Contains(when, "status") || strings.Contains(when, "amount")
		if perm {
			table, decisionOf["resource"] = permTable("", row("asked", "allow", when)), "refund"
		}
		if _, err := decision.CheckDecisionTable(cat, map[bool]string{true: "refund"}[perm], []byte(table)); err != nil {
			t.Errorf("%s: %v", when, err)
			continue
		}
		var doc any
		if err := json.Unmarshal([]byte(table), &doc); err != nil {
			t.Fatal(err)
		}
		rd := noOwners{onlyTables{t, decisionOf, map[string]any{"id": "v1", "decision_id": "d1", "table": doc}}}
		for i, facts := range facts {
			if facts == "" {
				continue
			}
			action := ""
			if perm {
				action = `,"action":"approve","record":{"amount":10,"status":"pending"}`
			}
			var body decision.EvaluateBody
			d := json.NewDecoder(strings.NewReader(`{"version_id":"v1"` + action + `,"inputs":` + inputs + `,"facts":{` + facts + `}}`))
			d.UseNumber()
			if err := d.Decode(&body); err != nil {
				t.Fatal(err)
			}
			status, got, err := j.Evaluate(context.Background(), rd, z0.Request{Actor: "ann", Via: "helper", Kind: z0.KindService, At: time.Now()}, "d1", body)
			if err != nil {
				t.Fatal(err)
			}
			if want := map[int]bool{0: true}[i]; status == 200 && (got["row"] == "asked") != want || status != 200 && want {
				t.Errorf("%s with %s: %d %v, want the row to hold: %v", when, facts, status, got, want)
			}
		}
	}
}

// noOwners fails the test when who owns the app is read.
type noOwners struct{ onlyTables }

func (r noOwners) OwnerIDs() (string, error) {
	r.t.Error("the owners are read, though the body says who asks")
	return "", nil
}

// Whoever may not read a rule may not try it: with the version_id of one whose table they do not get, every body is the same 403, and one they may not get at all stays a 404.
// Whoever reads the table tries it, and nothing changes where no version is named.
func TestAnEvaluateOfAVersionIsForWhoeverReadsItsTable(t *testing.T) {
	t.Parallel()
	a, refunds, version, refund := tryOut(t)
	var level, limits, hidden string
	a.opened(func() {
		level = a.decision("level", "")
		table := `{"hit":"FIRST","inputs":[{"name":"score","type":"int"}],"outputs":[{"name":"n","type":"int"}],"default":{"n":1},"rows":[{"key":"high","when":{"field":"$input.score","gt":5},"then":{"n":2}}]}`
		limits = a.put(level, "limits", table)
		hidden = strings.TrimPrefix(a.draft(refunds, "hidden", permTable("", row("all", "allow", actionIn(`"get"`)))), "/decision_versions/")
		tables := a.want(200, "GET", "/decisions?resource=decision_version", "")["items"].([]any)[0].(map[string]any)["id"].(string)
		// ann gets a version without its table, but one that says it is open, and bob the whole of each; one is shown to nobody
		a.put(tables, "no tables for ann", `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[`+
			`{"key":"hidden","when":{"field":"reason","eq":"hidden"},"then":{"effect":"deny"}},`+
			`{"key":"some","when":{"field":"$actor.id","eq":"ann"},"then":{"effect":"allow","fields":["decision_id","reason"]}},`+
			`{"key":"open","when":{"all":[{"field":"$actor.id","eq":"ann"},{"field":"reason","eq":"open"}]},"then":{"effect":"allow"}},`+
			`{"key":"all","when":{"field":"$actor.id","eq":"bob"},"then":{"effect":"allow"}}]}`)
	})
	if status, text, _ := send(t, "ann", "GET", a.url+"/decision_versions/"+version, ""); status != 200 || strings.Contains(text, `"table"`) || !strings.Contains(text, `"reason"`) {
		t.Fatalf("ann gets the version without its table: %d %s", status, text)
	}
	const whole = `,"action":"approve","record":{"amount":80},"old":{"amount":80},"inputs":{"approvals":1}`
	var first map[string]any
	for name, c := range map[string]struct {
		decision, version, more string
		bob                     int
	}{
		"as oneself":                   {refunds, version, whole, 200},
		"with facts":                   {refunds, version, whole + `,"facts":{"$actor.id":"bob","$actor.owner":false,"$request.kind":"person"}`, 200},
		"facts that are not whole":     {refunds, version, whole + `,"facts":{}`, 400},
		"an input there is not":        {refunds, version, `,"action":"approve","inputs":{"nope":1}`, 400},
		"no input":                     {refunds, version, `,"action":"approve","record":{"amount":80}`, 422},
		"a field there is not":         {refunds, version, `,"action":"approve","record":{"nope":80}`, 400},
		"no action":                    {refunds, version, `,"action":"fly"`, 400},
		"a table of values":            {level, limits, `,"inputs":{"score":9}`, 200},
		"one of values, no input":      {level, limits, ``, 400},
		"the version that is in force": {refunds, a.versionOf(refunds), `,"action":"get","record":{"amount":80}`, 200},
	} {
		body := `{"version_id":"` + c.version + `"` + c.more + `}`
		if status, got := a.evaluated("bob", c.decision, body); status != c.bob {
			t.Errorf("%s: whoever reads the table: %d %v, want %d", name, status, got, c.bob)
		}
		status, got := a.evaluated("ann", c.decision, body)
		if status != 403 || got["code"] != "forbidden" {
			t.Errorf("%s: whoever does not: %d %v, want a 403 forbidden", name, status, got)
		}
		if first == nil {
			first = got
		}
		if !reflect.DeepEqual(got, first) {
			t.Errorf("%s: %v, and of another body %v: the refusals differ", name, got, first)
		}
	}
	for _, tok := range []string{"ann", "bob"} {
		if status, got := a.evaluated(tok, refunds, `{"version_id":"`+hidden+`","action":"get","record":{}}`); status != 404 {
			t.Errorf("%s: a version they may not get: %d %v, want 404", tok, status, got)
		}
		// no version is named: what the request itself would be told, and a table of values that is there to be asked
		if status, got := a.evaluated(tok, refunds, `{"record_id":"`+refund+`","action":"approve"}`); status != 200 || got["row"] != "all" {
			t.Errorf("%s: the version in force on a stored record: %d %v", tok, status, got)
		}
		if status, got := a.evaluated(tok, level, `{"inputs":{"score":9}}`); status != 200 || got["row"] != "high" {
			t.Errorf("%s: the table of values in force: %d %v", tok, status, got)
		}
	}
	var open string
	a.opened(func() {
		open = strings.TrimPrefix(a.draft(refunds, "open", permTable("", row("all", "allow", actionIn(`"get"`)))), "/decision_versions/")
	})
	if status, got := a.evaluated("ann", refunds, `{"version_id":"`+open+`","action":"get","record":{"amount":1},"facts":{"$actor.id":"bob"}}`); status != 200 || got["effect"] != "allow" {
		t.Errorf("a version whose table a row shows her: %d %v", status, got)
	}
}

// Nobody is a visitor, as whoever comes with no sign-in is: only a row that is marked for them lets them in. In an application with no
// sign-in nobody is none, which the body says.
func TestAnEvaluateForNobodyIsAVisitors(t *testing.T) {
	t.Parallel()
	a := newJudged(t)
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))))
	var refunds string
	a.opened(func() { refunds = a.decision("refunds-access", "refund") })
	asked := func(when, more, facts string) map[string]any {
		t.Helper()
		var version string
		a.opened(func() {
			version = strings.TrimPrefix(a.draft(refunds, "a draft", permTable("", `{"key":"reads","when":`+when+`,"then":{"effect":"allow"}`+more+`}`)), "/decision_versions/")
		})
		status, got := a.evaluated("ann", refunds, `{"version_id":"`+version+`","action":"get","record":{"amount":1},"facts":`+facts+`}`)
		if status != 200 {
			t.Errorf("%s of %s: %d %v", facts, when, status, got)
		}
		return got
	}
	const read = `{"field":"$request.action","in":["get"]}`
	for name, c := range map[string]struct{ when, more, facts, effect string }{
		"nobody, a row for whoever signs in": {read, "", `{"$actor.id":null}`, "deny"},
		"nobody, a row for visitors too":     {read, `,"anonymous":true`, `{"$actor.id":null}`, "allow"},
		"nobody, who says to be a visitor":   {read, "", `{"$actor.id":null,"$request.anonymous":true}`, "deny"},
		"bob":                                {read, "", `{"$actor.id":"bob"}`, "allow"},
		"nobody, in an app with no sign-in":  {read, "", `{"$actor.id":null,"$request.anonymous":false}`, "allow"},
	} {
		if got := asked(c.when, c.more, c.facts); got["effect"] != c.effect {
			t.Errorf("%s: %v, want %s", name, got, c.effect)
		}
	}
}

// Priced has an amount as an invoice has it, a decimal.
type Priced struct{ z0.Schema }

func (Priced) Fields() []z0.Field {
	return []z0.Field{z0.Decimal("amount", 10, 2), z0.Int("lines").Optional(), z0.Date("due").Optional()}
}

// A number is taken for a decimal, as a condition takes one, and a value of another form is refused with where it stands and the form that works.
func TestAnEvaluateTakesANumberForADecimal(t *testing.T) {
	t.Parallel()
	a := newJudgedBy(t, verify, Priced{})
	a.engineTables(permTable("", row("editors", "allow", actionIn(versionActions))))
	var priced, version string
	a.opened(func() {
		priced = a.decision("priced-access", "priced")
		version = strings.TrimPrefix(a.draft(priced, "up to 100", permTable("", row("small", "allow", `{"all":[{"field":"amount","lte":100},{"field":"$old.amount","lte":100}]}`)+","+
			row("lines", "deny", `{"field":"lines","gt":5}`)+","+row("late", "deny", `{"field":"due","lt":"2026-01-01"}`))), "/decision_versions/")
	})
	for name, c := range map[string]struct {
		record, old, effect, says string
	}{
		"numbers":           {`"amount":80`, `"amount":80.5`, "allow", ""},
		"texts":             {`"amount":"80.00"`, `"amount":"80"`, "allow", ""},
		"a number over it":  {`"amount":100.01`, `"amount":80`, "deny", ""},
		"a word":            {`"amount":"much"`, `"amount":80`, "", `record/amount is not a decimal number in a string, such as "12.50"`},
		"of the old record": {`"amount":80`, `"amount":true`, "", "old/amount is not"},
		"a day":             {`"amount":80,"due":"soon"`, `"amount":80`, "", "record/due is not a calendar day, such as 2026-11-28"},
		"a whole number":    {`"amount":80,"lines":1.5`, `"amount":80`, "", "record/lines is not a whole number"},
	} {
		filled := func(of string) string {
			for _, more := range []string{`"lines":1`, `"due":"2026-06-01"`} {
				if !strings.Contains(of, strings.SplitN(more, ":", 2)[0]) {
					of += "," + more
				}
			}
			return of
		}
		status, got := a.evaluated("ann", priced, `{"version_id":"`+version+`","action":"patch","record":{`+filled(c.record)+`},"old":{`+filled(c.old)+`}}`)
		detail, _ := got["detail"].(string)
		if c.says == "" && (status != 200 || got["effect"] != c.effect) || c.says != "" && (status != 400 || !strings.Contains(detail, c.says)) {
			t.Errorf("%s: %d %v, want %s %s", name, status, got, c.effect, c.says)
		}
	}
}
