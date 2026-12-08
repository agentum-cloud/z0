// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/decision/fixture"
	"github.com/agentum-cloud/z0/internal/model"
)

// ptVerify makes a person of every token that is an id (the id of a person record), the owner of the tables of "ann", an agent of
// "agent|<id>|<via>" (the id of a person record that acts for the persons of the via, separated by commas) and a service of
// "service|<id>|<via>".
func ptVerify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Audience: []string{itemAud}, Claims: map[string]any{"token_kind": "access"}}
	if tok == worldOwner {
		p.Scopes = ownerScopes
		return p, nil
	}
	if id, ok := strings.CutPrefix(tok, "eval."); ok && len(id) == 36 { // a person who holds the scopes of the owner: the table of the decisions says what it may do
		p.Actor, p.Scopes = id, ownerScopes
		return p, nil
	}
	if id, ok := strings.CutPrefix(tok, "pwd."); ok && len(id) == 36 { // a person who logged in with a password alone
		p.Actor, p.Claims["amr"] = id, []string{"pwd"}
		return p, nil
	}
	if parts := strings.Split(tok, "."); len(parts) == 3 {
		p.Actor, p.Via = parts[1], strings.Join(strings.Split(parts[2], ","), model.ViaSep)
		p.Kind = map[string]z0.Kind{"agent": z0.KindAgent, "service": z0.KindService}[parts[0]]
		return p, nil
	}
	if len(tok) != 36 {
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

// ptTables are the resources of the fixture, every request allowed: the partition row is the only thing between a person and a record.
var ptTables = []string{"firm", "person", "seat", "invoice", "currency", "line", "entry", "note", "mark", "region", "shipment", "credit", "receipt", "memo", "node"}

func newPartitionWorld(t *testing.T, store string, more ...z0.Option) *World {
	t.Helper()
	opts := append([]z0.Option{z0.WithAuth(itemAud, ptVerify, "https://idp.test"), z0.WithDecisionTables([]string{worldOwner}), seedAllow(ptTables...), fixture.PartitionOption()}, more...)
	if store == "memory" {
		opts = append(opts, z0.InMemory())
	} else {
		itemDBWith(t, "testdata/partition.sql")
	}
	return serve(t, fixture.PartitionSchemas(), opts...)
}

// ptWorld is two firms, A and B, and persons: Lan of A, Mai of A and B, Bea of B, Zed of none; an invoice of each firm.
type ptWorld struct {
	*World
	A, B, lan, mai, bea, zed, invA, invB string
}

// create posts body to path as tok and returns the id of the record.
func (w *World) create(tok, path, body string) string {
	w.T.Helper()
	code, out := w.Call(tok, "POST", path, body)
	if code != 201 {
		w.T.Fatalf("create %s %s as %s: %d %s", path, body, tok, code, out)
	}
	var r struct{ ID string }
	_ = json.Unmarshal(out, &r)
	return r.ID
}

// seat writes the seat of a person in a firm as the owner of the tables, who is entitled to no firm. The reference of the seat to the firm
// is checked for its existence alone, so no seat of the creator is needed to write the first one.
func (w *World) seat(person, firm string) {
	w.T.Helper()
	w.create(worldOwner, "/seats", fmt.Sprintf(`{"user_id":%q,"firm_id":%q}`, person, firm))
}

func newPartition(t *testing.T, store string, more ...z0.Option) *ptWorld {
	t.Helper()
	w := &ptWorld{World: newPartitionWorld(t, store, more...)}
	w.A, w.B = w.create(worldOwner, "/firms", `{"name":"A"}`), w.create(worldOwner, "/firms", `{"name":"B"}`)
	person := func(name string) string { return w.create(worldOwner, "/people", `{"name":"`+name+`"}`) }
	w.lan, w.mai, w.bea, w.zed = person("lan"), person("mai"), person("bea"), person("zed")
	for _, s := range [][2]string{{w.lan, w.A}, {w.mai, w.A}, {w.mai, w.B}, {w.bea, w.B}} {
		w.seat(s[0], s[1])
	}
	w.invA = w.create(w.lan, "/invoices", fmt.Sprintf(`{"total":10,"firm_id":%q}`, w.A))
	w.invB = w.create(w.bea, "/invoices", fmt.Sprintf(`{"total":20,"firm_id":%q}`, w.B))
	return w
}

// ptEach runs f on a world of both stores.
func ptEach(t *testing.T, f func(t *testing.T, w *ptWorld)) {
	t.Helper()
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) { f(t, newPartition(t, store)) })
	}
}

