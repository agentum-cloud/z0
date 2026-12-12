// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/internal/model"
)

const (
	authRes  = "https://api.example.com"
	authMeta = authRes + "/.well-known/oauth-protected-resource"
)

var (
	restAud = []string{authRes}
	mcpAud  = []string{authRes + "/mcp"}
	bothAud = []string{authRes, authRes + "/mcp"}
)

// Memo has rows (memoRows) that read the principal: read to see (memos:read), write to change (memos:create), and nobody without one.
type Memo struct{ Schema }

func (Memo) Fields() []Field { return []Field{String("text").MaxLen(50)} }

// verifier is the verifier of the tests: the token names what it answers. calls counts its calls.
func verifier(calls *atomic.Int32) Verifier {
	return func(ctx context.Context, tok string) (Principal, error) {
		calls.Add(1)
		switch tok {
		case "rest":
			return Principal{Actor: "ann", Scopes: memoScopes, Audience: restAud}, nil
		case "mcp":
			return Principal{Actor: "ann", Scopes: memoScopes, Audience: mcpAud}, nil
		case "both":
			return Principal{Actor: "ann", Scopes: memoScopes, Audience: bothAud}, nil
		case "readonly":
			return Principal{Actor: "rob", Scopes: []string{"memos:read", "memos:list"}, Audience: bothAud}, nil
		case "slash":
			return Principal{Actor: "ann", Audience: []string{authRes + "/", authRes + "/mcp/"}}, nil
		case "prefix":
			return Principal{Actor: "ann", Audience: []string{authRes + "/mcp/x"}}, nil
		case "noactor":
			return Principal{Audience: bothAud}, nil
		case "badactor":
			return Principal{Actor: "a\xffb", Audience: bothAud}, nil
		case "nulactor":
			return Principal{Actor: "a\x00b", Audience: bothAud}, nil
		case "down":
			return Principal{}, errors.New("the key set did not answer")
		case "wrapped":
			return Principal{}, fmt.Errorf("expired: %w", ErrInvalidToken)
		case "panic":
			panic("boom")
		case "wait": // answers when the deadline ends, as a verifier that looks at its context does
			<-ctx.Done()
			return Principal{}, ctx.Err()
		}
		return Principal{}, ErrInvalidToken
	}
}

// seen is what the innermost layer (a WithMiddleware, after the pipeline) saw of each request that reached it.
type seen struct {
	mu   sync.Mutex
	rows []string
}

func (s *seen) add(r string) { s.mu.Lock(); s.rows = append(s.rows, r); s.mu.Unlock() }
func (s *seen) last() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.rows) == 0 {
		return ""
	}
	return s.rows[len(s.rows)-1]
}
func (s *seen) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.rows) }

