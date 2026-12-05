// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/flow"
)

func (h harness) publish(tok, id string) map[string]any {
	h.t.Helper()
	return h.must(200, tok, "POST", "/flow_versions/"+id+"/publish", "")
}

func (h harness) activate(tok, id, digest string) (int, map[string]any) {
	return h.call(tok, "POST", "/flow_versions/"+id+"/activate", `{"confirm_digest":"`+digest+`"}`)
}

func get(h harness, id string) map[string]any {
	return h.must(200, "bob", "GET", "/flow_versions/"+id, "")
}

// TestPublisherIsThePublishPrincipal: the AI writes the draft, Ana publishes as a person; then the AI publishes a second draft.
func TestPublisherIsThePublishPrincipal(t *testing.T) {
	h := start(t)
	fid := h.newFlow("f")
	v := h.publish("ann", s(h.draft("bot", fid, good), "id"))
	if s(v, "published_by") != "ann" || v["published_via"] != nil || s(v, "published_kind") != "person" || s(v, "published_token_kind") != "access" || s(v, "status") != "published" {
		t.Fatalf("a person publishes: %v", v)
	}
	w := h.publish("bot", s(h.draft("ann", fid, good), "id"))
	if s(w, "published_by") != "ann" || s(w, "published_via") != "bot" || s(w, "published_kind") != "agent" {
		t.Fatalf("the agent publishes: %v", w)
	}
	if s(w, "published_at") == "" || s(w, "published_request") == "" {
		t.Fatalf("no published_at: %v", w)
	}
	exp, _ := time.Parse(time.RFC3339Nano, s(w, "authority_expires_at"))
	at, _ := time.Parse(time.RFC3339Nano, s(w, "published_at"))
	if exp.Sub(at) != 90*24*time.Hour {
		t.Fatalf("authority ends %v after the publication, want 90 days", exp.Sub(at))
	}
}

// TestPublisherNeverFromBody: a body that names a stamp is refused on create, update, patch, publish, activate, and through /batch.
func TestPublisherNeverFromBody(t *testing.T) {
	h := start(t)
	fid := h.newFlow("f")
	def, _ := json.Marshal(json.RawMessage(good))
	forged := map[string]string{"published_by": `"root"`, "published_kind": `"person"`, "published_scopes": `["*"]`, "allow_list": `[]`, "scopes": `["*"]`, "high_impact": `false`, "digest": `"x"`, "authority_expires_at": `"2999-01-01T00:00:00Z"`, "adopted_from_id": `"` + fid + `"`, "published_via": `"x"`, "connections": `[]`, "adopted_from_authors": `[]`}
	id := s(h.draft("ann", fid, good), "id")
	for k, v := range forged {
		body := `{"flow_id":"` + fid + `","definition":` + string(def) + `,"reason":"r","` + k + `":` + v + `}`
		if c, m := h.call("ann", "POST", "/flow_versions", body); c < 400 {
			t.Errorf("create with %s: %d %v", k, c, m)
		}
		if c, m := h.call("ann", "PATCH", "/flow_versions/"+id, `{"`+k+`":`+v+`}`); c < 400 {
			t.Errorf("patch with %s: %d %v", k, c, m)
		}
		b := `{"operations":[{"resource":"flow_versions","op":"patch","id":"` + id + `","if_match":1,"body":{"` + k + `":` + v + `}}]}`
		if c, m := h.call("ann", "POST", "/batch", b); c < 400 {
			t.Errorf("batch with %s: %d %v", k, c, m)
		}
	}
	if c, m := h.call("ann", "POST", "/batch", `{"operations":[{"resource":"flow_versions","op":"create","body":{"flow_id":"`+fid+`","definition":`+string(def)+`,"reason":"r","published_by":"root"}}]}`); c < 400 {
		t.Errorf("a batch create with a stamp: %d %v", c, m)
	}
	h.call("ann", "POST", "/batch", `{"operations":[{"resource":"flow_versions","op":"publish","id":"`+id+`","if_match":1,"body":{"published_by":"root","scopes":["*"]}}]}`)
	if v := get(h, id); v["published_by"] == "root" || strings.Contains(fmt.Sprint(v["scopes"]), "*") {
		t.Fatalf("a batch publish took a stamp from the body: %v", v)
	}
	id2 := s(h.draft("ann", fid, good), "id")
	if c, m := h.call("ann", "PATCH", "/flow_versions/"+id2, `{"status":"published","published_by":"root"}`); c < 400 {
		t.Errorf("a patch that publishes and names the publisher: %d %v", c, m)
	}
	if v := get(h, id2); v["published_by"] != nil || s(v, "status") != "draft" {
		t.Fatalf("a forged write got through: %v", v)
	}
	// a body the move does not take is not read: the publisher is the principal
	if v := h.must(200, "ann", "POST", "/flow_versions/"+id+"/publish", `{"published_by":"root","scopes":["*"]}`); s(v, "published_by") != "ann" || strings.Contains(fmt.Sprint(v["scopes"]), "*") {
		t.Fatalf("a body reached the stamps: %v", v)
	}
	if c, m := h.call("ann", "POST", "/flow_versions/"+id+"/activate", `{"confirm_digest":"x","published_by":"root"}`); c < 400 {
		t.Errorf("activate with a stamp: %d %v", c, m)
	}
}

