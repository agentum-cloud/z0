// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// The values of a step as terms, and the one instant of a step (18.54; docs/flow.md, "The definition"; laws: FlowSteps v5).

// Booking is what the steps of these tests make: a quantity its create requires, a due instant and a JSON field.
type Booking struct{ Schema }

func (Booking) Fields() []Field {
	return []Field{Int("qty"), Time("due").Optional(), JSON("meta").Optional()}
}

func init() { rowsOf[reflect.TypeOf(Booking{})] = "[" + allowRow + "]" }

// termWorld is a world of the refunds and the bookings.
func termWorld(t *testing.T, mk appMaker, extra ...Option) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Refund{}, Booking{}}, append([]Option{owned, withOpenFlowRules(), asAnnUnlessOwner}, extra...)...)
}

// grant lets the flow fid do everything to the refunds and the bookings (a person too).
func (w *flowWorld) grant(fid string) {
	w.rows(fid)
	activate(w.t, w.app, "", Booking{}, refundRows(fid))
}

// bookings are the bookings there are.
func (w *flowWorld) bookings() []map[string]any {
	_, page := w.call("GET", "/bookings", "")
	items, _ := page["items"].([]any)
	var out []map[string]any
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

// flowOf makes a flow of the steps, started by the update of a refund, and grants it.
func (w *flowWorld) flowOf(name string, steps ...string) (fid, vid string) {
	w.t.Helper()
	fid, vid = w.flow(name, defT(steps...))
	w.grant(fid)
	return fid, vid
}

// runOf is flowOf and a run of the flow on the input.
func (w *flowWorld) runOf(name string, input map[string]any, steps ...string) string {
	w.t.Helper()
	fid, vid := w.flowOf(name, steps...)
	return w.startIn(input, fid, vid, "bob", "", "k-"+name)
}

// decidedAt is the instant the row of the node of the run keeps.
func (w *flowWorld) decidedAt(run, node string) time.Time {
	w.t.Helper()
	return fl.DecidedAt(w.steps(run)[node])
}

const (
	// priceStep makes a refund of 7 and keeps its amount as the price.
	priceStep = `{"stepId":"p","operationId":"create_refund","requestBody":{"amount":7},"outputs":{"price":"$response.body#/amount"}}`
	// product is the brief's order story: the quantity of the input times the price.
	product = `{"*":[{"ref":"$input.amount"},{"ref":"$steps.p.price"}]}`
)

// orderStep makes an order of the quantity qty.
func orderStep(qty string) string {
	return `{"stepId":"o","operationId":"create_booking","requestBody":{"qty":` + qty + `}}`
}

// incidentAt waits for the run to be an incident and fails the test unless its why and node are those given and the node has no row.
func (w *flowWorld) incidentAt(run, why, node string) {
	w.t.Helper()
	if s := w.ends(run); s != fl.RunIncident {
		w.t.Fatalf("%s: %v", s, w.steps(run))
	}
	if r := w.run(run); r["incident_code"] != why || r["node"] != node || w.steps(run)[node] != nil {
		w.t.Errorf("the incident %v %v, rows %v, want %s at %s with no row", r["incident_code"], r["node"], w.steps(run), why, node)
	}
}

// 18.54 T1 to T3 (FlowSteps order_story and per_head_story): {"*": [$input.qty, $steps.p.price]} with 3 and 7 sends 21 and the run is done; with the
// price step skipped the run is an incident `value` at the order, which has no row and sends nothing; a division by a quantity of 0 is the same
// incident, never a default.
// Law: FlowSteps.uncomputable_value_is_incident
func TestAStepValueIsATerm(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := termWorld(t, mk)
		done := w.runOf("order", map[string]any{"amount": 3}, priceStep, orderStep(product))
		if s := w.ends(done); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(done))
		}
		if os := w.bookings(); len(os) != 1 || os[0]["qty"] != float64(21) {
			t.Fatalf("the orders %v, want one of 21", os)
		}
		skipped := `{"stepId":"p","when":{"field":"$input.amount","gt":100},"operationId":"create_refund","requestBody":{"amount":7},"outputs":{"price":"$response.body#/amount"}}`
		w.incidentAt(w.runOf("skipped", map[string]any{"amount": 3}, skipped, orderStep(product)), fl.IncidentValue, "o")
		w.incidentAt(w.runOf("heads", map[string]any{"amount": 0}, orderStep(`{"/":[300,{"ref":"$input.amount"}]}`)), fl.IncidentValue, "o")
		if os := w.bookings(); len(os) != 1 {
			t.Errorf("an incident sent an order: %v", os)
		}
	})
}