// inner records "<method> <path> actor=<id> principal=<actor|-> auth=<header>", and answers /echo with the headers it got.
func (s *seen) inner() Option {
	return WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFrom(r.Context())
			if !ok {
				p.Actor = "-"
			}
			s.add(fmt.Sprintf("%s %s actor=%s principal=%s auth=%q", r.Method, r.URL.Path, model.ActorFrom(r.Context()).ID, p.Actor, r.Header.Get("Authorization")))
			if r.URL.Path == "/echo" {
				_ = json.NewEncoder(w).Encode(r.Header)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
}

type authFixture struct {
	app   *App
	calls *atomic.Int32
	seen  *seen
}

func newAuth(t *testing.T, v Verifier, schemas []Interface, opts ...Option) *authFixture {
	t.Helper()
	return newAuthAt(t, authRes, v, schemas, opts...)
}

// newAuthAt is newAuth for a resource at another address. The start warning goes nowhere.
func newAuthAt(t *testing.T, resource string, v Verifier, schemas []Interface, opts ...Option) *authFixture {
	t.Helper()
	f := &authFixture{calls: &atomic.Int32{}, seen: &seen{}}
	if v == nil {
		v = verifier(f.calls)
	}
	all := append(append([]Option{WithAuth(resource, v, "https://idp.example.com"), f.seen.inner()}, allowAllSeed(schemas)...), opts...)
	c := newConfig(append(all, pgStore(t, schemas, all...)))
	a, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf(), io.Discard, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	f.app = a
	return f
}

func (f *authFixture) do(method, target string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.Host = "localhost"
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Add(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	return w
}

func bearerOf(tok string) []string { return []string{"Authorization", "Bearer " + tok} }

func TestAuthPublicPathsAreExactAndAskNoOne(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Order{}})
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/healthz", 200}, {"HEAD", "/healthz", 200}, {"GET", "/%68ealthz", 200},
		{"GET", "/.well-known/oauth-protected-resource", 200}, {"HEAD", "/.well-known/oauth-protected-resource", 200},
		{"GET", "/.well-known/oauth-protected-resource/mcp", 200}, {"GET", "/_explorer", 200}, {"GET", "/%5Fexplorer", 200},
		{"POST", "/healthz", 405},
		{"GET", "//healthz", 401}, {"GET", "/./healthz", 401}, {"GET", "/x/../healthz", 401}, {"GET", "/healthz/", 401},
		{"GET", "/healthz.", 401}, {"GET", "/HEALTHZ", 401}, {"GET", "/healthz;x", 401}, {"GET", "/healthz%2F", 401},
		{"GET", "/_explorer/", 401}, {"GET", "/_explorer/openapi.json", 401}, {"GET", "/openapi.json", 401},
		{"GET", "/healthz-admin", 401}, {"GET", "/mcp", 401}, {"GET", "/", 401}, {"GET", "/orders", 401},
		{"GET", "/.well-known/oauth-protected-resource/", 401}, {"GET", "/.well-known/oauth-protected-resource/x", 401},
		{"GET", "/.well-known/oauth-authorization-server", 401},
	} {
		if w := f.do(c.method, c.path); w.Code != c.want {
			t.Errorf("%s %s: %d, want %d: %s", c.method, c.path, w.Code, c.want, w.Body)
		}
	}
	if n := f.calls.Load(); n != 0 {
		t.Errorf("the verifier was called %d times with no token", n)
	}
	// A token on a public path is not read: not verified, and not given to the handler.
	for _, h := range [][]string{bearerOf("garbage!"), {"Authorization", "Bearer rest, Bearer b"}, {"Authorization", "Basic x"}} {
		if w := f.do("GET", "/healthz", h...); w.Code != 200 || f.seen.last() != `GET /healthz actor= principal=- auth=""` {
			t.Errorf("%v on /healthz: %d, handler saw %s", h, w.Code, f.seen.last())
		}
	}
	two := httptest.NewRequest("GET", "/healthz", nil)
	two.Host = "localhost"
	two.Header.Add("Authorization", "Bearer a")
	two.Header.Add("Authorization", "Bearer b")
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, two)
	if f.calls.Load() != 0 || w.Code != 200 {
		t.Errorf("two headers on /healthz: %d, %d calls", w.Code, f.calls.Load())
	}
}

