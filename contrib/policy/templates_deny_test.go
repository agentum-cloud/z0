// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// anotherTable adds, to the bytes of a document, a table of allow rows for res that another module or a careless edit could add: the
// rows say only what is in when, over the columns action, kind and direct.
func anotherTable(t *testing.T, b []byte, res string, when ...map[string]any) Document {
	t.Helper()
	return edit(t, b, func(m map[string]any) {
		var rows []any
		for i, w := range when {
			rows = append(rows, map[string]any{"key": "extra-" + string(rune('a'+i)), "title": "extra", "effect": "allow", "when": w})
		}
		col := func(k, src, f string) map[string]any {
			return map[string]any{"key": k, "title": k, "source": src, "field": f}
		}
		m["tables"] = append(m["tables"].([]any), map[string]any{
			"key": "extra-" + res, "title": "extra", "resource": res, "rows": rows,
			"columns": []any{col("action", "$request", "action"), col("kind", "$request", "kind"), col("direct", "$actor", "direct")},
		})
	})
}

var approvalCallers = []struct {
	who    string
	req    z0.Request
	direct bool
}{
	{"a person who acts for themselves", z0.Request{Actor: "ann", Kind: z0.KindPerson}, true},
	{"a person through an agent", z0.Request{Actor: "ann", Kind: z0.KindPerson, Via: "bot"}, false},
	{"an agent", z0.Request{Actor: "bot", Kind: z0.KindAgent}, false},
	{"a service", z0.Request{Actor: "svc", Kind: z0.KindService}, false},
	{"a service that runs for a person", z0.Request{Actor: "ann", Kind: z0.KindService, Via: "flow"}, false},
	{"no actor", z0.Request{Kind: z0.KindPerson}, false},
	{"the system principal", z0.Request{Kind: z0.KindSystem}, false},
	{"the anonymous visitor", z0.Request{Anonymous: true}, false},
}

func evalDoc(t *testing.T, d Document, res string, op z0.Op, move string, req z0.Request, rec map[string]any) bool {
	t.Helper()
	req.Resource, req.Op, req.Move, req.At = res, op, move, time.Now()
	a, err := d.Eval(tplCatalogue(), nil, req, rec)
	if err != nil || a.Closed != "" {
		t.Fatalf("%v %q", err, a.Closed)
	}
	return a.Allow
}

// TestDocumentEvalSettingsApprovalDenyRowsBeatAnExtraAllowRow tests the document evaluator (Document.Eval, the check, a flow run's step); the
// engine reads the same deny rows for the confirm and the reject of the setting resource, see TestEngineSettingsApprovalDenyRowsRefuseTheSettingsMoves. Another table that allows a confirm or a reject to a service, an agent, a person
// through an agent, or to every caller, does not make Eval allow it to anyone but a person who acts for themselves.
func TestDocumentEvalSettingsApprovalDenyRowsBeatAnExtraAllowRow(t *testing.T) {
	_, b := expandDoc(t, prov("settings-approval", nil), prov("person-only", nil))
	plain := map[string]any{"redacted": false}
	for name, when := range map[string][]map[string]any{
		"a row for services":             {{"action": map[string]any{"in": names("confirm", "reject")}, "kind": map[string]any{"eq": "service"}}},
		"a row for agents":               {{"action": map[string]any{"in": names("confirm", "reject")}, "kind": map[string]any{"eq": "agent"}}},
		"a row for a person through one": {{"action": map[string]any{"in": names("confirm", "reject")}, "kind": map[string]any{"eq": "person"}, "direct": map[string]any{"eq": false}}},
		"a row for the action alone":     {{"action": map[string]any{"in": names("confirm", "reject")}}},
		"a row for the system principal": {{"action": map[string]any{"in": names("confirm", "reject")}, "kind": map[string]any{"eq": "system"}}},
		"one row each for the kinds":     {{"action": map[string]any{"eq": "confirm"}, "kind": map[string]any{"eq": "service"}}, {"action": map[string]any{"eq": "reject"}, "kind": map[string]any{"eq": "agent"}}},
	} {
		d := anotherTable(t, b, "setting", when...)
		for _, c := range approvalCallers {
			for _, move := range []string{"confirm", "reject"} {
				if got := evalDoc(t, d, "setting", z0.OpPatch, move, c.req, plain); got != c.direct {
					t.Errorf("%s, with %s: %s does %s: %v, want %v", name, "the template", c.who, move, got, c.direct)
				}
			}
		}
	}
}