// 18.54 T4 (D1, L7): a term over an empty field of a step that completed is NULL and is sent as null: a refund is made with no amount and the
// run is done; sent to a field the operation requires, the operation's own validation refuses it, and the run is an incident at that call,
// which made nothing.
func TestATermOverAnEmptyFieldIsSentAsNull(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := termWorld(t, mk)
		empty := `{"stepId":"p","operationId":"create_refund","requestBody":{"note":"empty"},"outputs":{"price":"$response.body#/amount"}}`
		twice := `{"*":[{"ref":"$steps.p.price"},2]}`
		run := w.runOf("null", map[string]any{"amount": 3}, empty, `{"stepId":"r","operationId":"create_refund","requestBody":{"note":"sent","amount":`+twice+`}}`)
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		var sent []map[string]any
		for _, r := range w.refunds() {
			if r["note"] == "sent" {
				sent = append(sent, r)
			}
		}
		if len(sent) != 1 || sent[0]["amount"] != nil {
			t.Errorf("the refund the null made: %v", sent)
		}
		run = w.runOf("required", map[string]any{"amount": 3}, empty, orderStep(twice))
		if s := w.ends(run); s != fl.RunIncident || statusOf(w, run, "o") != fl.StepFailed || w.run(run)["node"] != "o" || len(w.bookings()) != 0 {
			t.Errorf("%s at %v: rows %v, orders %v", s, w.run(run)["node"], w.steps(run), w.bookings())
		}
	})
}

// 18.54 R2: an object in a value is a term, and {"literal": x} is x. An object with an operator key in a JSON field is refused at the save as the
// term it is; written {"literal": ...} it is sent as that object.
func TestALiteralObjectIsSentAsItIs(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := termWorld(t, mk)
		fid := w.make("/flows", `{"name":"meta"}`)
		bad := defT(`{"stepId":"o","operationId":"create_booking","requestBody":{"qty":1,"meta":{"ref":"x"}}}`)
		if code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+bad+`}`); code == 201 || !strings.Contains(mustJSON(m), `"bad_reference"`) ||
			!strings.Contains(mustJSON(m), `/definition/steps/0/requestBody/meta`) {
			t.Errorf("an operator key in a JSON field: %d %v, want the term refused at its pointer", code, m)
		}
		run := w.runOf("literal", map[string]any{"amount": 3}, `{"stepId":"o","operationId":"create_booking","requestBody":{"qty":1,"meta":{"literal":{"ref":"x","*":[1,2]}}}}`)
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		if os := w.bookings(); len(os) != 1 || !reflect.DeepEqual(os[0]["meta"], map[string]any{"ref": "x", "*": []any{float64(1), float64(2)}}) {
			t.Errorf("the orders %v", os)
		}
	})
}

// 18.54 T7 (FlowSteps.redrive_same_body): a body that holds {"now": "24h"} is bound at the step's instant: the send whose answer is lost and the
// send again under the same key, at a later clock, carry the same body, and its due is the row's instant plus 24 hours.
// Law: FlowSteps.redrive_same_body
func TestAResendCarriesTheBodyOfTheStepsInstant(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var bodies []string
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/bookings" {
				next.ServeHTTP(w, r)
				return
			}
			mu.Lock()
			bodies = append(bodies, bodyOf(r))
			first := len(bodies) == 1
			mu.Unlock()
			if first { // lost on the way: nothing landed, and the driver does not know it
				time.Sleep(5 * time.Millisecond)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(w, r)
		})
		w := termWorld(t, mk)
		run := w.runOf("due", map[string]any{"amount": 3}, `{"stepId":"o","operationId":"create_booking","requestBody":{"qty":1,"due":{"now":"24h"}}}`)
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		mu.Lock()
		defer mu.Unlock()
		want := model.TimeText(w.decidedAt(run, "o").Add(24 * time.Hour))
		if len(bodies) != 2 || bodies[0] != bodies[1] || !strings.Contains(bodies[0], want) {
			t.Errorf("the sends %q, want two of one body with the due %s", bodies, want)
		}
	})
}

