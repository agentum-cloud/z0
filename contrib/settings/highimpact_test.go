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
// writes a setting holds the scope of each write it makes (create, update ...), and of the approval resources a cited change uses.
var writeScopes = []string{"settings:read", "settings:list", "settings:create", "settings:update", "settings:patch", "settings:delete", "settings:restore",
	"approval_requests:read", "approval_requests:create", "approvals:read", "approvals:create"}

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
		return z0.Principal{Actor: "biller", Kind: kind, Scopes: []string{"settings:read", "settings:list", "settings:create", "settings:update", "settings:patch", "settings:delete", "billing:admin"}, Audience: aud}, nil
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
		withSettings(rate, fixed, limit, marker), z0.WithAuth(aud, verifyHI, "https://idp.test"), withPublic(probeHI, "/probe")), extra...)...)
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

// A change the bounds refuse is the 422 whoever sends it, and a write in the bounds is in force at once: with the allow-all rows of the
// test, who may write is not in question (the rows of the policy, and a change that cites an approval_request: approval_test.go).
func TestAWriteIsHeldToTheBoundsAndInForceAtOnce(t *testing.T) {
	h := newHI(t)
	h.must(422, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"1000"}`)
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"50"}`), "id")
	h.waitProbe("50 5")
	h.must(422, "bob", "PATCH", "/settings/"+id, `{"value":"1000"}`)
	h.must(200, "bob", "PATCH", "/settings/"+id, `{"value":"60"}`)
	h.waitProbe("60 5")
	h.must(204, "ann", "DELETE", "/settings/"+id, ``)
	h.waitProbe("10 5")
}