func (w *ptWorld) status(tok, method, path, body string, hdr ...string) int {
	w.T.Helper()
	code, _ := w.Call(tok, method, path, body, hdr...)
	return code
}

// listed are the ids tok lists of path, sorted.
func (w *ptWorld) listed(tok, path string) []string {
	w.T.Helper()
	code, out := w.Call(tok, "GET", path+map[bool]string{true: "&", false: "?"}[strings.Contains(path, "?")]+"limit=200", "")
	if code != 200 {
		w.T.Fatalf("list %s as %s: %d %s", path, tok, code, out)
	}
	var page struct {
		Items []struct{ ID string }
	}
	_ = json.Unmarshal(out, &page)
	ids := []string{}
	for _, it := range page.Items {
		ids = append(ids, it.ID)
	}
	slices.Sort(ids)
	return ids
}

func sortedIDs(ids ...string) []string { slices.Sort(ids); return ids }

// viaAlso makes every request to the invoices act through the ids too, as a chain of accounts made by z0 itself does (a token's Via holds
// one id).
func (w *ptWorld) viaAlso(ids ...string) {
	w.Spy("invoice", func(next model.Rule) model.Rule {
		return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
			req.Via = model.Chain(append([]string{req.Via}, ids...)...)
			// the engine read the list for the request as it came; the chain made here is longer, so its list is read again, as the engine does
			req.Partitions = model.NewPartitionList([]string{}, true)
			if chain, n := model.ChainOf(req); len(chain) == n {
				var held map[string]bool
				for _, id := range chain {
					seats, err := rd.List("seat", model.MaxLimit, model.CondEq("user_id", id))
					if err != nil {
						return model.Decision{}, err
					}
					mine := map[string]bool{}
					for _, s := range seats {
						mine[s["firm_id"].(string)] = true
					}
					if held == nil {
						held = mine
					}
					for k := range held {
						if !mine[k] {
							delete(held, k)
						}
					}
				}
				req.Partitions = model.NewPartitionList(slices.AppendSeq([]string{}, maps.Keys(held)), true)
			}
			return next(ctx, rd, req)
		}
	})
}

func TestGetOfAnotherPartitionIs404(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, c := range []struct {
			tok, id string
			want    int
		}{{w.lan, w.invA, 200}, {w.lan, w.invB, 404}, {w.bea, w.invA, 404}, {w.bea, w.invB, 200}, {w.zed, w.invA, 404}, {w.zed, w.invB, 404}} {
			if got := w.status(c.tok, "GET", "/invoices/"+c.id, ""); got != c.want {
				t.Errorf("get %s: %d, want %d", c.id, got, c.want)
			}
		}
	})
}

func TestListShowsOnlyEntitledPartitions(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		if got := w.listed(w.lan, "/invoices"); !slices.Equal(got, []string{w.invA}) {
			t.Errorf("lan lists %v, want only %s", got, w.invA)
		}
		if got := w.listed(w.bea, "/invoices"); !slices.Equal(got, []string{w.invB}) {
			t.Errorf("bea lists %v, want only %s", got, w.invB)
		}
		if got := w.listed(w.zed, "/invoices"); len(got) != 0 {
			t.Errorf("zed lists %v, want none", got)
		}
		// the client's own filter narrows, never widens
		if got := w.listed(w.lan, "/invoices?firm_id="+w.B); len(got) != 0 {
			t.Errorf("lan filters on firm B: %v, want none", got)
		}
	})
}

func TestCreateIntoAnotherPartitionIs403(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		if got := w.status(w.lan, "POST", "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, w.B)); got != 403 {
			t.Errorf("lan creates in B: %d, want 403", got)
		}
		if got := w.status(w.lan, "POST", "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, w.A)); got != 201 {
			t.Errorf("lan creates in A: %d, want 201", got)
		}
	})
}