func TestAuthTheHeaderMatrix(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Order{}})
	long := strings.Repeat("a", 8192)
	for _, c := range []struct {
		name   string
		values []string
		want   int
		param  string // the error parameter of WWW-Authenticate
		called bool
	}{
		{"Bearer", []string{"Bearer rest"}, 200, "", true},
		{"bearer", []string{"bearer rest"}, 200, "", true},
		{"BEARER", []string{"BEARER rest"}, 200, "", true},
		{"two spaces", []string{"Bearer  rest"}, 200, "", true},
		{"trailing space", []string{"Bearer rest "}, 200, "", true},
		{"leading space", []string{" Bearer rest"}, 200, "", true},
		{"padding", []string{"Bearer rest=="}, 401, "invalid_token", true},
		{"8192", []string{"Bearer " + long}, 401, "invalid_token", true},
		{"8193", []string{"Bearer " + long + "a"}, 400, "invalid_request", false},
		{"8192 and =", []string{"Bearer " + long + "="}, 400, "invalid_request", false},
		{"none", nil, 401, "", false},
		{"empty", []string{""}, 401, "", false},
		{"basic", []string{"Basic cmVzdA=="}, 401, "", false},
		{"tab", []string{"Bearer\trest"}, 401, "", false},
		{"no token", []string{"Bearer"}, 400, "invalid_request", false},
		{"inner space", []string{"Bearer re st"}, 400, "invalid_request", false},
		{"comma", []string{"Bearer a,b"}, 400, "invalid_request", false},
		{"two in one", []string{"Bearer a, Bearer b"}, 400, "invalid_request", false},
		{"two lines", []string{"Bearer rest", "Bearer rest"}, 400, "invalid_request", false},
		{"empty and one", []string{"", "Bearer rest"}, 400, "invalid_request", false},
		{"tab inside", []string{"Bearer re\tst"}, 400, "invalid_request", false},
		{"NUL", []string{"Bearer re\x00st"}, 400, "invalid_request", false},
		{"newline", []string{"Bearer rest\n"}, 200, "", true}, // the ends are trimmed; Go's header reader never gives one
		{"inner newline", []string{"Bearer re\nst"}, 400, "invalid_request", false},
		{"quote", []string{`Bearer "rest"`}, 400, "invalid_request", false},
		{"non-ASCII", []string{"Bearer résumé"}, 400, "invalid_request", false},
		{"equals first", []string{"Bearer ==="}, 400, "invalid_request", false},
	} {
		before := f.calls.Load()
		req := httptest.NewRequest("GET", "/orders", nil)
		req.Host = "localhost"
		req.Header["Authorization"] = c.values
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, req)
		if w.Code != c.want || (f.calls.Load() > before) != c.called {
			t.Errorf("%s: %d (%d calls), want %d (called %v): %s", c.name, w.Code, f.calls.Load()-before, c.want, c.called, w.Body)
			continue
		}
		if c.want == 200 {
			continue
		}
		wa := w.Header().Get("WWW-Authenticate")
		want := `Bearer resource_metadata="` + authMeta + `"`
		if c.param != "" {
			want = `Bearer error="` + c.param + `", resource_metadata="` + authMeta + `"`
		}
		if wa != want {
			t.Errorf("%s: WWW-Authenticate %q, want %q", c.name, wa, want)
		}
	}
}

func TestAuthTheAnswersAreProblemsThatNoCacheKeeps(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Order{}})
	for _, c := range []struct {
		hdr  []string
		path string
		want int
		code string
		meta string
	}{
		{nil, "/orders", 401, "unauthorized", authMeta},
		{nil, "/mcp", 401, "unauthorized", authMeta + "/mcp"},
		{bearerOf("nope"), "/orders", 401, "unauthorized", authMeta},
		{bearerOf("wrapped"), "/orders", 401, "unauthorized", authMeta},
		{bearerOf("rest"), "/mcp", 401, "unauthorized", authMeta + "/mcp"},
		{[]string{"Authorization", "Bearer a b"}, "/orders", 400, "invalid_header", authMeta},
		{bearerOf("down"), "/orders", 503, "internal_error", ""},
		{bearerOf("panic"), "/orders", 500, "internal_error", ""},
		{bearerOf("noactor"), "/orders", 500, "internal_error", ""},
		{bearerOf("badactor"), "/orders", 500, "internal_error", ""},
		{bearerOf("nulactor"), "/orders", 500, "internal_error", ""},
	} {
		w := f.do("GET", c.path, c.hdr...)
		var p struct {
			Status int
			Code   string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != c.want || p.Status != c.want || p.Code != c.code ||
			w.Header().Get("Content-Type") != "application/problem+json" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%v %s: %d %v %s", c.hdr, c.path, w.Code, w.Header(), w.Body)
		}
		if got := w.Header().Get("WWW-Authenticate"); (c.meta == "") != (got == "") || (c.meta != "" && !strings.Contains(got, `resource_metadata="`+c.meta+`"`)) {
			t.Errorf("%v %s: WWW-Authenticate %q, want the metadata %q", c.hdr, c.path, got, c.meta)
		}
		if c.want == 503 && w.Header().Get("Retry-After") != "1" {
			t.Errorf("503 without Retry-After: %v", w.Header())
		}
	}
	if f.seen.count() != 0 {
		t.Errorf("a refused request reached a handler: %v", f.seen.rows)
	}
}

