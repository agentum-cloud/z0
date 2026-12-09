// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// The Digest value goes to a chain of persons on every path a request can take: here the paths of real authentication (the principal of a
// verifier's token, not a test header), MCP, and a Hook's Writer.

// authSend sends one request through the authenticated app, with the bearer token tok ("" for none).
func authSend(f *authFixture, method, path, body, tok string, hdr ...string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// Go-must 7a, 7b: with real authentication, a person's token gets the value on the REST create; an agent's, a service's, a
// verifier that says nothing, and every word that is no kind get a pending key; no token is 401 and makes no key; and only a person's token
// activates a pending key (the agent's own is 403).
func TestTheValueGoesToAPersonsTokenOnRESTAndToNoOther(t *testing.T) {
	t.Parallel()
	f := newAuth(t, kindVerifier, []Interface{Key{}})
	for tok := range map[string]bool{"person": true, "agent": true, "service": true, "unknown": true, "Person": true, "admin": true, "padded": true, "system": true} {
		c, body := authSend(f, "POST", "/keys", `{"name":"`+tok+`"}`, tok)
		if c != 201 {
			t.Fatalf("%s: %d %s", tok, c, body)
		}
		val, _ := decode(t, body)["token"].(string)
		if tok != "person" && strings.Contains(body, `"token"`) {
			t.Errorf("%s: the answer holds a value: %s", tok, body)
		} else if tok == "person" && !keyShape.MatchString(val) {
			t.Errorf("person: the answer holds no value: %s", body)
		}
	}
	if c, body := authSend(f, "POST", "/keys", `{"name":"nobody"}`, ""); c != 401 || strings.Contains(body, `"token"`) {
		t.Errorf("no token: %d %s, want 401 and no value", c, body)
	}
	_, list := authSend(f, "GET", "/keys", "", "person")
	if n := strings.Count(list, `"name"`); n != 8 {
		t.Errorf("%d keys listed, want the 8 made by a token and none by no token: %s", n, list)
	}
	if strings.Contains(list, `"token"`) {
		t.Errorf("a list holds a digest or a value: %s", list)
	}

	_, body := authSend(f, "POST", "/keys", `{"name":"a"}`, "agent")
	id := decode(t, body)["id"].(string)
	if c, got := authSend(f, "POST", "/keys/"+id+"/activate", "", "agent", "If-Match", `"1"`); c != 403 || strings.Contains(got, `"token"`) {
		t.Errorf("an agent's token activates: %d %s, want 403 and no value", c, got)
	}
	c, got := authSend(f, "POST", "/keys/"+id+"/activate", "", "person", "If-Match", `"1"`)
	if val, _ := decode(t, got)["token"].(string); c != 200 || !keyShape.MatchString(val) {
		t.Errorf("a person's token activates: %d %s, want the value", c, got)
	}
}

var (
	valueText = regexp.MustCompile(`p_[A-Za-z0-9_-]{43}`)
	idText    = regexp.MustCompile(`"id":"([0-9a-f-]{36})"`)
)

// Go-must 7a: MCP over HTTP acts at most as an agent (TestMCPKindAtMostAgent), so no token gets the value in the answer of its create
// tool, a person's included: the key is pending, a read through MCP shows no value, and the person's own REST token then activates it.
// A person who wants the value signs in over REST or the app: the token of MCP never gets it.
func TestNoTokenGetsTheValueThroughMCPAndAPersonActivatesAfterwards(t *testing.T) {
	t.Parallel()
	for _, tok := range []string{"person", "agent", "service", "unknown"} {
		f := newAuth(t, kindVerifier, []Interface{Key{}})
		ts := httptest.NewServer(f.app)
		t.Cleanup(ts.Close)
		cs, err := mcpWithToken(ts, tok)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		href := hrefOf(t, cs, "/keys")
		text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"name": "m"}})
		if isErr {
			t.Fatalf("%s: %s", tok, text)
		}
		if valueText.MatchString(text) || strings.Contains(text, `"token"`) {
			t.Errorf("%s: the create tool's result holds a value: %s", tok, text)
		}
		if list, _ := tool(t, cs, "run", map[string]any{"href": href}); valueText.MatchString(list) || strings.Contains(list, `"token"`) {
			t.Errorf("%s: a read through MCP holds a value or a digest: %s", tok, list)
		}
		if tok != "person" {
			continue
		}
		id := idText.FindStringSubmatch(text)[1]
		c, got := authSend(f, "POST", "/keys/"+id+"/activate", "", "person", "If-Match", `"1"`)
		if val, _ := decode(t, got)["token"].(string); c != 200 || !keyShape.MatchString(val) {
			t.Errorf("the person's REST token activates the key MCP made: %d %s, want the value", c, got)
		}
	}
}