func TestPatchOfAnotherPartitionIs404(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		_, _, hdr := w.Do(w.bea, "GET", "/invoices/"+w.invB, "")
		if got := w.status(w.lan, "PATCH", "/invoices/"+w.invB, `{"total":99}`, "If-Match", hdr.Get("ETag")); got != 404 {
			t.Errorf("lan patches B's invoice: %d, want 404", got)
		}
		if got := w.status(w.bea, "PATCH", "/invoices/"+w.invB, `{"total":99}`, "If-Match", hdr.Get("ETag")); got != 200 {
			t.Errorf("bea patches B's invoice: %d, want 200", got)
		}
		if got := w.status(w.lan, "DELETE", "/invoices/"+w.invB, "", "If-Match", hdr.Get("ETag")); got != 404 {
			t.Errorf("lan deletes B's invoice: %d, want 404", got)
		}
	})
}

func TestAnActorOfTwoPartitionsSeesBoth(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		if got, want := w.listed(w.mai, "/invoices"), sortedIDs(w.invA, w.invB); !slices.Equal(got, want) {
			t.Errorf("mai lists %v, want %v", got, want)
		}
		for _, id := range []string{w.invA, w.invB} {
			if got := w.status(w.mai, "GET", "/invoices/"+id, ""); got != 200 {
				t.Errorf("mai gets %s: %d", id, got)
			}
		}
		if got := w.status(w.mai, "POST", "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, w.B)); got != 201 {
			t.Errorf("mai creates in B: %d", got)
		}
	})
}

// A request that carries no list of partitions (no list is NULL, never an empty one) is entitled to nothing: no plan answers it, whatever
// the table says, and the trace names the generated row; the same request with its list is answered.
func TestNoActorNoBoundSeesNothing(t *testing.T) {
	w := newPartition(t, "memory")
	p := decision.PlanOf(w.Cat, "invoice", []byte(allowAllTable))
	if p.Closed != "" {
		t.Fatal(p.Closed)
	}
	for _, actor := range []string{"", w.lan} {
		for _, parts := range [][]string{nil, {w.A}} {
			_, _, ok, tr, err := onPlan(p).Scope(model.Request{Resource: "invoice", Op: model.OpList, Actor: actor, Kind: model.KindPerson, Partitions: model.NewPartitionList(parts, parts != nil)}, decision.Credential{})
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case parts == nil && ok:
				t.Errorf("actor %q, no list: the list is allowed", actor)
			case parts == nil && !slices.Contains(tr.Deny, decision.PartitionRow):
				t.Errorf("actor %q, no list: the trace names %v, not the generated row", actor, tr.Deny)
			case parts != nil && !ok:
				t.Errorf("actor %q, a list: the request is refused", actor)
			}
		}
	}
}

// Global lifts the partition constraint and no more: the table of the resource still decides, and a visitor has no entitlement.
func TestGlobalIsNotPublic(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		w.create(w.zed, "/currencies", `{"code":"EUR"}`) // a person of no firm reads and writes a Global resource
		if got := w.listed(w.zed, "/currencies"); len(got) != 1 {
			t.Errorf("zed lists %v currencies, want 1", got)
		}
		if got := w.status("", "GET", "/currencies", ""); got != 401 {
			t.Errorf("a visitor lists the currencies: %d, want 401", got)
		}
		w.Put("currency", closedTable)
		if got := w.status(w.mai, "GET", "/currencies", ""); got != 403 {
			t.Errorf("mai lists the currencies of a closed table: %d, want 403", got)
		}
	})
}

// The root is partitioned by its own id: its create is the root's table, and its creator reaches it once a seat is written.
func TestTheRootIsCreatedThenReachedThroughMembership(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		lone := w.create(w.zed, "/firms", `{"name":"lone"}`)
		if got := w.status(w.zed, "GET", "/firms/"+lone, ""); got != 404 {
			t.Errorf("zed gets the firm just created, with no seat: %d, want 404", got)
		}
		if got := w.listed(w.zed, "/firms"); len(got) != 0 {
			t.Errorf("zed lists %v firms before any seat", got)
		}
		// the firm and the seat to it in ONE batch: the creator reaches the firm through the seat it writes
		c := model.NewID()
		code, out := w.Call(w.zed, "POST", "/batch", fmt.Sprintf(`{"operations":[{"resource":"firms","op":"create","body":{"id":%q,"name":"C"}},{"resource":"seats","op":"create","body":{"user_id":%q,"firm_id":%q}}]}`, c, w.zed, c))
		if code != 200 {
			t.Fatalf("the batch of a firm and the seat to it: %d %s", code, out)
		}
		if got := w.status(w.zed, "GET", "/firms/"+c, ""); got != 200 {
			t.Errorf("zed gets the firm with a seat: %d, want 200", got)
		}
		if got := w.status(w.zed, "GET", "/firms/"+w.A, ""); got != 404 {
			t.Errorf("zed gets firm A: %d, want 404", got)
		}
		if got := w.listed(w.zed, "/firms"); !slices.Equal(got, []string{c}) {
			t.Errorf("zed lists %v, want only %s", got, c)
		}
	})
}

