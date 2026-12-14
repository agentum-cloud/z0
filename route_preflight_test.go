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

// Core's own refusal (401, 403) at a CrossOrigin route carries Access-Control-Allow-Origin: *, so that a browser client can read why it was
// refused (G3 ruling); the answer of the handler carries the CORS headers it sets (here none) and a route that is not CrossOrigin carries none.
func TestEveryAnswerOfACrossOriginRouteCarriesTheCORSOrigin(t *testing.T) {
	t.Parallel()
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}
		switch tok {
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
		Route{Method: "POST", Path: "/act", ID: "act", CrossOrigin: true, Handler: text("act")},
		Route{Method: "GET", Path: "/act", ID: "act_get", Handler: text("act_get")},
		Route{Method: "POST", Path: "/open", ID: "open", Public: true, CrossOrigin: true, Handler: text("open")},
		Route{Method: "POST", Path: "/shut", ID: "shut", Public: true, Handler: text("shut")},
	))
	cross := []string{"Origin", "https://spa.example.com", "Sec-Fetch-Site", "cross-site"}
	for _, c := range []struct {
		name, method, path string
		h                  []string
		code               int
		origin             string
	}{
		{"core 401 at a CrossOrigin route", "POST", "/act", cross, 401, "*"},
		{"core 403 at a CrossOrigin route", "POST", "/act", append([]string{"Authorization", "Bearer noscope"}, cross...), 403, "*"},
		{"the handler's answer is its own", "POST", "/act", append([]string{"Authorization", "Bearer with"}, cross...), 200, ""},
		{"a public CrossOrigin route, the handler's answer", "POST", "/open", cross, 200, ""},
		{"core 401 at a route that is not CrossOrigin", "GET", "/act", nil, 401, ""},
		{"core 403 at a route that is not CrossOrigin", "GET", "/act", []string{"Authorization", "Bearer noscope"}, 403, ""},
		{"a public route that is not CrossOrigin", "POST", "/shut", nil, 200, ""},
	} {
		req, err := http.NewRequest(c.method, ts.URL+c.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(c.h); i += 2 {
			req.Header.Set(c.h[i], c.h[i+1])
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		expose := ""
		if c.origin == "*" { // the challenge is readable by the script only when exposed (rg3s-3)
			expose = "WWW-Authenticate, Retry-After"
		}
		if got := r.Header.Get("Access-Control-Allow-Origin"); r.StatusCode != c.code || got != c.origin || r.Header.Get("Access-Control-Expose-Headers") != expose {
			t.Errorf("%s: %d with Access-Control-Allow-Origin %q and Expose-Headers %q, want %d with %q and %q", c.name, r.StatusCode, got, r.Header.Get("Access-Control-Expose-Headers"), c.code, c.origin, expose)
		}
	}
}

// crossPost sends a POST as a page of another origin does (body empty), with the headers h (key, value pairs), and gives the response.
func crossPost(t *testing.T, url string, h ...string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://spa.example.com")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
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

// CrossSite leaves the Guard's Origin check and nothing else (rg3s-1, RFC 9700 2.6): a form another site posts is served, and no preflight,
// no GET of the path and no answer carries a CORS header; a route that is neither CrossSite nor CrossOrigin refuses the same post (403).
func TestACrossSiteRouteLeavesTheOriginCheckAndAnswersNoCORS(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(
		Route{Method: "POST", Path: "/form", ID: "form", Public: true, CrossSite: true, Handler: text("form")},
		Route{Method: "GET", Path: "/form", ID: "form_get", Public: true, Handler: text("form_get")},
		Route{Method: "POST", Path: "/shut", ID: "shut", Public: true, Handler: text("shut")},
	))
	cors := func(r *http.Response) (n []string) {
		for k := range r.Header {
			if strings.HasPrefix(k, "Access-Control-") {
				n = append(n, k)
			}
		}
		return n
	}
	if r := crossPost(t, ts.URL+"/form"); r.StatusCode != 200 || len(cors(r)) != 0 {
		t.Errorf("a cross-site post of a CrossSite route: %d %v, want 200 and no CORS header", r.StatusCode, r.Header)
	}
	if r := crossPost(t, ts.URL+"/shut"); r.StatusCode != 403 {
		t.Errorf("a cross-site post of another route: %d, want 403", r.StatusCode)
	}
	if r := preflightOf(t, ts.URL+"/form", "POST"); r.StatusCode != 405 || len(cors(r)) != 0 {
		t.Errorf("the preflight of a CrossSite route: %d %v, want 405 and no CORS header", r.StatusCode, r.Header)
	}
	if r := preflightOf(t, ts.URL+"/form", "GET"); r.StatusCode != 405 || len(cors(r)) != 0 {
		t.Errorf("a preflight of the GET of that path: %d %v, want 405 and no CORS header", r.StatusCode, r.Header)
	}
}

// A refusal of the body that core writes inside the handler (Body.Read: 415) at a CrossOrigin route carries the any-origin headers too
// (rg3c-11), unless the handler has set an origin header itself; at a route that is not CrossOrigin it carries none.
func TestABodyRefusalAtACrossOriginRouteCarriesTheCORSOrigin(t *testing.T) {
	t.Parallel()
	body := Body{String("a")}
	read := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := body.Read(w, r); ok {
			w.WriteHeader(http.StatusNoContent)
		}
	})
	own := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "https://spa.example.com")
		read.ServeHTTP(w, r)
	})
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(
		Route{Method: "POST", Path: "/open", ID: "open", Public: true, CrossOrigin: true, Body: body, Handler: read},
		Route{Method: "POST", Path: "/own", ID: "own", Public: true, CrossOrigin: true, Body: body, Handler: own},
	))
	for path, want := range map[string]string{"/open": "*", "/own": "https://spa.example.com"} {
		r := crossPost(t, ts.URL+path, "Content-Type", "text/plain")
		if got := r.Header.Get("Access-Control-Allow-Origin"); r.StatusCode != 415 || got != want {
			t.Errorf("%s: %d with Access-Control-Allow-Origin %q, want 415 with %q", path, r.StatusCode, got, want)
		}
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
