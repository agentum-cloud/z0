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
	all := func(string, model.JudgeFunc) model.JudgeFunc {
		return func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil }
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

// activation is the request that puts a version in force: the action of its decision, with the ETag the decision has now.
type activation struct{ path, body, etag string }

// activation reads the decision of the version at path (as ann, with no judging of the reads in an app that has a judge to open).
func (a decisionsAPI) activation(version string) activation {
	a.t.Helper()
	_, got, _ := send(a.t, "ann", "GET", a.url+version, "")
	var v struct {
		DecisionID string `json:"decision_id"`
	}
	if err := json.Unmarshal([]byte(got), &v); err != nil || v.DecisionID == "" {
		a.t.Fatalf("read %s: %s", version, got)
	}
	_, _, h := send(a.t, "ann", "GET", a.url+"/decisions/"+v.DecisionID, "")
	return activation{"/decisions/" + v.DecisionID + "/activate", `{"active_version_id":"` + strings.TrimPrefix(version, "/decision_versions/") + `"}`, h.Get("ETag")}
}

// do sends the activation as ann and demands the status and each text in the answer.
func (a decisionsAPI) do(x activation, status int, texts ...string) map[string]any {
	a.t.Helper()
	code, got, _ := send(a.t, "ann", "POST", a.url+x.path, x.body, "If-Match", x.etag)
	if code != status {
		a.t.Fatalf("POST %s %s: %d, want %d: %s", x.path, x.body, code, status, got)
	}
	for _, s := range texts {
		if !strings.Contains(got, s) {
			a.t.Fatalf("POST %s %s: no %q in %s", x.path, x.body, s, got)
		}
	}
	var rec map[string]any
	_ = json.Unmarshal([]byte(got), &rec)
	return rec
}