// A seat for a root that does not exist is still refused: the existence of the root is checked, only the reading of it is not.
func TestASeatForAMissingRootIsStillRefused(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, firm := range []string{model.NewID(), "00000000-0000-4000-8000-000000000000"} {
			code, out := w.Call(worldOwner, "POST", "/seats", fmt.Sprintf(`{"user_id":%q,"firm_id":%q}`, w.zed, firm))
			if code != 400 || !strings.Contains(string(out), `"/firm_id"`) || !strings.Contains(string(out), "unknown_reference") {
				t.Errorf("a seat for the missing firm %s: %d %s, want 400 unknown_reference at /firm_id", firm, code, out)
			}
		}
	})
}

// The exception is the root edge of the entitlement alone: the edge to the user is still read through the get of its resource.
func TestTheUserEdgeOfASeatIsStillReadThroughTheGet(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		w.Put("person", closedTable)
		code, out := w.Call(worldOwner, "POST", "/seats", fmt.Sprintf(`{"user_id":%q,"firm_id":%q}`, w.zed, w.A))
		if code != 400 || !strings.Contains(string(out), `"/user_id"`) {
			t.Errorf("a seat for a person the creator cannot get: %d %s, want 400 unknown_reference at /user_id", code, out)
		}
	})
}

// The existence-only check tells nothing of a root: where the seat table refuses the creator, the answer for a firm it cannot read is the
// answer for an id that names no firm.
func TestAClosedSeatTableLeaksNoRoot(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		w.Put("seat", closedTable)
		var codes []int
		var bodies []string
		for _, firm := range []string{w.A, model.NewID()} {
			code, out := w.Call(w.zed, "POST", "/seats", fmt.Sprintf(`{"user_id":%q,"firm_id":%q}`, w.zed, firm))
			codes, bodies = append(codes, code), append(bodies, strings.ReplaceAll(string(out), firm, "<id>"))
		}
		if codes[0] != 403 || codes[1] != 403 || bodies[0] != bodies[1] {
			t.Errorf("a firm the creator cannot read: %d %s; a firm that does not exist: %d %s; want the same", codes[0], bodies[0], codes[1], bodies[1])
		}
	})
}

// A table that forgot the condition, and a version that holds no deny row, isolate as much as the first one.
func TestAForgottenConditionTableStillIsolates(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		w.Put("invoice", allowAllTable)
		if got := w.status(w.lan, "GET", "/invoices/"+w.invB, ""); got != 404 {
			t.Errorf("an allow-all table: lan gets B's invoice: %d, want 404", got)
		}
		if got := w.listed(w.lan, "/invoices"); !slices.Equal(got, []string{w.invA}) {
			t.Errorf("an allow-all table: lan lists %v", got)
		}
	})
}

func TestANewVersionWithNoDenyRowStillIsolates(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		deny := RowJSON("no-b", "deny", `{"field":"total","gt":1000}`)
		w.Put("invoice", TableJSON("", deny, RowJSON("read", "allow", `{"field":"$request.action","in":["get","list"]}`)))
		w.Put("invoice", TableJSON("", RowJSON("read", "allow", `{"field":"$request.action","in":["get","list"]}`))) // the version that drops the deny row
		if got := w.status(w.lan, "GET", "/invoices/"+w.invB, ""); got != 404 {
			t.Errorf("lan gets B's invoice: %d, want 404", got)
		}
		if got := w.status(w.lan, "GET", "/invoices/"+w.invA, ""); got != 200 {
			t.Errorf("lan gets A's invoice: %d, want 200", got)
		}
	})
}

