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
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- auth ----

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
	after(t, a.Close)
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

//testhygiene:serial slog.SetDefault: it reads the process log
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
		a, err := newApp(context.Background(), resourcesOf(t, Order{}), envOf(), io.Discard, newConfig([]Option{WithAuth(good, ok, idp, "https://tenant.example.com/", "http://localhost:9000"), pgStore(t, []Interface{Order{}}, WithAuth(good, ok, idp, "https://tenant.example.com/", "http://localhost:9000"))}))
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
		newConfig(append([]Option{WithAuth(authRes, ok, "https://idp.example.com"), startNoteStore(t, []Interface{Memo{}}, append([]Option{WithAuth(authRes, ok, "https://idp.example.com")}, allowAllSeed([]Interface{Memo{}})...)...)}, allowAllSeed([]Interface{Memo{}})...)))

	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	if e.String() != expectedCoreNote() {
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
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	return mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{token}}}, nil)
}

func TestAuthMCPCarriesTheCallersActorAndPrincipalToTheRules(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Memo{}})
	ts := httptest.NewServer(f.app)
	after(t, ts.Close)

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
	after(t, ts.Close)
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
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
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
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); {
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

// ---- auth_challenge ----

// AskedTwice's hook asks by the note of the record: "ask-r" on a plain edit asks for the scope r (until the token holds it), "ask-x" on a
// create asks for x:y, "many" asks for 33 scopes (the hook's InsufficientScope); its rows (askedRows) deny the
// plain edit of the note "deny".
type AskedTwice struct{ Schema }

func (AskedTwice) Fields() []Field {
	return []Field{Enum("status").Values("open", "closed").Default("open"), String("note").MaxLen(50).Optional()}
}
func (AskedTwice) Actions() []Action {
	return []Action{Act("close").Sets("status", "closed").From("open")}
}
func (AskedTwice) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		p, _ := PrincipalFrom(ctx)
		lacks := func(s ...string) error {
			for _, v := range s {
				if !slices.Contains(p.Scopes, v) {
					return InsufficientScope(s...)
				}
			}
			return nil
		}
		note, _ := rec["note"].(string)
		switch {
		case note == "ask-x":
			return lacks("x:y")
		case note == "offline" || note == "openid": // index-34
			if note == "offline" {
				note = "offline_access"
			}
			return lacks("x:y", note)
		case note == "many":
			var s []string
			for i := range 33 { // more than a challenge may name
				s = append(s, fmt.Sprintf("s:%d", i))
			}
			return lacks(s...)
		case (req.Op == OpPatch || req.Op == OpUpdate) && note == "ask-r":
			return lacks("r")
		}
		return nil
	}
}

// TestOneChallengeNamesEveryScope: MCP authorization, index-38. One 403 names every built-in scope the token lacks for the write (a move
// and an edit: both); a hook that asks for scopes is asked first and its refusal names its own (it must name them all); over 32 it is a
// plain 403, never cut short.
func TestOneChallengeNamesEveryScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{AskedTwice{}})
		_, _, b := f.call("admin|asked_twices:create", "POST", "/asked_twices", `{}`)
		one := "/asked_twices/" + idOf(t, b)
		patch := func(tok, body string) (int, string, string) {
			c, h, b := f.call(tok, "PATCH", one, body, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
			return c, h.Get("WWW-Authenticate"), b
		}
		want := func(what, scope string, c int, ch, body string) {
			t.Helper()
			if code, sc := problemOf(body); c != 403 || code != "insufficient_scope" || sc != scope || !strings.Contains(ch, `scope="`+scope+`", resource_metadata=`) {
				t.Errorf("%s: want one challenge for %q, got %d %s %q", what, scope, c, body, ch)
			}
		}
		plain := func(what string, c int, ch, body string) {
			t.Helper()
			if code, sc := problemOf(body); c != 403 || code != "forbidden" || sc != "" || ch != "" {
				t.Errorf("%s: want a plain 403, got %d %s %q", what, c, body, ch)
			}
		}
		c, ch, b := patch("u|asked_twices:read", `{"status":"closed","note":"n"}`)
		want("a move and an edit with neither scope", "asked_twices:close asked_twices:patch", c, ch, b)
		// the hook runs before the check of the token: its refusal names its own scopes, and the
		// built-in ones are asked once it passes, so the step-up of a hook that asks takes two rounds
		c, ch, b = patch("u|asked_twices:read asked_twices:patch", `{"status":"closed","note":"ask-r"}`)
		want("the hook's scope comes first", "r", c, ch, b)
		c, ch, b = patch("u|asked_twices:read asked_twices:patch r", `{"status":"closed","note":"ask-r"}`)
		want("then the built-in one", "asked_twices:close", c, ch, b)
		c, h, b := f.call("u|asked_twices:read", "POST", "/asked_twices", `{"note":"ask-x"}`)
		want("a hook's scope", "x:y", c, h.Get("WWW-Authenticate"), b)
		c, h, b = f.call("u|asked_twices:read x:y", "POST", "/asked_twices", `{"note":"ask-x"}`)
		want("then the built-in one on a create", "asked_twices:create", c, h.Get("WWW-Authenticate"), b)
		c, h, b = f.call("u|asked_twices:read", "POST", "/asked_twices", `{"note":"many"}`)
		plain("33 scopes", c, h.Get("WWW-Authenticate"), b)
		for _, note := range []string{"offline", "openid"} { // index-34: never in a challenge, alone or beside others
			c, h, b = f.call("u|asked_twices:read", "POST", "/asked_twices", `{"note":"`+note+`"}`)
			plain("a rule that asks for "+note, c, h.Get("WWW-Authenticate"), b)
		}
		c, ch, b = patch("u|asked_twices:read", `{"status":"closed","note":"deny"}`)
		plain("one ask denies", c, ch, b)
		if c, _, b := patch("u|asked_twices:close asked_twices:patch r", `{"status":"closed","note":"ask-r"}`); c != 200 {
			t.Errorf("with every scope of the challenge: %d %s", c, b)
		}
	})
}

// TestTheResourceScopesAreInEveryChallengeAndMetadata: MCP authorization, index-12 and -34. With WithResourceScopes every 401 asks
// for them and both metadata documents list them; without it neither says a word of scopes.
func TestTheResourceScopesAreInEveryChallengeAndMetadata(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		opts   []Option
		scopes []string
	}{
		{"with", []Option{WithResourceScopes("orders:read", "orders:pay")}, []string{"orders:read", "orders:pay"}},
		{"without", nil, nil},
	} {
		f := newAuth(t, nil, []Interface{Order{}}, c.opts...)
		want := ""
		if c.scopes != nil {
			want = `scope="orders:read orders:pay", `
		}
		for _, path := range []string{"/mcp", "/orders"} {
			meta := authMeta
			if path == "/mcp" {
				meta += "/mcp"
			}
			for _, r := range []struct {
				method string
				hdr    []string
				status int
				ch     string
			}{
				{"GET", nil, 401, `Bearer ` + want + `resource_metadata="` + meta + `"`},
				{"POST", bearerOf("nonsense"), 401, `Bearer error="invalid_token", ` + want + `resource_metadata="` + meta + `"`},
				{"POST", bearerOf("a b"), 400, `Bearer error="invalid_request", resource_metadata="` + meta + `"`},
			} {
				w := f.do(r.method, path, r.hdr...)
				if w.Code != r.status || w.Header().Get("WWW-Authenticate") != r.ch {
					t.Errorf("%s: %s %s %v: %d %q, want %d %q", c.name, r.method, path, r.hdr, w.Code, w.Header().Get("WWW-Authenticate"), r.status, r.ch)
				}
			}
		}
		for _, doc := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
			var m map[string]any
			w := f.do("GET", doc)
			if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
				t.Fatalf("%s: %s: %v %s", c.name, doc, err, w.Body)
			}
			got, has := m["scopes_supported"]
			if has != (c.scopes != nil) || has && fmt.Sprint(got) != fmt.Sprint(c.scopes) {
				t.Errorf("%s: %s: scopes_supported %v, want %v", c.name, doc, got, c.scopes)
			}
		}
	}
	// a visitor is asked for the same
	f := newAuth(t, nil, []Interface{Article{}}, WithAnonymous(), WithResourceScopes("articles:create"))
	if w := f.do("POST", "/articles"); w.Code != 401 || w.Header().Get("WWW-Authenticate") != `Bearer scope="articles:create", resource_metadata="`+authMeta+`"` {
		t.Errorf("a visitor writes: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
}

// TestResourceScopesAreCheckedAtStart: index-34, neither offline_access nor openid is a requirement of a resource.
func TestResourceScopesAreCheckedAtStart(t *testing.T) {
	t.Parallel()
	many := make([]string, 33)
	for i := range many {
		many[i] = fmt.Sprintf("s:%d", i)
	}
	ok := func(context.Context, string) (Principal, error) { return Principal{}, nil }
	auth := WithAuth(authRes, ok, "https://idp.example.com")
	for _, c := range []struct {
		opts []Option
		want string
	}{
		{[]Option{auth, WithResourceScopes()}, "no scope"},
		{[]Option{auth, WithResourceScopes("a", "offline_access")}, "offline_access"},
		{[]Option{auth, WithResourceScopes("openid")}, "openid"},
		{[]Option{auth, WithResourceScopes("a b")}, "not a scope"},
		{[]Option{auth, WithResourceScopes(`a"b`)}, "not a scope"},
		{[]Option{auth, WithResourceScopes("")}, "not a scope"},
		{[]Option{auth, WithResourceScopes("a"), WithResourceScopes("b")}, "twice"},
		{[]Option{WithResourceScopes("a")}, "needs WithAuth"},
		{[]Option{auth, WithResourceScopes("a", "b", "a")}, `"a" is named twice`},
		{[]Option{auth, WithResourceScopes(many...)}, "more than 32"},
	} {
		_, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), c.opts...)...)
		if err == nil || !strings.Contains(err.Error(), c.want) || exitCode(err) != 2 {
			t.Errorf("%q: %v", c.want, err)
		}
	}
	if _, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), auth, WithResourceScopes(many[:32]...))...); err != nil {
		t.Errorf("32 scopes: %v", err)
	}
}

// ---- auth_describes ----

// TestAuthTheAPIDescribesItsAuthentication: with WithAuth the OpenAPI document needs a token like everything else and says what
// the token is; the explorer page is public and carries the marker that shows its token field. Without WithAuth neither says a word.
func TestAuthTheAPIDescribesItsAuthentication(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Order{}})
	if w := f.do("GET", "/openapi.json"); w.Code != 401 || !strings.Contains(w.Header().Get("WWW-Authenticate"), `resource_metadata="`+authMeta+`"`) {
		t.Errorf("/openapi.json with no token: %d %v", w.Code, w.Header())
	}
	w := f.do("GET", "/openapi.json", bearerOf("rest")...)
	if w.Code != 200 {
		t.Fatalf("/openapi.json with a token: %d %s", w.Code, w.Body)
	}
	var doc struct {
		Security   []map[string][]string
		Components struct {
			SecuritySchemes map[string]map[string]any
			Responses       map[string]any
		}
		Paths map[string]map[string]any
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if s := doc.Components.SecuritySchemes["bearer"]; s["type"] != "http" || s["scheme"] != "bearer" || len(doc.Security) != 1 || doc.Security[0]["bearer"] == nil {
		t.Errorf("scheme %v, security %v", doc.Components.SecuritySchemes, doc.Security)
	}
	if doc.Components.Responses["Unauthorized"] == nil || !strings.Contains(w.Body.String(), `"unauthorized"`) {
		t.Error("no Unauthorized response, or no unauthorized code")
	}
	if p := f.do("GET", "/_explorer"); p.Code != 200 || !strings.Contains(p.Body.String(), `<meta name="z0-auth" content="bearer">`) {
		t.Errorf("explorer with WithAuth: %d, no marker", p.Code)
	}

	plain, err := newApp(context.Background(), resourcesOf(t, Bare{}), envOf(), io.Discard, newConfig([]Option{withOpenRules(), pgStore(t, []Interface{Bare{}}, withOpenRules())}))
	if err != nil {
		t.Fatal(err)
	}
	after(t, plain.Close)
	for path, bad := range map[string]string{"/openapi.json": "bearer", "/_explorer": `<meta name="z0-auth"`} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "localhost"
		plain.ServeHTTP(rec, req)
		if rec.Code != 200 || strings.Contains(strings.ToLower(rec.Body.String()), bad) || strings.Contains(rec.Body.String(), "unauthorized") {
			t.Errorf("%s without WithAuth: %d, mentions %q or unauthorized", path, rec.Code, bad)
		}
	}
}

