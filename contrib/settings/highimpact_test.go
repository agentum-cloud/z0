// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// rate is high impact and live; fixed is read at the start only.
var (
	rate  = &z0.Setting[int]{Key: "shop.api.rate", Default: 10, Min: 1, Max: 100, Live: true, HighImpact: true}
	fixed = &z0.Setting[int]{Key: "shop.api.fixed", Default: 5, Min: 1, Max: 100}
	// limit names its own scope: a token that has only settings:update may not write it.
	limit = &z0.Setting[int]{Key: "shop.bill.limit", Default: 1, Min: 1, Max: 100, Live: true, HighImpact: true, Scope: "billing:admin"}
)

// verifyHI: ann, bob and carol are people, agent7 is an agent that acts for ann (Via), agent7id and agentk are agents without Via, viap is a person with an agent behind it (Via), svc is
// a service and unk has no kind; each may read and update.
func verifyHI(_ context.Context, tok string) (z0.Principal, error) {
	who := map[string][2]string{"ann": {"ann", ""}, "bob": {"bob", ""}, "agent7": {"ann", "agent7"}, "carol": {"carol", ""}, "biller": {"biller", ""}, "agent7id": {"agent7", ""},
		"agentk": {"agentk", ""}, "viap": {"ann", "agent7"}, "svc": {"svc", ""}, "unk": {"unk", ""}, "sys": {"sys", ""}}
	w, ok := who[tok]
	if !ok {
		return z0.Principal{}, z0.ErrInvalidToken
	}
	kind := map[string]z0.Kind{"agent7": z0.KindAgent, "agent7id": z0.KindAgent, "agentk": z0.KindAgent, "svc": z0.KindService, "unk": z0.KindUnknown, "sys": z0.KindSystem}[tok]
	if kind == z0.KindUnknown && tok != "unk" {
		kind = z0.KindPerson
	}
	aud := []string{aud, aud + "/mcp"}
	if tok == "biller" { // may write the keys that name billing:admin, and no other
		return z0.Principal{Actor: "biller", Kind: kind, Scopes: []string{"settings:read", "billing:admin"}, Audience: aud}, nil
	}
	return z0.Principal{Actor: w[0], Via: w[1], Kind: kind, Scopes: []string{"settings:read", "settings:update"}, Audience: aud}, nil
}

// probeHI answers what the settings say now: "rate fixed separate_person".
var probeHI = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	_, _ = fmt.Fprintf(w, "%d %d %v", rate.Get(r.Context()), fixed.Get(r.Context()), settings.ConfirmSeparatePerson.Get(r.Context()))
})

type hi struct {
	t   *testing.T
	url string
}

func newHI(t *testing.T, extra ...z0.Option) hi { return newHIOf(t, settings.Setting{}, extra...) }

// newHIOf is newHI over the settings type of the app: the module's or an app's own with another Policy.
func newHIOf(t *testing.T, schema z0.Interface, extra ...z0.Option) hi {
	t.Helper()
	if len(extra) == 0 {
		extra = []z0.Option{z0.InMemory()}
	}
	app, err := z0.New([]z0.Interface{schema}, append(append(settings.Options(),
		z0.WithSettings(rate, fixed, limit), z0.WithAuth(aud, verifyHI, "https://idp.test"), z0.WithPublic(probeHI, "/probe")), extra...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return hi{t, ts.URL}
}

// call is one request as tok; a write to a record sends the ETag the record has, unless match is given.
func (h hi) call(tok, method, path, body string, match ...string) (int, map[string]any) {
	h.t.Helper()
	send := func(m, p, b, etag string) (*http.Response, []byte) {
		r, _ := http.NewRequest(m, h.url+p, strings.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		if etag != "" {
			r.Header.Set("If-Match", etag)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			h.t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		out, _ := io.ReadAll(resp.Body)
		return resp, out
	}
	etag := strings.Join(match, "")
	if etag == "" && method != "POST" && method != "GET" {
		resp, _ := send("GET", path, "", "")
		etag = resp.Header.Get("ETag")
	}
	resp, out := send(method, path, body, etag)
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	return resp.StatusCode, m
}

func (h hi) probe() string {
	resp, err := http.Get(h.url + "/probe")
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// waitProbe waits for the probe to answer want, within 3 s (the poll is a second).
func (h hi) waitProbe(want string) {
	h.t.Helper()
	got := ""
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if got = h.probe(); got == want {
			return
		}
	}
	h.t.Fatalf("the settings say %q, want %q within 3 s", got, want)
}

// must is a call that has to answer code.
func (h hi) must(code int, tok, method, path, body string, match ...string) map[string]any {
	h.t.Helper()
	c, m := h.call(tok, method, path, body, match...)
	if c != code {
		h.t.Fatalf("%s %s: %d, want %d: %v", method, path, c, code, m)
	}
	return m
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func TestAHighImpactChangeIsAProposalUntilAPersonConfirms(t *testing.T) {
	h := newHI(t)
	h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"50","status":"active"}`)
	c0, rows := h.call("ann", "GET", "/settings", "")
	if rows["items"] == nil {
		t.Fatalf("list: %d %v", c0, rows)
	}
	id := str(rows["items"].([]any)[0].(map[string]any), "id")
	c, m := h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "status") != "inactive" || str(m, "proposal") != "set" || str(m, "proposed_value") != "50" || m["value"] != nil || str(m, "proposed_by") != "ann" {
		t.Fatalf("a create of a high-impact key proposes and a client cannot set status: %d %v", c, m)
	}
	time.Sleep(1300 * time.Millisecond)
	if got := h.probe(); got != "10 5 false" {
		t.Fatalf("a proposal changed what Get answers: %s", got)
	}
	// the person confirms the value they name; the same person may (separate_person is off)
	if c, m = h.call("ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"60"}`); c != 422 {
		t.Fatalf("a confirm of a value that is not the pending one: %d %v", c, m)
	}
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"50"}`)
	h.waitProbe("50 5 false")
	// a second proposal leaves the value in force; a newer one replaces it and the confirm of the old one is refused
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"value":"60"}`)
	_, m = h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "value") != "50" || str(m, "status") != "active" || str(m, "proposed_value") != "60" {
		t.Fatalf("the proposal took the value in force away: %v", m)
	}
	stale := fmt.Sprint(m["version"])
	h.must(200, "bob", "PATCH", "/settings/"+id, `{"value":"70"}`)
	if c, m = h.call("ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"70"}`, `"`+stale+`"`); c != 412 {
		t.Fatalf("a confirm of a replaced proposal (old version): %d %v", c, m)
	}
	if c, m = h.call("ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"60"}`); c != 422 {
		t.Fatalf("a confirm that names the replaced value: %d %v", c, m)
	}
	// bounds are rechecked at the confirm: a proposal of 70 is in the bounds, a new bound of the release is not modelled here (see pg_test)
	// reject keeps the value in force
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"rejected"}`)
	_, m = h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "proposal") != "rejected" || str(m, "value") != "50" || m["proposed_value"] != nil {
		t.Fatalf("reject: %v", m)
	}
	time.Sleep(1300 * time.Millisecond)
	h.waitProbe("50 5 false")
	// an agent never confirms
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"value":"80"}`)
	if c, m = h.call("agent7", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"80"}`); c != 422 {
		t.Fatalf("an agent confirms: %d %v", c, m)
	}
	// a reset is a proposal too: DELETE is refused, the proposal of a reset applies by a confirm and never writes the default
	if c, m = h.call("ann", "DELETE", "/settings/"+id, ``); c != 422 || !strings.Contains(fmt.Sprint(m), "proposal_required") {
		t.Fatalf("a DELETE of a high-impact key in force: %d %v", c, m)
	}
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"reset"}`)
	if _, m = h.call("ann", "GET", "/settings/"+id, ""); str(m, "value") != "50" || str(m, "status") != "active" || str(m, "proposal") != "reset" {
		t.Fatalf("a proposal to reset changed the override in force: %v", m)
	}
	h.waitProbe("50 5 false")
	h.must(200, "bob", "PATCH", "/settings/"+id, `{"proposal":"none"}`)
	h.waitProbe("10 5 false")
	_, m = h.call("ann", "GET", "/settings/"+id, "")
	if m["value"] != nil || str(m, "status") != "inactive" {
		t.Fatalf("a confirmed reset leaves no override (the default is never written): %v", m)
	}
}