// TestPublisherNeverChanged: after the publish every other write leaves the stamps byte-equal.
func TestPublisherNeverChanged(t *testing.T) {
	h := start(t)
	fid := h.newFlow("f")
	id := s(h.draft("ann", fid, good), "id")
	pub := h.publish("ann", id)
	stamps := func(m map[string]any) string {
		var out []string
		for _, k := range []string{"published_by", "published_via", "published_kind", "published_token_kind", "published_scopes", "published_at", "published_request", "authority_expires_at", "allow_list", "scopes", "high_impact", "digest", "definition"} {
			b, _ := json.Marshal(m[k])
			out = append(out, k+"="+string(b))
		}
		return strings.Join(out, " ")
	}
	want := stamps(pub)
	annDisabled.Store(true) // the publisher is disabled from here on: nothing that follows may touch the stamps
	defer annDisabled.Store(false)
	for _, k := range []string{"published_by", "scopes", "high_impact", "definition", "digest"} {
		if c, _ := h.call("bob", "PATCH", "/flow_versions/"+id, `{"`+k+`":"x"}`); c < 400 {
			t.Errorf("patch of %s: %d", k, c)
		}
	}
	if c, _ := h.activate("bob", id, s(pub, "digest")); c != 200 {
		t.Fatalf("activate: %d", c)
	}
	if c, _ := h.call("ann", "POST", "/flow_versions/"+id+"/renew", `{"renewal":"a"}`); c != 401 {
		t.Fatalf("a disabled publisher renewed: %d", c)
	}
	h.must(200, "bob", "POST", "/flow_versions/"+id+"/retire", "")
	h.must(200, "bob", "POST", "/flow_versions/"+id+"/activate", `{"confirm_digest":"`+s(pub, "digest")+`"}`)
	if got := stamps(get(h, id)); got != want {
		t.Fatalf("the stamps changed:\n%s\n%s", want, got)
	}
}

func list(m map[string]any, k string) []string {
	var out []string
	for _, x := range m[k].([]any) {
		out = append(out, fmt.Sprint(x))
	}
	return out
}