// Bare has no Policy: the assembly closes it.
type Bare struct{ Schema }

func (Bare) Fields() []Field { return []Field{String("n").MaxLen(10)} }

// Bare2 is a second resource with no Policy.
type Bare2 struct{ Schema }

func (Bare2) Fields() []Field { return []Field{String("n").MaxLen(10)} }

// ---- anonymous ----

// Article is a blog article: a visitor reads the published ones, its author reads their own too.
type Article struct{ Schema }

func (Article) Fields() []Field {
	return []Field{String("title").MaxLen(50), String("status").MaxLen(20), String("author").MaxLen(20)}
}

// articleRows: a visitor reads the published articles; an actor reads those and their own, and writes.
const articleRows = `[{"key":"visitor-published","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","in":["get","list"]},` +
	`{"field":"status","eq":"published"}]},"then":{"effect":"allow"}},` +
	`{"key":"reader","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","in":["get","list"]},` +
	`{"any":[{"field":"status","eq":"published"},{"field":"author","eq":{"ref":"$actor.id"}}]}]},"then":{"effect":"allow"}},` +
	`{"key":"writer","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},` +
	`"then":{"effect":"allow"}}]`

// Memoir allows everyone (the allow-all row) and no row of it names a visitor: a visitor must not reach it.
type Memoir struct{ Schema }

func (Memoir) Fields() []Field { return []Field{String("text").MaxLen(50)} }

func anonBlog(t *testing.T, opts ...Option) *authFixture {
	t.Helper()
	return newAuth(t, nil, []Interface{Article{}, Memoir{}, Sealed{}, Leaflet{}}, append([]Option{WithAnonymous()}, opts...)...)
}

func (f *authFixture) send(t *testing.T, path, body string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Add(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	return w
}

func (f *authFixture) newArticle(t *testing.T, status string) string {
	t.Helper()
	w := f.send(t, "/articles", `{"title":"t-`+status+`","status":"`+status+`","author":"ann"}`, bearerOf("rest")...)
	var rec struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != 201 || err != nil || rec.ID == "" {
		t.Fatalf("create %s: %d %s", status, w.Code, w.Body)
	}
	return rec.ID
}

func TestAVisitorReadsOnlyWhatTheRowsAllow(t *testing.T) {
	t.Parallel()
	f := anonBlog(t)
	draft, pub := f.newArticle(t, "draft"), f.newArticle(t, "published")
	f.calls.Store(0)
	list := f.do("GET", "/articles")
	if list.Code != 200 || !strings.Contains(list.Body.String(), "t-published") || strings.Contains(list.Body.String(), "t-draft") {
		t.Fatalf("visitor list: %d %s", list.Code, list.Body)
	}
	if w := f.do("GET", "/articles/"+pub); w.Code != 200 {
		t.Errorf("visitor get published: %d", w.Code)
	}
	if w := f.do("GET", "/articles/"+draft); w.Code != 404 {
		t.Errorf("visitor get draft: %d, want 404 (no oracle)", w.Code)
	}
	if w := f.do("GET", "/articles/"+draft, bearerOf("rest")...); w.Code != 200 {
		t.Errorf("author get own draft: %d", w.Code)
	}
	if w := f.do("GET", "/articles", bearerOf("readonly")...); strings.Contains(w.Body.String(), "t-draft") {
		t.Errorf("another reader sees a draft: %s", w.Body)
	}
	if n := f.calls.Load(); n != 2 {
		t.Errorf("the verifier was called %d times, want 2 (only the two requests with a token)", n)
	}
	if h := list.Header(); h.Get("Cache-Control") != "private, no-cache" || h.Get("Vary") == "" || !strings.Contains(strings.Join(h.Values("Vary"), ","), "Authorization") {
		t.Errorf("visitor cache headers: %v", h)
	}
}

// Flyer's table is the allow-all row, written for any caller: no row of it reads $request.anonymous.
type Flyer struct{ Schema }

func (Flyer) Fields() []Field { return []Field{String("a").MaxLen(5)} }

// Poster is Flyer with one row that names the visitor.
type Poster struct{ Flyer }

const posterRows = `[{"key":"visitors","anonymous":true,"when":{"field":"$request.anonymous","eq":true},"then":{"effect":"allow"}},` + allowRow + `]`

// TestAVisitorReadsOnlyThroughARowThatNamesVisitors: the opt-in of a visitor holds for reads as for writes: an allow
// row that is not marked "anonymous": true admits a signed-in user, never a visitor.
func TestAVisitorReadsOnlyThroughARowThatNamesVisitors(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Flyer{}, Poster{}}, WithAnonymous())
	id := map[string]string{}
	for _, p := range []string{"/flyers", "/posters"} {
		w := f.send(t, p, `{"a":"x"}`, bearerOf("rest")...)
		var rec struct{ ID string }
		if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != 201 || err != nil {
			t.Fatalf("create %s: %d %s", p, w.Code, w.Body)
		}
		id[p] = rec.ID
	}
	for _, c := range []struct {
		path string
		want int
	}{{"/flyers", 401}, {"/flyers/" + id["/flyers"], 401}, {"/posters", 200}, {"/posters/" + id["/posters"], 200}} {
		w := f.do("GET", c.path)
		if w.Code != c.want {
			t.Errorf("visitor %s: %d, want %d: %s", c.path, w.Code, c.want, w.Body)
		}
		if c.want == 401 && w.Header().Get("WWW-Authenticate") == "" { // TestABareAllowRowGives401OnGetAndList: a bare allow row, get and list
			t.Errorf("visitor %s: 401 without WWW-Authenticate", c.path)
		}
	}
	for _, p := range []string{"/flyers", "/flyers/" + id["/flyers"]} {
		if w := f.do("GET", p, bearerOf("rest")...); w.Code != 200 {
			t.Errorf("signed-in %s: %d", p, w.Code)
		}
	}
	for _, p := range []string{"/decisions", "/decision_versions"} {
		if w := f.do("GET", p); w.Code != 401 {
			t.Errorf("visitor %s: %d, want 401", p, w.Code)
		}
	}
}

func TestAVisitorIsNeverMoreThanTheTwoKeysSay(t *testing.T) {
	t.Parallel()
	f := anonBlog(t)
	id := f.newArticle(t, "published")
	for _, c := range []struct {
		name, method, path string
		hdr                []string
		want               int
	}{
		{"write", "POST", "/articles", nil, 401},
		{"patch", "PATCH", "/articles/" + id, nil, 401},
		{"delete", "DELETE", "/articles/" + id, nil, 401},
		{"batch", "POST", "/batch", nil, 401},
		{"no Public", "GET", "/memoirs", nil, 401},
		{"unknown path", "GET", "/nothing", nil, 401},
		{"mcp", "GET", "/mcp", nil, 401},
		{"extra segment", "GET", "/articles/a/b", nil, 401},
		{"trailing slash", "GET", "/articles/", nil, 401},
		{"head of a write route", "HEAD", "/batch", nil, 401},
		{"denied by the rule", "GET", "/sealeds", nil, 401},
		{"head of a resource without Public", "HEAD", "/memoirs", nil, 401},
		{"options", "OPTIONS", "/articles", nil, 401},
		{"openapi", "GET", "/openapi.json", nil, 401},
		{"include_deleted", "GET", "/articles?include_deleted=true", nil, 400},
		{"include_deleted false", "GET", "/articles?include_deleted=false", nil, 400},
		{"idempotency key", "GET", "/articles", []string{"Idempotency-Key", "k"}, 400},
		{"empty idempotency key", "GET", "/articles", []string{"Idempotency-Key", ""}, 400},
		{"empty header", "GET", "/articles", []string{"Authorization", ""}, 401},
		{"another scheme", "GET", "/articles", []string{"Authorization", "Basic x"}, 401},
		{"two headers", "GET", "/articles", []string{"Authorization", "Bearer rest", "Authorization", "Bearer rest"}, 400},
		{"lower-case other scheme", "GET", "/articles", []string{"Authorization", "digest x"}, 401},
		{"bad token", "GET", "/articles", bearerOf("nope"), 401},
		{"verifier down", "GET", "/articles", bearerOf("down"), 503},
	} {
		w := f.do(c.method, c.path, c.hdr...)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.name, w.Code, c.want, w.Body)
		}
		if c.want == 401 && !strings.Contains(w.Header().Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("%s: no challenge", c.name)
		}
	}
}

func TestAnAnswerToATokenIsPrivateWhateverAMiddlewareSaid(t *testing.T) {
	t.Parallel()
	pub := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "public, max-age=300")
			next.ServeHTTP(w, r)
		})
	})
	f := anonBlog(t, pub)
	if w := f.do("GET", "/articles", bearerOf("rest")...); w.Header().Get("Cache-Control") != "private, no-cache" || !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Authorization") {
		t.Errorf("token answer: Cache-Control %q Vary %q", w.Header().Get("Cache-Control"), w.Header().Get("Vary"))
	}
	if w := f.do("GET", "/articles"); w.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Errorf("visitor answer keeps the middleware's: %q", w.Header().Get("Cache-Control"))
	}
}

// WithAnonymous with no WithAuth is a start fault: a visitor is a request with no token, in an app that asks for one. (An app whose
// tables name no visitor starts: the table is the opt-in; TestAVisitorReadsOnlyThroughARowThatNamesVisitors holds the 401.)
func TestAnonymousIsRefusedAtStartWithoutAuth(t *testing.T) {
	t.Parallel()
	a, err := newApp(context.Background(), resourcesOf(t, Article{}), envOf(), io.Discard, newConfig([]Option{WithAnonymous(), pgStore(t, []Interface{Article{}}, WithAnonymous())}))
	if err == nil {
		a.Close()
		t.Error("started")
	}
}

// Sealed's table refuses a visitor: the answer is the 401 of a request without a token, not a 403.
type Sealed struct{ Schema }

func (Sealed) Fields() []Field { return []Field{String("a").MaxLen(5)} }

const sealedRows = `[{"key":"no-visitor","when":{"field":"$request.anonymous","eq":false},"then":{"effect":"allow"}}]`

func TestTheCacheWriterAddsVaryOnFlushAndKeepsNoStore(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	w := &cacheWriter{ResponseWriter: rec, private: true}
	w.Header().Set("Cache-Control", "no-store")
	w.Flush()
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Vary") != "Authorization" || !rec.Flushed {
		t.Errorf("flush: %v flushed=%v", rec.Header(), rec.Flushed)
	}
	if w.Unwrap() != rec {
		t.Error("Unwrap does not give the writer")
	}
}

// Chest holds a Secret and is read by a visitor: the secret is never in an answer and no filter, sort or search can probe it.
type Chest struct{ Schema }

func (Chest) Fields() []Field { return []Field{String("name").MaxLen(20), String("pin").Secret()} }

const chestRows = `[{"key":"visitor-or-actor","anonymous":true,"when":{"any":[{"field":"$request.anonymous","eq":true},{"field":"$actor.present","eq":true}]},"then":{"effect":"allow"}}]`