func TestAuthTheAudienceIsThePathsOwn(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Order{}})
	for _, c := range []struct {
		tok, path string
		want      int
	}{
		{"rest", "/orders", 200}, {"mcp", "/orders", 401}, {"both", "/orders", 200},
		{"rest", "/mcp", 401}, {"mcp", "/mcp", 405}, {"both", "/mcp", 405}, // /mcp keeps no session: a GET is 405, past the pipeline
		{"rest", "/%6Dcp", 401}, {"mcp", "/%6Dcp", 405},
		{"rest", "/mcp/", 404}, {"mcp", "/mcp/", 401}, {"mcp", "//mcp", 401}, {"mcp", "/MCP", 401}, {"mcp", "/mcp/x", 401},
		{"slash", "/orders", 200}, {"slash", "/mcp", 405}, // equal once a trailing slash is cut from each side
		{"prefix", "/orders", 401}, {"prefix", "/mcp", 401}, // never a prefix
		{"rest", "/openapi.json", 200}, {"mcp", "/openapi.json", 401},
		{"readonly", "/orders", 200},
	} {
		if w := f.do("GET", c.path, bearerOf(c.tok)...); w.Code != c.want {
			t.Errorf("%s on %s: %d, want %d: %s", c.tok, c.path, w.Code, c.want, w.Body)
		}
	}
	if w := f.do("OPTIONS", "/mcp", "Origin", "https://app.example.com", "Access-Control-Request-Method", "POST"); w.Code != 401 {
		t.Errorf("a preflight to /mcp is %d: fail closed until CORS is decided", w.Code)
	}
}

func TestAuthTheVerifierCannotLetARequestThroughByFailing(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Order{}})
	f.app.timeout = 500 * time.Millisecond
	for _, tok := range []string{"down", "panic", "wait", "noactor", "badactor", "nulactor", "wrapped", "nope"} {
		w := f.do("GET", "/orders", bearerOf(tok)...)
		want := map[string]int{"down": 503, "wait": 503, "panic": 500, "noactor": 500, "badactor": 500, "nulactor": 500, "wrapped": 401, "nope": 401}[tok]
		if w.Code != want || strings.Contains(w.Body.String(), "boom") {
			t.Errorf("%s: %d %s, want %d", tok, w.Code, w.Body, want)
		}
	}
	// A verifier that does not look at its context cannot hold the request past the deadline either.
	release := make(chan struct{})
	g := newAuth(t, func(context.Context, string) (Principal, error) {
		<-release
		return Principal{Actor: "x", Audience: restAud}, nil
	}, []Interface{Order{}})
	g.app.timeout = 250 * time.Millisecond
	if w := g.do("GET", "/orders", bearerOf("slow")...); w.Code != 503 {
		t.Errorf("a verifier that blocks: %d %s", w.Code, w.Body)
	}
	close(release)
	if f.seen.count() != 0 || g.seen.count() != 0 {
		t.Error("a failed verification reached a handler")
	}
}

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *logBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func TestAuthTheTokenIsInNoLogLineAndNoAnswer(t *testing.T) {
	var log logBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	const tok = "tok-4f9c.SECRET"
	for _, how := range []string{"error", "panic", "actor"} {
		f := newAuth(t, func(_ context.Context, token string) (Principal, error) {
			switch how {
			case "error":
				return Principal{}, errors.New("cannot parse " + token)
			case "panic":
				panic("bad token " + token)
			}
			return Principal{Audience: restAud}, nil
		}, []Interface{Order{}})
		w := f.do("GET", "/orders", bearerOf(tok)...)
		if strings.Contains(w.Body.String(), tok) || strings.Contains(fmt.Sprint(w.Header()), tok) {
			t.Errorf("%s: the answer holds the token: %v %s", how, w.Header(), w.Body)
		}
	}
	if s := log.String(); strings.Contains(s, tok) || strings.Count(s, "[token]") != 1 || strings.Count(s, "level=ERROR") != 3 { // only the verifier's error held the token: a panic's line names its type
		t.Errorf("the log:\n%s", s)
	}
}

func TestAuthTheHandlerSeesTheActorThePrincipalAndNoAuthorization(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Order{}})
	w := f.do("GET", "/echo", "Authorization", "Bearer rest", "X-Keep", "1", "Cookie", "a=b")
	if w.Code != 200 || strings.Contains(strings.ToLower(w.Body.String()), "authorization") || !strings.Contains(w.Body.String(), `"X-Keep":["1"]`) {
		t.Errorf("the handler's headers: %d %s", w.Code, w.Body)
	}
	if got := f.seen.last(); got != `GET /echo actor=ann principal=ann auth=""` {
		t.Errorf("handler saw %s", got)
	}
	// The URL and a cookie are no places for a token.
	for _, w := range []*httptest.ResponseRecorder{f.do("GET", "/orders?access_token=rest"), f.do("GET", "/orders", "Cookie", "access_token=rest; Authorization=Bearer rest")} {
		if w.Code != 401 || strings.Contains(w.Header().Get("WWW-Authenticate"), "error=") {
			t.Errorf("a token outside the header: %d %v", w.Code, w.Header())
		}
	}
	if f.calls.Load() != 1 { // the /echo one
		t.Errorf("the verifier was called %d times", f.calls.Load())
	}
}

