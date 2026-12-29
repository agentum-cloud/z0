// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/pgtest"
)

// What the trail keeps of a write whose writer may not read the record: what they sent, where it is what is stored, and the side that they see.

// Claim is a resource that some people write and others read. Its Hook fills memo in, sets flagged by what the writer cannot see, and puts another value in
// a note that is "swap".
type Claim struct{ z0.Schema }

func (Claim) Fields() []z0.Field {
	return []z0.Field{
		z0.String("title").MaxLen(50),
		z0.String("note").MaxLen(50).Optional(),
		z0.String("memo").MaxLen(50).Optional(),
		z0.Int("salary").Optional(),
		z0.Int("level").Default(1),
		z0.Bool("flagged").Default(false).HookSet(),
		z0.JSON("data").Optional(),
		z0.String("label").MaxLen(110).Optional().Generated(),
		z0.String("pin").MaxLen(50).Optional().Secret(),
		z0.Enum("status").Values("new", "approved").Default("new"),
	}
}

func (Claim) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("new").Input("note")}
}

func (Claim) Hook() z0.Hook {
	return func(ctx context.Context, r z0.Request, rec map[string]any) error {
		switch {
		case r.Op == z0.OpCreate:
			vips, err := z0.ReaderFrom(ctx).List("claim", 1, z0.Eq("title", "vip"))
			if err != nil {
				return err
			}
			rec["memo"], rec["flagged"] = "FILLED", len(vips) > 0
		case r.Action == "approve":
			rec["memo"] = "HOOKED"
		}
		if data, _ := rec["data"].(map[string]any); rec["note"] == "inplace" && data != nil {
			data["x"] = "HOOK-IN" // the map that the Hook was given, changed and not replaced
		}
		if rec["note"] == "swap" {
			rec["note"] = "HOOK-NOTE"
		}
		return nil
	}
}

const (
	m = `{"changed":true}`
	// everybody writes a claim; olga reads each but the denied, ada the new ones, lea the approved ones, alice none; a row that nobody meets leaves salary out
	reads       = `{"field":"$request.action","in":["get","list"]}`
	allow       = `"then":{"effect":"allow"}`
	claimWrites = `{"key":"write","when":{"field":"$request.action","in":` + writes + `},` + allow + `}`
	claimReads  = `{"key":"olga","when":{"all":[` + reads + `,{"field":"$actor.id","eq":"olga"}]},` + allow + `},` +
		`{"key":"ada","when":{"all":[` + reads + `,{"field":"$actor.id","eq":"ada"},{"field":"status","eq":"new"}]},` + allow + `},` +
		`{"key":"lea","when":{"all":[` + reads + `,{"field":"$actor.id","eq":"lea"},{"field":"status","eq":"approved"}]},` + allow + `},` +
		`{"key":"denied","when":{"all":[` + reads + `,{"field":"title","eq":"denied"}]},"then":{"effect":"deny"}},` +
		`{"key":"clerk","when":{"all":[` + reads + `,{"field":"title","eq":"never"}]},"then":{"effect":"allow","fields":["title","note","memo","level","flagged","data","label","status"]}}`
	orderMake = `{"key":"make","when":{"field":"$request.action","eq":"create"},` + allow + `}`
	orderOlga = `{"key":"olga","when":{"all":[` + reads + `,{"field":"$actor.id","eq":"olga"}]},` + allow + `}`
)

// sight is a rig whose app has Claim beside the others, with the tables more of other resources.
func sight(t *testing.T, more ...string) *rig {
	t.Helper()
	return sightWith(t, more)
}

// sightWith is sight with options for the app.
func sightWith(t *testing.T, more []string, opts ...z0.Option) *rig {
	t.Helper()
	ddl, err := os.ReadFile("testdata/claims.sql")
	if err != nil {
		t.Fatal(err)
	}
	return newRigOf(t, append(slices.Clone(own), Claim{}), string(ddl), seedOf(append(more, table("claim", claimWrites, claimReads), table("audit", allowAll))...), nil, opts...)
}