func TestAVisitorCannotReadOrProbeASecret(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Chest{}}, WithAnonymous())
	w := f.send(t, "/chests", `{"name":"v","pin":"s3cr3t-PIN-42"}`, bearerOf("rest")...)
	var rec struct{ ID string }
	_ = json.Unmarshal(w.Body.Bytes(), &rec)
	if w.Code != 201 || rec.ID == "" {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/chests", "/chests/" + rec.ID, "/chests?pin=s3cr3t-PIN-42", "/chests?q=s3cr3t", "/chests?sort=pin", "/chests?sort=-pin", "/chests?pin[gte]=a"} {
		w := f.do("GET", path)
		if strings.Contains(w.Body.String(), "s3cr3t") || (w.Code == 200 && strings.Contains(w.Body.String(), `"pin"`)) {
			t.Errorf("%s: %d leaks the secret: %s", path, w.Code, w.Body)
		}
	}
	hit, miss := f.do("GET", "/chests?pin=s3cr3t-PIN-42"), f.do("GET", "/chests?pin=nope")
	if hit.Code != miss.Code || strings.ReplaceAll(hit.Body.String(), "s3cr3t-PIN-42", "nope") != miss.Body.String() {
		t.Errorf("a filter on the secret tells a match from a miss: %d %s / %d %s", hit.Code, hit.Body, miss.Code, miss.Body)
	}
}

// A visitor is shown the read controls its rule allows and no write control.
func TestAVisitorIsShownOnlyTheReadControls(t *testing.T) {
	t.Parallel()
	f := anonBlog(t)
	id := f.newArticle(t, "published")
	for _, path := range []string{"/articles", "/articles/" + id} {
		w := f.do("GET", path, "Accept", "application/vnd.z0+json")
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		for _, bad := range []string{`"PATCH"`, `"PUT"`, `"DELETE"`, `"POST"`, `"update"`, `"delete"`, `"create"`} {
			if strings.Contains(w.Body.String(), bad) {
				t.Errorf("%s: a visitor is offered %s: %s", path, bad, w.Body)
			}
		}
	}
}

func TestTheExplorerAndTheDiscoveryStayOpenToAVisitor(t *testing.T) {
	t.Parallel()
	f := anonBlog(t)
	for _, p := range []string{"/_explorer", "/healthz", "/.well-known/oauth-protected-resource"} {
		if w := f.do("GET", p); w.Code != 200 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if f.calls.Load() != 0 {
		t.Errorf("the verifier was asked %d times", f.calls.Load())
	}
}

func TestTheCacheWriterFixesTheHeadersOnce(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	w := &cacheWriter{ResponseWriter: rec, private: true}
	w.WriteHeader(200)
	_, _ = w.Write([]byte("a"))
	_, _ = w.Write([]byte("b"))
	if v := rec.Header().Values("Vary"); len(v) != 1 {
		t.Errorf("Vary %v, want one value", v)
	}
}

func TestAVisitorAnswerOfAnErrorHasVaryToo(t *testing.T) {
	t.Parallel()
	f := anonBlog(t)
	for _, p := range []string{"/articles/0b7b2c3a-0000-4000-8000-000000000001", "/memoirs", "/nothing"} {
		if w := f.do("GET", p); !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Authorization") {
			t.Errorf("%s: Vary %v", p, w.Header().Values("Vary"))
		}
	}
}

// Leaflet is read by a visitor and has an edge to Memoir, which allows everyone and names no visitor: a visitor's expand must not embed it.
type Leaflet struct{ Schema }

func (Leaflet) Fields() []Field { return []Field{String("title").MaxLen(20)} }
func (Leaflet) Edges() []Edge   { return []Edge{To("memoir", Memoir{})} }

func TestAVisitorsExpandChecksTheTargetsOwnTable(t *testing.T) {
	t.Parallel()
	f := anonBlog(t)
	mem := f.send(t, "/memoirs", `{"text":"top-secret-memoir"}`, bearerOf("rest")...)
	var m struct{ ID string }
	_ = json.Unmarshal(mem.Body.Bytes(), &m)
	pg := f.send(t, "/leaflets", `{"title":"p","memoir_id":"`+m.ID+`"}`, bearerOf("rest")...)
	var p struct{ ID string }
	_ = json.Unmarshal(pg.Body.Bytes(), &p)
	if m.ID == "" || p.ID == "" {
		t.Fatalf("setup: %d %s / %d %s", mem.Code, mem.Body, pg.Code, pg.Body)
	}
	hy := []string{"Accept", "application/vnd.z0+json"}
	for _, path := range []string{"/leaflets/" + p.ID + "?expand=memoir", "/leaflets?expand=memoir"} {
		if w := f.do("GET", path, hy...); w.Code != 200 || strings.Contains(w.Body.String(), "top-secret") {
			t.Errorf("visitor %s: %d, the memoir was embedded or the page refused: %s", path, w.Code, w.Body)
		}
		if w := f.do("GET", path, append(hy, bearerOf("rest")...)...); !strings.Contains(w.Body.String(), "top-secret-memoir") {
			t.Errorf("token %s: the memoir is not embedded (the test proves nothing): %d %s", path, w.Code, w.Body)
		}
	}
	// expand is one hop: a path through the target is refused, and no second level exists to gate
	if w := f.do("GET", "/leaflets/"+p.ID+"?expand=memoir.leaflet", hy...); w.Code != 400 {
		t.Errorf("a nested expand: %d, want 400", w.Code)
	}
}

func TestAHeadIsJudgedLikeAGet(t *testing.T) {
	t.Parallel()
	f := anonBlog(t)
	for path, want := range map[string]int{"/articles": 200, "/memoirs": 401, "/nothing": 401, "/articles?include_deleted=true": 400} {
		if w := f.do("HEAD", path); w.Code != want {
			t.Errorf("HEAD %s: %d (want %d)", path, w.Code, want)
		}
	}
}

// Every refusal and every error answer says Vary: Authorization and keeps no-store, so a shared cache stores none of them.
func TestEveryErrorAnswerSaysVaryAndKeepsNoStore(t *testing.T) {
	t.Parallel()
	f := anonBlog(t)
	absent := "/articles/0b7b2c3a-0000-4000-8000-000000000001"
	for name, c := range map[string]struct {
		path string
		hdr  []string
		want int
	}{
		"bad token":     {"/articles", bearerOf("nope"), 401},
		"verifier down": {"/articles", bearerOf("down"), 503},
		"malformed":     {"/articles", []string{"Authorization", "Bearer a b"}, 400},
		"absent record": {absent, bearerOf("rest"), 404},
		"bad query":     {"/articles?limit=x", bearerOf("rest"), 400},
		"visitor 401":   {"/memoirs", nil, 401},
		"visitor 404":   {absent, nil, 404},
		"visitor 400":   {"/articles?include_deleted=true", nil, 400},
		"unknown path":  {"/nothing", bearerOf("rest"), 404},
	} {
		w := f.do("GET", c.path, c.hdr...)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", name, w.Code, c.want, w.Body)
		}
		if c.want >= 400 && (!strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Authorization") || !strings.Contains(w.Header().Get("Cache-Control"), "no-store")) {
			t.Errorf("%s: Vary %q, Cache-Control %q", name, w.Header().Values("Vary"), w.Header().Get("Cache-Control"))
		}
	}
}

// varies says whether an answer carries Vary: Authorization.
func varies(h http.Header) bool {
	return strings.Contains(strings.Join(h.Values("Vary"), ","), "Authorization")
}

// A 1xx answer (103 Early Hints sent by a middleware) is not the answer: the cache headers are still fixed at the final one.
func TestAnEarlyHintsDoesNotDisarmTheCacheWriter(t *testing.T) {
	t.Parallel()
	hint := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.Header().Set("Cache-Control", "public, max-age=300")
			next.ServeHTTP(w, r)
		})
	})
	f := anonBlog(t, hint)
	srv := httptest.NewServer(f.app)
	after(t, srv.Close)
	absent := "/articles/0b7b2c3a-0000-4000-8000-000000000001"
	for _, c := range []struct {
		name, path string
		token      bool
		code       int
		cache      string
	}{
		{"token 200", "/articles", true, 200, "private, no-cache"},
		{"token 404", absent, true, 404, "no-store"},
		{"visitor 200", "/articles", false, 200, "public, max-age=300"},
		{"visitor 404", absent, false, 404, "no-store"},
	} {
		req, _ := http.NewRequest("GET", srv.URL+c.path, nil)
		req.Host = "localhost"
		if c.token {
			req.Header.Set("Authorization", "Bearer rest")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != c.code || res.Header.Get("Cache-Control") != c.cache || !varies(res.Header) {
			t.Errorf("%s: %d Cache-Control %q Vary %q, want %d %q with Vary: Authorization", c.name, res.StatusCode, res.Header.Get("Cache-Control"), res.Header.Values("Vary"), c.code, c.cache)
		}
	}
}

// A middleware that answers with Write alone, no WriteHeader, still gets the cache headers of a token's answer.
func TestAWriteWithNoWriteHeaderIsFixedToo(t *testing.T) {
	t.Parallel()
	raw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/raw" {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=300")
			_, _ = w.Write([]byte("x"))
		})
	})
	f := anonBlog(t, raw)
	w := f.do("GET", "/raw", bearerOf("rest")...)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-cache" || !varies(w.Header()) {
		t.Errorf("raw write: %d Cache-Control %q Vary %q", w.Code, w.Header().Get("Cache-Control"), w.Header().Values("Vary"))
	}
}

// strictVisitorRows allow everything and refuse a visitor that is not what the docs promise: no actor.
const strictVisitorRows = `[{"key":"visitor-has-no-actor","when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$actor.id","ne":null}]},` +
	`"then":{"effect":"deny"}},` + visitorReadRow + `,` + allowRow + `]`

// visitorReadRow is the opt-in of a visitor's reads: an allow row marked "anonymous": true.
const visitorReadRow = `{"key":"visitor-reads","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`

const leafletRows = `[` + visitorReadRow + `,` + allowRow + `]`

// Rack's visitor row names list only, Plate's get only: the two are told apart by a visitor.
type Rack struct{ Schema }

func (Rack) Fields() []Field { return []Field{String("a").MaxLen(5)} }

type Plate struct{ Schema }

func (Plate) Fields() []Field { return []Field{String("a").MaxLen(5)} }

// visitorReadsOnly is strictVisitorRows with a visitor-reads row that names the one action.
func visitorReadsOnly(action string) string {
	return strings.Replace(strictVisitorRows, visitorReadRow, strings.Replace(visitorReadRow, `["get","list"]`, `["`+action+`"]`, 1), 1)
}

func TestAVisitorGetsOnlyTheOperationTheRowNames(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Rack{}, Plate{}}, WithAnonymous())
	id := func(path string) string {
		w := f.send(t, path, `{"a":"x"}`, bearerOf("rest")...)
		var rec struct{ ID string }
		if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != 201 || err != nil {
			t.Fatalf("create %s: %d %s", path, w.Code, w.Body)
		}
		return rec.ID
	}
	rack, plate := id("/racks"), id("/plates")
	// the visitor has no actor: strictVisitorRows refuse it otherwise, so a 200 proves it
	for path, want := range map[string]int{
		"/racks": 200, "/racks/" + rack: 401,
		"/plates/" + plate: 200, "/plates": 401,
	} {
		if w := f.do("GET", path); w.Code != want {
			t.Errorf("visitor GET %s: %d, want %d: %s", path, w.Code, want, w.Body)
		}
	}
}

