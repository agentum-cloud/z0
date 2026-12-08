// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"fmt"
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
var ptTables = []string{"firm", "person", "seat", "invoice", "currency"}

func newPartitionWorld(t *testing.T, store string) *World {
	t.Helper()
	opts := []z0.Option{z0.WithAuth(itemAud, ptVerify, "https://idp.test"), z0.WithDecisionTables([]string{worldOwner}), seedAllow(ptTables...), fixture.PartitionOption()}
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

// seat writes the seat of a person in a firm as the owner of the tables, who is entitled to no firm. The reference of the seat to the firm is
// read through the firm's get, which the judge refuses to a person with no seat yet: while the first seats are written the firm's rule is
// the spy that allows (the bootstrap of a root is the app's own code, a handler or a module, until the plan settles how a creator reaches it).
func (w *World) seat(person, firm string) {
	w.T.Helper()
	w.Spy("firm", func(model.Rule) model.Rule {
		return func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }
	})
	defer w.Spy("firm", nil)
	w.create(worldOwner, "/seats", fmt.Sprintf(`{"user_id":%q,"firm_id":%q}`, person, firm))
}

func newPartition(t *testing.T, store string) *ptWorld {
	t.Helper()
	w := &ptWorld{World: newPartitionWorld(t, store)}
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

// A request with no actor and no bound is entitled to nothing: no plan answers it, whatever the table says.
func TestNoActorNoBoundSeesNothing(t *testing.T) {
	w := newPartition(t, "memory")
	p := decision.PlanOf(w.Cat, "invoice", []byte(allowAllTable))
	if p.Closed != "" {
		t.Fatal(p.Closed)
	}
	for _, actor := range []string{"", w.lan} {
		_, _, ok, tr, err := onPlan(p).Scope(model.Request{Resource: "invoice", Op: model.OpList, Actor: actor, Kind: model.KindPerson}, decision.Credential{})
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case actor == "" && ok:
			t.Errorf("no actor: the list is allowed")
		case actor == "" && !slices.Contains(tr.Deny, decision.PartitionRow):
			t.Errorf("no actor: the trace names %v, not the generated row", tr.Deny)
		case actor != "" && !ok:
			t.Errorf("an actor: the list is refused")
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
		c := w.create(w.zed, "/firms", `{"name":"C"}`)
		if got := w.status(w.zed, "GET", "/firms/"+c, ""); got != 404 {
			t.Errorf("zed gets the firm just created, with no seat: %d, want 404", got)
		}
		if got := w.listed(w.zed, "/firms"); len(got) != 0 {
			t.Errorf("zed lists %v firms before any seat", got)
		}
		w.seat(w.zed, c)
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
		// evaluate is asked as the owner of the tables, who is entitled to no firm: the row refuses the record whatever the table says
		code, out := w.Call(worldOwner, "POST", "/decisions/"+ds.Items[0].ID+"/evaluate", fmt.Sprintf(`{"record_id":%q,"action":"get"}`, w.invA))
		if code == 200 && !strings.Contains(string(out), `"row":"`+decision.PartitionRow+`"`) {
			t.Errorf("evaluate answers %d %s: want the row %s", code, out, decision.PartitionRow)
		}
		if code != 200 && code != 404 {
			t.Errorf("evaluate answers %d %s", code, out)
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
					eval[req.Actor+"/"+req.Old["id"].(string)] = a.Allow
				}
				return next(ctx, rd, req)
			}
		})
		for _, tok := range []string{w.lan, w.mai, w.bea, w.zed} {
			for _, inv := range []string{w.invA, w.invB} {
				_, _, hdr := w.Do(w.mai, "GET", "/invoices/"+inv, "")
				code := w.status(tok, "PATCH", "/invoices/"+inv, `{"total":5}`, "If-Match", hdr.Get("ETag"))
				if got, ok := eval[tok+"/"+inv]; ok && got != (code == 200) {
					t.Errorf("%s patches %s: the plan answers %d, the reference %v", tok, inv, code, got)
				} else if !ok && code != 404 {
					t.Errorf("%s patches %s: %d, and the reference was never asked", tok, inv, code)
				}
			}
		}
	})
}

// An agent with its own account and no one behind it is judged by its own seats. An agent acting for persons has a chain longer than itself:
// until the meet of the chain is read (the next phase) it is entitled to nothing, so it never sees more than a person of its chain would.
func TestAnAgentActingForPersonsIsClosedUntilTheMeet(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		alone, viaLan := "agent."+w.mai+".", "agent."+w.mai+"."+w.lan
		// the deny row fires on the request alone (the chain of the actor), so every read is the 403 of that row, as with no actor
		for _, c := range []struct {
			tok, id string
			want    int
		}{{alone, w.invA, 200}, {alone, w.invB, 200}, {viaLan, w.invA, 403}, {viaLan, w.invB, 403}} {
			if got := w.status(c.tok, "GET", "/invoices/"+c.id, ""); got != c.want {
				t.Errorf("%s gets %s: %d, want %d", c.tok, c.id, got, c.want)
			}
		}
		if got := w.status(viaLan, "GET", "/invoices", ""); got != 403 {
			t.Errorf("mai for lan lists: %d, want 403", got)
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
