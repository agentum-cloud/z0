// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// secret is the value of the Redacted setting no reader without settings:reveal may learn, by any surface.
const secret = "zebra-host-7431"

var hosts = &z0.Setting[string]{Key: "shop.net.hosts", Default: "a", OneOf: []string{"a", secret}, Live: true, Redacted: true}

var scopes = map[string][]string{
	"none":    nil,
	"reader":  {"settings:read", "settings:list"},
	"updater": {"settings:update", "settings:patch"},
	"upread":  writeScopes,
	"reveal":  {"settings:read", "settings:list"}, // the actor "reveal" is the one a table may name (pg_test.go: revealRows)
	"admin":   slices.Clone(writeScopes),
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
	db := newPG(t)
	ev := make(chan z0.Event, 16)
	app, err := z0.New([]z0.Interface{}, append(testOptions(), db.opt,
		withSettings(maxPage, hosts), z0.WithAuth(aud, verifyAll, "https://idp.test"),
		withHandler(z0.Handler{Name: "seen", Resources: []string{"setting"}, Func: func(_ context.Context, _ http.Handler, e z0.Event) error { ev <- e; return nil }}))...)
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

// Who reads a Redacted value is one deny row on redacted and the actor, which the owner chooses: ann reveals, bob gets the 404 of an absent id
// and no entry in a list, and a create of such a key by bob is refused whatever its value.
func TestRevealIsARowOnTheActor(t *testing.T) {
	h := scoped(t, table(
		`{"key":"hide","when":{"all":[{"field":"redacted","eq":true},{"field":"$actor.id","ne":"ann"}]},"then":{"effect":"deny"}}`,
		`{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`), maxPage, hosts)
	const sc = "|settings:read,settings:create,settings:update,settings:delete,settings:restore"
	ann, bob := "ann"+sc, "bob"+sc
	sid := str(h.must(201, ann, "POST", "/settings", `{"key":"shop.net.hosts","value":"\"`+secret+`\""}`), "id")
	oid := str(h.must(201, bob, "POST", "/settings", `{"key":"shop.api.max_page","value":"7"}`), "id")
	if v := str(h.must(200, ann, "GET", "/settings/"+sid, ""), "value"); !strings.Contains(v, secret) {
		t.Errorf("ann does not read the value: %q", v)
	}
	h.must(404, bob, "GET", "/settings/"+sid, "")
	if c, m := h.call(bob, "POST", "/settings", `{"key":"shop.net.hosts@eu","value":"\"a\""}`); c != 403 && c != 404 {
		t.Errorf("bob creates a Redacted key: %d %v", c, m)
	}
	for tok, want := range map[string]int{ann: 2, bob: 1} {
		items, _ := h.must(200, tok, "GET", "/settings", "")["items"].([]any)
		if len(items) != want || strings.Contains(fmt.Sprint(items), secret) != (want == 2) {
			t.Errorf("%s lists %d entries, want %d: %v", strings.SplitN(tok, "|", 2)[0], len(items), want, items)
		}
	}
	h.must(200, bob, "GET", "/settings/"+oid, "")
}

// A table that names settings:reveal, which the module no longer declares, is refused at the start: no row of a policy reads a scope the
// catalogue lacks, so a table left over from before cannot silently stop hiding a value.
func TestATableNamingSettingsRevealIsRefusedAtStart(t *testing.T) {
	_, err := z0.New([]z0.Interface{}, append(table(
		`{"key":"hide","when":{"all":[{"field":"redacted","eq":true},{"field":"$request.scopes","lacks":"settings:reveal"}]},"then":{"effect":"deny"}}`,
		`{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`),
		newPG(t).opt, withSettings(hosts), z0.WithAuth(aud, verifyAll, "https://idp.test"))...)
	if err == nil || !strings.Contains(err.Error(), "settings:reveal") {
		t.Fatalf("a table naming settings:reveal starts: %v", err)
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
