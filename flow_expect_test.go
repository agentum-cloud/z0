// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// A Shard is paid by a move whose Hook writes another shard: a write of the step's own resource below the step's own judgement.
type Shard struct{ Schema }

func (Shard) Fields() []Field {
	return []Field{String("note").MaxLen(20).Optional(), Enum("status").Values("open", "paid").Default("open")}
}
func (Shard) Actions() []Action { return []Action{Act("pay").Sets("status", "paid").From("open")} }
func (Shard) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Action != "pay" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("shard", map[string]any{"note": "shadow"})
		return err
	}
}

func init() { rowsOf[reflect.TypeOf(Shard{})] = "[" + allowRow + "]" }

// expectRows are the refund rows of TestARowTheStepExpects: people do everything, the flows of ids do everything, those of reads only get, and
// three deny rows refuse a pay: locked (an amount over 100, undetermined with none), frozen (the note frozen), and hidden (the note hidden, a
// get too). locked is named as, a rename.
func expectRows(ids, reads []string, locked string) string {
	in := func(l []string) string { b, _ := json.Marshal(l); return string(b) }
	return `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},` +
		`{"key":"flows","when":{"field":"$actor.id","in":` + in(ids) + `},"then":{"effect":"allow"}},` +
		`{"key":"reads","when":{"all":[{"field":"$actor.id","in":` + in(reads) + `},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}},` +
		`{"key":"` + locked + `","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"$old.amount","gt":100}]},"then":{"effect":"deny"}},` +
		`{"key":"frozen","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"$old.note","eq":"frozen"}]},"then":{"effect":"deny"}},` +
		`{"key":"hidden","when":{"all":[{"field":"$request.action","in":["get","pay"]},{"field":"note","eq":"hidden"}]},"then":{"effect":"deny"}}]`
}