func TestAuthTheMetadataComesFromTheResourceNotTheHost(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ resource, base string }{{authRes, ""}, {authRes + "/api", "/api"}} {
		f := newAuthAt(t, c.resource, nil, []Interface{Order{}})
		for suffix, want := range map[string]string{"": c.resource, "/mcp": c.resource + "/mcp"} {
			path := "/.well-known/oauth-protected-resource" + c.base + suffix
			req := httptest.NewRequest("GET", path, nil)
			req.Host = "evil.example.net"
			w := httptest.NewRecorder()
			f.app.ServeHTTP(w, req)
			if w.Code != 403 {
				t.Errorf("a foreign Host: %d", w.Code) // the Host check is outside the pipeline
			}
			// The URL the 401 advertises is the public document, and its resource is the address it describes.
			aud := "/orders"
			if suffix != "" {
				aud = "/mcp"
			}
			adv := f.do("GET", aud).Header().Get("WWW-Authenticate")
			if !strings.HasSuffix(adv, `resource_metadata="`+authRes+path+`"`) {
				t.Errorf("%s: the 401 advertises %q, want %s", path, adv, authRes+path)
			}
			for _, method := range []string{"GET", "HEAD"} {
				w = f.do(method, path)
				var md struct {
					Resource             string
					AuthorizationServers []string `json:"authorization_servers"`
				}
				if method == "HEAD" && w.Code == 200 && w.Body.Len() == 0 {
					continue
				}
				if err := json.Unmarshal(w.Body.Bytes(), &md); err != nil || w.Code != 200 || md.Resource != want || len(md.AuthorizationServers) != 1 || md.AuthorizationServers[0] != "https://idp.example.com" {
					t.Errorf("%s %s: %d %s", method, path, w.Code, w.Body)
				}
			}
			if w := f.do("POST", path); w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD, OPTIONS" {
				t.Errorf("POST %s: %d %v", path, w.Code, w.Header())
			}
			for _, near := range []string{path + "/", path + "/x", strings.ToUpper(path)} { // exact: the others need a token
				if w := f.do("GET", near); w.Code != 401 {
					t.Errorf("%s: %d", near, w.Code)
				}
			}
		}
		if c.base != "" { // the path-less documents are no longer public
			if w := f.do("GET", "/.well-known/oauth-protected-resource"); w.Code != 401 {
				t.Errorf("the root document of a resource with a path: %d", w.Code)
			}
		}
		if f.calls.Load() != 0 {
			t.Error("the verifier was asked about a public document")
		}
	}
	g := newAuth(t, nil, []Interface{Order{}}, WithoutMCP())
	if w := g.do("GET", "/.well-known/oauth-protected-resource/mcp"); w.Code != 404 {
		t.Errorf("no /mcp, so no document for it: %d", w.Code)
	}
}