func TestEvaluateOfAVersionShowsTheGeneratedRow(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		_, out := w.Call(worldOwner, "GET", "/decisions?resource=invoice", "")
		var ds struct{ Items []struct{ ID string } }
		_ = json.Unmarshal(out, &ds)
		if len(ds.Items) != 1 {
			t.Fatalf("the decision of invoice: %s", out)
		}
		// a draft that allows everything: the table says yes, the generated row is the only thing that can say no
		code, out := w.Call(worldOwner, "POST", "/decision_versions", `{"decision_id":"`+ds.Items[0].ID+`","table":`+allowAllTable+`}`)
		var v struct{ ID string }
		if err := json.Unmarshal(out, &v); code != 201 || err != nil {
			t.Fatalf("a draft version: %d %s", code, out)
		}
		// evaluate is asked by the version, as the owner of the tables, who is entitled to no firm: what the row says follows the inputs
		for _, c := range []struct {
			name, inputs string
			allow        bool
		}{
			// the row reads the list of the request, which evaluate has no viewer to read: it stays undetermined, as docs/policy.md says
			{"no list is given", `{}`, false},
		} {
			code, out := w.Call(worldOwner, "POST", "/decisions/"+ds.Items[0].ID+"/evaluate",
				fmt.Sprintf(`{"version_id":%q,"action":"get","record":{"id":%q,"firm_id":%q,"total":10},"inputs":%s}`, v.ID, w.invA, w.A, c.inputs))
			var a struct{ Effect, Row string }
			_ = json.Unmarshal(out, &a)
			switch {
			case code != 422 || !strings.Contains(string(out), `"undetermined"`):
				t.Errorf("%s: evaluate answers %d %s, want undetermined", c.name, code, out)
			case code == 422: // no list: the generated row cannot be judged and nothing is allowed
			case (a.Effect == "allow") != c.allow:
				t.Errorf("%s: evaluate answers the effect %q, want allow=%v: %s", c.name, a.Effect, c.allow, out)
			case !c.allow && a.Row != decision.PartitionRow:
				t.Errorf("%s: evaluate names the row %q, want %s: %s", c.name, a.Row, decision.PartitionRow, out)
			}
		}
	})
}

// The judge and the reference evaluator agree on the generated row, for every asker and every record.
func TestThePartitionRowAgreesWithTheReference(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		d := Checked(t, w.Cat, "invoice", allowAllTable)
		eval := map[string]bool{}
		w.Spy("invoice", func(next model.Rule) model.Rule {
			return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
				if req.Op == z0.OpPatch {
					r := req
					r.Op = z0.OpGet
					a, err := d.Eval(w.Cat, rd, r, decision.Credential{Held: true, Kind: "access"}, req.Old)
					if err != nil {
						return model.Deny(), fmt.Errorf("eval: %v", err)
					}
					eval[req.Actor+"."+req.Via+"/"+req.Old["id"].(string)] = a.Allow // the token of an agent is agent.<actor>.<via>, a person's the actor
				}
				return next(ctx, rd, req)
			}
		})
		for _, tok := range []string{w.lan, w.mai, w.bea, w.zed, "agent." + w.mai + "." + w.lan, "agent." + w.lan + "." + w.mai, "agent." + w.bea + "." + w.mai, "agent.cli." + w.mai} {
			for _, inv := range []string{w.invA, w.invB} {
				_, _, hdr := w.Do(w.mai, "GET", "/invoices/"+inv, "")
				code := w.status(tok, "PATCH", "/invoices/"+inv, `{"total":5}`, "If-Match", hdr.Get("ETag"))
				key := strings.TrimPrefix(tok, "agent.")
				if key == tok {
					key += "."
				}
				if got, ok := eval[key+"/"+inv]; ok && got != (code == 200) {
					t.Errorf("%s patches %s: the plan answers %d, the reference %v", tok, inv, code, got)
				} else if !ok && code != 404 {
					t.Errorf("%s patches %s: %d, and the reference was never asked", tok, inv, code)
				}
			}
		}
	})
}