// activate puts the version at path in force, the action of its decision.
func (a decisionsAPI) activate(status int, version string, texts ...string) map[string]any {
	a.t.Helper()
	return a.do(a.activation(version), status, texts...)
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
	t.Parallel()
	a := newDecisions(t)
	refunds, level := a.decision("refunds-access", "refund"), a.decision("approval-level", "")
	versions := a.decision("tables-access", "decision_version")

	// the tables of the refunds, and the documented four-eyes rows (ne with a reference in the where of an aggregate)
	a.want(201, "POST", "/decision_versions", versionOf(refunds, permTable(
		`[{"name":"approvals","value":{"count":{"resource":"refund_approval","where":{"all":[{"field":"refund_id","eq":{"ref":"$record.id"}},{"field":"refund_version","eq":{"ref":"$old.version"}}]}}}}]`,
		`{"key":"small","when":{"all":[{"field":"$request.action","eq":"update"},{"field":"amount","lte":500},{"field":"$input.approvals","gte":1}]},"then":{"effect":"allow"}}`)))
	a.want(201, "POST", "/decision_versions", versionOf(versions, permTable("",
		`{"key":"creator-only","when":{"all":[{"field":"$request.action","in":["delete"]},{"field":"created_by","ne":{"ref":"$actor.id"}}]},"then":{"effect":"deny"}}`)))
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

// A read correlated with the record that no index narrows is refused at save; one that reads no record is a warning, kept on
// the version, whose warnings a client never writes.
func TestAnUnindexedReadIsRefusedOrWarnedAtSave(t *testing.T) {
	t.Parallel()
	a := newDecisions(t, IndexedApproval{})
	refunds := a.decision("refunds-access", "refund")
	read := func(res, eq string) string { // a row of the reads: one of every action would warn write_after_decided too (refund's approved)
		return permTable(`[{"name":"n","value":{"count":{"resource":"`+res+`","where":{"field":"refund_version","eq":`+eq+`}}}}]`,
			`{"key":"k","when":{"all":[{"field":"$input.n","gte":1},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`)
	}
	a.want(422, "POST", "/decision_versions", versionOf(refunds, read("refund_approval", `{"ref":"$record.amount"}`)),
		"unindexed_read", "/inputs/0", "refund_approval", "refund_version", "z0.Fields")
	if v := a.want(201, "POST", "/decision_versions", versionOf(refunds, read("indexed_approval", `{"ref":"$record.amount"}`))); v["warnings"] != nil {
		t.Fatalf("an indexed read warns: %v", v["warnings"])
	}
	one := func(v map[string]any) {
		t.Helper()
		ws, _ := v["warnings"].([]any)
		if w, _ := ws[0].(map[string]any); len(ws) != 1 || w["code"] != "unindexed_read" || w["field"] != "/inputs/0" {
			t.Fatalf("want one unindexed_read warning at /inputs/0: %v", v["warnings"])
		}
	}
	mine := `"warnings":[{"code":"mine","field":"","detail":""}],"table"`
	a.want(400, "POST", "/decision_versions", strings.Replace(versionOf(refunds, read("refund_approval", "3")), `"table"`, mine, 1), "generated") // warnings are the save's, never a client's
	v := a.want(201, "POST", "/decision_versions", versionOf(refunds, read("refund_approval", "3")))
	one(v)
	id := v["id"].(string)
	one(a.want(200, "GET", "/decision_versions/"+id, ""))
}

// Capped has a name no index leads and a seat that one does; Roster is what a list of names is read from.
type Capped struct{ z0.Schema }

func (Capped) Fields() []z0.Field {
	return []z0.Field{z0.Enum("name").Values("ann", "bob"), z0.Enum("seat").Values("ann", "bob").Filter()}
}

type Roster struct{ z0.Schema }

func (Roster) Fields() []z0.Field { return []z0.Field{z0.Enum("who").Values("ann", "bob").Filter()} }

// A List binds the members of an uncorrelated list and PostgreSQL answers each branch of an OR by its own index, so an allow row of a
// get or a list that tests `F in` such a list warns unindexed_read when F leads no index; an indexed F, and a row of a write, do not.
func TestAnInOfAListOnAnUnindexedColumnIsWarnedAtSave(t *testing.T) {
	t.Parallel()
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
		if w, _ := ws[0].(map[string]any); w["code"] != "unindexed_read" || w["field"] != "/rows/0/when" || !strings.Contains(w["detail"].(string), `z0.Fields("name")`) {
			t.Errorf("%s: want one unindexed_read warning at /rows/0/when: %v", c.name, ws)
		}
	}
}

// An index of created_by does not serve it beside a list of ids, which it is read in lower case for: such a row is warned with the index or without it, and is
// told of no declaration that would not help. Beside a list of who wrote it is compared as it is, and its index serves.
// Law: Intersects.bare_column_exact_iff
func TestWhoWroteInAListOfIDsIsWarnedAtSave(t *testing.T) {
	t.Parallel()
	a := newDecisions(t, Folder{}, Team{}, Share{}, Signed{})
	d := a.decision("signed-access", "signed")
	for list, warns := range map[string]bool{"people": true, "makers": false} {
		inputs := `[{"name":"people","value":{"values":{"resource":"share","field":"folder_id","where":{"field":"folder_id","eq":"11111111-1111-4111-8111-111111111111"}}}},
			{"name":"makers","value":{"values":{"resource":"signed","field":"created_by","where":{"field":"created_by","eq":"ann"}}}}]`
		v := a.want(201, "POST", "/decision_versions", versionOf(d, permTable(inputs, row("k", "allow", `{"field":"created_by","in":{"ref":"$input.`+list+`"}}`))))
		b, _ := json.Marshal(v["warnings"])
		if got := strings.Contains(string(b), "/rows/0/when"); got != warns || strings.Contains(string(b), "z0.Fields") || warns && !strings.Contains(string(b), "outside the migrations: CREATE INDEX CONCURRENTLY ON signeds (lower(created_by)) WHERE deleted_at IS NULL") {
			t.Errorf("in $input.%s: warns %v, want %v: %s", list, got, warns, b)
		}
	}
}