func TestAuthNewRefusesWhatIsNotRight(t *testing.T) {
	t.Parallel()
	ok := func(context.Context, string) (Principal, error) { return Principal{}, nil }
	idp := "https://idp.example.com"
	for _, c := range []struct {
		name string
		opts []Option
		want string
	}{
		{"empty", []Option{WithAuth("", ok, idp)}, "empty resource"},
		{"trailing slash", []Option{WithAuth("https://api.example.com/", ok, idp)}, "ends in a slash"},
		{"http", []Option{WithAuth("http://api.example.com", ok, idp)}, "absolute https URL"},
		{"no scheme", []Option{WithAuth("api.example.com", ok, idp)}, "absolute https URL"},
		{"relative", []Option{WithAuth("/api", ok, idp)}, "absolute https URL"},
		{"no host", []Option{WithAuth("https:///a", ok, idp)}, "absolute https URL"},
		{"query", []Option{WithAuth("https://api.example.com?a=b", ok, idp)}, "absolute https URL"},
		{"fragment", []Option{WithAuth("https://api.example.com#a", ok, idp)}, "absolute https URL"},
		{"userinfo", []Option{WithAuth("https://u:p@api.example.com", ok, idp)}, "absolute https URL"},
		{"quote", []Option{WithAuth(`https://api.example.com/a"b`, ok, idp)}, "absolute https URL"},
		{"space", []Option{WithAuth("https://api.example.com/a b", ok, idp)}, "absolute https URL"},
		{"ftp", []Option{WithAuth("ftp://localhost", ok, idp)}, "absolute https URL"},
		{"nil verifier", []Option{WithAuth(authRes, nil, idp)}, "nil verifier"},
		{"no issuer", []Option{WithAuth(authRes, ok)}, "issuer"},
		{"empty issuer", []Option{WithAuth(authRes, ok, "")}, "issuer"},
		{"issuer http", []Option{WithAuth(authRes, ok, "http://idp.example.com")}, "issuer"},
		{"issuer relative", []Option{WithAuth(authRes, ok, "idp.example.com")}, "issuer"},
		{"second issuer bad", []Option{WithAuth(authRes, ok, idp, "HTTPS://idp.example.com")}, "issuer"},
		{"upper-case scheme", []Option{WithAuth("HTTPS://api.example.com", ok, idp)}, "canonical"},
		{"upper-case host", []Option{WithAuth("https://API.example.com", ok, idp)}, "canonical"},
		{"port 443", []Option{WithAuth("https://api.example.com:443", ok, idp)}, "canonical"},
		{"http port 80", []Option{WithAuth("http://localhost:80", ok, idp)}, "canonical"},
		{"twice", []Option{WithAuth(authRes, ok, idp), WithAuth(authRes, ok, idp)}, "twice"},
	} {
		_, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), c.opts...)...)
		if err == nil || !strings.Contains(err.Error(), c.want) || exitCode(err) != 2 {
			t.Errorf("%s: %v", c.name, err)
		}
		var e syncBuffer
		if code := run(context.Background(), []string{"serve"}, pgEnv(t, []Interface{Order{}}), strings.NewReader(""), io.Discard, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), c.opts...)...); code != 2 {
			t.Errorf("%s: Run exits %d: %s", c.name, code, e.String())
		}
	}
	for _, good := range []string{authRes, "https://api.example.com/base", "https://api.example.com:8443", "http://localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080"} {
		a, err := newApp(context.Background(), resourcesOf(t, Order{}), envOf(), io.Discard, newConfig([]Option{WithAuth(good, ok, idp, "https://tenant.example.com/", "http://localhost:9000"), pgStore(t, []Interface{Order{}}, WithAuth(good, ok, idp, "https://tenant.example.com/", "http://localhost:9000")), pgStore(t, []Interface{Order{}}, WithAuth(good, ok, idp, "https://tenant.example.com/", "http://localhost:9000"), pgStore(t, []Interface{Order{}}, WithAuth(good, ok, idp, "https://tenant.example.com/", "http://localhost:9000"))), pgStore(t, []Interface{Order{}}, WithAuth(good, ok, idp, "https://tenant.example.com/", "http://localhost:9000"), pgStore(t, []Interface{Order{}}, WithAuth(good, ok, idp, "https://tenant.example.com/", "http://localhost:9000")), pgStore(t, []Interface{Order{}}, WithAuth(good, ok, idp, "https://tenant.example.com/", "http://localhost:9000"), pgStore(t, []Interface{Order{}}, WithAuth(good, ok, idp, "https://tenant.example.com/", "http://localhost:9000"))))}))
		if err != nil {
			t.Errorf("%s: %v", good, err)
			continue
		}
		a.Close()
	}
}

func TestAuthWithAPolicyWarnsNothing(t *testing.T) {
	t.Parallel()
	var e syncBuffer
	ok := func(context.Context, string) (Principal, error) { return Principal{}, nil }
	a, err := newApp(context.Background(), resourcesOf(t, Memo{}), envOf(), &e,
		newConfig(append([]Option{WithAuth(authRes, ok, "https://idp.example.com"), pgStore(t, []Interface{Memo{}}, append([]Option{WithAuth(authRes, ok, "https://idp.example.com")}, allowAllSeed([]Interface{Memo{}})...)...)}, allowAllSeed([]Interface{Memo{}})...)))

	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	if e.String() != coreNote {
		t.Errorf("a warning with a policy, beyond core's closed note: %q", e.String())
	}
}

