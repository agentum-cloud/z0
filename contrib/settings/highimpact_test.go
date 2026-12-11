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
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// rate is live; fixed is read at the start only.
var (
	rate  = &z0.Setting[int]{Key: "shop.api.rate", Default: 10, Min: 1, Max: 100, Live: true}
	fixed = &z0.Setting[int]{Key: "shop.api.fixed", Default: 5, Min: 1, Max: 100}
	// limit names its own scope: a token that has only settings:update may not write it.
	limit = &z0.Setting[int]{Key: "shop.bill.limit", Default: 1, Min: 1, Max: 100, Live: true, Scope: "billing:admin"}
	// marker is written to see a reload: the probe answers it at "/probe?marker".
	marker    = &z0.Setting[int]{Key: "shop.api.marker", Default: 0, Min: 0, Max: 1 << 30, Live: true}
	markerSeq atomic.Int64
)

// writeScopes are the scopes of the settings resource besides reveal: a token that holds a name of the catalogue is checked, so a test that
// writes a setting holds the scope of each write it makes (create, update, confirm ...).
var writeScopes = []string{"settings:read", "settings:create", "settings:update", "settings:delete", "settings:restore", "settings:confirm", "settings:reject"}

// verifyHI: ann, bob and carol are people, agent7 is an agent that acts for ann (Via), agent7id and agentk are agents without Via, viap is a person with an agent behind it (Via), svc is
// a service and unk has no kind; each may read and update.
func verifyHI(_ context.Context, tok string) (z0.Principal, error) {
	who := map[string][2]string{"ann": {"ann", ""}, "bob": {"bob", ""}, "agent7": {"ann", "agent7"}, "carol": {"carol", ""}, "biller": {"biller", ""}, "agent7id": {"agent7", ""},
		"agentk": {"agentk", ""}, "viap": {"ann", "agent7"}, "svc": {"svc", ""}, "unk": {"unk", ""}, "sys": {"sys", ""}}
	w, ok := who[tok]
	if !ok {
		return z0.Principal{}, z0.ErrInvalidToken
	}
	kind := map[string]z0.Kind{"agent7": z0.KindAgent, "agent7id": z0.KindAgent, "agentk": z0.KindAgent, "svc": z0.KindService, "unk": z0.KindUnknown, "sys": z0.Kind("system")}[tok]
	if kind == z0.KindUnknown && tok != "unk" {
		kind = z0.KindPerson
	}
	aud := []string{aud, aud + "/mcp"}
	if tok == "biller" { // may write the keys that name billing:admin, and no other
		return z0.Principal{Actor: "biller", Kind: kind, Scopes: []string{"settings:read", "settings:create", "settings:update", "settings:delete", "settings:confirm", "billing:admin"}, Audience: aud}, nil
	}
	return z0.Principal{Actor: w[0], Via: w[1], Kind: kind, Scopes: writeScopes, Audience: aud}, nil
}

// probeHI answers what the settings say now: "rate fixed".
var probeHI = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("marker") {
		_, _ = fmt.Fprint(w, marker.Get(r.Context()))
		return
	}
	_, _ = fmt.Fprintf(w, "%d %d", rate.Get(r.Context()), fixed.Get(r.Context()))
})

type hi struct {
	t   *testing.T
	url string
}

func newHI(t *testing.T, extra ...z0.Option) hi { return newHIOn(t, newPG(t), extra...) }

// newHIOn is newHI on a database of the test's, which another App of it shares (a restart).
func newHIOn(t *testing.T, db pg, extra ...z0.Option) hi {
	t.Helper()
	return newHIWith(t, db, settings.Setting{}, testOptions(), extra...)
}

// newHIWith is newHIOn over the settings type of the app and the options the module and its rules come with.
func newHIWith(t *testing.T, db pg, schema z0.Interface, base []z0.Option, extra ...z0.Option) hi {
	t.Helper()
	list := []z0.Interface{schema}
	if _, plain := schema.(settings.Setting); plain { // the plugin brings it
		list = nil
	}
	app, err := z0.New(list, append(append(base, db.opt,
		z0.WithSettings(rate, fixed, limit, marker), z0.WithAuth(aud, verifyHI, "https://idp.test"), z0.WithPublic(probeHI, "/probe")), extra...)...)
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

func (h hi) probe() string { return h.get("/probe") }

func (h hi) get(path string) string {
	resp, err := http.Get(h.url + path)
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

// reloaded returns once the app has read the stored settings as they are now: it writes the marker and waits for the probe to answer it. The
// loader reads every setting from one snapshot, so what the probe then says about the others is what the rows say after the writes before this
// call. The marker row is deleted again, so a test may call it more than once.
func (h hi) reloaded() {
	h.t.Helper()
	n := markerSeq.Add(1)
	id := str(h.must(201, "ann", "POST", "/settings", fmt.Sprintf(`{"key":"shop.api.marker","value":"%d"}`, n)), "id")
	want := fmt.Sprint(n)
	for end := time.Now().Add(3 * time.Second); h.get("/probe?marker") != want; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			h.t.Fatalf("the marker %s was not read within 3 s", want)
		}
	}
	h.must(204, "ann", "DELETE", "/settings/"+id, ``)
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
	h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","proposal":"set","proposed_value":"50"}`)
	c0, rows := h.call("ann", "GET", "/settings", "")
	if rows["items"] == nil {
		t.Fatalf("list: %d %v", c0, rows)
	}
	id := str(rows["items"].([]any)[0].(map[string]any), "id")
	c, m := h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "status") != "inactive" || str(m, "proposal") != "set" || str(m, "proposed_value") != "50" || m["value"] != nil || str(m, "proposed_by") != "ann" {
		t.Fatalf("a create of a high-impact key proposes:%d %v", c, m)
	}
	h.reloaded()
	if got := h.probe(); got != "10 5" {
		t.Fatalf("a proposal changed what Get answers: %s", got)
	}
	// the person confirms the value they name; the allow-all rules of the test let the proposer confirm (who may is the policy rows, tested in contrib/policy)
	if c, m = h.call("ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"60"}`); c != 422 {
		t.Fatalf("a confirm of a value that is not the pending one: %d %v", c, m)
	}
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"50"}`)
	h.waitProbe("50 5")
	// a second proposal leaves the value in force; a newer one replaces it and the confirm of the old one is refused
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"set","proposed_value":"60"}`)
	_, m = h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "value") != "50" || str(m, "status") != "active" || str(m, "proposed_value") != "60" {
		t.Fatalf("the proposal took the value in force away: %v", m)
	}
	stale := fmt.Sprint(m["version"])
	h.must(200, "bob", "PATCH", "/settings/"+id, `{"proposal":"set","proposed_value":"70"}`)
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
	h.reloaded()
	if got := h.probe(); got != "50 5" {
		t.Fatalf("a reject changed what Get answers: %s", got)
	}
	// the proposal of a reset applies by a confirm and never writes the default
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"reset"}`)
	if _, m = h.call("ann", "GET", "/settings/"+id, ""); str(m, "value") != "50" || str(m, "status") != "active" || str(m, "proposal") != "reset" {
		t.Fatalf("a proposal to reset changed the override in force: %v", m)
	}
	h.waitProbe("50 5")
	h.must(200, "bob", "PATCH", "/settings/"+id, `{"proposal":"none"}`)
	h.waitProbe("10 5")
	_, m = h.call("ann", "GET", "/settings/"+id, "")
	if m["value"] != nil || str(m, "status") != "inactive" {
		t.Fatalf("a confirmed reset leaves no override (the default is never written): %v", m)
	}
}