// A request that carries no chain (no actor: the chain is made from the actor and its Via) is denied on a partitioned resource, by the plan
// and by the reference, whatever place of the engine builds it. The forms are the requests of: the policy path (engine request, which REST,
// /batch, /mcp, a handler and a flow step all reach with the principal of their context: no principal, a visitor), a question of z0.Allowed
// (the zero Principal), the probe of start (engine NoUserOps: a request of an operation and nothing else), and the engine's own work (Internal,
// with its handler name). The requests of the decision resources (versionlife, evaluate, the definition of a flow) judge Global resources,
// which the generated row does not reach. A world is asked once, from inside a request, so the reference reads through its reader.
func TestARequestWithNoChainIsDeniedOnEveryPath(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		p := decision.PlanOf(w.Cat, "invoice", []byte(allowAllTable))
		d := Checked(t, w.Cat, "invoice", allowAllTable)
		forms := []struct {
			name string
			req  model.Request
		}{
			{"policy: the context has no principal", model.Request{}},
			{"policy: a visitor", model.Request{Anonymous: true}},
			{"policy: a visitor of a kind", model.Request{Anonymous: true, Kind: model.KindPerson}},
			{"noone: the probe of start", model.Request{Resource: "invoice"}},
			{"handler: the engine's own work with no actor", model.Request{Internal: true, Handler: "outbox"}},
			{"flow: a step of the engine with no actor", model.Request{Internal: true, Handler: "flow", Kind: model.KindService}},
		}
		var ran bool
		w.Spy("invoice", func(next model.Rule) model.Rule {
			return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
				if ran || req.Actor != w.lan {
					return next(ctx, rd, req)
				}
				ran = true
				rec, _, err := rd.Get("invoice", w.invA)
				if err != nil {
					t.Error(err)
				}
				for _, f := range forms {
					for _, op := range []model.Op{model.OpGet, model.OpList, model.OpCreate, model.OpPatch, model.OpDelete} {
						r := f.req
						r.Resource, r.Op = "invoice", op
						if _, _, ok, _, err := onPlan(p).Scope(r, decision.Credential{}); err != nil || ok {
							t.Errorf("%s, %s: the plan answers ok=%v err=%v, want a denial", f.name, op, ok, err)
						}
						if v, err := onTable(d).Eval(w.Cat, rd, r, decision.Credential{}, rec); err != nil || v.Allow {
							t.Errorf("%s, %s: the reference answers %+v err=%v, want a denial", f.name, op, v, err)
						}
					}
				}
				// z0.Allowed, from a rule: the zero Principal asks as a visitor, and no op is yes
				for _, op := range []model.Op{model.OpGet, model.OpList, model.OpCreate, model.OpPatch, model.OpDelete} {
					q := z0.Request{Resource: "invoice", Op: op}
					switch op {
					case model.OpGet, model.OpDelete:
						q.Old = rec
					case model.OpCreate:
						q.New = rec
					case model.OpPatch:
						q.Old, q.New = rec, rec
					}
					if err := z0.Allowed(ctx, q, z0.Principal{}); !errors.Is(err, z0.ErrForbidden) {
						t.Errorf("z0.Allowed of a visitor, %s: %v, want a refusal", op, err)
					}
				}
				return next(ctx, rd, req)
			}
		})
		if got := w.status(w.lan, "GET", "/invoices/"+w.invA, ""); got != 200 {
			t.Fatalf("lan gets A's invoice: %d", got)
		}
		if !ran {
			t.Fatal("the rule was never asked for lan")
		}
		// the places that reach the engine with no token: REST, /batch and /mcp refuse a visitor before any rule
		for _, c := range [][3]string{{"GET", "/invoices/" + w.invA, ""}, {"GET", "/invoices", ""}, {"POST", "/batch", `{"operations":[{"resource":"invoices","op":"create","body":{"total":1}}]}`}} {
			if got := w.status("", c[0], c[1], c[2]); got != 401 {
				t.Errorf("a visitor %s %s: %d, want 401", c[0], c[1], got)
			}
		}
	})
}