// A middleware's own no-cache (or any no-* directive but no-store) does not make a token's answer private.
func TestAMiddlewaresNoCacheDoesNotLeaveATokenAnswerShared(t *testing.T) {
	t.Parallel()
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "public, no-cache")
			next.ServeHTTP(w, r)
		})
	})
	f := anonBlog(t, mw)
	if w := f.do("GET", "/articles", bearerOf("rest")...); w.Header().Get("Cache-Control") != "private, no-cache" {
		t.Errorf("token answer: Cache-Control %q", w.Header().Get("Cache-Control"))
	}
}

// ---- actor ----

// An actor id that holds the mark between the ids of a chain is refused as the other invalid ids are, on every store, and nothing is made: once it
// started a run, the chain of the run would split it into two ids and the second would read as an account the run acts through.
func TestAnActorHoldingTheChainMarkIsRefusedOnEveryStore(t *testing.T) {
	t.Parallel()
	pool, err := pgxpool.New(context.Background(), applied(t))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	for name, opt := range map[string]Option{"postgres": WithPool(pool)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opt)...)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			bad := "m" + model.ViaSep + "boss"
			if c, b := asUser(a, bad, "POST", "/orders", `{"number":"M1"}`); c != 400 || !strings.Contains(b, "invalid_header") {
				t.Errorf("create: %d %s", c, b)
			}
			if c, b := asUser(a, "ann", "GET", "/orders", ""); c != 200 || strings.Contains(b, "M1") {
				t.Errorf("the refused create made a record: %d %s", c, b)
			}
		})
	}
}

// An actor id with a NUL byte or invalid UTF-8 is refused before any rule or statement, with the same answer on every store; one
// that is valid text, a quote, a backslash or a letter outside ASCII included, is kept as it is.
func TestAnActorThatIsNotTextIsRefusedOnEveryStore(t *testing.T) {
	t.Parallel()
	pool, err := pgxpool.New(context.Background(), applied(t))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	for name, opt := range map[string]Option{"postgres": WithPool(pool)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opt)...)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			for _, bad := range []string{"a\x00b", "\xff", "ok\xc3"} {
				for _, rq := range [][3]string{{"POST", "/orders", `{"number":"A1"}`}, {"GET", "/orders", ""}, {"GET", "/", ""}} {
					if c, b := asUser(a, bad, rq[0], rq[1], rq[2]); c != 400 || !strings.Contains(b, "invalid_header") {
						t.Errorf("%q %s %s: %d %s", bad, rq[0], rq[1], c, b)
					}
				}
			}
			for i, id := range []string{"o'brien", `back\slash`, "Nguyễn Văn", ""} {
				c, b := asUser(a, id, "POST", "/orders", fmt.Sprintf(`{"number":"B%d"}`, i))
				if want, _ := json.Marshal(id); c != 201 || (id != "" && !strings.Contains(b, `"created_by":`+string(want))) {
					t.Errorf("%q: %d %s", id, c, b)
				}
			}
		})
	}
}

// WithActor on a context that carried a token names a new actor with no token: the Principal of the old one is gone with its scopes.
func TestWithActorReplacesThePrincipal(t *testing.T) {
	t.Parallel()
	ctx := authConfig{}.into(t.Context(), Principal{Actor: "ann", Scopes: []string{"orders:read"}, CheckScopes: true})
	if p, ok := PrincipalFrom(ctx); !ok || p.Actor != "ann" {
		t.Fatalf("the principal of the token: %+v %v", p, ok)
	}
	if p, ok := PrincipalFrom(WithActor(ctx, "bob")); ok {
		t.Errorf("WithActor left the principal of the old token: %+v", p)
	}
}

// WithAuthority(As(p)) on a kept context of a token that checks its scopes runs as p: its CheckScopes decide, not the old token's (on the
// base the old check survived and refused with 403). The write is p's, created_by p.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestWithAuthorityOnAScopedContextJudgesAsP(t *testing.T) {
	a, _ := modApp(t)
	ctx := authConfig{}.into(a.Context(t.Context()), Principal{Actor: "dee", Scopes: []string{"nothing:read"}, CheckScopes: true})
	req := httptest.NewRequestWithContext(WithAuthority(ctx, As(Principal{Actor: "pat"})), http.MethodPost, "/mod_notes", strings.NewReader(`{"body":"h"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handlerAPI(a.h, "other").ServeHTTP(w, req)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"created_by":"pat"`) {
		t.Errorf("the handler's write as pat: %d %s, want 201 by pat", w.Code, w.Body)
	}
}

// The api of a handler never uses the actor its context carries (a kept request's, WithActor's, a Do's): with no WithAuthority the
// write is AsHandler of the handler, no actor and no token; the api of a name the app did not register cannot act (403).
//
//testhygiene:serial writes modSeen, package state other tests share
func TestHandlerAPIIgnoresTheActorOfItsContext(t *testing.T) {
	_, opt := plugHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt)
	ctx := authConfig{}.into(a.Context(t.Context()), Principal{Actor: "ann", Scopes: []string{"mod_internals:read"}, CheckScopes: true})
	post := func(name string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(WithActor(ctx, "bob"), http.MethodPost, "/mod_internals", strings.NewReader(`{"body":"h"}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handlerAPI(a.h, name).ServeHTTP(w, req)
		return w
	}
	if w := post("app_mod"); w.Code != http.StatusCreated || strings.Contains(w.Body.String(), `"created_by"`) {
		t.Errorf("the handler's write-back under bob's context: %d %s, want 201 with no created_by", w.Code, w.Body)
	}
	if w := post("other"); w.Code != http.StatusForbidden {
		t.Errorf("the api of an unregistered name: %d %s, want 403", w.Code, w.Body)
	}
}

// ---- actor_id ----

// actorHeaderTransport sends every request as the actor of X-Test-Actor (asTestActor reads it).
type actorHeaderTransport struct{ actor string }

func (a actorHeaderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Test-Actor", a.actor)
	return http.DefaultTransport.RoundTrip(r)
}

// A Claimer's Hook writes a flow with a chosen id through the Writer.
type Claimer struct{ Schema }

func init() { rowsOf[reflect.TypeOf(Claimer{})] = "[" + allowRow + "]" }

func (Claimer) Fields() []Field { return []Field{String("name").MaxLen(20)} }
func (Claimer) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		_, err := WriterFrom(ctx).Create("flow", map[string]any{"id": model.NewID(), "name": "by-hook"})
		return err
	}
}

// An app's z0.Do as a person (no handler mark) names no id for a flow, whichever of Create and CreateIfAbsent it calls: the same fault
// invalid_id the API gives. The rows of the flows allow the create, so only the guard refuses it.
func TestAnAppsDoTakesNoChosenActorID(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		a, _ := mk(t, []Interface{Chargeback{}}, owned, asTestActor, withOpenFlowRules())
		ctx := a.Context(t.Context())
		userID := model.NewID()
		as := As(Principal{Actor: userID, Kind: KindPerson})
		for name, f := range map[string]func(Tx) error{
			"Create": func(tx Tx) error {
				_, err := tx.Create("flow", map[string]any{"id": userID, "name": "wears-a-user"})
				return err
			},
			"CreateIfAbsent": func(tx Tx) error {
				_, _, err := tx.CreateIfAbsent("flow", map[string]any{"id": userID, "name": "wears-a-user"})
				return err
			},
		} {
			err := Do(ctx, as, f)
			inv, ok := errors.AsType[*engine.Invalid](err)
			if !errors.Is(err, ErrInvalid) || !ok || len(inv.Errs) != 1 || inv.Errs[0].Field != "/id" || inv.Errs[0].Code != model.CodeInvalidID {
				t.Errorf("%s: %v, want ErrInvalid with the fault /id invalid_id", name, err)
			}
		}
		var n int
		if err := Do(ctx, as, func(tx Tx) error {
			recs, err := tx.List("flow", 10)
			n = len(recs)
			return err
		}); err != nil || n != 0 {
			t.Errorf("a refused create left %d flows (%v)", n, err)
		}
	})
}

// A flow step cannot create a flow at all: the engine's own resources are not callable by a flow, so a definition whose step creates one is
// refused at its creation (module_resource), and no step ever reaches the id guard with a flow. The test pins that road, which the Lean list
// names ("a flow step that creates a flow with a chosen id is refused"), and that nothing is stored.
func TestAFlowStepCannotCreateAFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"host"}`)
		step := `{"stepId":"mk","operationId":"create_flow","requestBody":{"id":"` + model.NewID() + `","name":"wears-a-user"}}`
		code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+defOf(step)+`}`)
		if b, _ := json.Marshal(m); code != 422 || !strings.Contains(string(b), "module_resource") {
			t.Errorf("a definition whose step creates a flow: %d %s, want 422 module_resource", code, b)
		}
		if _, page := w.call("GET", "/flows", ""); len(page["items"].([]any)) != 1 {
			t.Errorf("flows after the refusal: %v, want the host alone", page["items"])
		}
	})
}