// noOf is the outcome.no of the row of node.
func noOf(w *flowWorld, run, node string) map[string]any {
	o, _ := w.steps(run)[node]["outcome"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	return no
}

// TestARowTheStepExpects (19.8, FlowExpect): a call that lists {"row": k} takes a refusal by the row k of its target's table, judged before
// the send or in the send's own transaction, as its outcome: failed, kept as not_allowed with the row and the match's mark, read by the later
// steps as code and row, and nothing written. Every other refusal stays an incident: another row, the default (a lost grant), undetermined by
// the listed row, the read refused before the send, a nested write of the same table refused by the listed row (a Hook's), another table's
// refusal naming the key (a Hook's), a 403 with the row on the wire alone, and the row renamed. With no expect the same refusal is judged the
// same way and is an incident.
func TestARowTheStepExpects(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}, Bill{}, Stub{}, Shard{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
		refund := func(body string) string { return w.make("/refunds", body) }
		a, b, c, d := refund(`{"amount":200,"note":"a"}`), refund(`{"amount":40,"note":"b"}`), refund(`{"amount":40,"note":"frozen"}`), refund(`{"amount":40,"note":"frozen"}`)
		e, u, h, a2, f := refund(`{"amount":40,"note":"e"}`), refund(`{"note":"u"}`), refund(`{"amount":40,"note":"hidden"}`), refund(`{"amount":200,"note":"a2"}`), refund(`{"amount":40,"note":"f"}`)
		bill, shard := w.make("/bills", `{}`), w.make("/shards", `{"note":"l"}`)

		// the send's own transaction sees b over 100 (the check before it did not); f's 403 is the wire's alone, naming the row
		var once sync.Once
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "POST /refunds/" + b + "/pay":
				once.Do(func() {
					_, hd, _ := hdo(t, "GET", w.base+"/refunds/"+b, "")
					if code, _, body := hdo(t, "PATCH", w.base+"/refunds/"+b, `{"amount":200}`, "Content-Type", "application/merge-patch+json", "If-Match", hd.Get("ETag")); code != 200 {
						t.Errorf("patch b: %d %s", code, body)
					}
				})
			case "POST /refunds/" + f + "/pay":
				rw.Header().Set("Content-Type", "application/problem+json")
				rw.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(rw).Encode(map[string]any{"status": 403, "code": "forbidden", "decision": "refund", "row": "locked"})
				return
			}
			next.ServeHTTP(rw, r)
		})

		pay := func(res, id, expect string) string {
			return `{"stepId":"pay","operationId":"pay_` + res + `","parameters":{"id":"` + id + `"}` + expect + `}`
		}
		after := func(id, row string) string {
			return `{"stepId":"` + id + `","when":{"all":[{"field":"$steps.pay.code","eq":"not_allowed"},{"field":"$steps.pay.row","eq":"` + row + `"}]},"operationId":"create_refund","requestBody":{"amount":1,"note":"` + id + `"}}`
		}
		locked := `,"expect":[{"row":"locked"}]`
		flows := map[string]string{
			"before":     defOf(pay("refund", a, locked), after("before", "locked")),
			"send":       defOf(pay("refund", b, locked), after("send", "locked")),
			"two":        defOf(pay("refund", c, `,"expect":[{"row":"locked"},{"row":"frozen"}]`), after("two_locked", "locked"), after("two_frozen", "frozen")),
			"other_row":  defOf(pay("refund", d, locked), after("other_row", "frozen")),
			"lost":       defOf(pay("refund", e, locked)),
			"undecided":  defOf(pay("refund", u, locked)),
			"hidden":     defOf(pay("refund", h, `,"expect":[{"row":"hidden"}]`)),
			"none":       defOf(pay("refund", a2, "")),
			"forged":     defOf(pay("refund", f, locked)),
			"nested":     defOf(pay("shard", shard, locked)),
			"otherTable": defOf(pay("bill", bill, locked)),
		}
		fids, vids, granted := map[string]string{}, map[string]string{}, []string{}
		for name, def := range flows {
			fids[name], vids[name] = w.flow(name, def)
			if name != "lost" {
				granted = append(granted, fids[name])
			}
		}
		activate(t, w.app, "", Refund{}, expectRows(granted, []string{fids["lost"]}, "locked"))
		activate(t, w.app, "", Shard{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flow","when":{"all":[{"field":"$actor.id","eq":"`+fids["nested"]+`"},{"field":"$request.action","in":["get","pay","create"]}]},"then":{"effect":"allow"}},`+
			`{"key":"locked","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}}]`)
		activate(t, w.app, "", Bill{}, refundRows(fids["otherTable"]))
		activate(t, w.app, "", Stub{}, `[`+stubReads+`,{"key":"locked","when":{"field":"$request.action","eq":"create"},"then":{"effect":"deny"}}]`)

		runs := map[string]string{}
		for name := range flows {
			runs[name] = w.start(fids[name], vids[name], "bob", "", "k-"+name)
		}
		ends := map[string]string{}
		for name, run := range runs {
			ends[name] = w.ends(run)
		}

		// kept: before the send (refused_before_send_goes_on), in the send (gl_lock_race_goes_on), and which of two rows (two_rows_read_apart)
		for name, want := range map[string]map[string]string{"before": {"before": fl.StepCompleted}, "send": {"send": fl.StepCompleted},
			"two": {"two_locked": fl.StepSkipped, "two_frozen": fl.StepCompleted}} {
			run := runs[name]
			if ends[name] != fl.RunCompleted {
				t.Errorf("%s: the run is %s: %v", name, ends[name], w.steps(run))
				continue
			}
			no := noOf(w, run, "pay")
			row := "locked"
			if name == "two" {
				row = "frozen"
			}
			if statusOf(w, run, "pay") != fl.StepFailed || no["code"] != fl.IncidentNotAllowed || no["row"] != row || no[fl.ExpectedKey] != true || no["status"] != float64(403) || len(no) != 4 { // no table, version or near
				t.Errorf("%s: the step keeps %v", name, no)
			}
			for node, st := range want {
				if got := statusOf(w, run, node); got != st {
					t.Errorf("%s: %s is %q, want %q: %v", name, node, got, st, w.steps(run))
				}
			}
		}
		for _, id := range []string{a, b, c} { // an expected refusal pays nothing
			if _, m := w.call("GET", "/refunds/"+id, ""); m["status"] != "open" {
				t.Errorf("the refused refund %s is %v", id, m["status"])
			}
		}

		// incidents: the step keeps no mark, whatever row it names
		for name, row := range map[string]string{"other_row": "frozen", "lost": "", "undecided": "", "hidden": "", "none": "locked", "forged": "", "nested": "", "otherTable": ""} {
			run := runs[name]
			no := noOf(w, run, "pay")
			if ends[name] != fl.RunIncident || statusOf(w, run, "pay") != fl.StepFailed || no[fl.ExpectedKey] != nil || no["row"] != nilIfEmpty(row) {
				t.Errorf("%s: the run is %s, the step keeps %v", name, ends[name], no)
			}
			if name == "other_row" && statusOf(w, run, "other_row") != "" {
				t.Errorf("other_row: a later step ran: %v", w.steps(run))
			}
		}
		if no := noOf(w, runs["hidden"], "pay"); no["code"] != fl.IncidentReadRefused {
			t.Errorf("hidden: %v", no)
		}
		// expect changes no judgement: the same refusal with and without it, the mark alone apart (Law 4)
		if b, n := noOf(w, runs["before"], "pay"), noOf(w, runs["none"], "pay"); b["code"] != n["code"] || b["row"] != n["row"] || b["status"] != n["status"] || len(b) != len(n)+1 {
			t.Errorf("with expect %v, without %v", b, n)
		}

		// renamed_row_incident: the row is held now; the step that lists locked meets it as another row
		activate(t, w.app, "", Refund{}, expectRows(granted, []string{fids["lost"]}, "held"))
		run := w.start(fids["before"], vids["before"], "bob", "", "k-renamed")
		if got := w.ends(run); got != fl.RunIncident || noOf(w, run, "pay")["row"] != "held" || noOf(w, run, "pay")[fl.ExpectedKey] != nil {
			t.Errorf("a renamed row: %s %v", got, w.steps(run))
		}
	})
}