// A count by one id is saved where the column of the ids is that of the records that are counted, whose index serves it for each record of a list. The other way round who
// wrote it is read in lower case, which its index does not serve: refused, and told of no index to declare. Who wrote both is compared as it is.
func TestACountByWhoWroteIsSavedWhereAnIndexServes(t *testing.T) {
	t.Parallel()
	a := newDecisions(t, Folder{}, Team{}, Share{}, Signed{})
	d := a.decision("signed-access", "signed")
	count := func(resource, where string) string {
		return versionOf(d, permTable(`[{"name":"n","value":{"count":{"resource":"`+resource+`","where":`+where+`}}}]`, row("k", "allow", `{"field":"$input.n","gte":1}`)))
	}
	a.want(201, "POST", "/decision_versions", count("share", `{"field":"folder_id","eq":{"ref":"$record.created_by"}}`))
	a.want(201, "POST", "/decision_versions", count("signed", `{"field":"created_by","eq":{"ref":"$record.created_by"}}`))
	got := a.want(422, "POST", "/decision_versions", count("signed", `{"field":"created_by","eq":{"ref":"$record.id"}}`), "unindexed_read", "who wrote it is read in lower case beside one, does not narrow")
	if detail, _ := got["detail"].(string); strings.Contains(detail, "z0.Fields") {
		t.Errorf("it is told of an index that would not help: %s", detail)
	}
	a.want(422, "POST", "/decision_versions", count("signed", `{"field":"created_by","ne":{"ref":"$record.id"}}`), "unindexed_read")
	a.want(422, "POST", "/decision_versions", count("signed", `{"field":"created_by","gt":{"ref":"$record.id"}}`), "kind_mismatch")
}

// Signed has an index of who wrote it.
type Signed struct{ z0.Schema }

func (Signed) Fields() []z0.Field  { return []z0.Field{z0.String("title").MaxLen(20)} }
func (Signed) Indexes() []z0.Index { return []z0.Index{z0.Fields("created_by")} }

func TestOnePermissionTablePerResource(t *testing.T) {
	t.Parallel()
	a := newDecisions(t)
	id := a.decision("refunds-access", "refund")
	a.want(409, "POST", "/decisions", `{"name":"second","resource":"refund"}`, "unique_conflict")
	a.want(409, "POST", "/decisions", `{"name":"refunds-access"}`, "unique_conflict")
	a.want(400, "PATCH", "/decisions/"+id, `{"resource":"refund_approval"}`)
	value := a.decision("level", "")
	a.want(400, "PATCH", "/decisions/"+value, `{"resource":"refund_approval"}`)
	a.want(200, "PATCH", "/decisions/"+id, `{"title":"Refunds"}`)
}

// A decision table in the new format reads the two lists, values and path, in its inputs; they are saved as any input is.
func TestDecisionVersionSavesValuesAndPath(t *testing.T) {
	t.Parallel()
	a := newDecisions(t, Folder{})
	d := a.decision("refunds-access", "refund")
	inputs := `[{"name":"approved","value":{"values":{"resource":"refund_approval","field":"refund_id","where":{"field":"refund_version","eq":1}}}},
		{"name":"above","value":{"path":{"resource":"folder","edge":"parent_id","from":{"ref":"$actor.id"}}}}]`
	rows := row("mine", "allow", `{"field":"id","in":{"ref":"$input.approved"}}`) + "," +
		row("frozen", "deny", `{"field":"id","in":{"ref":"$input.above"}}`)
	a.want(201, "POST", "/decision_versions", versionOf(d, permTable(inputs, rows)))
	a.want(422, "POST", "/decision_versions", versionOf(d, permTable(strings.Replace(inputs, "parent_id", "name", 1), rows)), "hook_refused")
}