// claim is the id of a claim that who makes.
func (g *rig) claim(who, body string) string {
	g.t.Helper()
	c, b := g.askAs(who, "POST", "/claims", body)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(b), &rec); c != 201 || err != nil {
		g.t.Fatalf("%s makes %s: %d %s", who, body, c, b)
	}
	return rec.ID
}

// does is one write of who that is taken.
func (g *rig) does(who, method, path, body, version string) {
	g.t.Helper()
	if c, b := g.askAs(who, method, path, body, `"`+version+`"`); c != 200 {
		g.t.Fatalf("%s: %s %s %s: %d %s", who, method, path, body, c, b)
	}
}

// says fails unless the changes got are want (JSON).
func says(t *testing.T, what string, got map[string]any, want string) {
	t.Helper()
	var w map[string]any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("%s: %v", want, err)
	}
	if !reflect.DeepEqual(got, w) {
		b, _ := json.Marshal(got)
		t.Errorf("%s:\n got %s\nwant %s", what, b, want)
	}
}

// last is what the newest row of the claim says.
func (g *rig) last(id string) map[string]any {
	g.t.Helper()
	h := g.history("claim", id)
	if len(h) == 0 {
		g.t.Fatalf("the claim %s has no row", id)
	}
	return h[len(h)-1].Changes
}

// Somebody who may make a claim and not read one leaves a row with every value they sent, and the Default of what they left out. What the Hook filled in, what
// the database made, a field that a row leaves out and a Secret are names alone.
// Law: MaskWrite.trail_witness
func TestABlindCreateKeepsWhatWasSent(t *testing.T) {
	t.Parallel()
	g := sight(t)
	id := g.claim("alice", `{"title":"a","note":"n","salary":7,"pin":"P-1","data":{"k":1}}`)
	if c, _ := g.askAs("alice", "GET", "/claims/"+id, ""); c != 404 {
		t.Fatalf("the writer reads the claim: %d", c)
	}
	says(t, "a blind create", g.last(id), `{"title":"a","note":"n","data":{"k":1},"level":1,"status":"new","memo":`+m+`,"flagged":`+m+`,"label":`+m+`,"salary":`+m+`,"pin":`+m+`}`)
	// one that a deny row keeps from everybody is no other: whoever wants a value of it out of the trail marks the field Secret
	says(t, "a create nobody may read", g.last(g.claim("olga", `{"title":"denied"}`)), `{"title":"denied","level":1,"status":"new","memo":`+m+`,"flagged":`+m+`,"label":`+m+`}`)
	// in a batch, and once for a key that is sent twice
	for range 2 {
		if c, b, _ := g.call("POST", "/batch", `{"operations":[{"resource":"claims","op":"create","body":{"title":"batch","level":3}}]}`, "Idempotency-Key", "k1"); c != 200 {
			t.Fatalf("the batch: %d %s", c, b)
		}
	}
	var n int
	var ch map[string]any
	if err := g.pool.QueryRow(t.Context(), `SELECT count(*) OVER (), changes FROM audits WHERE changes->>'title' = 'batch'`).Scan(&n, &ch); err != nil || n != 1 {
		t.Fatalf("the rows of the batch: %d %v", n, err)
	}
	says(t, "a create in a batch", ch, `{"title":"batch","level":3,"status":"new","memo":`+m+`,"flagged":`+m+`,"label":`+m+`}`)
}

// A field that no client sends says nothing of what the Hook decided, whether or not that is its Default.
// Law: MaskWrite.trail_witness
func TestTheDefaultOfAHookSetFieldTellsNoVerdict(t *testing.T) {
	t.Parallel()
	g := sight(t)
	const body = `{"title":"same"}`
	free := g.last(g.claim("alice", body))
	g.claim("olga", `{"title":"vip"}`) // from now on the Hook flags what is made
	id := g.claim("alice", body)
	var flagged bool
	if err := g.pool.QueryRow(t.Context(), `SELECT flagged FROM claims WHERE id = $1`, id).Scan(&flagged); err != nil || !flagged {
		t.Fatalf("the Hook did not flag it (%v)", err)
	}
	if got := g.last(id); !reflect.DeepEqual(got, free) || !changed(got["flagged"]) {
		t.Errorf("the writer is told what the Hook decided: %v, then %v", free, got)
	}
}

