// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/rest"
)

// The Allow-Headers of core's preflight answer is the one list of request headers z0 reads, never what the preflight asks for: a page that
// sends MCP-Protocol-Version, Idempotency-Key or If-Match is allowed to, a header z0 does not read is not.
func TestThePreflightAllowsTheHeadersCoreReadsAndReflectsNone(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(Route{Method: "POST", Path: "/act", ID: "act", Public: true, CrossOrigin: true, Handler: h}))
	r := preflightOf(t, ts.URL+"/act", "POST", "Access-Control-Request-Headers", "MCP-Protocol-Version, X-Not-Read")
	if r.StatusCode != 204 {
		t.Fatalf("the preflight: %d, want 204", r.StatusCode)
	}
	allowed := r.Header.Get("Access-Control-Allow-Headers")
	for _, name := range []string{"Authorization", "Content-Type", "If-Match", "Idempotency-Key", "MCP-Protocol-Version", "Mcp-Session-Id", "Approval-Request"} {
		if !strings.Contains(allowed, name) {
			t.Errorf("Allow-Headers %q lacks %s", allowed, name)
		}
	}
	if strings.Contains(allowed, "X-Not-Read") || allowed != rest.RequestHeaders {
		t.Errorf("Allow-Headers %q reflects the request or differs from the one list", allowed)
	}
}

// A path served by a legacy Plugin.Public handler that is not opened to another origin gets no preflight into its handler (rg3a3-2: the
// guard of serveRoute): a 405, with the handler not called; the request itself still reaches it.
func TestALegacyPublicHandlerNeverSeesAPreflight(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	legacy := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { ran.Add(1); w.WriteHeader(http.StatusNoContent) })
	_, ts := postgresApp(t, []Interface{Mailbag{}}, plugPublic(legacy, "/legacy"))
	if r := preflightOf(t, ts.URL+"/legacy", "POST"); r.StatusCode != 405 || ran.Load() != 0 {
		t.Errorf("the preflight of a legacy public path: %d, handler ran %d times, want 405 and 0", r.StatusCode, ran.Load())
	}
	if code, _ := send(t, "POST", ts.URL+"/legacy", `{}`, ""); code != 204 || ran.Load() != 1 {
		t.Errorf("the request itself: %d, handler ran %d times, want 204 and 1", code, ran.Load())
	}
}

// preflightOf sends an OPTIONS with Access-Control-Request-Method asked, from another origin, with the headers h (key, value pairs).
func preflightOf(t *testing.T, url, asked string, h ...string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodOptions, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://spa.example.com")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Access-Control-Request-Method", asked)
	for i := 0; i < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, r.Body)
	_ = r.Body.Close()
	return r
}

// Core answers every preflight of an opened operation itself (rg3a2-1): no handler runs for an OPTIONS that carries
// Access-Control-Request-Method, with no token or with one, checked or not, held scope or not; a preflight of a method that is not opened is
// a 405 (a 401 with no token on a route behind it), never a handler's. A request of the method itself still runs its handler.
func TestCoreAnswersEveryPreflightAndNoHandlerSeesOne(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ran.Add(1); _, _ = io.WriteString(w, "ran "+r.Method) })
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}
		switch tok {
		case "plain":
		case "noscope":
			p.CheckScopes, p.Scopes = true, []string{"mailbags:list"}
		case "with":
			p.Scopes = []string{"routes:act"}
		default:
			return Principal{}, ErrInvalidToken
		}
		return p, nil
	}
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), routedPlugin(
		Route{Method: "POST", Path: "/act", ID: "act", CrossOrigin: true, Handler: h},
		Route{Method: "GET", Path: "/act", ID: "act_get", Handler: h},
		Route{Method: "POST", Path: "/open", ID: "open", Public: true, CrossOrigin: true, Handler: h},
		Route{Method: "POST", Path: "/shut", ID: "shut", Public: true, Handler: h},
	))
	bearer := func(tok string) []string { return []string{"Authorization", "Bearer " + tok} }
	for _, c := range []struct {
		path, asked string
		h           []string
		code        int
	}{
		{"/act", "POST", nil, 204},
		{"/act", "POST", bearer("plain"), 204},
		{"/act", "POST", bearer("noscope"), 204},
		{"/act", "POST", bearer("with"), 204},
		{"/open", "POST", nil, 204},
		{"/open", "POST", bearer("plain"), 204},
		{"/act", "GET", nil, 401}, // GET /act is not opened to another origin
		{"/act", "GET", bearer("with"), 405},
		{"/act", "DELETE", bearer("with"), 405},
		{"/shut", "POST", nil, 405},
		{"/open", "GET", nil, 405},
	} {
		r := preflightOf(t, ts.URL+c.path, c.asked, c.h...)
		if r.StatusCode != c.code {
			t.Errorf("OPTIONS %s asking %s %v: %d, want %d", c.path, c.asked, c.h, r.StatusCode, c.code)
		}
		if c.code != 204 {
			continue
		}
		if got := r.Header.Get("Access-Control-Allow-Methods"); got != c.asked {
			t.Errorf("OPTIONS %s: Allow-Methods %q, want %q", c.path, got, c.asked)
		}
		if r.Header.Get("Access-Control-Allow-Origin") != "*" || r.Header.Get("Access-Control-Allow-Headers") != rest.RequestHeaders ||
			r.Header.Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("OPTIONS %s: the CORS headers are %v, want any origin, the request headers z0 reads, no credentials", c.path, r.Header)
		}
	}
	// an OPTIONS that is no preflight is no request any route serves
	if code, _ := send(t, "OPTIONS", ts.URL+"/act", "", "", bearer("with")...); code != 405 {
		t.Errorf("an OPTIONS with no Access-Control-Request-Method: %d, want 405", code)
	}
	if ran.Load() != 0 {
		t.Fatalf("a handler ran %d times for a preflight, want 0", ran.Load())
	}
	if code, body := send(t, "POST", ts.URL+"/act", "", "", bearer("with")...); code != 200 || !strings.Contains(body, "ran POST") {
		t.Errorf("the request itself: %d %q, want its handler's answer", code, body)
	}
}

// A token that holds only the scope of one route is a checked token (rg3a2-2): it gets 403 insufficient_scope at another route, and at every
// resource operation (where an unchecked token is judged by the table alone).
func TestATokenOfOneRouteScopeIsCheckedEverywhereElse(t *testing.T) {
	t.Parallel()
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}
		switch tok {
		case "a":
			p.Scopes = []string{"routes:a"}
		case "plain": // no scope at all: judged by the table
		default:
			return Principal{}, ErrInvalidToken
		}
		return p, nil
	}
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), routedPlugin(
		Route{Method: "GET", Path: "/a", ID: "a", Handler: text("a")},
		Route{Method: "GET", Path: "/b", ID: "b", Handler: text("b")},
	))
	for _, c := range []struct {
		tok, path string
		code      int
		want      string
	}{
		{"a", "/a", 200, "a GET /a"},
		{"a", "/b", 403, "routes:b"},
		{"a", "/mailbags", 403, "mailbags:list"},
		{"plain", "/mailbags", 200, ""},
	} {
		code, body := send(t, "GET", ts.URL+c.path, "", "", "Authorization", "Bearer "+c.tok)
		if code != c.code || !strings.Contains(body, c.want) || c.code == 403 && !strings.Contains(body, "insufficient_scope") {
			t.Errorf("token %s at %s: %d %q, want %d with %q", c.tok, c.path, code, body, c.code, c.want)
		}
	}
}
