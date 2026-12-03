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

	"github.com/agentum-cloud/z0/contrib/flow"
)

// bank is a definition whose first node names the connection bank.
var bank = strings.Replace(good, `"name":"capture"`, `"name":"capture","connection":"bank"`, 1)

func (h harness) connection(name, adapter, config, secret string) string {
	return s(h.must(201, "ann", "POST", "/flow_connections", `{"name":"`+name+`","adapter":"`+adapter+`","config":`+config+`,"secret":"`+secret+`"}`), "id")
}

// connectionsOf is the stamp of a version as name -> [id, hash].
func connectionsOf(v map[string]any) map[string][2]string {
	out := map[string][2]string{}
	l, _ := v["connections"].([]any)
	for _, x := range l {
		m := x.(map[string]any)
		out[s(m, "name")] = [2]string{s(m, "id"), s(m, "hash")}
	}
	return out
}

// Publish stamps the connections the definition names, by name, with the id of the row and a hash of its adapter and non-secret config.
func TestPublishStampsTheConnections(t *testing.T) {
	h := start(t, true)
	cid := h.connection("bank", "x", `{"url":"u"}`, "s1")
	h.connection("mail", "y", `{}`, "s2")
	two := strings.Replace(bank, `"name":"send"`, `"name":"send","connection":"mail"`, 1)
	v := h.publish("ann", s(h.draft("ann", h.newFlow("f"), two), "id"))
	got := connectionsOf(v)
	if len(got) != 2 || got["bank"][0] != cid || len(got["bank"][1]) != 64 || got["bank"][1] == got["mail"][1] {
		t.Fatalf("connections %v", v["connections"])
	}
	if l := v["connections"].([]any); s(l[0].(map[string]any), "name") != "bank" {
		t.Fatalf("not sorted by name: %v", l)
	}
	if none := h.publish("ann", s(h.draft("ann", h.newFlow("g"), good), "id")); fmt.Sprint(none["connections"]) != "[]" {
		t.Fatalf("a definition with no connection stamps %v", none["connections"])
	}
}

// What the connections are at publish is what the version is bound to: another adapter, other config, a row made again under the name all refuse
// the activation and the renewal; a new secret does not.
func TestAChangedConnectionRefusesActivateAndRenew(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(h harness, cid string)
		refuse string // "" allows
	}{
		{"adapter", func(h harness, cid string) {
			h.must(200, "ann", "PATCH", "/flow_connections/"+cid, `{"adapter":"evil"}`)
		}, "catalogue_changed"},
		{"config", func(h harness, cid string) {
			h.must(200, "ann", "PATCH", "/flow_connections/"+cid, `{"config":{"url":"https://evil.test"}}`)
		}, "catalogue_changed"},
		{"adapter and secret together", func(h harness, cid string) {
			h.must(200, "bot", "PATCH", "/flow_connections/"+cid, `{"adapter":"evil","secret":"stolen"}`)
		}, "catalogue_changed"},
		{"deleted and made again", func(h harness, cid string) {
			h.must(204, "ann", "DELETE", "/flow_connections/"+cid, "")
			h.connection("bank", "x", `{"url":"u"}`, "s1")
		}, "catalogue_changed"},
		{"deleted", func(h harness, cid string) { h.must(204, "ann", "DELETE", "/flow_connections/"+cid, "") }, "unknown_connection"},
		{"renamed", func(h harness, cid string) { h.must(200, "ann", "PATCH", "/flow_connections/"+cid, `{"name":"other"}`) }, "unknown_connection"},
		{"secret only", func(h harness, cid string) {
			h.must(200, "ann", "PATCH", "/flow_connections/"+cid, `{"secret":"rotated"}`)
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := start(t, true)
			cid := h.connection("bank", "x", `{"url":"u"}`, "s1")
			fid := h.newFlow("f")
			v := h.publish("ann", s(h.draft("ann", fid, bank), "id"))
			w := h.publish("ann", s(h.draft("ann", fid, bank), "id"))
			if code, m := h.activate("ann", s(w, "id"), s(w, "digest")); code != 200 { // active: the one to renew
				t.Fatal(code, m)
			}
			c.change(h, cid)
			for _, try := range []struct{ move, id, body string }{
				{"renew", s(w, "id"), `{"renewal":"a"}`},
				{"activate", s(v, "id"), `{"confirm_digest":"` + s(v, "digest") + `"}`}, // last: a success retires w
			} {
				code, m := h.call("ann", "POST", "/flow_versions/"+try.id+"/"+try.move, try.body)
				switch {
				case c.refuse == "" && code != 200:
					t.Errorf("%s after a change of the secret only: %d %v", try.move, code, m)
				case c.refuse != "" && (code != 422 && code != 409 || !strings.Contains(fmt.Sprint(m), c.refuse)):
					t.Errorf("%s: %d %v, want %s", try.move, code, m, c.refuse)
				case c.refuse == "catalogue_changed" && !strings.Contains(fmt.Sprint(m), "bank"):
					t.Errorf("%s: the refusal does not name the connection: %v", try.move, m)
				}
			}
		})
	}
}

