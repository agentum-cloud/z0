// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/model"
)

type Refund struct{ z0.Schema }

// Refund and RefundApproval are repeated in testdata/ddldecisions: change both and regenerate testdata/schema_decisions.sql.
func (Refund) Fields() []z0.Field {
	return []z0.Field{z0.Int("amount"), z0.Enum("status").Values("pending", "approved").Default("pending").Filter()}
}
func (Refund) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("pending")}
}

type RefundApproval struct{ z0.Schema }

func (RefundApproval) Fields() []z0.Field { return []z0.Field{z0.Int("refund_version")} }
func (RefundApproval) Edges() []z0.Edge   { return []z0.Edge{z0.To("refund", Refund{})} }

// decisionsAPI is an app of the decision tables whose rules allow everything: what is refused here is refused by the kernel.
type decisionsAPI struct {
	t   *testing.T
	url string
}

func newDecisions(t *testing.T, more ...z0.Interface) decisionsAPI {
	t.Helper()
	schemas, _, err := decisions(append([]z0.Interface{Refund{}, RefundApproval{}}, more...))
	if err != nil {
		t.Fatal(err)
	}
	all := func(string, model.Rule) model.Rule {
		return func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }
	}
	auth := z0.WithAuth(aud, verify, "https://idp.test")
	app, _, err := assembleAround(all, schemas, pgFor(t, schemas, auth), auth)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return decisionsAPI{t, ts.URL}
}

// want sends the request, with the ETag of the record for a path to one, and demands the status and each text in the answer.
func (a decisionsAPI) want(status int, method, path, body string, texts ...string) map[string]any {
	a.t.Helper()
	return a.by("ann", status, method, path, body, texts...)
}

// by is want for the holder of the token tok.
func (a decisionsAPI) by(tok string, status int, method, path, body string, texts ...string) map[string]any {
	a.t.Helper()
	var hdr []string
	if method == "PATCH" || method == "DELETE" || strings.Count(path, "/") == 3 {
		record := strings.Join(strings.Split(path, "/")[:3], "/")
		_, _, h := send(a.t, tok, "GET", a.url+record, "")
		hdr = []string{"If-Match", h.Get("ETag")}
	}
	code, got, _ := send(a.t, tok, method, a.url+path, body, hdr...)
	if code != status {
		a.t.Fatalf("%s: %s %s %s: %d, want %d: %s", tok, method, path, body, code, status, got)
	}
	for _, s := range texts {
		if !strings.Contains(got, s) {
			a.t.Fatalf("%s %s %s: no %q in %s", method, path, body, s, got)
		}
	}
	var rec map[string]any
	if code != http.StatusNoContent {
		if err := json.Unmarshal([]byte(got), &rec); err != nil {
			a.t.Fatal(err)
		}
	}
	return rec
}

func (a decisionsAPI) decision(name, resource string) string {
	a.t.Helper()
	body := map[string]string{"name": name}
	if resource != "" {
		body["resource"] = resource
	}
	b, _ := json.Marshal(body)
	return a.want(201, "POST", "/decisions", string(b))["id"].(string)
}

func versionOf(decision, table string) string {
	return `{"decision_id":"` + decision + `","table":` + table + `}`
}

func permTable(inputs, rows string) string {
	if inputs != "" {
		inputs = `"inputs":` + inputs + `,`
	}
	return `{"hit":"PRIORITY",` + inputs + `"outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],` +
		`"default":{"effect":"deny"},"rows":[` + rows + `]}`
}

const anyRow = `{"key":"all","then":{"effect":"allow"}}`

const levelTable = `{"hit":"FIRST","inputs":[{"name":"amount","type":"decimal"}],"outputs":[{"name":"level","type":"int"}],"default":{"level":1},` +
	`"rows":[{"key":"large","when":{"field":"$input.amount","gt":10000},"then":{"level":3}}]}`