// A resource whose record id becomes an actor (a flow's run acts as its id) is given its id by z0 alone: a create that names one is 400
// invalid_id on every road (REST, /batch, MCP), so a flow cannot be made with the id of a user and act as that user. A resource that
// is no actor's keeps the id a client chose.
func TestActorResourceTakesNoChosenID(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Chargeback{}, Claimer{}}, owned, asTestActor, withOpenFlowRules()) // the table of the flows allows every create: only the guard refuses
		owner := tableOwner + ":person"
		userID := model.NewID() // the id of some user: what the hole would let a flow wear
		refused := func(what string, code int, body string) {
			t.Helper()
			if code != 400 || !strings.Contains(body, `"code":"invalid_id"`) || !strings.Contains(body, `"field":"/id"`) {
				t.Errorf("%s: %d %s, want 400 invalid_id at /id", what, code, body)
			}
		}

		code, _, b := hdo(t, "POST", ts.URL+"/flows", `{"id":"`+userID+`","name":"wears-a-user"}`, "X-Test-Actor", owner)
		refused("REST", code, b)
		code, _, b = hdo(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"flows","op":"create","body":{"id":"`+userID+`","name":"wears-a-user"}}]}`, "X-Test-Actor", owner)
		refused("/batch", code, b)

		// MCP: the same create, as the owner
		hc := &http.Client{Transport: actorHeaderTransport{owner}}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		t.Cleanup(cancel)
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: hc}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		text, _ := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/flows"), "control": "create", "input": map[string]any{"id": userID, "name": "wears-a-user"}})
		if !strings.Contains(text, `"status":400`) || !strings.Contains(text, "invalid_id") {
			t.Errorf("MCP: %s, want 400 invalid_id", text)
		}

		// nothing was stored by any of the three
		if code, _, b = hdo(t, "GET", ts.URL+"/flows", "", "X-Test-Actor", owner); code != 200 || strings.Contains(b, "wears-a-user") {
			t.Errorf("a refused create left a flow: %d %s", code, b)
		}

		// a flow with no id gets the id z0 draws, and it is a UUID v4
		code, _, b = hdo(t, "POST", ts.URL+"/flows", `{"name":"mine"}`, "X-Test-Actor", owner)
		var made struct{ ID string }
		if err := json.Unmarshal([]byte(b), &made); code != 201 || err != nil {
			t.Fatalf("a flow with no id: %d %s", code, b)
		}
		if _, ok := model.ClientID(made.ID); !ok || made.ID == userID {
			t.Errorf("the id of a flow is %q, want a drawn UUID v4", made.ID)
		}

		// a Hook's inner write is refused the same way, and the write that asked for it fails whole
		code, _, b = hdo(t, "POST", ts.URL+"/claimers", `{"name":"c"}`, "X-Test-Actor", owner)
		if code != 422 || !strings.Contains(b, "the hook wrote an invalid flow") {
			t.Errorf("a Hook's flow with an id: %d %s, want 422 hook_refused", code, b)
		}
		if _, _, b = hdo(t, "GET", ts.URL+"/flows", "", "X-Test-Actor", owner); strings.Contains(b, "by-hook") {
			t.Errorf("a Hook made a flow with a chosen id: %s", b)
		}

		// a resource that is no actor's keeps the chosen id
		chosen := model.NewID()
		_, ts2 := mk(t, []Interface{Chargeback{}}, asTestActor) // no owner declared: the table of the chargeback is the test seed's, open
		code, _, b = hdo(t, "POST", ts2.URL+"/chargebacks", `{"id":"`+chosen+`","amount":5}`)
		if code != 201 || !strings.Contains(b, `"id":"`+chosen+`"`) {
			t.Errorf("a chargeback with a chosen id: %d %s, want 201 with that id", code, b)
		}
	})
}

// ---- kind ----

// Deal is a resource whose rule allows everything and records who asked: the kind, the agent behind and the actor of each write.
type Deal struct{ Schema }

func (Deal) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

type dealAsk struct {
	Op                string
	Kind              Kind
	Via, Actor, Title string
}

var dealAsked struct {
	sync.Mutex
	asks []dealAsk
}

// dealSpy records who asks each write of Deal (spyOf); the allow-all row answers.
func dealSpy(_ context.Context, req Request) {
	if req.Op != OpGet && req.Op != OpList {
		dealAsked.Lock()
		t, _ := req.New["title"].(string)
		dealAsked.asks = append(dealAsked.asks, dealAsk{string(req.Op), req.Kind, req.Via, req.Actor, t})
		dealAsked.Unlock()
	}
}

func takeAsks() []dealAsk {
	dealAsked.Lock()
	defer dealAsked.Unlock()
	defer func() { dealAsked.asks = nil }()
	return append([]dealAsk(nil), dealAsked.asks...)
}

func kindVerifier(_ context.Context, tok string) (Principal, error) {
	p := Principal{Actor: "u-" + tok, Scopes: []string{"deals:view", "deals:write"}, Audience: bothAud} // outside the catalogue: the token is not checked
	switch tok {
	case "person":
		p.Kind = KindPerson
	case "agent":
		p.Kind, p.Via = KindAgent, "key-1"
	case "service":
		p.Kind = KindService
	case "unknown": // a verifier that says nothing
	default:
		k, odd := oddKinds[tok]
		if !odd {
			return Principal{}, ErrInvalidToken
		}
		p.Kind = k
	}
	return p, nil
}

// oddKinds are words a verifier may return that are not person, agent or service: z0 reads each as unknown, never passes it on; "system"
// is one, since no request is z0 itself.
var oddKinds = map[string]Kind{"Person": "Person", "PERSON": "PERSON", "admin": "admin", "padded": "person ", "system": "system"}

func (f *authFixture) post(t *testing.T, path, body, tok string) {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	if w.Code != 201 {
		t.Fatalf("%s: %d %s", tok, w.Code, w.Body)
	}
}

// A Rule reads the kind of the principal, and the agent behind the write, as Request.Kind and Request.Via; a verifier that says nothing
// is unknown, never a person.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestARuleReadsTheKindAndTheAgentOfTheRequest(t *testing.T) {
	f := newAuth(t, kindVerifier, []Interface{Deal{}})
	for tok, want := range map[string]dealAsk{
		"person":  {"create", KindPerson, "", "u-person", ""},
		"agent":   {"create", KindAgent, "key-1", "u-agent", ""},
		"service": {"create", KindService, "", "u-service", ""},
		"unknown": {"create", KindUnknown, "", "u-unknown", ""},
	} {
		takeAsks()
		f.post(t, "/deals", `{}`, tok)
		if got := takeAsks(); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %+v, want %+v", tok, got, want)
		}
	}
}

// A request with no Principal (no WithAuth) is unknown.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestARequestWithNoPrincipalIsUnknown(t *testing.T) {
	_, ts := postgresApp(t, []Interface{Deal{}})
	takeAsks()
	if c, b := send(t, "POST", ts.URL+"/deals", `{}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	if got := takeAsks(); len(got) != 1 || got[0].Kind != KindUnknown {
		t.Errorf("%+v", got)
	}
}

// MCP over HTTP carries the kind of the token.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestMCPCarriesTheKindOfTheToken(t *testing.T) {
	var created bool // the probe that draws the controls asks the rule as well: every ask carries the kind
	for _, k := range mcpCreateAsks(t, "agent") {
		if k.Kind != KindAgent || k.Via != "key-1" {
			t.Errorf("%+v", k)
		}
		created = created || k.Op == "create" && k.Title == "x"
	}
	if !created {
		t.Error("the create was not asked")
	}
}

// MCP over HTTP acts at most as an agent: a person's token is judged as an agent, as over stdio; an agent and a service keep theirs.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestMCPKindAtMostAgent(t *testing.T) {
	for tok, want := range map[string]Kind{"person": KindAgent, "agent": KindAgent, "service": KindService, "unknown": KindUnknown} {
		asks := mcpCreateAsks(t, tok)
		if len(asks) == 0 {
			t.Errorf("%s: the rule was not asked", tok)
		}
		for _, k := range asks {
			if k.Kind != want || k.Actor != "u-"+tok {
				t.Errorf("%s: %+v, want the kind %q", tok, k, want)
			}
		}
	}
}

// Allowed with the zero Principal asks as a visitor: a row marked "anonymous": true admits it, a row on an actor named "anonymous" does not.
func TestAllowedAsksAsAVisitor(t *testing.T) {
	t.Parallel()
	visitor := `{"key":"visitor","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	named := `{"key":"named","when":{"all":[{"field":"$actor.id","eq":"anonymous"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	ask := Request{Resource: "mailing", Op: OpCreate, New: map[string]any{"title": "x"}}
	for row, want := range map[string]bool{visitor: true, named: false} {
		a, err := pgNew(t, []Interface{Mailing{}, Deal{}}, FixtureTables(mailingSeed(row)))
		if err != nil {
			t.Fatal(err)
		}
		err = Allowed(a.carry(t.Context()), ask, Principal{})
		if (err == nil) != want {
			t.Errorf("%s: %v, want allowed %v", row, err, want)
		}
		a.Close()
	}
}

// A visitor's write is admitted only by an allow row marked "anonymous": true: a row that does not
// mark it (none, or on the action) admits a signed-in person and refuses a visitor; a marked row admits the visitor.
func TestAVisitorWriteNeedsARowOnVisitors(t *testing.T) {
	t.Parallel()
	everyone := `{"key":"everyone","then":{"effect":"allow"}}`
	visitor := `{"key":"visitor","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true}]},"then":{"effect":"allow"}}`
	ask := Request{Resource: "mailing", Op: OpCreate, New: map[string]any{"title": "x"}}
	for _, c := range []struct {
		row            string
		person, anyone bool
	}{{everyone, true, false}, {anyoneCreates, true, false}, {visitor, false, true}} {
		a, err := pgNew(t, []Interface{Mailing{}, Deal{}}, FixtureTables(mailingSeed(c.row)))
		if err != nil {
			t.Fatal(err)
		}
		if err := Allowed(a.carry(t.Context()), ask, Principal{Actor: "ann", Kind: KindPerson}); (err == nil) != c.person {
			t.Errorf("%s: a person's create: %v, want allowed %v", c.row, err, c.person)
		}
		if err := Allowed(a.carry(t.Context()), ask, Principal{}); (err == nil) != c.anyone {
			t.Errorf("%s: a visitor's create: %v, want allowed %v", c.row, err, c.anyone)
		}
		a.Close()
	}
}

// mcpCreateAsks creates a deal over MCP with the token and returns what the rule was asked.
func mcpCreateAsks(t *testing.T, tok string) []dealAsk {
	t.Helper()
	f := newAuth(t, kindVerifier, []Interface{Deal{}})
	ts := httptest.NewServer(f.app)
	after(t, ts.Close)
	cs, err := mcpWithToken(ts, tok)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	takeAsks()
	href := hrefOf(t, cs, "/deals")
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"title": "x"}}); isErr {
		t.Fatal(text)
	}
	return takeAsks()
}

// Filer's hook writes a deal through the Writer: the inner write carries the kind of the outer one, unchanged.
type Filer struct{ Schema }

func (Filer) Fields() []Field { return []Field{String("title").MaxLen(20)} }
func (Filer) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		_, err := WriterFrom(ctx).Create("deal", map[string]any{"title": rec["title"]})
		return err
	}
}

//testhygiene:serial writes dealAsked, package state other tests share
func TestAWritersInnerWriteCarriesTheKind(t *testing.T) {
	f := newAuth(t, kindVerifier, []Interface{Deal{}, Filer{}})
	for _, tok := range []string{"person", "agent", "service", "unknown"} {
		takeAsks()
		f.post(t, "/filers", `{"title":"w"}`, tok)
		got := takeAsks()
		if len(got) != 1 || got[0].Op != "create" || got[0].Title != "w" || got[0].Actor != "u-"+tok || got[0].Kind != kindOf(tok) {
			t.Errorf("%s: %+v", tok, got)
		}
	}
}

func kindOf(tok string) Kind { p, _ := kindVerifier(context.Background(), tok); return p.Kind }

// apiCall is one request a handler sends through its api, as p when p is set.
type apiCall struct {
	p                  *Principal
	method, path, body string
}