// An agent is entitled to what its own seats and the seats of every person it acts for hold together: the meet of its chain.
func TestAnAgentViaLanHasTheMeet(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, c := range []struct {
			name, tok, id string
			want          int
		}{
			{"alone, no one behind it: its own seats", "agent." + w.mai + ".", w.invB, 200},
			{"both hold A", "agent." + w.mai + "." + w.lan, w.invA, 200},
			{"the agent holds B, the person does not", "agent." + w.mai + "." + w.lan, w.invB, 404},
			{"the person holds B, the agent does not", "agent." + w.lan + "." + w.mai, w.invB, 404},
			{"the person holds A, the agent does not", "agent." + w.bea + "." + w.lan, w.invA, 404},
			{"the same account twice is one", "agent." + w.mai + "." + w.mai, w.invB, 200},
			{"a person with no seat", "agent." + w.mai + "." + w.zed, w.invA, 404},
		} {
			if got := w.status(c.tok, "GET", "/invoices/"+c.id, ""); got != c.want {
				t.Errorf("%s: %d, want %d", c.name, got, c.want)
			}
		}
		viaLan := "agent." + w.mai + "." + w.lan
		if got := w.listed(viaLan, "/invoices"); !slices.Equal(got, []string{w.invA}) {
			t.Errorf("mai for lan lists %v, want only %s", got, w.invA)
		}
		if got := w.status(viaLan, "POST", "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, w.B)); got != 403 {
			t.Errorf("mai for lan creates in B: %d, want 403", got)
		}
		if got := w.status(viaLan, "POST", "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, w.A)); got != 201 {
			t.Errorf("mai for lan creates in A: %d, want 201", got)
		}
	})
}

// A Via of several persons: the agent is entitled to a firm only when every one of them is.
func TestAViaOfTwoPersonsNeedsAll(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		kim := w.create(worldOwner, "/people", `{"name":"kim"}`)
		w.seat(kim, w.A)
		w.seat(kim, w.B)
		for _, c := range []struct {
			via     []string
			a, b    int
			comment string
		}{
			{[]string{w.mai}, 200, 200, "one person who holds both"},
			{[]string{w.mai, w.lan}, 200, 404, "lan holds A only"},
			{[]string{w.mai, w.bea}, 404, 200, "bea holds B only"},
			{[]string{w.lan, w.bea}, 404, 404, "no firm both hold"},
			{[]string{w.mai, w.lan, w.bea}, 404, 404, "three persons"},
			{[]string{w.mai, w.lan, "auth0-5f7c"}, 404, 404, "an outside subject is counted and holds nothing"},
		} {
			// a verifier's Via is one id (the admission refuses a chain): the chain of several is made by code of z0, which the spy plays
			tok := "agent." + kim + "." + c.via[0]
			w.viaAlso(c.via[1:]...)
			for id, want := range map[string]int{w.invA: c.a, w.invB: c.b} {
				if got := w.status(tok, "GET", "/invoices/"+id, ""); got != want {
					t.Errorf("%s (%s) gets %s: %d, want %d", strings.Join(c.via, ","), c.comment, id, got, want)
				}
			}
		}
	})
}

// A member of the chain that is no id (an actor named cli, a subject of an outside issuer) holds no seat: it is left out of the list but
// counted, so the agent is entitled to nothing, and never to more than the others hold.
func TestAChainMemberThatIsNoIdFailsClosed(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, tok := range []string{"agent.cli." + w.mai, "agent.cli." + w.lan, "agent." + w.mai + ".cli", "agent." + w.lan + ".auth0-5f7c", "agent." + w.mai + ".google-oauth2-1"} {
			for _, id := range []string{w.invA, w.invB} {
				if got := w.status(tok, "GET", "/invoices/"+id, ""); got != 404 {
					t.Errorf("%s gets %s: %d, want 404", tok, id, got)
				}
			}
			if got := w.listed(tok, "/invoices"); len(got) != 0 {
				t.Errorf("%s lists %v, want none", tok, got)
			}
		}
		if got := w.status("service.cli."+w.lan, "GET", "/invoices/"+w.invA, ""); got != 404 {
			t.Errorf("a service named cli: %d, want 404", got)
		}
	})
}

func TestAServiceIgnoresItsVia(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		for _, c := range []struct {
			tok, id string
			want    int
		}{{"service." + w.lan + "." + w.mai, w.invA, 200}, {"service." + w.lan + "." + w.mai, w.invB, 404}, {"service." + w.zed + "." + w.mai, w.invA, 404}} {
			if got := w.status(c.tok, "GET", "/invoices/"+c.id, ""); got != c.want {
				t.Errorf("%s gets %s: %d, want %d", c.tok, c.id, got, c.want)
			}
		}
	})
}