func TestDecisionVersionSaveCheck(t *testing.T) {
	a := newDecisions(t)
	refunds, level := a.decision("refunds-access", "refund"), a.decision("approval-level", "")
	versions := a.decision("tables-access", "decision_version")

	// the tables of the draft §4, and the documented four-eyes rows (plan-155 O5: ne with a reference in the where of an aggregate)
	a.want(201, "POST", "/decision_versions", versionOf(refunds, permTable(
		`[{"name":"approvals","value":{"count":{"resource":"refund_approval","where":{"all":[{"field":"refund_id","eq":{"ref":"$record.id"}},{"field":"refund_version","eq":{"ref":"$old.version"}}]}}}}]`,
		`{"key":"small","when":{"all":[{"field":"$request.action","eq":"update"},{"field":"amount","lte":500},{"field":"$input.approvals","gte":1}]},"then":{"effect":"allow"}}`)))
	a.want(201, "POST", "/decision_versions", versionOf(versions, permTable(
		`[{"name":"others","value":{"count":{"resource":"decision_approval","where":{"all":[{"field":"decision_version_id","eq":{"ref":"$record.id"}},{"field":"record_version","eq":{"ref":"$old.version"}},{"field":"created_by","ne":{"ref":"$record.created_by"}}]}}}}]`,
		`{"key":"needs-another","when":{"all":[{"field":"$request.action","eq":"activate"},{"field":"$input.others","lt":1}]},"then":{"effect":"deny"}},`+
			`{"key":"creator-only","when":{"all":[{"field":"$request.action","in":["update","patch"]},{"field":"created_by","ne":{"ref":"$actor.id"}}]},"then":{"effect":"deny"}}`)))
	a.want(201, "POST", "/decision_versions", versionOf(level, levelTable))
	a.want(201, "POST", "/decision_versions", versionOf(level,
		`{"hit":"PRIORITY","outputs":[{"name":"level","values":["high","low"]}],"rows":[{"key":"k","when":{"field":"$request.kind","eq":"agent"},"then":{"level":"high"}}]}`))

	for name, c := range map[string]struct{ decision, table, at string }{
		"FIRST on a permission table":   {refunds, strings.Replace(permTable("", anyRow), "PRIORITY", "FIRST", 1), "/hit"},
		"a caller input on permissions": {refunds, permTable(`[{"name":"x","type":"int"}]`, anyRow), "/inputs/0"},
		"allow before deny":             {refunds, strings.Replace(permTable("", anyRow), `["deny","allow"]`, `["allow","deny"]`, 1), "/outputs"},
		"a default that allows":         {refunds, strings.Replace(permTable("", anyRow), `"default":{"effect":"deny"}`, `"default":{"effect":"allow"}`, 1), "/default"},
		"an unknown field":              {refunds, permTable("", `{"key":"k","when":{"field":"nothing","eq":1},"then":{"effect":"allow"}}`), "/rows/0"},
		"an unknown resource read":      {refunds, permTable(`[{"name":"n","value":{"count":{"resource":"nothing","where":{"field":"id","ne":null}}}}]`, anyRow), "/inputs"},
		"a value of the wrong kind":     {level, strings.Replace(levelTable, `{"level":3}`, `{"level":"3"}`, 1), "/rows/0/then/level"},
		"no value for the output":       {level, strings.Replace(levelTable, `{"level":3}`, `{}`, 1), "/rows/0/then/level"},
		"an unknown type of an input":   {level, strings.Replace(levelTable, `"type":"decimal"`, `"type":"money"`, 1), "/inputs/0/type"},
		"an input compared as another":  {level, strings.Replace(levelTable, `"type":"decimal"`, `"type":"bool"`, 1), "/rows/0/when"},
		"a record field of no resource": {level, strings.Replace(levelTable, `"$input.amount"`, `"amount"`, 1), "/rows/0/when"},
		"PRIORITY with nothing ranked":  {level, strings.Replace(levelTable, "FIRST", "PRIORITY", 1), "/outputs"},
	} {
		code, body, _ := send(t, "ann", "POST", a.url+"/decision_versions", versionOf(c.decision, c.table))
		if code != 422 || !strings.Contains(body, c.at) {
			t.Errorf("%s: %d, want 422 at %s: %s", name, code, c.at, body)
		}
	}
	a.want(422, "POST", "/decisions", `{"name":"x","resource":"nothing"}`, "no resource")
}

// IndexedApproval is RefundApproval with an index on refund_version.
type IndexedApproval struct{ z0.Schema }

func (IndexedApproval) Fields() []z0.Field  { return []z0.Field{z0.Int("refund_version")} }
func (IndexedApproval) Indexes() []z0.Index { return []z0.Index{z0.Fields("refund_version")} }