// A person who sees a claim while it is new approves it: the row has both sides of the status and of the Input, and hides what the Hook made of the rest.
// One who sees the approved alone has the new sides.
// Law: MaskWrite.sides_apart
func TestAnApprovalOutOfSightKeepsItsStatus(t *testing.T) {
	t.Parallel()
	g := sight(t, table("approval_request", allowAll))
	id := g.claim("olga", `{"title":"b"}`)
	g.does("ada", "POST", "/claims/"+id+"/approve", `{"note":"why"}`, "1")
	says(t, "an approval out of sight", g.last(id), `{"status":["new","approved"],"note":[null,"why"],"memo":["FILLED",`+m+`],"label":["b/new",`+m+`]}`)
	id = g.claim("olga", `{"title":"c"}`)
	g.does("lea", "POST", "/claims/"+id+"/approve", `{}`, "1")
	says(t, "an approval into sight", g.last(id), `{"status":[`+m+`,"approved"],"memo":[`+m+`,"HOOKED"],"label":[`+m+`,"c/approved"]}`)
	id = g.claim("olga", `{"title":"d"}`)
	g.does("alice", "POST", "/claims/"+id+"/approve", `{"note":"blind"}`, "1")
	says(t, "a blind approval", g.last(id), `{"status":[`+m+`,"approved"],"note":[`+m+`,"blind"],"memo":`+m+`,"label":`+m+`}`)
	// one that cites an approval request is the person's own, and says what they sent
	id = g.claim("olga", `{"title":"e"}`)
	c, b, _ := g.callAs("ada", "POST", "/approval_requests", `{"operation":"approve_claim","record_id":"`+id+`","input":{"note":"cited"},"expires_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
	var request struct{ ID string }
	if err := json.Unmarshal([]byte(b), &request); c != 201 || err != nil {
		t.Fatalf("the request: %d %s", c, b)
	}
	if c, b, _ := g.callAs("ada", "POST", "/claims/"+id+"/approve", `{"note":"cited"}`, "If-Match", `"1"`, "Approval-Request", request.ID); c != 200 {
		t.Fatalf("the approval that cites it: %d %s", c, b)
	}
	says(t, "an approval that cites a request", g.last(id), `{"status":["new","approved"],"note":[null,"cited"],"memo":["FILLED",`+m+`],"label":["e/new",`+m+`]}`)
	// the members of a set, each with its own row: what the code of a module writes as ada is not what she sent, and she saw the old side
	one, two := g.claim("olga", `{"title":"one"}`), g.claim("olga", `{"title":"two"}`)
	if err := z0.Do(g.app.Context(t.Context()), z0.As(z0.Principal{Actor: "ada", Kind: z0.KindPerson}), func(tx z0.Tx) error {
		_, err := tx.PatchWhere("claim", map[string]any{"status": "approved"}, z0.Eq("status", "new"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for title, id := range map[string]string{"one": one, "two": two} {
		says(t, "a member of a set", g.last(id), `{"status":["new",`+m+`],"memo":["FILLED",`+m+`],"label":["`+title+`/new",`+m+`]}`)
	}
}

// A blind patch has the new value alone, and none where what is stored is not what was sent: a Hook's value, in the same map too, and a JSON value merged into one
// with members that the writer did not name.
// Law: MaskWrite.keeps_what_was_asked
func TestABlindPatchKeepsTheNewSideWhereItIsWhatWasSent(t *testing.T) {
	t.Parallel()
	g := sight(t)
	id := g.claim("olga", `{"title":"a","note":"x","data":{"a":1,"b":"HID"}}`)
	for i, c := range []struct{ what, body, want string }{
		{"a value", `{"note":"b"}`, `{"note":[` + m + `,"b"]}`},
		{"the value that is stored", `{"note":"b"}`, `{}`},
		{"a value that is taken away", `{"note":null}`, `{"note":[` + m + `,null]}`},
		{"a value where there was none", `{"note":"c"}`, `{"note":[` + m + `,"c"]}`},
		{"a value the Hook replaced", `{"note":"swap"}`, `{"note":` + m + `}`},
		{"a JSON value beside a hidden member", `{"data":{"a":2}}`, `{"data":` + m + `}`},
		{"a JSON value with every member", `{"data":{"a":3,"b":"MINE"}}`, `{"data":[` + m + `,{"a":3,"b":"MINE"}]}`},
		{"a JSON value the Hook changed in place", `{"note":"inplace","data":{"a":4,"b":"MINE"}}`, `{"note":[` + m + `,"inplace"],"data":` + m + `}`},
		{"a field that a row leaves out", `{"salary":9,"pin":"P-2","note":"d"}`, `{"note":[` + m + `,"d"],"salary":` + m + `,"pin":` + m + `}`},
	} {
		g.does("alice", "PATCH", "/claims/"+id, c.body, string(rune('1'+i)))
		says(t, c.what, g.last(id), c.want)
	}
}

// Of a replace that ends out of sight the members the client sent are kept: not the Default of one left out, nor a Generated field that is sent again, whose
// value the database makes as the row is stored.
// Law: MaskWrite.sides_apart
func TestAReplaceOutOfSightKeepsWhatWasSentAlone(t *testing.T) {
	t.Parallel()
	g := sight(t)
	id := g.claim("olga", `{"title":"b","note":"n","level":5}`)
	g.does("ada", "PUT", "/claims/"+id, `{"title":"c","status":"approved","label":"b/new"}`, "1")
	says(t, "a replace out of sight", g.last(id), `{"title":["b","c"],"status":["new","approved"],"note":["n",`+m+`],"level":[5,`+m+`],"memo":["FILLED",`+m+`],"label":["b/new",`+m+`]}`)
}

// What stays as it was: a resource that no row reads, and a write that is not the writer's own (a Hook's, a handler's).
// Law: MaskWrite.others_as_today
func TestWhatNobodyReadsOrTheWriterDidNotSendStaysNamesAlone(t *testing.T) {
	t.Parallel()
	hd, opt := z0.WithPlugin(z0.Plugin{Name: "quiet", Handler: z0.Handler{Resources: []string{"note"}, Func: func(context.Context, http.Handler, z0.Event) error { return nil }}})
	g := newRigWith(t, seedOf(table("note", writeNote), table("order", orderMake, orderOlga), table("audit", allowAll)), nil, opt)
	if c, b := g.askAs("alice", "POST", "/notes", `{"title":"hook","body":"b"}`); c != 201 {
		t.Fatalf("a note: %d %s", c, b)
	}
	if err := z0.Do(g.app.Context(t.Context()), z0.AsHandler(hd), func(tx z0.Tx) error {
		_, err := tx.Create("order", map[string]any{"title": "from-handler"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	says(t, "a resource that nobody reads", g.trail("note")[0].Changes, `{"title":`+m+`,"body":`+m+`,"status":`+m+`}`)
	orders := g.trail("order")
	if len(orders) != 2 {
		t.Fatalf("the orders: %+v", orders)
	}
	for _, r := range orders {
		says(t, "an order of the Hook of alice, or of a handler", r.Changes, `{"title":`+m+`}`)
	}
	if c, b := g.askAs("alice", "POST", "/orders", `{"title":"mine"}`); c != 201 {
		t.Fatalf("an order: %d %s", c, b)
	}
	if !slices.ContainsFunc(g.trail("order"), func(r row) bool { return r.Changes["title"] == "mine" }) {
		t.Errorf("an order that alice sent: %+v", g.trail("order"))
	}
}

// What the code of a module writes as a person is not what the person sent: a value that it read raw stays out of their row, by a route that acts as whoever
// calls it and by a delivery that acts as who wrote. Where they may read the record as it is then, the row has it, as they do.
// Law: MaskWrite.own_row_tells_nothing
func TestWhatTheCodeOfAModuleWritesAsAPersonIsNotWhatTheySent(t *testing.T) {
	t.Parallel()
	const secret = "OLGAS-SECRET"
	copies := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := z0.PrincipalFrom(r.Context())
		if err := z0.Do(r.Context(), z0.As(p), func(tx z0.Tx) error {
			all, err := tx.List("claim", 1, z0.Eq("title", "olgas"))
			if err != nil || len(all) != 1 {
				return errors.Join(err, errors.New("no claim of olga"))
			}
			_, err = tx.Patch("claim", all[0]["id"].(string), map[string]any{"memo": all[0]["note"]})
			return err
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	_, opt := z0.WithPlugin(z0.Plugin{Name: "clerk", Routes: []z0.Route{{Method: "POST", Path: "/copy", ID: "copy_note", Summary: "Copies a note.", Handler: copies}},
		Handler: z0.Handler{Resources: []string{"order"}, Func: func(ctx context.Context, api http.Handler, e z0.Event) error {
			as := z0.WithAuthority(ctx, z0.As(z0.Principal{Actor: e.Actor, Via: e.Via, Kind: e.Kind}))
			req := httptest.NewRequestWithContext(as, "POST", "/claims", strings.NewReader(`{"title":"delivered","note":"computed"}`))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			if api.ServeHTTP(res, req); res.Code != 201 {
				return fmt.Errorf("the claim of the delivery: %d %s", res.Code, res.Body)
			}
			return nil
		}}})
	g := sightWith(t, []string{table("order", orderMake, orderOlga)}, opt)
	id := g.claim("olga", `{"title":"olgas","note":"`+secret+`"}`)
	for who, want := range map[string]string{"alice": `{"memo":` + m + `}`, "ada": `{"memo":["FILLED","` + secret + `"]}`} {
		if _, err := g.pool.Exec(t.Context(), `UPDATE claims SET memo = 'FILLED' WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		if c, b := g.askAs(who, "POST", "/copy", ""); c != 200 {
			t.Fatalf("the route as %s: %d %s", who, c, b)
		}
		var handler string
		if err := g.pool.QueryRow(t.Context(), `SELECT coalesce(handler,'') FROM audits WHERE record_id=$1 AND created_by=$2 ORDER BY record_version DESC LIMIT 1`, id, who).Scan(&handler); err != nil || handler != "clerk" {
			t.Error(handler, err)
		}
		says(t, "the route as "+who, g.last(id), want)
	}

	if c, b := g.askAs("alice", "POST", "/orders", `{"title":"o"}`); c != 201 {
		t.Fatalf("an order: %d %s", c, b)
	}
	const made = `SELECT id::text FROM claims WHERE title = 'delivered' AND created_by = 'alice'`
	for end := time.Now().Add(pgtest.Patience); g.pool.QueryRow(t.Context(), made).Scan(&id) != nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the delivery made no claim")
		}
	}
	says(t, "a delivery as alice", g.last(id), `{"title":`+m+`,"note":`+m+`,"level":`+m+`,"status":`+m+`,"memo":`+m+`,"flagged":`+m+`,"label":`+m+`}`)
}