// inAHandler sends the calls through the api of a handler, once, and returns their status codes in order.
func inAHandler(t *testing.T, calls []apiCall) []int {
	t.Helper()
	done := make(chan []int, 1)
	var first atomic.Bool
	h := Handler{Name: "h", Resources: []string{"deal"}, Func: func(ctx context.Context, api http.Handler, e Event) error {
		if !first.CompareAndSwap(false, true) { // the handler's own writes are events too
			return nil
		}
		var codes []int
		for _, c := range calls {
			cx := ctx
			if c.p != nil {
				cx = WithAuthority(ctx, As(*c.p))
			}
			req := httptest.NewRequestWithContext(cx, c.method, c.path, strings.NewReader(c.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			api.ServeHTTP(w, req)
			codes = append(codes, w.Code)
		}
		done <- codes
		return nil
	}}
	a, err := pgNew(t, []Interface{Deal{}}, append(allowAllSeed([]Interface{Deal{}}), withHandler(h))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	ts := httptest.NewServer(a)
	after(t, ts.Close)
	takeAsks()
	if c, b := send(t, "POST", ts.URL+"/deals", `{"title":"seed"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	select {
	case codes := <-done:
		return codes
	case <-time.After(pgtest.Patience):
		t.Fatal("the handler did not finish")
	}
	return nil
}

func dealPost(p *Principal, title string) apiCall {
	return apiCall{p, "POST", "/deals", `{"title":"` + title + `"}`}
}

// A handler's api: a request with WithAuthority(As(p)) runs as p, its kind kept, never narrowed (presence is the direct row), and
// never raised (unknown stays unknown, and so does a word that is not a kind, "system" included); one without is the handler's own write,
// with no actor and the kind unknown.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestAHandlerAPIRunsAsItsAuthorityWithNoNarrowing(t *testing.T) {
	calls := []apiCall{
		dealPost(&Principal{Actor: "pat", Kind: KindPerson, Via: "bot"}, "p"),
		dealPost(&Principal{Actor: "pat", Kind: KindUnknown}, "u"),
		dealPost(nil, "none"),
	}
	want := map[string]dealAsk{
		"p":    {"create", KindPerson, "bot", "pat", "p"},
		"u":    {"create", KindUnknown, "", "pat", "u"},
		"none": {"create", KindUnknown, "", "", "none"},
	}
	for w := range oddKinds {
		title := "odd-" + w
		calls = append(calls, dealPost(&Principal{Actor: "pat", Kind: oddKinds[w]}, title))
		want[title] = dealAsk{"create", KindUnknown, "", "pat", title}
	}
	for i, c := range inAHandler(t, calls) {
		if c != 201 {
			t.Fatalf("call %d: %d", i, c)
		}
	}
	asks := map[string]dealAsk{}
	for _, k := range takeAsks() {
		asks[k.Title] = k
	}
	for title, w := range want {
		if asks[title] != w {
			t.Errorf("%s: %+v, want %+v", title, asks[title], w)
		}
	}
}

// The Scopes and CheckScopes of WithPrincipal reach the handler's api: a read-only principal reads and cannot write, one with the create
// scope creates, and none of them gets more than it holds.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestAHandlerAPIChecksTheScopesOfWithPrincipal(t *testing.T) {
	read := &Principal{Actor: "pat", Scopes: []string{"deals:list", "deals:read"}, CheckScopes: true}
	write := &Principal{Actor: "pat", Scopes: []string{"deals:create"}, CheckScopes: true}
	none := &Principal{Actor: "pat", CheckScopes: true}
	unchecked := &Principal{Actor: "pat"}
	get := func(p *Principal) apiCall { return apiCall{p, "GET", "/deals", ""} }
	calls := []apiCall{get(read), dealPost(read, "r"), dealPost(write, "w"), get(none), dealPost(none, "n"), dealPost(unchecked, "c")}
	want := []int{200, 403, 201, 403, 403, 201}
	for i, c := range inAHandler(t, calls) {
		if c != want[i] {
			t.Errorf("call %d: %d, want %d", i, c, want[i])
		}
	}
}

// A word that is not one of the four kinds is unknown on every route a principal takes: REST, /batch, MCP over HTTP and stdio.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestAWordThatIsNotAKindIsUnknown(t *testing.T) {
	f := newAuth(t, kindVerifier, []Interface{Deal{}})
	a := authConfig{resource: authRes, verify: kindVerifier}
	for tok := range oddKinds {
		takeAsks()
		f.post(t, "/deals", `{}`, tok)
		if w := f.send(t, "/batch", `{"operations":[{"resource":"deals","op":"create","body":{}}]}`, bearerOf(tok)...); w.Code != 200 {
			t.Fatalf("%s: /batch %d %s", tok, w.Code, w.Body)
		}
		asks := takeAsks()
		if len(asks) != 2 {
			t.Errorf("%s: %+v", tok, asks)
		}
		for _, k := range append(asks, mcpCreateAsks(t, tok)...) {
			if k.Kind != KindUnknown {
				t.Errorf("%s: %+v", tok, k)
			}
		}
		if p, err := a.stdio(context.Background(), tok); err != nil || p.Kind != KindUnknown {
			t.Errorf("%s over stdio: %q %v", tok, p.Kind, err)
		}
	}
}

// The public ServeHTTP reads no WithAuthority: the request runs with no actor and no kind.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestWithAuthorityIsIgnoredByServeHTTP(t *testing.T) {
	a, err := pgNew(t, []Interface{Deal{}}, allowAllSeed([]Interface{Deal{}})...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	ctx := WithAuthority(context.Background(), As(Principal{Actor: "pat", Kind: KindPerson}))
	req := httptest.NewRequestWithContext(ctx, "POST", "/deals", strings.NewReader(`{}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	takeAsks()
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	var o struct {
		CreatedBy string `json:"created_by"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	if got := takeAsks(); w.Code != 201 || o.CreatedBy != "" || len(got) != 1 || got[0].Kind != KindUnknown || got[0].Actor != "" {
		t.Errorf("%d %s %+v", w.Code, w.Body, got)
	}
}

// z0 mcp over stdio: the principal of Z0_TOKEN is an agent at most.
func TestStdioNarrowsAPersonToAnAgent(t *testing.T) {
	t.Parallel()
	a := authConfig{resource: authRes, verify: kindVerifier}
	for tok, want := range map[string]Kind{"person": KindAgent, "agent": KindAgent, "service": KindService, "unknown": KindUnknown, "system": KindUnknown} {
		p, err := a.stdio(context.Background(), tok)
		if err != nil || p.Kind != want {
			t.Errorf("%s: %v %v", tok, p.Kind, err)
		}
	}
}

// A kind never rises: narrowing is a minimum, with unknown the lowest, and the zero Principal is unknown.
func TestAKindNeverRises(t *testing.T) {
	t.Parallel()
	ks := []Kind{KindPerson, KindAgent, KindService, KindUnknown}
	for _, c := range ks { // a stray word ranks with unknown: lowered to unknown by anything, never kept
		if got := model.NarrowKind("system", c); got != KindUnknown {
			t.Errorf("system narrowed to %q: %q", c, got)
		}
	}
	for _, k := range ks { // a ceiling that is a stray word raises nothing: the answer is unknown, never the word
		if got := model.NarrowKind(k, "system"); got != KindUnknown {
			t.Errorf("%q narrowed to the system: %q", k, got)
		}
	}
	for i, k := range ks {
		for j, c := range ks {
			if got, want := model.NarrowKind(k, c), ks[max(i, j)]; got != want {
				t.Errorf("%q narrowed to %q: %q", k, c, got)
			}
		}
	}
	if (Principal{}).Kind != KindUnknown {
		t.Error("the zero Principal is not unknown")
	}
	// the words are wire values: the key column, the claim of oidc and the body of a mint
	if KindPerson != "person" || KindAgent != "agent" || KindService != "service" || KindUnknown != "" {
		t.Errorf("the kind words changed: %q %q %q %q", KindPerson, KindAgent, KindService, KindUnknown)
	}
}

// ParseKind is the one vocabulary: three words give their kinds, every other word, the system's and a wrong case included, is unknown.
func TestParseKindIsTheOneVocabulary(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]Kind{"person": KindPerson, "agent": KindAgent, "service": KindService, "system": KindUnknown, "": KindUnknown,
		"Person": KindUnknown, "admin": KindUnknown, "person ": KindUnknown} {
		if got := ParseKind(in); got != want {
			t.Errorf("ParseKind(%q) = %q, want %q", in, got, want)
		}
	}
}

// A verifier that returns "system" gets unknown on every path: TestAWordThatIsNotAKindIsUnknown runs it over REST, /batch, MCP
// and stdio ("system" is one of its words); here the principal a rule reads carries unknown as well.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestAVerifiersSystemKindIsUnknown(t *testing.T) {
	f := newAuth(t, func(context.Context, string) (Principal, error) {
		return Principal{Actor: "u", Kind: "system", Scopes: []string{"deals:view", "deals:write"}, Audience: bothAud}, nil
	}, []Interface{Deal{}})
	takeAsks()
	f.post(t, "/deals", `{}`, "x")
	asks := takeAsks()
	if len(asks) == 0 {
		t.Fatal("the rule was not asked")
	}
	for _, k := range asks {
		if k.Kind != KindUnknown || k.Actor != "u" {
			t.Errorf("%+v", k)
		}
	}
}

// A handler's write-back without WithAuthority reaches the rule as the handler's own write: no actor, the kind unknown (it was a
// service before).
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestAHandlersWriteBackIsUnknownWithNoActor(t *testing.T) {
	if codes := inAHandler(t, []apiCall{dealPost(nil, "wb")}); len(codes) != 1 || codes[0] != 201 {
		t.Fatalf("%v", codes)
	}
	var found bool
	for _, k := range takeAsks() {
		if k.Title == "wb" {
			found = true
			if k.Kind != KindUnknown || k.Actor != "" || k.Via != "" {
				t.Errorf("%+v", k)
			}
		}
	}
	if !found {
		t.Error("the write-back was not asked")
	}
}

// Mailing has no Go rule: the permission table of Rules judges it.
type Mailing struct{ Schema }

func (Mailing) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

// mailingSeed is a permission table of mailing: anyone creates, and the invoice-mailer row.
func mailingSeed(rows ...string) []byte {
	return []byte(`[{"name":"mailings","resource":"mailing","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
}

const (
	anyoneCreates = `{"key":"anyone-creates","when":{"all":[{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	invoiceMailer = `{"key":"invoice-mailer","when":{"all":[{"field":"$request.handler","eq":"send_invoice"},{"field":"$request.action","eq":"patch"}]},"then":{"effect":"allow"}}`
)

// No request is z0 itself: "system" is no kind a row may test, so a table that names it stops the start.
func TestNoSystemKind(t *testing.T) {
	t.Parallel()
	if slices.Contains(dec.Kinds, "system") {
		t.Errorf("the kinds a row may test hold the system: %v", dec.Kinds)
	}
	system := `{"key":"z0","when":{"all":[{"field":"$request.kind","eq":"system"}]},"then":{"effect":"allow"}}`
	if a, err := pgNew(t, []Interface{Mailing{}}, FixtureTables(mailingSeed(anyoneCreates, system))); err == nil {
		a.Close()
		t.Error("a row on $request.kind \"system\" started")
	}
}

// A handler's write-back without WithPrincipal is told by $request.handler: the invoice-mailer row admits the patch of the handler
// send_invoice (a handler's name is [a-z][a-z0-9_]*), and neither another handler's nor a client's.
func TestTheInvoiceMailerRowAdmitsOnlyItsHandler(t *testing.T) {
	t.Parallel()
	codes := make(chan [2]any, 2)
	patcher := func(name, title string) Handler {
		return Handler{Name: name, Resources: []string{"mailing"}, Func: func(ctx context.Context, api http.Handler, e Event) error {
			if e.Op != OpCreate {
				return nil
			}
			req := httptest.NewRequestWithContext(ctx, "PATCH", "/mailings/"+e.RecordID, strings.NewReader(`{"title":"`+title+`"}`))
			req.Header.Set("Content-Type", "application/merge-patch+json")
			req.Header.Set("If-Match", `"1"`)
			w := httptest.NewRecorder()
			api.ServeHTTP(w, req)
			codes <- [2]any{name, w.Code}
			return nil
		}}
	}
	a, err := pgNew(t, []Interface{Mailing{}}, FixtureTables(mailingSeed(anyoneCreates, invoiceMailer)),
		withHandler(patcher("send_invoice", "sent")), withHandler(patcher("other", "other")))

	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	ts := httptest.NewServer(a)
	after(t, ts.Close)
	c, b := send(t, "POST", ts.URL+"/mailings", `{"title":"a"}`, "")
	if c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	got := map[any]any{}
	for range 2 {
		select {
		case c := <-codes:
			got[c[0]] = c[1]
		case <-time.After(pgtest.Patience):
			t.Fatalf("the handlers did not finish: %v", got)
		}
	}
	if got["send_invoice"] != 200 || got["other"] == 200 {
		t.Errorf("codes %v, want send_invoice 200 and other refused", got)
	}
	var o struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(b), &o)
	if c, _, body := hdo(t, "PATCH", ts.URL+"/mailings/"+o.ID, `{"title":"x"}`, "If-Match", `"2"`, "Content-Type", "application/merge-patch+json"); c < 400 {
		t.Errorf("a client's patch: %d %s", c, body)
	}
}

// The mcp command over stdio with neither Z0_ACTOR nor WithAuth has no actor and is unknown; with Z0_ACTOR it is that actor, an agent.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestStdioWithoutAnActorIsUnknown(t *testing.T) {
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run","arguments":{"href":"/deals","control":"create","input":{"title":"stdio"}}}}` + "\n"
	for _, c := range []struct {
		env   []string
		actor string
		kind  Kind
	}{{nil, "", KindUnknown}, {[]string{"Z0_ACTOR", "ann"}, "ann", KindAgent}} {
		takeAsks()
		out, errs, code := mcpCommandRunOf(t, []Interface{Deal{}}, in, 2, pgEnv(t, []Interface{Deal{}}, c.env...))
		if code != 0 {
			t.Fatalf("exit %d %s: %s", code, errs, out)
		}
		warning := "z0: warning: Z0_ACTOR is not set: requests run with no user and an unknown kind, and records you create have no owner; set Z0_ACTOR\n"
		if got := strings.Contains(quiet(errs), warning); got != (c.actor == "") {
			t.Errorf("%v: the warning is %v in %q", c.env, got, errs)
		}
		var found bool
		for _, k := range takeAsks() {
			if k.Title == "stdio" {
				found = true
				if k.Actor != c.actor || k.Kind != c.kind {
					t.Errorf("%v: %+v", c.env, k)
				}
			}
		}
		if !found {
			t.Errorf("%v: the create was not asked", c.env)
		}
	}
}

// Whoever comes over stdio for an owner is an agent: it saves a draft, which says so, and what it would put in force waits for the yes of a person.
func TestStdioIsAnAgent(t *testing.T) {
	t.Parallel()
	d, v := model.NewID(), model.NewID()
	call := func(id int, href, control, rest string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"run","arguments":{"href":"%s","control":"%s",%s}}}`, id, href, control, rest) + "\n"
	}
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		call(2, "/decisions", "create", `"input":{"id":"`+d+`","name":"drafted"}`)
	env := pgEnv(t, []Interface{Deal{}}, "Z0_OWNER", "ann", "Z0_ACTOR", "ann")
	hello, _, _ := strings.Cut(in, `{"jsonrpc":"2.0","id":2`)
	if out, errs, code := mcpCommandRunOf(t, []Interface{Deal{}}, in, 2, env); code != 0 || !strings.Contains(out, `\"status\":201`) {
		t.Fatalf("exit %d %s: %s", code, errs, out)
	}
	in = hello + call(2, "/decision_versions", "create", `"input":{"id":"`+v+`","decision_id":"`+d+`","table":`+emptyTable+`}`)
	out, errs, code := mcpCommandRunOf(t, []Interface{Deal{}}, in, 2, env)
	if code != 0 {
		t.Fatalf("exit %d %s: %s", code, errs, out)
	}
	u := env("DATABASE_URL")
	if countOf(t, u, `SELECT count(*) FROM decision_versions WHERE id = $1 AND created_by = 'ann' AND created_kind = 'agent'`, v) != 1 {
		t.Fatalf("the draft is not there, by ann's agent: %s", out)
	}
	in = hello + call(2, "/decisions/"+d, "activate", `"version":1,"input":{"active_version_id":"`+v+`"}`)
	out, errs, code = mcpCommandRunOf(t, []Interface{Deal{}}, in, 2, env)
	if code != 0 || !strings.Contains(out, "waits for the approval of others") {
		t.Errorf("an activation over stdio: exit %d %s: %s", code, errs, out)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decisions WHERE id = $1 AND active_version_id IS NULL`, d); n != 1 {
		t.Error("the draft is in force with no yes of a person")
	}
}

// ---- kind_narrow ----

// NarrowKind is the lower of two kinds, and unknown when either is no word of the vocabulary: a stray word never survives a narrowing.
func TestNarrowKindIsTheOneOrder(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ k, ceiling, want Kind }{
		{KindPerson, KindAgent, KindAgent}, {KindService, KindPerson, KindService}, {KindAgent, KindAgent, KindAgent},
		{"system", KindPerson, KindUnknown}, {KindPerson, "system", KindUnknown}, {KindAgent, KindUnknown, KindUnknown},
	} {
		if got := NarrowKind(c.k, c.ceiling); got != c.want {
			t.Errorf("NarrowKind(%q, %q) = %q, want %q", c.k, c.ceiling, got, c.want)
		}
	}
}

// ---- public ----

// TestWithPublicServesExactPathsWithNoToken: a public path runs outside the token check and inside the Host and Origin check, and its
// handler sees no Authorization header and no actor.
func TestWithPublicServesExactPathsWithNoToken(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var sawAuth, sawActor, sawPrincipal string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		sawAuth, sawActor, sawPrincipal = r.Header.Get("Authorization"), model.ActorFrom(r.Context()).ID, "-"
		if p, ok := PrincipalFrom(r.Context()); ok {
			sawPrincipal = p.Actor
		}
		w.WriteHeader(http.StatusNoContent)
	})
	verify := func(_ context.Context, tok string) (Principal, error) {
		if tok == "good" {
			return Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}, nil
		}
		return Principal{}, ErrInvalidToken
	}
	_, ts := postgresApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), plugPublic(h, "/auth/token", "/auth/otp"))
	for path, want := range map[string]int{
		"/auth/token": 204, "/auth/otp": 204,
		"/auth/token/": 401, "//auth/token": 401, "/auth": 401, "/auth/token/x": 401, "/auth/tok": 401, "/Auth/token": 401, "/auth/other": 401,
	} {
		if code, body := send(t, "POST", ts.URL+path, `{}`, ""); code != want {
			t.Errorf("%s: %d, want %d: %s", path, code, want, body)
		}
	}
	if code, _ := send(t, "POST", ts.URL+"/auth/token", `{}`, "", "Authorization", "Bearer good"); code != 204 {
		t.Fatalf("with a token: %d", code)
	}
	mu.Lock()
	if sawAuth != "" || sawActor != "" || sawPrincipal != "-" {
		t.Errorf("the handler saw Authorization %q, actor %q, principal %q, want none", sawAuth, sawActor, sawPrincipal)
	}
	mu.Unlock()
	if code, _ := send(t, "POST", ts.URL+"/auth/token", `{}`, "evil.example"); code != 403 {
		t.Errorf("a foreign Host reached a public path: %d", code)
	}
	if code, _ := send(t, "POST", ts.URL+"/auth/token", `{}`, "", "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site"); code != 403 {
		t.Errorf("a cross-site browser POST reached a public path: %d", code)
	}
	if code, _ := send(t, "GET", ts.URL+"/orders", "", ""); code != 401 {
		t.Errorf("an API path without a token: %d, want 401", code)
	}
}

// Without WithAuth a public path is a mounted route, and the API is untouched.
func TestWithPublicWithoutAuthMountsARoute(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Order{}}, plugPublic(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hi") }), "/hello"))
	if code, body := send(t, "GET", ts.URL+"/hello", "", ""); code != 200 || body != "hi" {
		t.Errorf("/hello: %d %q", code, body)
	}
	if code, _ := send(t, "GET", ts.URL+"/hello/", "", ""); code != 404 {
		t.Errorf("/hello/: %d, want 404", code)
	}
	if code, _ := send(t, "GET", ts.URL+"/orders", "", ""); code != 200 {
		t.Errorf("/orders: %d", code)
	}
}

// A module may take an exact path under /.well-known that z0 does not serve itself, and only that exact path.
func TestWithPublicTakesOtherPathsUnderWellKnown(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "mine "+r.URL.Path) })
	_, ts := postgresApp(t, []Interface{Order{}}, plugPublic(h, "/.well-known/jwks.json", "/.well-known/oauth-authorization-server/tenant"))
	for path, code := range map[string]int{
		"/.well-known/jwks.json": 200, "/.well-known/oauth-authorization-server/tenant": 200,
		"/.well-known/jwks.json/x": 404, "/.well-known/jwks.json/": 404, "/.well-known/oauth-authorization-server": 404, "/.well-known/JWKS.json": 404,
		"/.well-known/other": 404, "/.well-known": 404, "/orders": 200,
	} {
		got, body := send(t, "GET", ts.URL+path, "", "")
		if got != code || (code == 200 && path != "/orders" && body != "mine "+path) {
			t.Errorf("%s: %d %q, want %d", path, got, body, code)
		}
	}
}

func TestWithPublicRefusesWhatIsNotRight(t *testing.T) {
	t.Parallel()
	ok := http.NotFoundHandler()
	for name, opts := range map[string][]Option{
		"no slash":          {plugPublic(ok, "auth")},
		"root":              {plugPublic(ok, "/")},
		"resource":          {plugPublic(ok, "/orders")},
		"resource below":    {plugPublic(ok, "/orders/x")},
		"openapi":           {plugPublic(ok, "/openapi.json")},
		"catalogue":         {plugPublic(ok, "/catalogue.json")},
		"mcp":               {plugPublic(ok, "/mcp")},
		"batch":             {plugPublic(ok, "/batch")},
		"healthz":           {plugPublic(ok, "/healthz")},
		"explorer":          {plugPublic(ok, "/_explorer")},
		"well-known dir":    {plugPublic(ok, "/.well-known")},
		"9728":              {plugPublic(ok, "/.well-known/oauth-protected-resource")},
		"9728 mcp":          {plugPublic(ok, "/.well-known/oauth-protected-resource/mcp")},
		"9728 below":        {plugPublic(ok, "/.well-known/oauth-protected-resource/x")},
		"well-known slash":  {plugPublic(ok, "/.well-known/")},
		"well-known query":  {plugPublic(ok, "/.well-known/jwks.json?x")},
		"well-known dots":   {plugPublic(ok, "/.well-known/../x")},
		"well-known escape": {plugPublic(ok, "/.well-known/%4awks.json")},
		"twice":             {plugPublic(ok, "/a"), plugPublic(ok, "/a")},
		"twice at once":     {plugPublic(ok, "/a", "/a")},
		"nil":               {plugPublic(nil, "/a")},
		"query":             {plugPublic(ok, "/auth?x")},
		"fragment":          {plugPublic(ok, "/auth#x")},
		"escape":            {plugPublic(ok, "/auth/%74oken")},
		"double slash":      {plugPublic(ok, "//healthz")},
		"dot dot":           {plugPublic(ok, "/auth/../healthz")},
	} {
		_, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...)
		if err == nil || !strings.Contains(err.Error(), "route") || exitCode(err) != 2 {
			t.Errorf("%s: New: %v", name, err)
		}
		for _, cmd := range []string{"serve", "mcp"} {
			var e syncBuffer
			if code := run(context.Background(), []string{cmd}, pgEnv(t, []Interface{Order{}}), strings.NewReader(""), io.Discard, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...); code != 2 {
				t.Errorf("%s: %s exits %d: %s", name, cmd, code, e.String())
			}
		}
	}
}

// The text of the refusal is the same on every run: the paths are read in order, not in the order of a map.
func TestWithPublicRefusalTextIsStable(t *testing.T) {
	t.Parallel()
	ok := http.NotFoundHandler()
	var first string
	for i := 0; i < 20; i++ {
		_, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), plugPublic(ok, "/orders", "/mcp", "x", "/"))...)
		if err == nil {
			t.Fatal("accepted")
		}
		if i == 0 {
			first = err.Error()
		} else if err.Error() != first {
			t.Fatalf("the text changed:\n%s\n%s", first, err)
		}
	}
}

// A public path has the 30 second deadline of every request and runs inside every WithMiddleware function, which sees no token.
func TestWithPublicHasTheDeadlineAndTheMiddleware(t *testing.T) {
	t.Parallel()
	var left time.Duration
	var hasDeadline bool
	var auth string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d time.Time
		d, hasDeadline = r.Context().Deadline()
		left = time.Until(d)
		auth = r.Header.Get("Authorization")
	})
	var ran atomic.Int32
	var mwSawAuth, mwSawPrincipal atomic.Bool
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ran.Add(1)
			if r.Header.Get("Authorization") != "" {
				mwSawAuth.Store(true)
			}
			if _, ok := PrincipalFrom(r.Context()); ok {
				mwSawPrincipal.Store(true)
			}
			r.Header.Set("Authorization", "Bearer added-by-middleware")
			next.ServeHTTP(w, r)
		})
	})
	verify := func(context.Context, string) (Principal, error) { return Principal{}, ErrInvalidToken }
	_, ts := postgresApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), mw, plugPublic(h, "/pub"))
	if code, _ := send(t, "GET", ts.URL+"/pub", "", "", "Authorization", "Bearer sent"); code != 200 || !hasDeadline || left < 25*time.Second || left > 30*time.Second {
		t.Errorf("status %d, deadline %v, %v left, want one of about 30 s", code, hasDeadline, left)
	}
	if ran.Load() != 1 {
		t.Errorf("the WithMiddleware function ran %d times on a public path, want 1", ran.Load())
	}
	if mwSawAuth.Load() || mwSawPrincipal.Load() {
		t.Errorf("the middleware saw a token (%v) or a principal (%v) on a public path", mwSawAuth.Load(), mwSawPrincipal.Load())
	}
	if auth != "" {
		t.Errorf("the handler got the Authorization header a middleware added: %q", auth)
	}
	if send(t, "GET", ts.URL+"/orders", "", ""); ran.Load() != 1 {
		t.Errorf("a refused API request ran the middleware: %d", ran.Load()) // authenticate refuses before it, as before
	}
}

// Both chains are one list: the first given is the outermost on a public path too, and a path outside the public map does not run the
// public chain.
func TestWithPublicMiddlewareOrderAndPaths(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var trace []string
	mark := func(name string) Option {
		return WithMiddleware(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				trace = append(trace, name+" "+r.URL.Path)
				mu.Unlock()
				next.ServeHTTP(w, r)
			})
		})
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	_, ts := postgresApp(t, []Interface{Order{}}, mark("a"), mark("b"), plugPublic(h, "/pub"))
	for _, c := range []struct {
		path string
		want int
	}{{"/pub", 204}, {"/orders", 200}, {"/pub/", 404}, {"/other", 404}} {
		if code, body := send(t, "GET", ts.URL+c.path, "", ""); code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.path, code, c.want, body)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if got, want := strings.Join(trace, ","), "a /pub,b /pub,a /orders,b /orders,a /pub/,b /pub/,a /other,b /other"; got != want {
		t.Errorf("trace %q, want %q", got, want)
	}
}

// A middleware that answers early on a public path is honoured: the handler is not reached.
func TestWithPublicMiddlewareThatAnswersEarlyIsHonoured(t *testing.T) {
	t.Parallel()
	var reached atomic.Bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Store(true) })
	limit := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/pub" {
				http.Error(w, "slow down", http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	_, ts := postgresApp(t, []Interface{Order{}}, limit, plugPublic(h, "/pub"))
	if code, _ := send(t, "GET", ts.URL+"/pub", "", ""); code != 503 || reached.Load() {
		t.Errorf("status %d, handler reached %v, want 503 and no", code, reached.Load())
	}
}

// A middleware that rewrites the path of a public request to a path that is not public gets the API of no one: 404.
func TestWithPublicMiddlewareCannotRewriteToTheAPI(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	rewrite := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/pub" {
				r.URL.Path = "/orders"
			}
			next.ServeHTTP(w, r)
		})
	})
	verify := func(context.Context, string) (Principal, error) { return Principal{}, ErrInvalidToken }
	_, ts := postgresApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), rewrite, plugPublic(h, "/pub"))
	if code, _ := send(t, "GET", ts.URL+"/pub", "", ""); code != 404 {
		t.Errorf("status %d, want 404", code)
	}
}

// The constructor of a middleware runs once, whatever the number of public routes, and an actor it sets does not reach the handler.
func TestWithPublicMiddlewareConstructorRunsOnceAndSetsNoActor(t *testing.T) {
	t.Parallel()
	var built atomic.Int32
	var actor atomic.Value
	actor.Store("unset")
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { actor.Store(model.ActorFrom(r.Context()).ID) })
	setActor := WithMiddleware(func(next http.Handler) http.Handler {
		built.Add(1)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), "mw-actor")))
		})
	})
	_, ts := postgresApp(t, []Interface{Order{}}, setActor, plugPublic(h, "/pub", "/pub2"))
	if built.Load() != 1 {
		t.Errorf("the constructor ran %d times, want 1", built.Load())
	}
	send(t, "GET", ts.URL+"/pub2", "", "")
	if got := actor.Load(); got != "" {
		t.Errorf("the handler saw the actor %q of a middleware, want none", got)
	}
}

// The one-line example of docs/auth.md: a middleware that requires a Principal and lets the paths that carry none through.
func TestWithPublicPrincipalMiddlewareExampleOfTheDocs(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	requirePrincipal := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := PrincipalFrom(r.Context()); !ok && !slices.Contains([]string{"/healthz", "/_explorer", "/auth/login", "/auth/token"}, r.URL.Path) {
				http.Error(w, "no principal", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	verify := func(_ context.Context, tok string) (Principal, error) {
		if tok == "good" {
			return Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}, nil
		}
		return Principal{}, ErrInvalidToken
	}
	_, ts := postgresApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), requirePrincipal, plugPublic(h, "/auth/login", "/auth/token", "/auth/other"))
	for path, want := range map[string]int{"/auth/login": 204, "/auth/token": 204, "/healthz": 200, "/_explorer": 200, "/auth/other": 403} {
		if code, body := send(t, "GET", ts.URL+path, "", ""); code != want {
			t.Errorf("%s: %d, want %d: %s", path, code, want, body)
		}
	}
	if code, body := send(t, "GET", ts.URL+"/orders", "", "", "Authorization", "Bearer good"); code != 200 {
		t.Errorf("/orders with a token: %d: %s", code, body)
	}
}

// A panic in a WithPublic handler or a middleware, which run outside the recover of the API, reaches net/http as http.ErrAbortHandler
// (the connection is dropped, nothing is logged by net/http): no log line holds the value, which may be a credential; the type is logged.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAPublicPanicIsLoggedByTypeNotByValue(t *testing.T) {
	const secret = "tok-SECRET-4711"
	pub := plugPublic(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(secret) }), "/pub")
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/mw" {
				panic(secret)
			}
			next.ServeHTTP(w, r)
		})
	})
	var out strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	a, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), mw, pub)...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, path := range []string{"/pub", "/mw"} {
		var got any
		func() {
			defer func() { got = recover() }()
			a.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://127.0.0.1"+path, nil))
		}()
		if got != http.ErrAbortHandler {
			t.Errorf("%s: recovered %v, want http.ErrAbortHandler", path, got)
		}
	}
	if got := out.String(); strings.Contains(got, secret) || !strings.Contains(got, "string") {
		t.Errorf("the log of the panics: %s", got)
	}
}

// A middleware that panics on a public path: the panic goes to net/http (which drops the connection, as on the API), the handler is not reached.
func TestWithPublicMiddlewareThatPanicsNeverReachesTheHandler(t *testing.T) {
	t.Parallel()
	var reached atomic.Bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Store(true) })
	boom := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("boom") })
	})
	a, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), boom, plugPublic(h, "/pub"))...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var got any
	func() {
		defer func() { got = recover() }()
		a.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://127.0.0.1/pub", nil))
	}()
	if got != http.ErrAbortHandler || reached.Load() {
		t.Errorf("recovered %v, handler reached %v, want http.ErrAbortHandler for net/http and no handler", got, reached.Load())
	}
}

// TestWithPublicAuthorizationGivesTheHeaderToThatHandlerOnly: the handler of a listed path sees the header the client sent; the
// middleware does not, no principal is made from it, every other public path stays stripped (such a handler asked for no credential, and
// a bearer token of the API in it would let a module, or what it logs and forwards, replay it), and the API takes no Basic.
func TestWithPublicAuthorizationGivesTheHeaderToThatHandlerOnly(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	saw := map[string]string{}
	var principal, mwSaw bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		saw[r.URL.Path] = strings.Join(r.Header.Values("Authorization"), "|")
		_, ok := PrincipalFrom(r.Context())
		principal = principal || ok || model.ActorFrom(r.Context()).ID != ""
		w.WriteHeader(http.StatusNoContent)
	})
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			mwSaw = mwSaw || r.Header.Get("Authorization") != ""
			mu.Unlock()
			r.Header.Set("Authorization", "Basic added-by-middleware")
			if to := r.Header.Get("X-To"); to != "" {
				r = r.Clone(r.Context())
				r.URL.Path = to
			}
			next.ServeHTTP(w, r)
		})
	})
	verify := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}, nil
	}
	_, ts := postgresApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), mw,
		plugRoutes("t", []Route{{Method: "POST", Path: "/token", ID: "token", Public: true, Authorization: true, Handler: h}, {Method: "POST", Path: "/other", ID: "other", Public: true, Handler: h}}))
	for path, want := range map[string]string{"/token": "Basic Y2xpZW50OnNlY3JldA==", "/other": ""} {
		if code, body := send(t, "POST", ts.URL+path, "", "", "Authorization", "Basic Y2xpZW50OnNlY3JldA=="); code != 204 {
			t.Fatalf("%s: %d %s", path, code, body)
		}
		mu.Lock()
		if saw[path] != want {
			t.Errorf("%s: the handler saw %q, want %q", path, saw[path], want)
		}
		mu.Unlock()
	}
	if code, body := send(t, "POST", ts.URL+"/token", "", ""); code != 204 {
		t.Fatalf("with no header: %d %s", code, body)
	}
	mu.Lock()
	if saw["/token"] != "" || principal || mwSaw {
		t.Errorf("the handler saw %q with none sent, a principal %v, the middleware a header %v", saw["/token"], principal, mwSaw)
	}
	mu.Unlock()
	if code, body := send(t, "GET", ts.URL+"/orders", "", "", "Authorization", "Basic Y2xpZW50OnNlY3JldA=="); code != 401 {
		t.Errorf("Basic at the API: %d %s", code, body)
	}
	// a middleware that rewrites the path gives the header to no handler: not to the listed one from another path, nor from it to another
	for from, to := range map[string]string{"/other": "/token", "/token": "/other", "/orders": "/token"} {
		mu.Lock()
		delete(saw, to)
		mu.Unlock()
		code, body := send(t, "POST", ts.URL+from, "", "", "Authorization", "Basic Y2xpZW50OnNlY3JldA==", "X-To", to)
		want := 204
		if from == "/orders" { // the API, before any rewrite
			want = 401
		}
		mu.Lock()
		got, reached := saw[to]
		mu.Unlock()
		if code != want || got != "" || reached != (want == 204) {
			t.Errorf("%s rewritten to %s: %d %s, reached %v, saw %q", from, to, code, body, reached, got)
		}
	}
	if _, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), plugRoutes("t", []Route{{Method: "POST", Path: "/token", ID: "token", Authorization: true, Handler: h}}))...); err == nil || !strings.Contains(err.Error(), "Authorization needs Public") {
		t.Errorf("a path that is not public: %v", err)
	}
}

// ---- public_fuzz ----

// FuzzPublicFault: a path that routeFault accepts for a public route is a path a module may take, whatever the bytes: it starts with /, is not /, is clean,
// holds no ?, # or %, names no resource and no name of z0, and is not one z0 serves under /.well-known; and the verdict is the same twice.
func FuzzPublicFault(f *testing.F) {
	rs := []model.Resource{{Plural: "orders"}}
	f.Fuzz(func(t *testing.T, p string) {
		err := newConfig([]Option{plugPublic(http.NotFoundHandler(), p)}).routeFault(rs)
		if again := newConfig([]Option{plugPublic(http.NotFoundHandler(), p)}).routeFault(rs); (err == nil) != (again == nil) {
			t.Fatalf("%q: not deterministic", p)
		}
		if err != nil {
			return
		}
		first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		switch {
		case !strings.HasPrefix(p, "/"), p == "/", path.Clean(p) != p, strings.ContainsAny(p, "?#%"):
			t.Fatalf("%q accepted, but it is not a clean path of its own", p)
		case first == "orders", first == "openapi.json", first == "mcp", first == "batch", first == "healthz", first == "_explorer", first == "catalogue.json":
			t.Fatalf("%q accepted, but it begins with a name of z0 or a resource", p)
		case p == "/.well-known", p == wellKnown, strings.HasPrefix(p, wellKnown+"/"):
			t.Fatalf("%q accepted, but z0 serves it", p)
		}
	})
}
