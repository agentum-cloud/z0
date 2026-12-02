// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// secret is the value of the Redacted setting no reader without settings:reveal may learn, by any surface.
const secret = "zebra-host-7431"

var hosts = &z0.Setting[string]{Key: "shop.net.hosts", Default: "a", OneOf: []string{"a", secret}, Live: true, Redacted: true}

var scopes = map[string][]string{
	"none":    nil,
	"reader":  {"settings:read"},
	"updater": {"settings:update"},
	"upread":  {"settings:read", "settings:update"},
	"reveal":  {"settings:read", "settings:reveal"},
	"admin":   {"settings:read", "settings:update", "settings:reveal"},
}

func verifyAll(_ context.Context, tok string) (z0.Principal, error) {
	sc, ok := scopes[tok]
	if !ok {
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return z0.Principal{Actor: tok, Scopes: sc, Audience: []string{aud, aud + "/mcp"}}, nil
}

type bearer struct{ tok string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	if b.tok != "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+b.tok)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// rig is an app with two settings, one Redacted, an override stored for each, and a way to ask as any principal.
type rig struct {
	ts       *httptest.Server
	idOpen   string
	idSecret string
	events   chan z0.Event
}

func do(t *testing.T, url, tok, method, path, body string, hdr ...string) (int, string) {
	t.Helper()
	r, _ := http.NewRequest(method, url+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := (&http.Client{Transport: bearer{tok}}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var b strings.Builder
	buf := make([]byte, 4096)
	for n, _ := resp.Body.Read(buf); n > 0; n, _ = resp.Body.Read(buf) {
		b.Write(buf[:n])
	}
	return resp.StatusCode, b.String()
}

func newRig(t *testing.T) *rig {
	t.Helper()
	ev := make(chan z0.Event, 16)
	app, err := z0.New([]z0.Interface{settings.Setting{}}, append(settings.Options(),
		z0.WithSettings(maxPage, hosts), z0.InMemory(), z0.WithAuth(aud, verifyAll, "https://idp.test"),
		z0.WithHandler(z0.Handler{Name: "seen", Resources: []string{"setting"}, Func: func(_ context.Context, _ http.Handler, e z0.Event) error { ev <- e; return nil }}))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	g := &rig{ts: ts, events: ev}
	for key, val := range map[string]string{"shop.api.max_page": `7`, "shop.net.hosts": `"` + secret + `"`} {
		b, _ := json.Marshal(map[string]string{"key": key, "value": val})
		code, body := do(t, ts.URL, "admin", "POST", "/settings", string(b))
		var rec struct{ ID string }
		_ = json.Unmarshal([]byte(body), &rec)
		if code != 201 {
			t.Fatalf("store %s: %d %s", key, code, body)
		}
		if key == "shop.api.max_page" {
			g.idOpen = rec.ID
		} else {
			g.idSecret = rec.ID
		}
	}
	return g
}

func TestARedactedValueReachesNoReaderWithoutReveal(t *testing.T) {
	g := newRig(t)
	for _, tok := range []string{"", "none", "updater"} { // a visitor, a token with no scope, a writer who may not read
		for _, p := range []string{"/settings", "/settings/" + g.idOpen, "/settings/" + g.idSecret, "/settings?key=shop.net.hosts"} {
			if code, body := do(t, g.ts.URL, tok, "GET", p, ""); code != 401 && code != 403 || strings.Contains(body, secret) {
				t.Errorf("%q reads %s: %d %s", tok, p, code, body)
			}
		}
	}
	for _, tok := range []string{"reader", "upread"} { // may read, may not reveal
		if code, body := do(t, g.ts.URL, tok, "GET", "/settings/"+g.idSecret, ""); code != 404 || strings.Contains(body, secret) {
			t.Errorf("%s gets the redacted row: %d %s", tok, code, body)
		}
		if code, body := do(t, g.ts.URL, tok, "GET", "/settings/"+g.idOpen, ""); code != 200 {
			t.Errorf("%s gets the open row: %d %s", tok, code, body)
		}
		code, body := do(t, g.ts.URL, tok, "GET", "/settings", "")
		if code != 200 || strings.Contains(body, secret) || strings.Contains(body, "shop.net.hosts") || !strings.Contains(body, "shop.api.max_page") {
			t.Errorf("%s lists: %d %s", tok, code, body)
		}
		for _, q := range []string{"?key=shop.net.hosts", "?redacted=true", "?value=" + secret, "?sort=value", "?expand=value"} { // a filter or sort cannot reach it
			if code, body := do(t, g.ts.URL, tok, "GET", "/settings"+q, ""); strings.Contains(body, secret) || code == 200 && strings.Contains(body, "shop.net.hosts") {
				t.Errorf("%s filters %s: %d %s", tok, q, code, body)
			}
		}
		// /batch: the answer of a write holds the value, so the write itself is refused
		bt := `{"operations":[{"resource":"settings","op":"create","body":{"key":"shop.net.hosts@eu","value":"\"` + secret + `\""}}]}`
		if code, body := do(t, g.ts.URL, tok, "POST", "/batch", bt, "Idempotency-Key", "k-"+tok); code < 400 || strings.Contains(body, secret) {
			t.Errorf("%s batch-writes a redacted key: %d %s", tok, code, body)
		}
		if tok == "reader" { // a reader may not write even an open setting
			if code, body := do(t, g.ts.URL, tok, "POST", "/settings", `{"key":"shop.api.max_page@eu","value":"9"}`); code != 403 {
				t.Errorf("reader writes: %d %s", code, body)
			}
		}
		if code, body := do(t, g.ts.URL, tok, "PATCH", "/settings/"+g.idSecret, `{"value":"\"a\""}`); code < 400 || strings.Contains(body, secret) {
			t.Errorf("%s patches the redacted row: %d %s", tok, code, body)
		}
	}
	for _, tok := range []string{"reveal", "admin"} {
		code, body := do(t, g.ts.URL, tok, "GET", "/settings/"+g.idSecret, "")
		if code != 200 || !strings.Contains(body, secret) {
			t.Errorf("%s gets the redacted row: %d %s", tok, code, body)
		}
		if code, body := do(t, g.ts.URL, tok, "GET", "/settings?key=shop.net.hosts", ""); code != 200 || !strings.Contains(body, secret) {
			t.Errorf("%s filters to it: %d %s", tok, code, body)
		}
	}
}

func TestARedactedValueReachesNoMCPReaderWithoutReveal(t *testing.T) {
	g := newRig(t)
	for tok, wantSecret := range map[string]bool{"reader": false, "upread": false, "reveal": true, "admin": true} {
		cl := &http.Client{Transport: bearer{tok}}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: g.ts.URL + "/mcp", HTTPClient: cl}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, href := range []string{"/settings", "/settings/" + g.idSecret, "/settings?key=shop.net.hosts"} {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "open", Arguments: map[string]any{"href": href}})
			if err != nil {
				t.Fatal(err)
			}
			text := res.Content[0].(*mcp.TextContent).Text
			if got := strings.Contains(text, secret); got != wantSecret {
				t.Errorf("%s opens %s: secret shown %v: %s", tok, href, got, text)
			}
		}
		_ = cs.Close()
	}
}

func TestTheChangeEventCarriesNoValue(t *testing.T) {
	g := newRig(t)
	e := <-g.events // the create of the first row; Event has ids and metadata only (Resource, RecordID, Op, Version, Actor, Move, RequestID)
	if b, _ := json.Marshal(e); strings.Contains(string(b), secret) || e.Resource != "setting" {
		t.Errorf("event %s", b)
	}
	for len(g.events) > 0 {
		if b, _ := json.Marshal(<-g.events); strings.Contains(string(b), secret) {
			t.Errorf("event %s", b)
		}
	}
}

// With the module registered, /openapi.json lists the Redacted key but none of its bounds, enum or default, and holds its OneOf value nowhere.
func TestTheDocumentOfARedactedKeyHoldsNoBound(t *testing.T) {
	g := newRig(t)
	code, body := do(t, g.ts.URL, "admin", "GET", "/openapi.json", "")
	if code != 200 || strings.Contains(body, secret) {
		t.Fatalf("%d, the document holds the value: %v", code, strings.Contains(body, secret))
	}
	var doc struct {
		S map[string]map[string]any `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	e, ok := doc.S["shop.net.hosts"]
	if !ok || e["redacted"] != true {
		t.Fatalf("the Redacted key is not listed as redacted: %v", e)
	}
	if _, ok := doc.S["shop.api.max_page"]["default"]; !ok {
		t.Fatalf("an open key lost its default: %v", doc.S["shop.api.max_page"])
	}
	for _, m := range []string{"default", "minimum", "maximum", "enum"} {
		if _, ok := e[m]; ok {
			t.Errorf("the entry of a Redacted key has %q", m)
		}
		if s, _ := e["schema"].(map[string]any); s != nil {
			if _, ok := s[m]; ok {
				t.Errorf("the schema of a Redacted key has %q", m)
			}
		}
	}
}