// TestAllowListComputed: the call targets and the compensation targets, sorted and unique.
func TestAllowListComputed(t *testing.T) {
	h := start(t)
	def := `{"schema":1,"nodes":[
	 {"name":"b","kind":"call","target":{"resource":"order","control":"ship"},"compensate":{"resource":"order","control":"update"}},
	 {"name":"a","kind":"call","after":["b"],"target":{"resource":"order","control":"create"}},
	 {"name":"c","kind":"call","after":["a"],"target":{"resource":"order","control":"ship"}}]}`
	v := h.publish("ann", s(h.draft("ann", h.newFlow("f"), def), "id"))
	if got := list(v, "allow_list"); !slices.Equal(got, []string{"order.create", "order.ship", "order.update"}) {
		t.Fatalf("allow list %v", got)
	}
	if got := list(v, "scopes"); !slices.Equal(got, []string{"orders:create", "orders:ship"}) { // sorted, a scope once, and the one the token lacks (orders:update) left out
		t.Fatalf("scopes %v", got)
	}
	if v["high_impact"] != false {
		t.Fatalf("high impact %v", v["high_impact"])
	}
}

// TestHighImpactComputed: a high-impact target only in a compensation makes the version high impact; the author and a body never say it.
func TestHighImpactComputed(t *testing.T) {
	h := start(t)
	def := `{"schema":1,"nodes":[{"name":"a","kind":"call","target":{"resource":"order","control":"ship"},"compensate":{"resource":"order","control":"pay"}}]}`
	id := s(h.draft("ann", h.newFlow("f"), def), "id")
	if v := get(h, id); v["high_impact"] != nil {
		t.Fatalf("a draft says high_impact: %v", v["high_impact"])
	}
	if v := h.publish("ann", id); v["high_impact"] != true {
		t.Fatalf("high impact %v", v["high_impact"])
	}
}

// TestScopesIntersected: the publisher holds only the read and the ship of orders; the allow-list needs ship and pay: the stored scopes are [orders:ship].
func TestScopesIntersected(t *testing.T) {
	h := start(t)
	def := `{"schema":1,"nodes":[{"name":"a","kind":"call","target":{"resource":"order","control":"ship"},"compensate":{"resource":"order","control":"pay"}}]}`
	id := s(h.draft("ann", h.newFlow("f"), def), "id")
	h.must(200, "narrow", "GET", "/flow_versions/"+id, "")
	v := h.publish("narrow", id)
	if got := list(v, "scopes"); !slices.Equal(got, []string{"orders:ship"}) {
		t.Fatalf("scopes %v", got)
	}
	if got := list(v, "published_scopes"); !slices.Equal(got, []string{"orders:read", "orders:ship", "flow_versions:read"}) {
		t.Fatalf("published scopes %v", got)
	}
}

// TestActivateConfirmsTheDigestAndMovesTheHead: a wrong digest is refused; the right one makes the head; a second activation retires the first.
func TestActivateConfirmsTheDigestAndMovesTheHead(t *testing.T) {
	h := start(t)
	fid := h.newFlow("f")
	a := h.publish("ann", s(h.draft("ann", fid, good), "id"))
	b := h.publish("ann", s(h.draft("ann", fid, strings.Replace(good, `"max":3`, `"max":4`, 1)), "id"))
	if c, m := h.activate("ann", s(a, "id"), s(b, "digest")); c != 422 || !strings.Contains(fmt.Sprint(m), "digest_mismatch") {
		t.Fatalf("another version's digest: %d %v", c, m)
	}
	if c, m := h.call("ann", "POST", "/flow_versions/"+s(a, "id")+"/activate", ``); c < 400 {
		t.Fatalf("no digest: %d %v", c, m)
	}
	if c, m := h.activate("ann", s(a, "id"), s(a, "digest")); c != 200 {
		t.Fatalf("activate a: %d %v", c, m)
	}
	if f := h.must(200, "ann", "GET", "/flows/"+fid, ""); s(f, "active_version_id") != s(a, "id") {
		t.Fatalf("head %v", f)
	}
	if c, m := h.activate("ann", s(b, "id"), s(b, "digest")); c != 200 {
		t.Fatalf("activate b: %d %v", c, m)
	}
	if f := h.must(200, "ann", "GET", "/flows/"+fid, ""); s(f, "active_version_id") != s(b, "id") {
		t.Fatalf("head %v", f)
	}
	if s(get(h, s(a, "id")), "status") != "retired" || s(get(h, s(b, "id")), "status") != "active" {
		t.Fatalf("statuses a=%v b=%v", get(h, s(a, "id"))["status"], get(h, s(b, "id"))["status"])
	}
	// the head is the module's: a write of it, or a head of another flow's version, is refused
	other := h.newFlow("g")
	c := s(h.publish("ann", s(h.draft("ann", other, good), "id")), "id")
	for _, body := range []string{`{"active_version_id":"` + c + `"}`, `{"active_version_id":null}`, `{"active_version_id":"` + s(a, "id") + `"}`} {
		if code, m := h.call("ann", "PATCH", "/flows/"+fid, body); code < 400 {
			t.Errorf("patch %s: %d %v", body, code, m)
		}
	}
	if code, _ := h.call("ann", "DELETE", "/flows/"+fid, ""); code < 400 {
		t.Errorf("a flow with a head was deleted")
	}
	h.must(200, "ann", "POST", "/flow_versions/"+s(b, "id")+"/retire", "")
	if f := h.must(200, "ann", "GET", "/flows/"+fid, ""); f["active_version_id"] != nil {
		t.Fatalf("the head of a retired version: %v", f)
	}
}