// TestTemplateFlowApprovalDenyRowsBeatAnExtraAllowRow: the same for the activation of a high-impact flow.
func TestTemplateFlowApprovalDenyRowsBeatAnExtraAllowRow(t *testing.T) {
	_, b := expandDoc(t, prov("flow-approval", nil), prov("person-only", nil))
	high, plain := map[string]any{"high_impact": true}, map[string]any{"high_impact": false}
	for name, when := range map[string][]map[string]any{
		"a row for services":             {{"action": map[string]any{"eq": "activate"}, "kind": map[string]any{"eq": "service"}}},
		"a row for agents":               {{"action": map[string]any{"eq": "activate"}, "kind": map[string]any{"eq": "agent"}}},
		"a row for a person through one": {{"action": map[string]any{"eq": "activate"}, "kind": map[string]any{"eq": "person"}, "direct": map[string]any{"eq": false}}},
		"a row for the action alone":     {{"action": map[string]any{"eq": "activate"}}},
	} {
		d := anotherTable(t, b, "flow_version", when...)
		for _, c := range approvalCallers {
			if got := evalDoc(t, d, "flow_version", z0.OpPatch, "activate", c.req, high); got != c.direct {
				t.Errorf("%s: %s activates a high-impact flow: %v, want %v", name, c.who, got, c.direct)
			}
		}
	}
	// a flow that is not high impact is not caught by the deny rows: the extra row for agents lets an agent activate it
	d := anotherTable(t, b, "flow_version", map[string]any{"action": map[string]any{"eq": "activate"}, "kind": map[string]any{"eq": "service"}})
	if !evalDoc(t, d, "flow_version", z0.OpPatch, "activate", z0.Request{Actor: "svc", Kind: z0.KindService}, plain) {
		t.Error("the deny rows of the approval stop a service from activating an ordinary flow")
	}
}

// TestDocumentEvalSettingsApprovalDenyRowDoesNotBlockReadsOrOtherActions tests Document.Eval only: the deny rows are for confirm and reject
// only; a read, a patch and a create that another row allows to a service stay allowed.
func TestDocumentEvalSettingsApprovalDenyRowDoesNotBlockReadsOrOtherActions(t *testing.T) {
	_, b := expandDoc(t, prov("settings-approval", nil), prov("person-only", nil))
	d := anotherTable(t, b, "setting", map[string]any{"action": map[string]any{"in": names("read", "patch", "create")}, "kind": map[string]any{"eq": "service"}})
	plain := map[string]any{"redacted": false}
	svc := z0.Request{Actor: "svc", Kind: z0.KindService}
	for _, w := range []struct {
		op   z0.Op
		move string
	}{{z0.OpGet, ""}, {z0.OpList, ""}, {z0.OpPatch, ""}, {z0.OpCreate, ""}} {
		if !evalDoc(t, d, "setting", w.op, w.move, svc, plain) {
			t.Errorf("a service, allowed by another row, is refused for op %v: the deny rows reach past confirm and reject", w.op)
		}
	}
}

// TestEngineSettingsApprovalDenyRowsRefuseTheSettingsMoves pins where the guarantee lives for the resource of contrib/settings: the engine
// judges settings.confirm and settings.reject by the meta rows AND the deny rows of z0/settings-approval, so with meta rows that list the
// moves without person_only an agent, and a person through an agent, are still refused by the deny rows; with those two rows taken out they
// confirm (the meta rows allow it, a table never allows). A person who acts for themselves confirms either way, and the proposer withdraws.
func TestEngineSettingsApprovalDenyRowsRefuseTheSettingsMoves(t *testing.T) {
	_, b := expandDoc(t, prov("settings-approval", map[string]any{"resource": "setting"}), prov("person-only", nil))
	seedWith := func(meta string, dropDeny bool) string {
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		var rows any
		if err := json.Unmarshal([]byte(meta), &rows); err != nil {
			t.Fatal(err)
		}
		m["meta"] = rows
		delete(m, "templates")
		if dropDeny {
			for _, tb := range m["tables"].([]any) {
				tb := tb.(map[string]any)
				var keep []any
				for _, r := range tb["rows"].([]any) {
					if r := r.(map[string]any); r["effect"] != "deny" || !strings.HasSuffix(r["key"].(string), "decides") {
						keep = append(keep, r)
					}
				}
				tb["rows"] = keep
			}
		}
		seed, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(seed)
	}
	scopes := WithScopes("settings:reveal", "settings:read", "settings:update")

	n := 0
	proposeBy := func(a *setApp, tok string) string { // one more proposal, under a key of its own
		n++
		code, m := a.call(tok, "POST", "/settings", `{"key":"shop.api.rate`+string(rune('0'+n))+`","value":"5"}`)
		if code != 201 {
			t.Fatalf("%s proposes: %d %v", tok, code, m)
		}
		return "/settings/" + m["id"].(string)
	}
	for name, seed := range map[string]string{"no person_only": seedWith(metaSettingsOne, false), "person_only": seedWith(metaSettingsFour, false)} {
		a := newSettingsAppWith(t, seed, true, scopes)
		p := proposeBy(a, "ann")
		for _, tok := range []string{"bot", "viaann"} {
			if c := a.confirm(tok, p); c != 403 {
				t.Errorf("%s: %s confirms past the deny rows: %d, want 403", name, tok, c)
			}
			if c := a.reject(tok, p); c != 403 {
				t.Errorf("%s: %s rejects past the deny rows: %d, want 403", name, tok, c)
			}
		}
		if c := a.confirm("bob", p); c != 200 {
			t.Errorf("%s: a person who acts for themselves confirms: %d, want 200", name, c)
		}
		if c := a.reject("bot", proposeBy(a, "bot")); c != 200 {
			t.Errorf("%s: an agent withdraws its own proposal: %d, want 200", name, c)
		}
	}

	bare := newSettingsAppWith(t, seedWith(metaSettingsOne, true), true, scopes) // the meta rows allow, no row denies
	for _, tok := range []string{"bot", "viaann"} {
		if c := bare.confirm(tok, proposeBy(bare, "ann")); c != 200 {
			t.Errorf("no deny row, no person_only: %s confirms: %d, want 200", tok, c)
		}
	}
}