// 18.54 T7a (FlowSteps.end_rejudged_flips, R1): a step whose `end` is "X before now" is decided done before X; the drive after X (a delay holds
// the run past it) reads the step back at its own instant, so the run goes on to the last step and is not ended at that step.
// Law: FlowSteps.redrive_extends
func TestAnEndReadBackKeepsItsAnswer(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := termWorld(t, mk)
		a := `{"stepId":"a","operationId":"create_refund","requestBody":{"amount":1},"end":{"field":"$input.created_at","lt":{"now":"0s"}}}`
		fid, vid := w.flowOf("end", a, `{"stepId":"b","delay":"3s"}`, `{"stepId":"c","operationId":"create_refund","requestBody":{"amount":2}}`)
		x := time.Now().Add(2 * time.Second) // after the set-up, which may take a while on a loaded machine
		run := w.startIn(map[string]any{"amount": 3, "created_at": model.TimeText(x)}, fid, vid, "bob", "", "k1")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		if statusOf(w, run, "c") != fl.StepCompleted || !w.decidedAt(run, "a").Before(x) || time.Now().Before(x) {
			t.Errorf("the run ended at a: rows %v", w.steps(run))
		}
	})
}

// 18.54 T7b (M2 b): the rules judge the body the step sends: a row of the orders that lets the flow make one only when its due is more than 23 hours
// away allows the call at the first drive, and the body judged is the body sent.
func TestTheRulesJudgeTheBodySent(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var judged []any
		var sent []map[string]any
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/bookings" {
				var m map[string]any
				_ = json.Unmarshal([]byte(bodyOf(r)), &m)
				mu.Lock()
				sent = append(sent, m)
				mu.Unlock()
			}
			next.ServeHTTP(w, r)
		})
		var fid string
		w := termWorld(t, mk, withSpy("booking", func(_ context.Context, req Request) {
			mu.Lock()
			defer mu.Unlock()
			if req.Actor == fid && req.Op == OpCreate && fid != "" {
				judged = append(judged, req.New["due"])
			}
		}))
		f, vid := w.flow("judged", defT(`{"stepId":"o","operationId":"create_booking","requestBody":{"qty":1,"due":{"now":"24h"}}}`))
		mu.Lock()
		fid = f
		mu.Unlock()
		w.rows(fid)
		activate(t, w.app, "", Booking{}, `[{"key":"flow","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"due","gt":{"now":"23h"}}]},"then":{"effect":"allow"}}]`)
		run := w.startIn(map[string]any{"amount": 3}, fid, vid, "bob", "", "k1")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		mu.Lock()
		defer mu.Unlock()
		if len(judged) < 2 || len(sent) != 1 || judged[0] != sent[0]["due"] || judged[len(judged)-1] != sent[0]["due"] {
			t.Errorf("judged %v, sent %v: the rules judged another body", judged, sent)
		}
	})
}

// 18.54 T7c (FlowSteps.wait_when_rejudged_pays): a wait whose `when` is "X after now" is registered before X and polled after it: it is not judged
// again, so it stays waiting and is never skipped; at its timeout the run is an incident, and the payout after it never runs.
// Law: FlowSteps.when_kept_at_stored_instant
func TestAWaitIsNotJudgedAgainWhileItWaits(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := termWorld(t, mk)
		refund := w.refund(`{"amount":1}`)
		wait := `{"stepId":"approval","when":{"field":"$input.created_at","gt":{"now":"0s"}},` +
			`"wait":{"record":{"resource":"refund","id":"$input.id"},"until":` + paidUntil + `,"timeout":"5s"}}`
		fid, vid := w.flowOf("wait", wait, mkStep)
		x := time.Now().Add(3 * time.Second) // after the set-up, which may take a while on a loaded machine
		run := w.startIn(map[string]any{"id": refund, "created_at": model.TimeText(x)}, fid, vid, "bob", refund, "k1")
		if s := w.ends(run); s != fl.RunIncident || w.run(run)["incident_code"] != fl.IncidentWaitTimeout || time.Now().Before(x) {
			t.Fatalf("%s %v: %v", s, w.run(run)["incident_code"], w.steps(run))
		}
		ws := w.waits(run)
		if len(ws) != 1 || !fl.DecidedAt(ws[0]).Before(x) || !fl.DecidedAt(ws[0]).Equal(w.decidedAt(run, "approval")) || w.steps(run)["mk"] != nil || w.liveRefunds(40) != 0 {
			t.Errorf("the wait %v, rows %v, refunds %v", ws, w.steps(run), w.refunds())
		}
	})
}

