// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// actorHeaderTransport sends every request as the actor of X-Test-Actor (asTestActor reads it).
type actorHeaderTransport struct{ actor string }

func (a actorHeaderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Test-Actor", a.actor)
	return http.DefaultTransport.RoundTrip(r)
}

// A Claimer's Hook writes a flow with a chosen id through the Writer.
type Claimer struct{ Schema }

func init() { rowsOf[reflect.TypeOf(Claimer{})] = "[" + allowRow + "]" }

func (Claimer) Fields() []Field { return []Field{String("name").MaxLen(20)} }
func (Claimer) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		_, err := WriterFrom(ctx).Create("flow", map[string]any{"id": model.NewID(), "name": "by-hook"})
		return err
	}
}

// An app's z0.Do as a person (no handler mark) names no id for a flow, whichever of Create and CreateIfAbsent it calls: the same fault
// invalid_id the API gives. The rows of the flows allow the create, so only the guard refuses it.
func TestAnAppsDoTakesNoChosenActorID(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		a, _ := mk(t, []Interface{Chargeback{}}, owned, asTestActor, withOpenFlowRules())
		ctx := a.Context(t.Context())
		userID := model.NewID()
		as := As(Principal{Actor: userID, Kind: KindPerson})
		for name, f := range map[string]func(Tx) error{
			"Create": func(tx Tx) error {
				_, err := tx.Create("flow", map[string]any{"id": userID, "name": "wears-a-user"})
				return err
			},
			"CreateIfAbsent": func(tx Tx) error {
				_, _, err := tx.CreateIfAbsent("flow", map[string]any{"id": userID, "name": "wears-a-user"})
				return err
			},
		} {
			err := Do(ctx, as, f)
			inv, ok := errors.AsType[*engine.Invalid](err)
			if !errors.Is(err, ErrInvalid) || !ok || len(inv.Errs) != 1 || inv.Errs[0].Field != "/id" || inv.Errs[0].Code != model.CodeInvalidID {
				t.Errorf("%s: %v, want ErrInvalid with the fault /id invalid_id", name, err)
			}
		}
		var n int
		if err := Do(ctx, as, func(tx Tx) error {
			recs, err := tx.List("flow", 10)
			n = len(recs)
			return err
		}); err != nil || n != 0 {
			t.Errorf("a refused create left %d flows (%v)", n, err)
		}
	})
}

// A flow step cannot create a flow at all: the engine's own resources are not callable by a flow, so a definition whose step creates one is
// refused at its creation (module_resource), and no step ever reaches the id guard with a flow. The test pins that road, which the Lean list
// names ("a flow step that creates a flow with a chosen id is refused"), and that nothing is stored.
func TestAFlowStepCannotCreateAFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"host"}`)
		step := `{"stepId":"mk","operationId":"create_flow","requestBody":{"id":"` + model.NewID() + `","name":"wears-a-user"}}`
		code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+defOf(step)+`}`)
		if b, _ := json.Marshal(m); code != 422 || !strings.Contains(string(b), "module_resource") {
			t.Errorf("a definition whose step creates a flow: %d %s, want 422 module_resource", code, b)
		}
		if _, page := w.call("GET", "/flows", ""); len(page["items"].([]any)) != 1 {
			t.Errorf("flows after the refusal: %v, want the host alone", page["items"])
		}
	})
}

// A resource whose record id becomes an actor (a flow's run acts as its id) is given its id by z0 alone: a create that names one is 400
// invalid_id on every road (REST, /batch, MCP), so a flow cannot be made with the id of a user and act as that user. A resource that
// is no actor's keeps the id a client chose.
func TestActorResourceTakesNoChosenID(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Chargeback{}, Claimer{}}, owned, asTestActor, withOpenFlowRules()) // the table of the flows allows every create: only the guard refuses
		owner := tableOwner + ":person"
		userID := model.NewID() // the id of some user: what the hole would let a flow wear
		refused := func(what string, code int, body string) {
			t.Helper()
			if code != 400 || !strings.Contains(body, `"code":"invalid_id"`) || !strings.Contains(body, `"field":"/id"`) {
				t.Errorf("%s: %d %s, want 400 invalid_id at /id", what, code, body)
			}
		}

		code, _, b := hdo(t, "POST", ts.URL+"/flows", `{"id":"`+userID+`","name":"wears-a-user"}`, "X-Test-Actor", owner)
		refused("REST", code, b)
		code, _, b = hdo(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"flows","op":"create","body":{"id":"`+userID+`","name":"wears-a-user"}}]}`, "X-Test-Actor", owner)
		refused("/batch", code, b)

		// MCP: the same create, as the owner
		hc := &http.Client{Transport: actorHeaderTransport{owner}}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		t.Cleanup(cancel)
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: hc}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		text, _ := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/flows"), "control": "create", "input": map[string]any{"id": userID, "name": "wears-a-user"}})
		if !strings.Contains(text, `"status":400`) || !strings.Contains(text, "invalid_id") {
			t.Errorf("MCP: %s, want 400 invalid_id", text)
		}

		// nothing was stored by any of the three
		if code, _, b = hdo(t, "GET", ts.URL+"/flows", "", "X-Test-Actor", owner); code != 200 || strings.Contains(b, "wears-a-user") {
			t.Errorf("a refused create left a flow: %d %s", code, b)
		}

		// a flow with no id gets the id z0 draws, and it is a UUID v4
		code, _, b = hdo(t, "POST", ts.URL+"/flows", `{"name":"mine"}`, "X-Test-Actor", owner)
		var made struct{ ID string }
		if err := json.Unmarshal([]byte(b), &made); code != 201 || err != nil {
			t.Fatalf("a flow with no id: %d %s", code, b)
		}
		if _, ok := model.ClientID(made.ID); !ok || made.ID == userID {
			t.Errorf("the id of a flow is %q, want a drawn UUID v4", made.ID)
		}

		// a Hook's inner write is refused the same way, and the write that asked for it fails whole
		code, _, b = hdo(t, "POST", ts.URL+"/claimers", `{"name":"c"}`, "X-Test-Actor", owner)
		if code != 422 || !strings.Contains(b, "the hook wrote an invalid flow") {
			t.Errorf("a Hook's flow with an id: %d %s, want 422 hook_refused", code, b)
		}
		if _, _, b = hdo(t, "GET", ts.URL+"/flows", "", "X-Test-Actor", owner); strings.Contains(b, "by-hook") {
			t.Errorf("a Hook made a flow with a chosen id: %s", b)
		}

		// a resource that is no actor's keeps the chosen id
		chosen := model.NewID()
		_, ts2 := mk(t, []Interface{Chargeback{}}, asTestActor) // no owner declared: the table of the chargeback is the test seed's, open
		code, _, b = hdo(t, "POST", ts2.URL+"/chargebacks", `{"id":"`+chosen+`","amount":5}`)
		if code != 201 || !strings.Contains(b, `"id":"`+chosen+`"`) {
			t.Errorf("a chargeback with a chosen id: %d %s, want 201 with that id", code, b)
		}
	})
}