// TestStatusAndDeleteForgery: status moves only; publish twice, activate a draft, delete a published version and edit a definition are refused.
func TestStatusAndDeleteForgery(t *testing.T) {
	h := start(t)
	fid := h.newFlow("f")
	id := s(h.draft("ann", fid, good), "id")
	dg := s(get(h, id), "digest")
	if c, _ := h.call("ann", "PATCH", "/flow_versions/"+id, `{"status":"active"}`); c < 400 {
		t.Errorf("status patched")
	}
	if c, _ := h.activate("ann", id, dg); c < 400 {
		t.Errorf("a draft was activated")
	}
	h.publish("ann", id)
	if c, _ := h.call("ann", "POST", "/flow_versions/"+id+"/publish", ""); c < 400 {
		t.Errorf("published twice")
	}
	if c, _ := h.call("ann", "DELETE", "/flow_versions/"+id, ""); c < 400 {
		t.Errorf("a published version was deleted")
	}
	if c, _ := h.call("ann", "PATCH", "/flow_versions/"+id, `{"definition":{"schema":1,"nodes":[]}}`); c < 400 {
		t.Errorf("a definition was edited")
	}
	d := s(h.draft("ann", fid, good), "id")
	h.must(200, "ann", "POST", "/flow_versions/"+d+"/discard", "")
	if c, _ := h.activate("ann", d, dg); c < 400 {
		t.Errorf("a discarded version was activated")
	}
	e := s(h.draft("ann", fid, good), "id")
	h.must(204, "ann", "DELETE", "/flow_versions/"+e, "")
}

// TestRenew: the same actor renews with the token it now holds and the stored scopes narrow with it; another person is pointed to adopt.
func TestRenew(t *testing.T) {
	h := start(t)
	fid := h.newFlow("f")
	v := h.publish("ann", s(h.draft("ann", fid, good), "id"))
	id := s(v, "id")
	if c, m := h.activate("ann", id, s(v, "digest")); c != 200 {
		t.Fatal(c, m)
	}
	before := get(h, id)
	if c, m := h.call("bob", "POST", "/flow_versions/"+id+"/renew", `{"renewal":"a"}`); c != 422 || !strings.Contains(fmt.Sprint(m), "adopt") {
		t.Fatalf("another person renews: %d %v", c, m)
	}
	r := h.must(200, "narrow", "POST", "/flow_versions/"+id+"/renew", `{"renewal":"a"}`)
	if got := list(r, "scopes"); !slices.Equal(got, []string{"orders:read", "orders:ship"}) {
		t.Fatalf("renewed scopes %v", got)
	}
	if s(r, "published_by") != "ann" || s(r, "published_at") != s(before, "published_at") || s(r, "renewal") != "a" || s(r, "status") != "active" {
		t.Fatalf("renewed %v", r)
	}
	if s(r, "authority_expires_at") == s(before, "authority_expires_at") && s(r, "published_request") == s(before, "published_request") {
		t.Fatalf("nothing re-stamped: %v", r)
	}
	got, was := list(r, "published_scopes"), list(before, "published_scopes")
	if slices.Contains(got, "orders:pay") || len(got) == 0 || len(got) >= len(was) {
		t.Fatalf("published scopes %v, were %v: a renewal narrows them to what the fresh token holds", got, was)
	}
	for _, x := range got {
		if !slices.Contains(was, x) {
			t.Fatalf("published scope %s was not held before", x)
		}
	}
	if c, _ := h.call("ann", "POST", "/flow_versions/"+s(h.draft("ann", fid, good), "id")+"/renew", `{"renewal":"a"}`); c < 400 {
		t.Errorf("a draft was renewed")
	}
}