// A step of a flow is the write of the flow itself, so its row has what the step sent, though the flow may not read what it makes.
// Law: MaskWrite.keeps_what_was_asked
func TestTheTrailKeepsWhatAStepOfAFlowSent(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", allowAll), table("order", orderMake, orderOlga), table("audit", allowAll), table("flow", allowAll), table("flow_version", allowAll),
		table("flow_run", allowAll), table("flow_step", allowAll), table("flow_wait", allowAll)))
	flow := g.made("/flows", `{"name":"orders"}`)
	version := g.made("/flow_versions", `{"flow_id":"`+flow.ID+`","definition":{"trigger":{"type":"note.create"},"steps":[{"stepId":"o","operationId":"create_order","requestBody":{"title":"by-the-flow"}}]}}`)
	g.activate("/flows", flow.ID, version.ID)
	g.create("/notes", `{"title":"go"}`)
	var rs []row
	for end := time.Now().Add(pgtest.Patience); len(rs) == 0; time.Sleep(20 * time.Millisecond) {
		if rs = g.trail("order"); time.Now().After(end) {
			var runs, handed string
			_ = g.pool.QueryRow(t.Context(), `SELECT coalesce((SELECT string_agg(r::text, ' ') FROM flow_runs r), ''), coalesce((SELECT string_agg(o::text, ' ') FROM z0_outbox o), '')`).Scan(&runs, &handed)
			t.Fatalf("the flow made no order: its runs %s, the outbox %s", runs, handed)
		}
	}
	if rs[0].By != flow.ID || rs[0].Handler != "" {
		t.Errorf("the order is by %q as %q, want the flow %s", rs[0].By, rs[0].Handler, flow.ID)
	}
	says(t, "the order of a flow", rs[0].Changes, `{"title":"by-the-flow"}`)
}