func TestSeparatePersonIsASettingOfItsOwn(t *testing.T) {
	h := newHI(t)
	// turning the switch on is high impact itself: proposed, then confirmed by a person (the switch is still off)
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"settings.confirm.separate_person","value":"true"}`), "id")
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"true"}`)
	h.waitProbe("10 5 true")
	rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"20"}`), "id")
	for _, tok := range []string{"ann", "agent7"} { // the proposer's person, and the agent acting for them
		if c, m := h.call(tok, "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"20"}`); c != 422 {
			t.Fatalf("%s confirms what agent7 proposed for ann: %d %v", tok, c, m)
		}
	}
	h.must(200, "bob", "PATCH", "/settings/"+rid, `{"value":"20"}`) // not a change of the value: nothing replaced
	h.must(200, "bob", "PATCH", "/settings/"+rid, `{"value":"30"}`) // bob proposes: the proposer is bob alone now
	if c, m := h.call("bob", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"30"}`); c != 422 {
		t.Fatalf("bob confirms his own proposal: %d %v", c, m)
	}
	if c, m := h.call("ann", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"30"}`); c != 422 { // bob replaced it: ann proposed through agent7 earlier
		t.Fatalf("ann confirms after her agent proposed and bob replaced the proposal: %d %v", c, m)
	}
	h.must(200, "carol", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"30"}`)
	h.waitProbe("30 5 true")
}

// An agent proposes for ann, bob proposes the same value again: ann may not confirm while the switch is on, may when it is off (the
// earlier proposers are kept when a proposal is replaced).
func TestAReplacedProposalKeepsTheEarlierProposers(t *testing.T) {
	h := newHI(t)
	sid := str(h.must(201, "ann", "POST", "/settings", `{"key":"settings.confirm.separate_person","value":"true"}`), "id")
	h.must(200, "ann", "PATCH", "/settings/"+sid, `{"proposal":"none","proposed_value":"true"}`)
	h.waitProbe("10 5 true")
	rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
	h.must(200, "bob", "PATCH", "/settings/"+rid, `{"value":"5"}`)
	for _, tok := range []string{"ann", "bob", "agent7"} {
		if c, m := h.call(tok, "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"5"}`); c != 422 {
			t.Fatalf("%s confirms with the switch on: %d %v", tok, c, m)
		}
	}
	h.must(200, "carol", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"5"}`)
	h.waitProbe("5 5 true")
	// the switch off: the proposer confirms
	h.must(200, "carol", "PATCH", "/settings/"+sid, `{"value":"false"}`)
	h.must(200, "ann", "PATCH", "/settings/"+sid, `{"proposal":"none","proposed_value":"false"}`) // ann proposed nothing here: carol did
	h.waitProbe("5 5 false")
	h.must(200, "agent7", "PATCH", "/settings/"+rid, `{"value":"6"}`)
	h.must(200, "ann", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"6"}`)
	h.waitProbe("6 5 false")
}