// 15.7 S11: a read correlated with the record that no index narrows is refused at save; one that reads no record is a warning, kept on
// the version, whose warnings a client never writes.
func TestAnUnindexedReadIsRefusedOrWarnedAtSave(t *testing.T) {
	a := newDecisions(t, IndexedApproval{})
	refunds := a.decision("refunds-access", "refund")
	read := func(res, eq string) string {
		return permTable(`[{"name":"n","value":{"count":{"resource":"`+res+`","where":{"field":"refund_version","eq":`+eq+`}}}}]`,
			`{"key":"k","when":{"field":"$input.n","gte":1},"then":{"effect":"allow"}}`)
	}
	a.want(422, "POST", "/decision_versions", versionOf(refunds, read("refund_approval", `{"ref":"$record.amount"}`)),
		"unindexed_read", "/inputs/0", "refund_approval", "refund_version", "z0.Fields")
	if v := a.want(201, "POST", "/decision_versions", versionOf(refunds, read("indexed_approval", `{"ref":"$record.amount"}`))); v["warnings"] != nil {
		t.Fatalf("an indexed read warns: %v", v["warnings"])
	}
	one := func(v map[string]any) {
		t.Helper()
		ws, _ := v["warnings"].([]any)
		if w, _ := ws[0].(map[string]any); len(ws) != 1 || w["code"] != "unindexed_read" || w["pointer"] != "/inputs/0" {
			t.Fatalf("want one unindexed_read warning at /inputs/0: %v", v["warnings"])
		}
	}
	mine := `"warnings":[{"code":"mine","pointer":"","detail":""}],"table"`
	a.want(400, "POST", "/decision_versions", strings.Replace(versionOf(refunds, read("refund_approval", "3")), `"table"`, mine, 1), "generated") // warnings are the save's, never a client's
	v := a.want(201, "POST", "/decision_versions", versionOf(refunds, read("refund_approval", "3")))
	one(v)
	id := v["id"].(string)
	one(a.want(200, "GET", "/decision_versions/"+id, ""))
	a.want(400, "PATCH", "/decision_versions/"+id, `{"warnings":[],"reason":"edited"}`, "generated")
	one(a.want(200, "PATCH", "/decision_versions/"+id, `{"reason":"edited"}`))
}

// Capped has a name no index leads and a seat that one does; Roster is what a list of names is read from.
type Capped struct{ z0.Schema }

func (Capped) Fields() []z0.Field {
	return []z0.Field{z0.Enum("name").Values("ann", "bob"), z0.Enum("seat").Values("ann", "bob").Filter()}
}

type Roster struct{ z0.Schema }

func (Roster) Fields() []z0.Field { return []z0.Field{z0.Enum("who").Values("ann", "bob").Filter()} }

// RT89 Q1: a List binds the members of an uncorrelated list and PostgreSQL answers each branch of an OR by its own index, so an allow row of a
// get or a list that tests `F in` such a list warns unindexed_read when F leads no index; an indexed F, and a row of a write, do not.
func TestAnInOfAListOnAnUnindexedColumnIsWarnedAtSave(t *testing.T) {
	a := newDecisions(t, Roster{}, Capped{})
	capped := a.decision("capped-access", "capped")
	inputs := `[{"name":"x","value":{"values":{"resource":"roster","field":"who","where":{"field":"who","eq":"ann"}}}}]`
	row := func(field, action string) string {
		when := `{"field":"` + field + `","in":{"ref":"$input.x"}}`
		if action != "" {
			when = `{"all":[` + when + `,{"field":"$request.action","eq":"` + action + `"}]}`
		}
		return permTable(inputs, `{"key":"k","when":`+when+`,"then":{"effect":"allow"}}`)
	}
	for _, c := range []struct {
		name, field, action string
		warns               bool
	}{{"an unindexed column", "name", "", true}, {"of a list", "name", "list", true}, {"an indexed column", "seat", "", false}, {"of a write", "name", "update", false}} {
		v := a.want(201, "POST", "/decision_versions", versionOf(capped, row(c.field, c.action)))
		ws, _ := v["warnings"].([]any)
		if !c.warns {
			if len(ws) != 0 {
				t.Errorf("%s: warns: %v", c.name, ws)
			}
			continue
		}
		if len(ws) != 1 {
			t.Fatalf("%s: want one unindexed_read warning at /rows/0/when: %v", c.name, ws)
		}
		if w, _ := ws[0].(map[string]any); w["code"] != "unindexed_read" || w["pointer"] != "/rows/0/when" || !strings.Contains(w["detail"].(string), `z0.Fields("name")`) {
			t.Errorf("%s: want one unindexed_read warning at /rows/0/when: %v", c.name, ws)
		}
	}
}

func TestOnePermissionTablePerResource(t *testing.T) {
	a := newDecisions(t)
	id := a.decision("refunds-access", "refund")
	a.want(409, "POST", "/decisions", `{"name":"second","resource":"refund"}`, "unique_conflict")
	a.want(400, "PATCH", "/decisions/"+id, `{"resource":"refund_approval"}`)
	value := a.decision("level", "")
	a.want(400, "PATCH", "/decisions/"+value, `{"resource":"refund_approval"}`)
	a.want(200, "PATCH", "/decisions/"+id, `{"title":"Refunds"}`)
}