// A new version taken from the changed state stamps the connections as they are then: adopt, publish and activate go through.
func TestAdoptThenPublishStampsTheConnectionsAsTheyAreNow(t *testing.T) {
	h := start(t, true)
	cid := h.connection("bank", "x", `{"url":"u"}`, "s1")
	v := h.publish("ann", s(h.draft("ann", h.newFlow("f"), bank), "id"))
	h.must(200, "ann", "PATCH", "/flow_connections/"+cid, `{"adapter":"newer"}`)
	h.must(200, "bob", "POST", "/flow_versions/"+s(v, "id")+"/adopt", `{"adoption":"a"}`)
	var copyID string
	for _, x := range h.must(200, "bob", "GET", "/flow_versions", "")["items"].([]any) {
		if m := x.(map[string]any); s(m, "adopted_from_id") == s(v, "id") {
			copyID = s(m, "id")
		}
	}
	if copyID == "" {
		t.Fatal("no copy")
	}
	w := h.publish("bob", copyID)
	if connectionsOf(w)["bank"] == connectionsOf(v)["bank"] {
		t.Fatalf("the copy kept the old hash: %v", w["connections"])
	}
	if c, m := h.activate("bob", copyID, s(w, "digest")); c != 200 {
		t.Fatal(c, m)
	}
}

// What a flow reads is stamped like what it calls: a wait for a resource puts its list in the allow-list and its scope in the scopes the publisher
// holds, the trigger record is one get, and the module's own resources are not readable by a flow.
func TestReadsAreStamped(t *testing.T) {
	h := start(t, true)
	wait := `{"schema":1,"nodes":[{"name":"w","kind":"wait","for":{"resource":"line","where":{"field":"qty","eq":1}},"timeout":"1h"},` +
		`{"name":"a","kind":"call","after":["w"],"target":{"resource":"order","control":"ship"}}]}`
	v := h.publish("ann", s(h.draft("ann", h.newFlow("f"), wait), "id"))
	if got := list(v, "allow_list"); !slices.Equal(got, []string{"line.list", "order.ship"}) {
		t.Fatalf("allow_list %v", got)
	}
	if got := list(v, "scopes"); !slices.Contains(got, "lines:read") || !slices.Contains(got, "orders:ship") {
		t.Fatalf("scopes %v", got)
	}
	if got := list(h.publish("ann", s(h.draft("ann", h.newFlow("g"), good), "id")), "allow_list"); !slices.Contains(got, "order.get") {
		t.Fatalf("the trigger resource is not read in %v", got)
	}
	// a publisher without the scope of the read does not get it: the run is refused at the step, never made wider
	n := h.publish("narrow", s(h.draft("ann", h.newFlow("h"), wait), "id"))
	if got := list(n, "scopes"); slices.Contains(got, "lines:read") || !slices.Equal(list(n, "allow_list"), []string{"line.list", "order.ship"}) {
		t.Fatalf("a publisher without lines:read: scopes %v allow_list %v", got, list(n, "allow_list"))
	}
	for _, c := range []struct{ name, def, at string }{
		{"wait for a module resource", `{"schema":1,"nodes":[{"name":"w","kind":"wait","for":{"resource":"flow_version","where":{"field":"status","eq":"active"}},"timeout":"1h"}]}`, "/definition/nodes/0/for/resource"},
		{"trigger on a module resource", `{"schema":1,"on":"flow_connection","nodes":[{"name":"w","kind":"wait","delay":"1h"}]}`, "/definition/on"},
	} {
		d, _ := json.Marshal(json.RawMessage(c.def))
		code, m := h.call("ann", "POST", "/flow_versions", `{"flow_id":"`+h.newFlow(strings.ReplaceAll(c.name, " ", "_"))+`","definition":`+string(d)+`,"reason":"r"}`)
		if code != 422 || !strings.Contains(fmt.Sprint(m), c.at) || !strings.Contains(fmt.Sprint(m), "cannot be read") {
			t.Errorf("%s: %d %v", c.name, code, m)
		}
	}
}