// Go-must 9b: a create made through a Hook's Writer by an agent has no holder and gets a pending key, and so does the one nested in
// it; neither shows a value. (A person's nested create is refused: TestACreateNestedInADigestCreateNeverFillsTheOuterAnswer.)
func TestAHookWriterCreateByAnAgentIsPending(t *testing.T) {
	t.Parallel()
	digestAppOf(t, []Interface{SelfNester{}, Key{}}, func(t *testing.T, u string, store model.Store) {
		c, body := send(t, "POST", u+"/self_nesters", `{"name":"outer-key"}`, "", asHeader("agent", "bot", "")...)
		if c != 201 || strings.Contains(body, `"token"`) {
			t.Fatalf("an agent's create with a Hook that writes a Key: %d %s, want 201 and no value", c, body)
		}
		for _, res := range []string{"self_nester", "key"} {
			rows := storedRows(t, store, res)
			if len(rows) != 1 || rows[0]["token"] != nil || rows[0]["hint"] != nil {
				t.Errorf("%s rows %v, want one pending row", res, rows)
			}
		}
	})
}

// Go-must 5: a replay of a create, and of an activate, under one Idempotency-Key answers the kept record, says it is a replay and
// shows no value; the first answer of each is no-store and shows the value once.
func TestAReplayOfACreateAndOfAnActivateIsMarkedAndHidesTheValue(t *testing.T) {
	t.Parallel()
	digestApp(t, func(t *testing.T, u string, store model.Store) {
		asPerson := func(extra ...string) []string { return append(append([]string{}, person...), extra...) }
		c, h, first := hdo(t, "POST", u+"/keys", `{"name":"a"}`, asPerson("Idempotency-Key", "c1")...)
		val, _ := decode(t, first)["token"].(string)
		if c != 201 || !keyShape.MatchString(val) || h.Get("Cache-Control") != "no-store" || h.Get("Idempotent-Replayed") != "" {
			t.Fatalf("create: %d %v %s", c, h, first)
		}
		c, h, again := hdo(t, "POST", u+"/keys", `{"name":"a"}`, asPerson("Idempotency-Key", "c1")...)
		if c != 201 || h.Get("Idempotent-Replayed") != "true" || strings.Contains(again, val) || strings.Contains(again, `"token"`) {
			t.Errorf("create replay: %d %v %s, want 201, Idempotent-Replayed true and no value", c, h, again)
		}

		id, _ := pendingKey(t, u)
		act := asPerson("Idempotency-Key", "a1", "If-Match", `"1"`)
		c, h, first = hdo(t, "POST", u+"/keys/"+id+"/activate", "", act...)
		val, _ = decode(t, first)["token"].(string)
		if c != 200 || !keyShape.MatchString(val) || h.Get("Cache-Control") != "no-store" || h.Get("Idempotent-Replayed") != "" {
			t.Fatalf("activate: %d %v %s, want 200, the value and no-store", c, h, first)
		}
		c, h, again = hdo(t, "POST", u+"/keys/"+id+"/activate", "", act...)
		if c != 200 || h.Get("Idempotent-Replayed") != "true" || strings.Contains(again, val) || strings.Contains(again, `"token"`) {
			t.Errorf("activate replay: %d %v %s, want 200, Idempotent-Replayed true and no value", c, h, again)
		}
		for _, r := range storedRows(t, store, "key") {
			if r["id"] == id && r["token"] != model.DigestHex(val) {
				t.Errorf("the replay changed the digest of the activated key: %v", r["token"])
			}
		}
		_ = store.View(t.Context(), func(tx model.Tx) error {
			for _, k := range []string{"c1", "a1"} {
				row, ok, err := tx.LoadKey("ann"+model.ViaSep, k, time.Time{}) // a key is kept under its actor and its Via
				if !ok || err != nil || strings.Contains(string(row.Value), val) || strings.Contains(string(row.Value), model.DigestHex(val)) {
					t.Errorf("the kept answer %s (found %v, %v) holds the value or the digest: %s", k, ok, err, row.Value)
				}
			}
			return nil
		})
	})
}