// A release beside this one: the trigger of before under this program, and this trigger under the program of before, which names no side to keep, write the row
// of before. The start says that the function is older.
// Law: MaskWrite.release_pairs
func TestAReleaseBesideThisOneWritesTheRowOfBefore(t *testing.T) {
	t.Parallel()
	whole, err := audit.SQL(own)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("testdata/z0_audit_v0.9.0.sql")
	if err != nil {
		t.Fatal(err)
	}
	old := string(b)
	pool := database(t, whole)
	const (
		id     = "00000000-0000-4000-8000-000000000001"
		before = `{"resource":"note","id":"` + id + `","op":"patch","action":"","hidden":["body","memo","title"],"secrets":[]`
		now    = before + `,"keep_old":["title"],"keep_new":["body","title"]}`
		names  = `{"title":` + m + `,"body":` + m + `,"memo":` + m + `,"status":["new","approved"]}`
	)
	// row is what the trigger writes of one statement that is announced so
	row := func(announced, sql string) (out map[string]any) {
		t.Helper()
		err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), `DELETE FROM notes; DELETE FROM audits`); err != nil {
				return err
			}
			if !strings.HasPrefix(sql, "INSERT") {
				if _, err := tx.Exec(t.Context(), `INSERT INTO notes (id, version, created_at, updated_at, title, status) VALUES ('`+id+`', 1, now(), now(), 'a', 'new'); DELETE FROM audits`); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(t.Context(), `SELECT set_config('z0.write', $1, true)`, announced); err != nil {
				return err
			}
			if _, err := tx.Exec(t.Context(), sql); err != nil {
				return err
			}
			return tx.QueryRow(t.Context(), `SELECT changes FROM audits`).Scan(&out)
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	const (
		update = `UPDATE notes SET version = 2, title = 'b', body = 'y', memo = 'z', status = 'approved' WHERE id = '` + id + `'`
		create = `INSERT INTO notes (id, version, created_at, updated_at, title, body, status) VALUES ('` + id + `', 1, now(), now(), 'a', 'x', 'new')`
	)
	says(t, "this program, this trigger", row(now, update), `{"title":["a","b"],"body":[`+m+`,"y"],"memo":`+m+`,"status":["new","approved"]}`)
	says(t, "a create", row(now, create), `{"title":"a","body":"x","status":"new"}`)
	// an old side is never one of a create: nothing was before it
	says(t, "a create that names an old side", row(before+`,"keep_old":["title"]}`, create), `{"title":`+m+`,"body":`+m+`,"status":"new"}`)
	says(t, "the program of before, this trigger", row(before+`}`, update), names)
	says(t, "the program of before, this trigger, a create", row(before+`}`, create), `{"title":`+m+`,"body":`+m+`,"status":"new"}`)
	if _, err := pool.Exec(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	says(t, "this program, the trigger of before", row(now, update), names)
	says(t, "the program and the trigger of before", row(before+`}`, update), names)
	if err := starts(t, pool, audit.Of(own), audit.Required()); err == nil || !strings.Contains(err.Error(), "the function z0_audit() of the database") || strings.Contains(err.Error(), "trigger that") {
		t.Errorf("the start beside the trigger of before: %v", err)
	}
}