// TestAnOkEvaluateReadsNoRow (19.8 FIX M1, FlowExpect `lift`: an ok answer's code and row are empty): a table asked with `expect` answers deny
// by its row short, and the step completes; a later step reads its row as NULL, not the answering row (which the step row keeps), so the
// branch of a refusal does not run and the run ends completed.
func TestAnOkEvaluateReadsNoRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk, withOpenFlowRules("decision"))
		_, page := w.call("GET", "/decisions?resource=refund", "")
		items, _ := page["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("the table of the refunds: %v", page)
		}
		name, _ := items[0].(map[string]any)["name"].(string)
		check := `{"stepId":"check","operationId":"evaluate_decision","parameters":{"id":"` + name + `"},"requestBody":{"record_id":"$steps.mk.rid","action":"pay"},` +
			`"outputs":{"effect":"$response.body#/effect"},"expect":[{"row":"short"}]}`
		branch := func(id, op string) string {
			return `{"stepId":"` + id + `","when":{"field":"$steps.check.row","` + op + `":null},"operationId":"create_refund","requestBody":{"amount":1}}`
		}
		fid, vid := w.flow("refund", defT(stepMk, check, branch("refused", "ne"), branch("answered", "eq")))
		activate(t, w.app, "", Refund{}, shortPayDenied(fid))
		run := w.startIn(map[string]any{"amount": 40}, fid, vid, "bob", "", "k40")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		ok, _ := w.steps(run)["check"]["outcome"].(map[string]any)["ok"].(map[string]any)
		if statusOf(w, run, "check") != fl.StepCompleted || ok["effect"] != "deny" || ok["row"] != "short" {
			t.Errorf("check: %v", w.steps(run)["check"])
		}
		if r, a := statusOf(w, run, "refused"), statusOf(w, run, "answered"); r != fl.StepSkipped || a != fl.StepCompleted {
			t.Errorf("refused %q, answered %q: %v", r, a, w.steps(run))
		}
	})
}

// TestExpectRowSaveChecks (19.8, FlowExpect.saved_no_bare): a call lists {"row": k} beside its codes, and a later step reads its code and row;
// a step that expects names no output code or row of its own. The refusals are in saveRefusals.
func TestExpectRowSaveChecks(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	ok := `{` + onCreate + `"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"$input.id"},"expect":["action_refused",{"row":"needs-two"}]},` +
		`{"stepId":"b","when":{"all":[{"field":"$steps.a.code","eq":"not_allowed"},{"field":"$steps.a.row","eq":"needs-two"}]},"delay":"1h"}]}`
	if code, body := save(ok); code != 201 {
		t.Fatalf("an expect of a row: %d %s", code, body)
	}
	for name, def := range map[string]string{
		"an output named code": `{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"x"},"outputs":{"code":"$response.body#/status"},"expect":[{"row":"k"}]}]}`,
		"an output named row":  `{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"x"},"outputs":{"row":"$response.body#/status"},"expect":["action_refused"]}]}`,
	} {
		code, body := save(def)
		if !strings.Contains(body, `"code":"bad_name"`) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}