func resourcesOf(t *testing.T, s ...Interface) []model.Resource {
	t.Helper()
	rs, err := resources(s)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// A server of the SDK's client: it sends the token of the test on every request.
type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func mcpWithToken(ts *httptest.Server, token string) (*mcp.ClientSession, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{token}}}, nil)
}

func TestAuthMCPCarriesTheCallersActorAndPrincipalToTheRules(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Memo{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)

	if cs, err := mcpWithToken(ts, ""); err == nil {
		_ = cs.Close()
		t.Fatal("initialize without a token worked")
	} else if !strings.Contains(strings.ToLower(err.Error()), "unauthorized") {
		t.Errorf("no token: %v", err)
	}
	for _, tok := range []string{"rest", "nope"} { // a token for the API is not one for /mcp
		if cs, err := mcpWithToken(ts, tok); err == nil {
			_ = cs.Close()
			t.Fatalf("initialize with the token %s worked", tok)
		}
	}

	cs, err := mcpWithToken(ts, "mcp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	href := hrefOf(t, cs, "/memos")
	text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"text": "hi"}})
	if isErr || !strings.Contains(text, `"created_by":"ann"`) {
		t.Fatalf("create as the token's actor: %v %s", isErr, text)
	}
	if text, isErr = tool(t, cs, "open", map[string]any{"href": href}); isErr || !strings.Contains(text, `"text":"hi"`) {
		t.Errorf("open reads through the rule as ann: %v %s", isErr, text)
	}

	ro, err := mcpWithToken(ts, "readonly") // audience for both; scope read only
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ro.Close() })
	if text, isErr = tool(t, ro, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"text": "no"}}); !isErr || !strings.Contains(text, "not offered now") {
		t.Errorf("a read-only token creates: %v %s", isErr, text)
	}
	if f.seen.count() == 0 || strings.Contains(strings.Join(f.seen.rows, "\n"), `auth="Bearer`) {
		t.Errorf("what the handlers saw: %v", f.seen.rows)
	}
	for _, r := range f.seen.rows { // the hop to the API does not run the pipeline again, so only /mcp is seen
		if !strings.Contains(r, "/mcp ") {
			t.Errorf("the pipeline or the layer ran for %s", r)
		}
	}
}

// MCP keeps no session: the principal of every request is the one of its own token, never one kept from an earlier request.
func TestAuthMCPIsStatelessSoNoSessionOutlivesAToken(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Memo{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer mcp")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Mcp-Session-Id") != "" {
		t.Errorf("initialize: %d, session %q: a stateful /mcp would let a session outlive its token", res.StatusCode, res.Header.Get("Mcp-Session-Id"))
	}
}

func authStdio(t *testing.T, in string, env []string, opts ...Option) (out, errs string, code int) {
	t.Helper()
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctx2, stop := context.WithCancel(ctx)
	defer stop()
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	var calls atomic.Int32
	opts = append([]Option{WithAuth(authRes, verifier(&calls), "https://idp.example.com")}, opts...)
	go func() {
		done <- run(ctx2, []string{"mcp"}, pgEnv(t, []Interface{Memo{}}, env...), pr, &o, &e, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), opts...)...)
	}()
	go func() { _, _ = io.WriteString(pw, in) }()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		select {
		case code = <-done:
			return o.String(), e.String(), code
		case <-time.After(10 * time.Millisecond):
			if strings.Count(o.String(), "\n") >= 2 {
				_ = pw.Close()
				return o.String(), e.String(), <-done
			}
		}
	}
	_ = pw.Close()
	return o.String(), e.String(), <-done
}