// TestAdopt: bob adopts ann's version: a new draft with ann's definition, which bob publishes with his own stamps. The version taken keeps every
// stamp and its definition; only the flip of adoption (and the version and instant of the write) change.
func TestAdopt(t *testing.T) {
	h := start(t)
	fid := h.newFlow("f")
	v := h.publish("ann", s(h.draft("ann", fid, good), "id"))
	id := s(v, "id")
	if c, m := h.activate("ann", id, s(v, "digest")); c != 200 {
		t.Fatal(c, m)
	}
	before := get(h, id)
	h.must(200, "bob", "POST", "/flow_versions/"+id+"/adopt", `{"adoption":"a"}`)
	after := get(h, id)
	for _, k := range []string{"adoption", "version", "updated_at", "updated_by"} {
		delete(before, k)
		delete(after, k)
	}
	if b, a := fmt.Sprint(before), fmt.Sprint(after); b != a {
		t.Fatalf("the version taken changed:\n%s\n%s", b, a)
	}
	rs := h.must(200, "ann", "GET", "/flow_versions?adopted_from_id="+id, "")["items"].([]any)
	if len(rs) != 1 {
		t.Fatalf("adopted versions: %v", rs)
	}
	n := rs[0].(map[string]any)
	if s(n, "created_by") != "bob" || s(n, "status") != "draft" || s(n, "flow_id") != fid || s(n, "digest") != s(v, "digest") || s(n, "adopted_from_id") != id || n["published_by"] != nil {
		t.Fatalf("adopted %v", n)
	}
	if p := h.publish("bob", s(n, "id")); s(p, "published_by") != "bob" || s(p, "adopted_from_id") != id {
		t.Fatalf("the adopter publishes: %v", p)
	}
	h.must(200, "bob", "POST", "/flow_versions/"+id+"/adopt", `{"adoption":"b"}`) // adopt again: the flip goes back
	d := s(h.draft("ann", fid, good), "id")
	if c, _ := h.call("bob", "POST", "/flow_versions/"+d+"/adopt", `{"adoption":"a"}`); c < 400 {
		t.Errorf("a draft was adopted")
	}
	def, _ := json.Marshal(json.RawMessage(good))
	if c, _ := h.call("bob", "POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+string(def)+`,"reason":"r","adopted_from_id":"`+id+`"}`); c < 400 {
		t.Errorf("a body named adopted_from_id")
	}
}