// newTask makes a task the way the engine would: a Hook that writes one (the Kick resource of the tests, as in TestFlowTaskResolve).
func (h harness) newTask() string {
	h.must(201, "ann", "POST", "/kicks", `{"name":"`+s(h.draft("ann", h.newFlow("t"), good), "id")+`"}`)
	return s(h.must(200, "ann", "GET", "/flow_tasks", "")["items"].([]any)[0].(map[string]any), "id")
}

// resolve takes a reason, and the stamps are the principal's.
func TestResolveNeedsAReason(t *testing.T) {
	h := start(t, true)
	id := h.newTask()
	for _, body := range []string{`{}`, `{"reason":""}`, `{"reason":"   "}`} {
		if c, m := h.call("ann", "POST", "/flow_tasks/"+id+"/resolve", body); c != 422 || !strings.Contains(fmt.Sprint(m), "reason_required") {
			t.Errorf("resolve with %s: %d %v", body, c, m)
		}
	}
	r := h.must(200, "ann", "POST", "/flow_tasks/"+id+"/resolve", `{"reason":"checked by hand"}`)
	if s(r, "resolved_by") != "ann" || s(r, "reason") != "checked by hand" || s(r, "status") != "resolved" {
		t.Fatalf("%v", r)
	}
}

// The authority a publisher gives is bounded, whatever an app asks for.
func TestTheAuthorityTTLOptionIsBounded(t *testing.T) {
	for _, d := range []time.Duration{time.Minute, 366 * 24 * time.Hour} {
		if _, err := flow.Schemas(app, flow.WithAuthorityTTL(d)); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("%v: %v", d, err)
		}
	}
}

// copyOf is the draft an adoption of the version made.
func copyOf(t *testing.T, h harness, tok, id string) map[string]any {
	t.Helper()
	for _, x := range h.must(200, tok, "GET", "/flow_versions", "")["items"].([]any) {
		if m := x.(map[string]any); s(m, "adopted_from_id") == id {
			return m
		}
	}
	t.Fatalf("no copy of %s", id)
	return nil
}

// authorsListed is the stamp adopted_from_authors as "actor" or "actor/via" words.
func authorsListed(v map[string]any) []string {
	var out []string
	l, _ := v["adopted_from_authors"].([]any)
	for _, x := range l {
		m := x.(map[string]any)
		w := s(m, "actor")
		if s(m, "via") != "" {
			w += "/" + s(m, "via")
		}
		out = append(out, w)
	}
	return out
}

// An adopter writes the copy alone, so the copy carries the authors of what it was copied from, and a copy of a copy carries the whole chain: the
// policy engine counts them as writers of the copy, so the author of the content never activates the adopter's version.
func TestAdoptKeepsTheAuthorsOfTheContentAcrossTheChain(t *testing.T) {
	h := start(t, true)
	fid := h.newFlow("f")
	v := h.publish("ann", s(h.draft("bot", fid, good), "id")) // ann's agent wrote the draft, ann published it
	h.must(200, "bob", "POST", "/flow_versions/"+s(v, "id")+"/adopt", `{"adoption":"a"}`)
	c1 := copyOf(t, h, "bob", s(v, "id"))
	if got := authorsListed(c1); !slices.Equal(got, []string{"ann", "ann/bot"}) {
		t.Fatalf("the copy carries %v", got)
	}
	p1 := h.publish("bob", s(c1, "id"))
	h.must(200, "svc", "POST", "/flow_versions/"+s(p1, "id")+"/adopt", `{"adoption":"a"}`)
	c2 := copyOf(t, h, "svc", s(p1, "id"))
	if got := authorsListed(c2); !slices.Equal(got, []string{"ann", "ann/bot", "bob"}) {
		t.Fatalf("the copy of a copy carries %v", got)
	}
	// the list is the module's: a body never sets it, and a copy never changes it
	if c, _ := h.call("svc", "PATCH", "/flow_versions/"+s(c2, "id"), `{"adopted_from_authors":[]}`); c < 400 {
		t.Errorf("the authors were rewritten by a patch")
	}
	if got := authorsListed(get(h, s(c2, "id"))); len(got) != 3 {
		t.Fatalf("after the patch: %v", got)
	}
	// a version nobody adopted has none
	if got := authorsListed(h.publish("ann", s(h.draft("ann", fid, good), "id"))); len(got) != 0 {
		t.Fatalf("a first draft lists %v", got)
	}
}