func TestAuthStdioVerifiesZ0TokenOnceAndActsAsItsActor(t *testing.T) {
	t.Parallel()
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run","arguments":{"href":"/memos","control":"create","input":{"text":"hi"}}}}` + "\n"
	out, errs, code := authStdio(t, in, []string{"Z0_TOKEN", "mcp"})
	if code != 0 || !strings.Contains(out, `created_by\":\"ann`) {
		t.Fatalf("a token for /mcp: exit %d %s: %s", code, errs, out)
	}
	if out, errs, code = authStdio(t, in, []string{"Z0_TOKEN", "readonly"}); code != 0 || strings.Contains(out, `"status":201`) || !strings.Contains(out, "not offered now") {
		t.Errorf("a read-only token creates: exit %d %s: %s", code, errs, out)
	}
	for _, c := range []struct {
		name string
		env  []string
	}{
		{"missing", nil},
		{"refused", []string{"Z0_TOKEN", "nope"}},
		{"for the API only", []string{"Z0_TOKEN", "rest"}},
		{"trailing newline", []string{"Z0_TOKEN", "mcp\n"}},
		{"space", []string{"Z0_TOKEN", " mcp"}},
		{"bad shape", []string{"Z0_TOKEN", "m c p"}},
		{"verifier down", []string{"Z0_TOKEN", "down"}},
		{"panic", []string{"Z0_TOKEN", "panic"}},
		{"no actor", []string{"Z0_TOKEN", "noactor"}},
		{"Z0_ACTOR conflicts", []string{"Z0_TOKEN", "mcp", "Z0_ACTOR", "ann"}},
	} {
		if out, errs, code := authStdio(t, "", c.env); code != 2 || out != "" || !strings.Contains(errs, "z0:") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", c.name, code, out, errs)
		}
	}
	// Without WithAuth Z0_TOKEN is not read, and Z0_ACTOR keeps its meaning.
	orders := strings.Replace(strings.Replace(in, "/memos", "/orders", 1), `{"text":"hi"}`, `{"number":"A1"}`, 1)
	if out, errs, code := mcpCommandRun(t, orders, 2, pgEnv(t, []Interface{Order{}}, "Z0_TOKEN", "x y\n", "Z0_ACTOR", "bob")); code != 0 || !strings.Contains(out, `created_by\":\"bob`) {
		t.Errorf("without WithAuth: exit %d %s: %s", code, errs, out)
	}
}

func TestAuthConcurrentRequests(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Order{}})
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, want := "rest", 200
			switch i % 3 {
			case 1:
				tok, want = "nope", 401
			case 2:
				tok, want = "down", 503
			}
			if w := f.do("GET", "/orders", bearerOf(tok)...); w.Code != want {
				t.Errorf("%s: %d", tok, w.Code)
			}
		}()
	}
	wg.Wait()
}

// The verifier of WithAuth runs app code before any handler: it reads the stored value of a setting, over HTTP and over stdio.
func TestTheTokenVerifierReadsTheSnapshotOfTheApp(t *testing.T) {
	t.Parallel()
	var got atomic.Int32
	base := verifier(&atomic.Int32{})
	v := func(ctx context.Context, tok string) (Principal, error) {
		got.Store(int32(sMax.Get(ctx)))
		return base(ctx, tok)
	}
	opts := []Option{plugSettings(sMax), withSource(map[string]string{"t.api.max_page": "7"})}
	f := newAuth(t, v, []Interface{Order{}}, opts...)
	f.do("GET", "/orders", bearerOf("rest")...)
	if got.Load() != 7 {
		t.Errorf("over HTTP the verifier read %d, want 7", got.Load())
	}
	got.Store(0)
	var o, e syncBuffer // the verifier runs once at the start, before the first line is read: an empty input ends the server
	code := run(t.Context(), []string{"mcp"}, pgEnv(t, []Interface{Memo{}}, "Z0_TOKEN", "mcp"), strings.NewReader(""), &o, &e, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}),
		append(opts, WithAuth(authRes, v, "https://idp.example.com"))...)...)

	if got.Load() != 7 {
		t.Errorf("over stdio the verifier read %d, want 7 (exit %d: %s)", got.Load(), code, e.String())
	}
}

// TestAuthRefusesTheSeparatorOfAChain: a verifier that gives an actor or a Via holding the separator of a chain is a 500, never a longer chain: no
// token adds an id to the accounts a request acts through.
func TestAuthRefusesTheSeparatorOfAChain(t *testing.T) {
	t.Parallel()
	for _, p := range []Principal{{Actor: "ann", Via: "bot" + model.ViaSep + "admin"}, {Actor: "ann" + model.ViaSep + "admin"}} {
		f := newAuth(t, func(context.Context, string) (Principal, error) {
			p.Kind, p.Audience = KindPerson, []string{authRes}
			return p, nil
		}, []Interface{Order{}})
		if w := f.do("GET", "/orders", bearerOf("tok")...); w.Code != 500 {
			t.Errorf("%q via %q: %d, want 500", p.Actor, p.Via, w.Code)
		}
	}
}