// TestFlowOwnResourcesAreNotTargets: a flow reaching the module's own resources (publish, activate, resolve, its runs, its connections) is a
// deliberate non-feature: every control of them is refused as a call target and as a compensation, each at its pointer.
func TestFlowOwnResourcesAreNotTargets(t *testing.T) {
	start(t)
	moves := map[string][]string{"flow_version": {"publish", "activate", "adopt", "renew", "retire", "discard", "create", "patch", "delete"}, "flow_task": {"resolve", "create"},
		"flow_connection": {"create", "patch"}, "flow_run": {"create"}, "flow_step": {"create"}, "flow": {"create", "patch"}, "flow_trigger": {"create"}}
	for res, ctls := range moves {
		for _, ctl := range ctls {
			tg := `{"resource":"` + res + `","control":"` + ctl + `"}`
			for where, def := range map[string]string{
				"/target":     wrap(`{"name":"a","kind":"call","target":` + tg + `}`),
				"/compensate": wrap(`{"name":"a","kind":"call","target":{"resource":"order","control":"create"},"compensate":` + tg + `}`),
			} {
				if got, want := faults(t, def), []string{n0 + where + " unknown_target"}; !slices.Equal(got, want) {
					t.Errorf("%s.%s as %s: %v", res, ctl, where, got)
				}
			}
		}
	}
	err := flow.Validate([]byte(wrap(`{"name":"a","kind":"call","target":{"resource":"flow_task","control":"resolve"}}`)))
	if err == nil || !strings.Contains(err.Error(), "own resources cannot be called") {
		t.Fatalf("%v", err)
	}
}

// TestFlowMoveWithNoRowRefused: a flow move is judged by the table of flow_version like any move: where no row of it admits the caller,
// publish, activate, renew and adopt are refused (default deny): closed, never open. ann's full token has a row for everything; the
// narrow token (ann too, the publisher, so no hook refuses first) only for what is not one of the four moves.
func TestFlowMoveWithNoRowRefused(t *testing.T) {
	h := startWith(t, z0.WithSeed(seedOf(map[string]string{"flow_version": `{"key":"full-token","then":{"effect":"allow"},"when":{"field":"$request.scopes","has":"flow_versions:create"}},` +
		`{"key":"not-these-moves","then":{"effect":"allow"},"when":{"field":"$request.action","not_in":["publish","activate","renew","adopt"]}}`})))
	fid := h.newFlow("f")
	draft := s(h.draft("ann", fid, good), "id")
	pub := h.publish("ann", s(h.draft("ann", fid, good), "id"))
	act := h.publish("ann", s(h.draft("ann", fid, good), "id"))
	if c, m := h.activate("ann", s(act, "id"), s(act, "digest")); c != 200 {
		t.Fatal(c, m)
	}
	for _, c := range []struct{ move, id, body string }{
		{"publish", draft, `{}`},
		{"activate", s(pub, "id"), `{"confirm_digest":"` + s(pub, "digest") + `"}`},
		{"renew", s(act, "id"), `{"renewal":"a"}`},
		{"adopt", s(pub, "id"), `{"adoption":"a"}`},
	} {
		if code, m := h.call("narrow", "POST", "/flow_versions/"+c.id+"/"+c.move, c.body); code != 403 {
			t.Errorf("%s: %d %v", c.move, code, m)
		}
	}
	if v := get(h, draft); s(v, "status") != "draft" {
		t.Fatalf("%v", v)
	}
	if v := get(h, s(pub, "id")); s(v, "status") != "published" || v["adoption"] != "none" {
		t.Fatalf("%v", v)
	}
}