func TestActiveVersionNeverWrittenByAClient(t *testing.T) {
	a := newDecisions(t)
	other := `"00000000-0000-4000-8000-000000000001"`
	a.want(422, "POST", "/decisions", `{"name":"x","active_version_id":`+other+`}`, "active_version_id")
	id := a.decision("level", "")
	a.want(422, "PATCH", "/decisions/"+id, `{"active_version_id":`+other+`}`, "active_version_id")
}

func TestDraftOnlyEditable(t *testing.T) {
	a := newDecisions(t)
	d, other := a.decision("level", ""), a.decision("other", "")
	v := "/decision_versions/" + a.want(201, "POST", "/decision_versions", versionOf(d, levelTable))["id"].(string)
	edited := `{"table":` + strings.Replace(levelTable, "10000", "5", 1) + `}`
	a.want(200, "PATCH", v, edited)
	a.want(422, "PATCH", v, `{"table":{"hit":"NONE"}}`) // a draft is checked at every save
	a.want(422, "PATCH", v, `{"status":"active","table":`+levelTable+`}`, "only a draft")
	a.want(200, "POST", v+"/activate", "")
	a.want(422, "PATCH", v, `{"table":`+levelTable+`}`, "only a draft")
	a.want(422, "PATCH", v, `{"reason":"later"}`, "only a draft")
	a.want(400, "PATCH", v, `{"decision_id":"`+other+`"}`, "immutable") // the parent is an Immutable edge: the engine refuses it, not the version Hook
	a.want(422, "POST", v+"/retire", "", "never by itself")
	a.want(422, "DELETE", v, "", "in force")
	gone := "/decision_versions/" + a.want(201, "POST", "/decision_versions", versionOf(d, levelTable))["id"].(string)
	a.want(200, "POST", gone+"/discard", "")
	a.want(422, "PATCH", gone, edited, "only a draft")
	a.want(204, "DELETE", gone, "")
}

// An approval is one for each actor and content, never changed, and a withdrawn one never comes back (the version check is a row: TestAnApprovalOfAnotherVersionIsRefusedByTheRow).
func TestApprovalIsImmutableAndOnce(t *testing.T) {
	a := newDecisions(t)
	rec := a.want(201, "POST", "/decision_versions", versionOf(a.decision("level", ""), levelTable))
	id := rec["id"].(string)
	approval := func(version string) string {
		return `{"decision_version_id":"` + id + `","record_version":` + version + `}`
	}
	first := "/decision_approvals/" + a.want(201, "POST", "/decision_approvals", approval("1"))["id"].(string)
	a.want(409, "POST", "/decision_approvals", approval("1"), "unique_conflict")
	if code, body, _ := send(t, "bot", "POST", a.url+"/decision_approvals", approval("1")); code != 201 {
		t.Fatalf("another actor approves the same content: %d %s", code, body)
	}
	a.want(200, "PATCH", "/decision_versions/"+id, `{"reason":"edited"}`)
	a.want(201, "POST", "/decision_approvals", approval("2"))                 // this world allows all: the row stale-version is in the seeded one
	a.want(405, "PATCH", first, `{"reason":"changed"}`, "method_not_allowed") // Immutable: no update, patch or restore
	a.want(204, "DELETE", first, "")
	if code, body, _ := send(t, "ann", "POST", a.url+first+"/restore", "", "If-Match", `"2"`); code != 404 || !strings.Contains(body, "no_such_path") {
		t.Fatalf("a withdrawn approval came back: %d %s", code, body)
	}
}

// A decision table in the new format reads the two lists, values and path, in its inputs; they are saved as any input is.
func TestDecisionVersionSavesValuesAndPath(t *testing.T) {
	a := newDecisions(t, Folder{})
	d := a.decision("refunds-access", "refund")
	inputs := `[{"name":"approved","value":{"values":{"resource":"refund_approval","field":"refund_id","where":{"field":"refund_version","eq":1}}}},
		{"name":"above","value":{"path":{"resource":"folder","edge":"parent_id","from":{"ref":"$actor.id"}}}}]`
	rows := row("mine", "allow", `{"field":"id","in":{"ref":"$input.approved"}}`) + "," +
		row("frozen", "deny", `{"field":"id","in":{"ref":"$input.above"}}`)
	a.want(201, "POST", "/decision_versions", versionOf(d, permTable(inputs, rows)))
	a.want(422, "POST", "/decision_versions", versionOf(d, permTable(strings.Replace(inputs, "parent_id", "name", 1), rows)), "hook_refused")
}