// 18.54 T7d: the undo of a step reads the instant of its own row: an undo whose answer is lost is sent again, at a later clock, with the body bound
// at that instant. A retried step is a new row, decided anew: it sends its new instant.
func TestAnUndoAndARetryReadTheirOwnInstant(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var patches, creates []string
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/bookings/"):
				mu.Lock()
				patches = append(patches, bodyOf(r))
				first := len(patches) == 1
				mu.Unlock()
				if first {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
			case r.Method == "POST" && r.URL.Path == "/bookings" && strings.Contains(bodyOf(r), `"due"`):
				mu.Lock()
				creates = append(creates, bodyOf(r))
				first := len(creates) == 1
				mu.Unlock()
				if first { // a refusal: the run is an incident, and retry makes the next try
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(http.StatusUnprocessableEntity)
					_, _ = w.Write([]byte(`{"code":"nope"}`))
					return
				}
			}
			next.ServeHTTP(w, r)
		})
		w := termWorld(t, mk)
		undo := `{"stepId":"a","operationId":"create_booking","requestBody":{"qty":1},"outputs":{"oid":"$response.body#/id"},` +
			`"compensate":{"operationId":"patch_booking","parameters":{"id":"$steps.a.oid"},"requestBody":{"due":{"now":"1h"}}}}`
		paid := w.paidRefund()
		run := w.runOf("undo", map[string]any{"amount": 3}, undo, refused(paid))
		if s := w.ends(run); s != fl.RunIncident {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		w.until(run, fl.RunCompensated)
		mu.Lock()
		want := model.TimeText(w.decidedAt(run, fl.UndoPrefix+"a").Add(time.Hour))
		if len(patches) != 2 || patches[0] != patches[1] || !strings.Contains(patches[0], want) {
			t.Errorf("the undos %q, want two of one body with the due %s", patches, want)
		}
		mu.Unlock()

		retried := w.runOf("retry", map[string]any{"amount": 3}, `{"stepId":"x","operationId":"create_booking","requestBody":{"qty":2,"due":{"now":"1h"}}}`)
		if s := w.ends(retried); s != fl.RunIncident {
			t.Fatalf("%s: %v", s, w.steps(retried))
		}
		time.Sleep(10 * time.Millisecond) // the next try's instant is another
		if code := w.move(retried, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		w.until(retried, fl.RunCompleted)
		mu.Lock()
		defer mu.Unlock()
		rows := w.stepRows(retried, "x")
		want = model.TimeText(fl.DecidedAt(rows[len(rows)-1]).Add(time.Hour))
		if len(creates) != 2 || creates[0] == creates[1] || !strings.Contains(creates[1], want) || len(rows) != 2 {
			t.Errorf("the tries %q, want the second with the due %s of its own row; rows %v", creates, want, rows)
		}
	})
}

// 18.54: an each's filters are values too. A term computes its filter at the each's instant ("b" and the note of a step: the batch b1); one that
// reads a step that did not complete is an incident `value` at the each, and so is one that is NULL (a filter on NULL lists nothing it means):
// neither makes the list.
func TestAnEachFilterIsAValue(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "100")
		w.eachRows("b1", 5, 6)
		each := func(batch string) string {
			return `{"stepId":"e","each":{"operationId":"list_each_rows","parameters":{"batch":` + batch + `}},"steps":[` + itemMk + `]}`
		}
		noted := func(note string) string {
			return `{"stepId":"p","operationId":"create_refund","requestBody":{"amount":1` + note + `},"outputs":{"note":"$response.body#/note","amount":"$response.body#/amount"}}`
		}
		b1 := `{"concat":["b",{"ref":"$steps.p.note"}]}`
		run := w.eachRun(defOf(noted(`,"note":"1"`), each(b1)), "k1")
		if s := w.ends(run); s != fl.RunCompleted || !slices.Equal(snapAmounts(w, run), []int{5, 6}) {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		skipped := `{"stepId":"q","when":{"field":"$steps.p.amount","gt":100},"operationId":"create_refund","requestBody":{"amount":2},"outputs":{"note":"$response.body#/note"}}`
		for key, def := range map[string]string{
			"null":    defOf(noted(""), each(`{"ref":"$steps.p.note"}`)),
			"skipped": defOf(noted(`,"note":"1"`), skipped, each(`{"concat":["b",{"ref":"$steps.q.note"}]}`)),
		} {
			run := w.eachRun(def, key)
			if s := w.ends(run); s != fl.RunIncident || w.run(run)["incident_code"] != fl.IncidentValue || w.run(run)["node"] != "e" || w.steps(run)["e:items"] != nil {
				t.Errorf("%s: %s %v at %v, rows %v", key, s, w.run(run)["incident_code"], w.run(run)["node"], w.steps(run))
			}
		}
	})
}