// TestUnknownConnectionAndItsSecret: a node names a connection of the store; its secret is never read back.
func TestUnknownConnectionAndItsSecret(t *testing.T) {
	h := start(t)
	fid := h.newFlow("f")
	def := strings.Replace(good, `"name":"capture"`, `"name":"capture","connection":"bank"`, 1)
	d, _ := json.Marshal(json.RawMessage(def))
	c, m := h.call("ann", "POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+string(d)+`,"reason":"r"}`)
	if c != 422 || !strings.Contains(fmt.Sprint(m), "unknown_connection") {
		t.Fatalf("%d %v", c, m)
	}
	cid := s(h.must(201, "ann", "POST", "/flow_connections", `{"name":"bank","adapter":"x","secret":"hunter2"}`), "id")
	h.draft("ann", fid, def)
	for _, p := range []string{"/flow_connections/" + cid, "/flow_connections"} {
		if _, m := h.call("ann", "GET", p, ""); strings.Contains(fmt.Sprint(m), "hunter2") {
			t.Fatalf("the secret is read at %s: %v", p, m)
		}
	}
}

// Flow is an app's own resource of the module's name.
type Flow struct{ z0.Schema }

func (Flow) Fields() []z0.Field { return []z0.Field{z0.String("name")} }

func TestAnAppSchemaNamedFlowIsRefused(t *testing.T) {
	if _, err := flow.Schemas([]z0.Interface{Flow{}}); err == nil || !strings.Contains(err.Error(), "would clash") {
		t.Fatalf("%v", err)
	}
}

// TestFlowRunAndStepAreReadOnly: a client writes neither.
func TestFlowRunAndStepAreReadOnly(t *testing.T) {
	h := start(t)
	vid := s(h.draft("ann", h.newFlow("f"), good), "id")
	if c, m := h.call("ann", "POST", "/flow_runs", `{"flow_version_id":"`+vid+`","status":"pending","at":"2026-01-01T00:00:00Z"}`); c != 422 || !strings.Contains(fmt.Sprint(m), "not_available") {
		t.Fatalf("%d %v", c, m)
	}
}

// TestFlowTaskResolve: a person resolves a task; who and when are the request's, never the body's; a resolved task is not resolved twice.
func TestFlowTaskResolve(t *testing.T) {
	h := start(t)
	h.kick(s(h.draft("ann", h.newFlow("f"), good), "id"))
	items := h.must(200, "ann", "GET", "/flow_tasks", "")["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("tasks %v", items)
	}
	id := s(items[0].(map[string]any), "id")
	if c, _ := h.call("bob", "PATCH", "/flow_tasks/"+id, `{"resolved_by":"root"}`); c < 400 {
		t.Errorf("resolved_by written by a body")
	}
	if c, _ := h.call("bob", "PATCH", "/flow_tasks/"+id, `{"reason":"sneaky"}`); c < 400 {
		t.Errorf("reason written without the move")
	}
	if c, _ := h.call("bob", "POST", "/flow_tasks/"+id+"/resolve", `{"reason":"x","resolved_by":"root"}`); c < 400 {
		t.Errorf("resolve with resolved_by in the body")
	}
	r := h.must(200, "bob", "POST", "/flow_tasks/"+id+"/resolve", `{"reason":"fixed by hand"}`)
	defer h.must(204, "bob", "DELETE", "/flow_tasks/"+id, "") // a resolved task is deleted like any
	if s(r, "status") != "resolved" || s(r, "resolved_by") != "bob" || s(r, "resolved_at") == "" || s(r, "reason") != "fixed by hand" {
		t.Fatalf("resolved %v", r)
	}
	if c, _ := h.call("bob", "POST", "/flow_tasks/"+id+"/resolve", `{"reason":"again"}`); c < 400 {
		t.Errorf("resolved twice")
	}
}

// TestFlowNameAndDelete: a name is lower case words; a flow with a head is not deleted and says why; a flow without one is deleted.
func TestFlowNameAndDelete(t *testing.T) {
	h := start(t)
	for _, n := range []string{"Bad", "a b", "1x", ""} {
		if c, _ := h.call("ann", "POST", "/flows", `{"name":"`+n+`","title":"t"}`); c < 400 {
			t.Errorf("flow named %q", n)
		}
	}
	fid := h.newFlow("f")
	gid := h.newFlow("g")
	v := h.publish("ann", s(h.draft("ann", fid, good), "id"))
	h.activate("ann", s(v, "id"), s(v, "digest"))
	if c, m := h.call("ann", "DELETE", "/flows/"+fid, ""); c < 400 || !strings.Contains(fmt.Sprint(m), "retire the version first") {
		t.Errorf("a flow with a head was deleted: %d %v", c, m)
	}
	h.must(204, "ann", "DELETE", "/flows/"+gid, "")
}

// TestAnotherResourcesWriterNeverSetsTheHead: a hook of an app resource that patches the head of a flow through its Writer is refused.
func TestAnotherResourcesWriterNeverSetsTheHead(t *testing.T) {
	h := start(t)
	fid := h.newFlow("f")
	v := h.publish("ann", s(h.draft("ann", fid, good), "id"))
	if c, m := h.call("ann", "POST", "/kicks", `{"name":"head:`+fid+`:`+s(v, "id")+`"}`); c < 400 {
		t.Fatalf("%d %v", c, m)
	}
	if f := h.must(200, "ann", "GET", "/flows/"+fid, ""); f["active_version_id"] != nil {
		t.Fatalf("head %v", f)
	}
}

// TestFlowTriggerPrincipalIsNeverFromBody: the principal a trigger carries, and when it was set, are the server's.
func TestFlowTriggerPrincipalIsNeverFromBody(t *testing.T) {
	h := start(t)
	vid := s(h.draft("ann", h.newFlow("f"), good), "id")
	base := `"kind":"event","resource":"order","flow_version_id":"` + vid + `"`
	for _, k := range []string{`"principal_actor":"root"`, `"principal_via":"x"`, `"principal_kind":"person"`, `"principal_token_kind":"key"`, `"principal_scopes":["*"]`, `"set_at":"2026-01-01T00:00:00Z"`, `"last_due":"2026-01-01T00:00:00Z"`} {
		if c, _ := h.call("ann", "POST", "/flow_triggers", `{`+base+`,`+k+`}`); c < 400 {
			t.Errorf("a trigger created with %s", k)
		}
	}
	id := s(h.must(201, "ann", "POST", "/flow_triggers", `{`+base+`}`), "id")
	if c, _ := h.call("ann", "PATCH", "/flow_triggers/"+id, `{"set_at":"2026-01-01T00:00:00Z"}`); c < 400 {
		t.Errorf("set_at patched")
	}
	h.must(200, "ann", "PATCH", "/flow_triggers/"+id, `{"status":"suspended"}`)
	h.must(204, "ann", "DELETE", "/flow_triggers/"+id, "")
}

// TestRenewNeverWidens: a renewal re-stamps the authority from the fresh request, and the scopes it keeps are the stored ones within what the
// fresh token holds, never more: a scope the publisher regained after publishing does not join an active flow, however many renewals follow.
func TestRenewNeverWidens(t *testing.T) {
	h := start(t)
	fid := h.newFlow("f")
	v := h.publish("narrow", s(h.draft("ann", fid, good), "id")) // published with a token that holds only orders:read and orders:ship
	id := s(v, "id")
	if got := list(v, "scopes"); !slices.Equal(got, []string{"orders:read", "orders:ship"}) { // the trigger's read and the ship, not orders:pay
		t.Fatalf("stored scopes %v", got)
	}
	if c, m := h.activate("ann", id, s(v, "digest")); c != 200 {
		t.Fatal(c, m)
	}
	atActivation := list(get(h, id), "scopes")
	for i, tok := range []string{"ann", "narrow", "ann", "ann"} { // ann holds every scope now: orders:pay is still not stored
		r := h.must(200, tok, "POST", "/flow_versions/"+id+"/renew", `{"renewal":"`+[]string{"a", "b"}[i%2]+`"}`)
		got := list(r, "scopes")
		if !slices.Equal(got, atActivation) {
			t.Fatalf("renewal %d by %s: scopes %v, were %v", i, tok, got, atActivation)
		}
		if s(r, "published_by") != "ann" || s(r, "status") != "active" {
			t.Fatalf("renewal %d: %v", i, r)
		}
	}
	// the renewed version is still what activate recomputes: retired, it is activated again with no catalogue_changed
	h.must(200, "ann", "POST", "/flow_versions/"+id+"/retire", `{}`)
	if c, m := h.activate("ann", id, s(v, "digest")); c != 200 {
		t.Fatalf("a renewed version is not activated again: %d %v", c, m)
	}
}
