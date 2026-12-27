// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- app ----

// postgresApp serves an App of the schemas on a scratch database of PostgreSQL, on a loopback httptest server.
func postgresApp(t *testing.T, schemas []Interface, opts ...Option) (*App, *httptest.Server) {
	t.Helper()
	return postgresAppEnv(t, os.Getenv, schemas, opts...)
}

// newEnv is New with the environment getenv gives (what New reads from the process): a test passes the variable in, and needs no t.Setenv.
func newEnv(getenv func(string) string, schemas []Interface, opts ...Option) (*App, error) {
	rs, err := resources(schemas)
	if err != nil {
		return nil, err
	}
	return newApp(context.Background(), rs, getenv, os.Stderr, newConfig(opts))
}

// postgresAppEnv is postgresApp over the environment getenv gives.
func postgresAppEnv(t *testing.T, getenv func(string) string, schemas []Interface, opts ...Option) (*App, *httptest.Server) {
	t.Helper()
	opts = append(allowAllSeed(schemas), opts...)
	a, err := newEnv(ownedEnv(getenv, opts), schemas, append([]Option{withTuning(tuneOf(t)), pgStore(t, schemas, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return a, ts
}

// send makes a request to base+path; host, when not empty, is the Host header, and h the other headers (key, value pairs).
func send(t *testing.T, method, url, body, host string, h ...string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if host != "" {
		req.Host = host
	}
	for i := 0; i < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

func TestNewServesTheWholeServiceInMemory(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Order{}})
	if c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 || !strings.Contains(b, `"number":"A1"`) {
		t.Fatalf("create: %d %s", c, b)
	}
	if c, b := send(t, "GET", ts.URL+"/orders", "", ""); c != 200 || !strings.Contains(b, `"A1"`) {
		t.Errorf("list: %d %s", c, b)
	}
	if c, b := send(t, "GET", ts.URL+"/openapi.json", "", ""); c != 200 || !strings.Contains(b, `"openapi"`) {
		t.Errorf("openapi: %d %.80s", c, b)
	}
	if c, _ := send(t, "GET", ts.URL+"/_explorer", "", ""); c != 200 {
		t.Errorf("explorer: %d", c)
	}
	cs := mcpSession(t, ts.URL+"/mcp") // initialize runs in Connect
	if tools, err := cs.ListTools(context.Background(), nil); err != nil || len(tools.Tools) != 2 {
		t.Errorf("mcp tools: %v %v", tools, err)
	}
}

func TestTwoAppsInOneProcessKeepTheirOwnSchemasAndRecords(t *testing.T) {
	t.Parallel()
	_, a := postgresApp(t, []Interface{Order{}})
	_, b := postgresApp(t, []Interface{Note{}})
	if c, _ := send(t, "POST", a.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatalf("create: %d", c)
	}
	if c, _ := send(t, "GET", a.URL+"/notes", "", ""); c != 404 {
		t.Errorf("the first app serves notes: %d", c)
	}
	if c, b2 := send(t, "GET", b.URL+"/notes", "", ""); c != 200 || strings.Contains(b2, "A1") {
		t.Errorf("the second app: %d %s", c, b2)
	}
	if c, _ := send(t, "GET", b.URL+"/orders", "", ""); c != 404 {
		t.Errorf("the second app serves orders: %d", c)
	}
}

// A handler of the user's in front of the App names the actor; created_by comes out, and the Idempotency-Key is the actor's.
func TestWithActorInAUserMiddlewareFillsCreatedBy(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	mux := http.NewServeMux()
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), r.Header.Get("X-User"))))
	}))
	ts := httptest.NewServer(mux)
	defer ts.Close()
	c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, "", "X-User", "u-42", "Idempotency-Key", "k1")
	if c != 201 || !strings.Contains(b, `"created_by":"u-42"`) {
		t.Fatalf("%d %s", c, b)
	}
	// The same key of another actor is another request, not a replay.
	c2, b2 := send(t, "POST", ts.URL+"/orders", `{"number":"B2"}`, "", "X-User", "u-43", "Idempotency-Key", "k1")
	if c2 != 201 || !strings.Contains(b2, `"created_by":"u-43"`) {
		t.Errorf("another actor, same key: %d %s", c2, b2)
	}
}

func TestNewReturnsTheProblemsAtOnceAndRunPrintsThemAndExits1(t *testing.T) {
	t.Parallel()
	bad := []Interface{nilField{}, badValues{}, bareEnum{}}
	a, err := pgNew(t, bad, allowAllSeed(bad)...)
	if err == nil || a != nil {
		t.Fatalf("%v %v", a, err)
	}
	for _, want := range []string{`"nil_field"`, `"bad_values"`, `"bare_enum"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s is not in %v", want, err)
		}
	}
	code, _, errs := do(t, pgEnv(t, bad), bad)
	if code != 1 || !strings.Contains(errs, `"nil_field"`) || !strings.Contains(errs, `"bare_enum"`) {
		t.Errorf("Run: %d %s", code, errs)
	}
}

// No DATABASE_URL and no pool is "no store", a wrong setup (exit 2): there is no other store to fall back on.
func TestNoDatabaseURLAndNoPoolIsNoStore(t *testing.T) {
	t.Parallel()
	a, err := newApp(context.Background(), mustResources(t), env(nil), io.Discard, newConfig(nil))
	if err == nil || err.Error() != "no store: set DATABASE_URL" {
		t.Errorf("%v", err)
	}
	if a != nil {
		a.Close()
	}
	if code, _, errs := do(t, env(nil), []Interface{Order{}}); code != 2 || !strings.Contains(errs, "no store: set DATABASE_URL") {
		t.Errorf("Run: %d %s", code, errs)
	}
}

func mustResources(t *testing.T) []model.Resource {
	t.Helper()
	rs, err := resources([]Interface{Order{}})
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// The service on a loopback address answers only to the Host of the machine itself, on every path.
func TestRebinding(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Order{}})
	paths := []string{"/", "/orders", "/orders/x", "/openapi.json", "/_explorer", "/mcp", "/nowhere"}
	for _, p := range paths {
		for _, m := range []string{"GET", "DELETE"} {
			c, b := send(t, m, ts.URL+p, "", "rebind.evil.example")
			if c != 403 || !strings.Contains(b, `"invalid_host"`) {
				t.Errorf("%s %s with a foreign Host: %d %.100s", m, p, c, b)
			}
		}
	}
	_, port, _ := net.SplitHostPort(ts.Listener.Addr().String())
	for _, h := range []string{"localhost", "127.0.0.1", "[::1]", "LOCALHOST:" + port, "127.0.0.1:" + port, "[::1]:" + port} {
		if c, _ := send(t, "GET", ts.URL+"/openapi.json", "", h); c != 200 {
			t.Errorf("Host %s: %d", h, c)
		}
	}
	// A Host that only begins like the machine is not the machine.
	for _, h := range []string{"localhost.evil.example", "127.0.0.1.evil.example", "evil.example:80"} {
		if c, _ := send(t, "GET", ts.URL+"/openapi.json", "", h); c != 403 {
			t.Errorf("Host %s: %d", h, c)
		}
	}
}

// A request with no Host (HTTP/1.0, a proxy health check) is answered: a browser always sends one, so none is no rebinding.
func TestNoHost(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Order{}})
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, "GET /openapi.json HTTP/1.0\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(conn).ReadString('\n'); !strings.Contains(line, " 200 ") {
		t.Errorf("GET with no Host: %q", line)
	}
}

// The names of Z0_ALLOWED_HOSTS are accepted on every path; any other name is not. The list is read by New
// (an embedder) and by Run.
func TestAllowedHosts(t *testing.T) {
	t.Parallel()
	_, ts := postgresAppEnv(t, envOf("Z0_ALLOWED_HOSTS", " API.Example.com, ,shop.example.com "), []Interface{Order{}})
	for _, p := range []string{"/", "/orders", "/openapi.json", "/_explorer"} {
		for _, h := range []string{"api.example.com", "Api.Example.COM:8443", "shop.example.com"} {
			if c, _ := send(t, "GET", ts.URL+p, "", h); c != 200 {
				t.Errorf("GET %s, Host %s: %d", p, h, c)
			}
		}
	}
	if c, b := send(t, "POST", ts.URL+"/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, "api.example.com", "Accept", "application/json, text/event-stream"); c != 200 {
		t.Errorf("POST /mcp initialize, a listed Host: %d %s", c, b)
	}
	// A name is not a pattern; a trailing dot is another name; an unlisted name is refused with the way out.
	for _, h := range []string{"evil.example.com", "x.example.com", "api.example.com.", "example.com", "other.example"} {
		c, b := send(t, "GET", ts.URL+"/openapi.json", "", h)
		if c != 403 || !strings.Contains(b, `"invalid_host"`) || !strings.Contains(b, "Z0_ALLOWED_HOSTS") {
			t.Errorf("Host %s: %d %.200s", h, c, b)
		}
	}
	// A Docker or Compose service name has an underscore.
	if got, err := allowedHosts("my_service, Api-2.example.com"); err != nil || !slices.Equal(got, []string{"my_service", "api-2.example.com"}) {
		t.Errorf("my_service: %q %v", got, err)
	}
	// An empty list allows nothing.
	if got, err := allowedHosts(" , "); len(got) != 0 || err != nil {
		t.Errorf("an empty list: %q %v", got, err)
	}
}

// An entry that looks like a pattern or an address with a port is refused at start, naming the entry: a name is exact.
func TestAnAllowedHostThatIsNoExactNameIsRefused(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"*.example.com", "*", "api.example.com:8443", "https://api.example.com", "api.example.com/x", "a b.example.com", "user@x.com", "x.com?", "x.com#f", "100%", "a\nb.example.com", "[::1]", "bücher.example"} {
		_, err := newEnv(envOf("Z0_ALLOWED_HOSTS", "ok.example.com,"+bad), []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), pgStore(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...))...)
		if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), strconv.Quote(bad)) || !strings.Contains(err.Error(), "exact") {
			t.Errorf("%q: %v", bad, err)
		}
		if code, _, errs := do(t, pgEnv(t, []Interface{Order{}}, "Z0_ALLOWED_HOSTS", bad), []Interface{Order{}}); code != 2 || !strings.Contains(errs, "exact") {
			t.Errorf("Run with %q: exit %d %q", bad, code, errs)
		}
	}
}

// Run reads the same variable.
func TestRunAcceptsTheAllowedHosts(t *testing.T) {
	t.Parallel()
	a := start(t, pgEnv(t, []Interface{Order{}}, "Z0_ALLOWED_HOSTS", "api.example.com"), []Interface{Order{}})
	if c, _ := send(t, "GET", a.base+"/openapi.json", "", "api.example.com"); c != 200 {
		t.Errorf("a listed Host: %d", c)
	}
	if c, _ := send(t, "GET", a.base+"/openapi.json", "", "other.example.com"); c != 403 {
		t.Errorf("an unlisted Host: %d", c)
	}
	a.stop(t)
}

// The Host is checked on every address: inside Docker or on a LAN the local address is not loopback, and a rebinding page still
// reaches it.
func TestRebindingAppliesToANonLoopbackBind(t *testing.T) {
	t.Parallel()
	a, err := newEnv(envOf("Z0_ALLOWED_HOSTS", "api.example.com"), []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), pgStore(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...))...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	at := func(ip, host string) int {
		r := httptest.NewRequest("GET", "/openapi.json", nil)
		r.Host = host
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(ip), Port: 8080}))
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w.Code
	}
	for _, ip := range []string{"10.0.0.5", "172.17.0.2", "0.0.0.0", "127.0.0.1", "::1"} {
		if c := at(ip, "evil.example"); c != 403 {
			t.Errorf("local address %s, a foreign Host: %d", ip, c)
		}
		for _, h := range []string{"10.0.0.5:8080", "192.168.1.9", "[fd00::1]", "[fd00::1]:8080", "localhost:8080", "api.example.com", "API.example.com:8443"} {
			if c := at(ip, h); c != 200 {
				t.Errorf("local address %s, Host %s: %d", ip, h, c)
			}
		}
	}
}

func TestACrossOriginWriteOfABrowserIsRefusedAndAnyOtherClientIsNot(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Order{}})
	_, port, _ := net.SplitHostPort(ts.Listener.Addr().String())
	self := "http://127.0.0.1:" + port
	post := func(h ...string) (int, string) {
		return send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, "", h...)
	}
	if c, b := post("Origin", "https://evil.example"); c != 403 || !strings.Contains(b, `"invalid_origin"`) {
		t.Errorf("a foreign Origin: %d %s", c, b)
	}
	if c, _ := post("Sec-Fetch-Site", "cross-site"); c != 403 {
		t.Errorf("a cross-site fetch: %d", c)
	}
	if c, _ := post(); c != 201 {
		t.Errorf("curl, no Origin: %d", c)
	}
	if c, _ := post("Origin", self, "Sec-Fetch-Site", "same-origin"); c != 201 {
		t.Errorf("the explorer, same origin: %d", c)
	}
	if c, _ := send(t, "GET", ts.URL+"/orders", "", "", "Origin", "https://evil.example"); c != 200 {
		t.Errorf("a read from another origin (the browser's own rules decide): %d", c)
	}
}

func TestTheBindAddress(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		env  []string
		want string
		err  bool
	}{
		{nil, "localhost:8080", false},
		{[]string{"PORT", "9000"}, "localhost:9000", false},
		{[]string{"Z0_LISTEN", ":0"}, ":0", false},
		{[]string{"Z0_LISTEN", "0.0.0.0:80"}, "0.0.0.0:80", false},
		{[]string{"Z0_LISTEN", ":0", "PORT", "9000"}, ":0", false}, // both set: Z0_LISTEN wins (a PaaS presets PORT)
		{[]string{"Z0_LISTEN", ":0", "PORT", "abc"}, ":0", false},  // the unused PORT is not read
		{[]string{"Z0_LISTEN", "localhost"}, "", true},
	} {
		got, err := bindAddr(envOf(tc.env...))
		if got != tc.want || (err != nil) != tc.err {
			t.Errorf("%v: %q %v", tc.env, got, err)
		}
	}
}

// A pool of the caller's stays open after Close, and serves the App meanwhile.
func TestCloseLeavesAGivenPoolOpen(t *testing.T) {
	t.Parallel()
	pool, err := pgxpool.New(context.Background(), applied(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	a, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	defer ts.Close()
	if c, b := send(t, "POST", ts.URL+"/orders", `{"number":"A1"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	a.Close()
	a.Close()
	if err := pool.Ping(context.Background()); err != nil {
		t.Errorf("the pool was closed: %v", err)
	}
}

// Interface is sealed by Schema: a type that embeds it is one, and a pointer to it too (the seal has no state).
func TestInterfaceIsSealedByTheEmbeddedSchema(t *testing.T) {
	t.Parallel()
	var _ Interface = Order{}
	var _ Interface = &Order{}
	Order{}.schema()
}

// /healthz answers 200 in an app whose resources are closed by a policy, and stays behind the Host guard.
func TestHealthzIsOutsideThePolicyAndBehindTheHostGuard(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Doc{}, Member{}, Order{}})
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if b, _ := io.ReadAll(resp.Body); resp.StatusCode != 200 || string(b) != `{"status":"ok"}` || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("%d %s %v", resp.StatusCode, b, resp.Header)
	}
	if c, _ := send(t, "HEAD", ts.URL+"/healthz", "", ""); c != 200 {
		t.Errorf("HEAD: %d", c)
	}
	if c, _ := send(t, "POST", ts.URL+"/healthz", "", ""); c != 405 {
		t.Errorf("POST: %d", c)
	}
	if c, b := send(t, "GET", ts.URL+"/healthz", "", "evil.example"); c != 403 || !strings.Contains(b, "invalid_host") {
		t.Errorf("Host evil.example: %d %s", c, b)
	}
}

// An origin of Z0_TRUSTED_ORIGINS may write from a browser; any other origin still gets 403 invalid_origin.
func TestATrustedOriginMayWriteFromABrowser(t *testing.T) {
	t.Parallel()
	_, ts := postgresAppEnv(t, envOf("Z0_TRUSTED_ORIGINS", " https://app.example.com , "), []Interface{Order{}})
	_, b := send(t, "POST", ts.URL+"/orders", `{}`, "", "Origin", "https://app.example.com", "Sec-Fetch-Site", "cross-site")
	if strings.Contains(b, "invalid_origin") {
		t.Errorf("a trusted origin: %s", b)
	}
	for _, o := range []string{"https://evil.example.com", "http://app.example.com", "https://app.example.com:8443"} {
		if c, b := send(t, "POST", ts.URL+"/orders", `{}`, "", "Origin", o, "Sec-Fetch-Site", "cross-site"); c != 403 || !strings.Contains(b, "invalid_origin") {
			t.Errorf("origin %s: %d %.200s", o, c, b)
		}
	}
}

// An entry of Z0_TRUSTED_ORIGINS that is no bare http or https origin is refused at start (exit 2), naming the entry.
func TestAMalformedTrustedOriginIsRefusedAtStart(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"*", "*.example.com", "app.example.com", "ftp://x.example.com", "https://x.example.com/path", "https://x.example.com/", "https://u@x.example.com", "https://x.example.com?q=1", "https://", "https://*.example.com", "HTTPS://app.example.com", "https://App.Example.com", "https://a.com:99999", "https://a.com:0", "https://a.com:", "https://a.com?", "https://a.com#", "https://a.com#x", "https://a.*.com"} {
		_, err := newEnv(envOf("Z0_TRUSTED_ORIGINS", "https://ok.example.com,"+bad), []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), pgStore(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...))...)
		if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), strconv.Quote(bad)) {
			t.Errorf("%q: %v", bad, err)
		}
		if code, _, errs := do(t, pgEnv(t, []Interface{Order{}}, "Z0_TRUSTED_ORIGINS", bad), []Interface{Order{}}); code != 2 || !strings.Contains(errs, "Z0_TRUSTED_ORIGINS") {
			t.Errorf("Run with %q: exit %d %q", bad, code, errs)
		}
	}
}

// the origins a browser sends are accepted: a name, a port from 1 to 65535, an IP in brackets
func TestTrustedOriginsAcceptsWhatABrowserSends(t *testing.T) {
	t.Parallel()
	list := "https://app.example.com, http://localhost:3000,https://a.example.com:65535,http://[::1]:8080,http://127.0.0.1"
	got, err := trustedOrigins(list)
	if err != nil || len(got) != 5 {
		t.Fatalf("%v: %v", got, err)
	}
}

// TestTheTuningDefaults: with no seam set (a nil tuning, as a config or an App built by hand), each duration is its documented default; a seam
// set changes its own.
func TestTheTuningDefaults(t *testing.T) {
	t.Parallel()
	var none *tuning
	for _, c := range []struct {
		name      string
		got, want time.Duration
	}{
		{"grace", none.grace(), 30 * time.Second},
		{"purge", none.purge(), time.Hour},
		{"settings", none.settings(), time.Second},
		{"beat", none.beat(), model.InstanceBeat},
		{"poll", none.poll(), 10 * time.Second},
		{"waitPoll", none.waitPoll(), 0},
	} {
		if c.got != c.want {
			t.Errorf("%s: %v, want %v", c.name, c.got, c.want)
		}
	}
	tu := new(tuning)
	tu.handlerGrace.Set(time.Second)
	if got := tu.grace(); got != time.Second {
		t.Errorf("the seam set: grace %v", got)
	}
}

// ---- assemble ----

// stdioSession runs `z0 mcp` on in and returns what it wrote, until it has answered the three lines of the session.
func stdioSession(t *testing.T, in string, opts ...Option) (out, errs string, code int) {
	t.Helper()
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"mcp"}, pgEnv(t, []Interface{Order{}}), pr, &o, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...)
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

// A z0 mcp session is a production surface: its requests run through the WithMiddleware functions as an HTTP request does.
func TestStdioRunsTheMiddleware(t *testing.T) {
	t.Parallel()
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run","arguments":{"href":"/orders","control":"create","input":{"number":"n1"}}}}` + "\n"
	actor := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), "by-middleware")))
		})
	}
	out, errs, code := stdioSession(t, in, WithMiddleware(actor))
	if code != 0 || !strings.Contains(out, `created_by\":\"by-middleware`) {
		t.Fatalf("the middleware did not run for stdio: exit %d %s: %s", code, errs, out)
	}
}

// One check refuses a wrong option for every entry: New, serve, mcp, ddl and migrate.
func TestACheckRefusesAWrongOptionEverywhere(t *testing.T) {
	t.Parallel()
	nop := func(context.Context, http.Handler, Event) error { return nil }
	for _, c := range []struct {
		name, want string
		opt        Option
	}{
		{"nil middleware", "WithMiddleware is given a nil function", WithMiddleware(nil)},
		{"handler of no resource", `Plugin.Handler names "nope", which is no resource of the app`, withHandler(Handler{Name: "ok", Func: nop, Resources: []string{"nope"}})},
	} {
		if _, err := pgNew(t, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), c.opt)...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: New: %v", c.name, err)
		}
		for _, cmd := range [][]string{{"ddl"}, {"mcp"}, {"serve"}, {"migrate", "check"}} {
			var o, e syncBuffer
			ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
			code := run(ctx, cmd, pgEnv(t, []Interface{Memo{}}), strings.NewReader(""), &o, &e, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), c.opt)...)
			cancel()
			if code != 2 || !strings.Contains(e.String(), c.want) {
				t.Errorf("%s: %v: exit %d: %s", c.name, cmd, code, e.String())
			}
		}
	}
}

// A wrong option is refused before any database is opened: with an unreachable one, the answer is the option's, not the connection's.
func TestACheckRunsBeforeTheStoreIsOpened(t *testing.T) {
	t.Parallel()
	const want = "WithMiddleware is given a nil function"
	env := envOf("DATABASE_URL", "postgres://nobody@127.0.0.1:1/none", "Z0_DEV_DATABASE_URL", "postgres://nobody@127.0.0.1:1/none")
	for _, cmd := range [][]string{{"mcp"}, {"serve"}, {"migrate", "check"}} {
		var o, e syncBuffer
		ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
		code := run(ctx, cmd, env, strings.NewReader(""), &o, &e, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), WithMiddleware(nil))...)
		cancel()
		if code != 2 || !strings.Contains(e.String(), want) {
			t.Errorf("%v: exit %d: %s", cmd, code, e.String())
		}
	}
}

// countPurges replaces the purge of the Idempotency-Keys by a counter, every 5 ms, until the test ends.
func countPurges(t *testing.T) *atomic.Int32 {
	t.Helper()
	t.Cleanup(func() { tuneOf(t).purgeEvery.Set(0); tuneOf(t).purgeStore.Store(nil) })
	tuneOf(t).purgeEvery.Set(5 * time.Millisecond)
	var n atomic.Int32
	countOnly := func(context.Context, model.Store, time.Time) (int, error) { n.Add(1); return 0, nil }
	tuneOf(t).purgeStore.Store(&countOnly)
	return &n
}

// stoppedCounting says n no longer grows: a purge that survived its App would go on for a few purgeEvery.
func stoppedCounting(t *testing.T, n *atomic.Int32, what string) {
	t.Helper()
	before := n.Load()
	time.Sleep(10 * tuneOf(t).purge())
	if after := n.Load(); after != before {
		t.Errorf("%s: the purge goes on after the App is closed (%d calls, then %d)", what, before, after)
	}
}

// A z0 mcp session purges the Idempotency-Keys as the HTTP server does, and stops when the session ends.
func TestStdioPurgesTheKeys(t *testing.T) {
	t.Parallel()
	n := countPurges(t)
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"mcp"}, pgEnv(t, []Interface{Order{}}), pr, &o, &e, []Interface{Order{}}, append([]Option{withTuning(tuneOf(t))}, allowAllSeed([]Interface{Order{}})...)...)
	}()
	for end := time.Now().Add(pgtest.Patience); n.Load() == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	if n.Load() == 0 {
		t.Error("the keys were not purged during a z0 mcp session")
	}
	_ = pw.Close()
	if code := <-done; code != 0 {
		t.Errorf("exit %d: %s", code, e.String())
	}
	stoppedCounting(t, n, "stdio")
}

// Close stops the purge of an App made by New.
func TestCloseStopsThePurge(t *testing.T) {
	t.Parallel()
	n := countPurges(t)
	a, err := pgNew(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(pgtest.Patience); n.Load() == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	a.Close()
	stoppedCounting(t, n, "New")
}

// Close waits for a purge in flight.
func TestCloseWaitsForThePurge(t *testing.T) {
	t.Parallel()
	countPurges(t) // restores purgeEvery and purgeStore at the end
	var inflight, finished atomic.Bool
	slow := func(context.Context, model.Store, time.Time) (int, error) {
		inflight.Store(true)
		time.Sleep(100 * time.Millisecond) // a statement that does not look at its context
		finished.Store(true)
		return 0, nil
	}
	tuneOf(t).purgeStore.Store(&slow)
	a, err := pgNew(t, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(pgtest.Patience); !inflight.Load() && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	a.Close()
	if !finished.Load() {
		t.Error("Close returned while a purge was still running")
	}
}

// The stdio server reaches the API in process: the HTTP /mcp endpoint is not mounted behind it (a hop to it answers 404, not 405).
func TestStdioMountsNoHTTPMCP(t *testing.T) {
	t.Parallel()
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"open","arguments":{"href":"/mcp"}}}` + "\n"
	out, errs, code := stdioSession(t, in)
	if code != 0 || !strings.Contains(out, "404") || strings.Contains(out, "405") {
		t.Errorf("exit %d %s: %s", code, errs, out)
	}
}

// The test hook of the outbox runner is in the tuning only the tests give (withTuning), never a field of the config a user fills with options.
func TestTheConfigCarriesNoRunnerHook(t *testing.T) {
	t.Parallel()
	ct := reflect.TypeOf(config{})
	for i := range ct.NumField() {
		if f := ct.Field(i); strings.Contains(f.Type.String(), "outbox.") {
			t.Errorf("config.%s is %s: a test hook does not belong in the production config", f.Name, f.Type)
		}
	}
}

// ---- z0 ----

var update = flag.Bool("update", false, "rewrite testdata golden files")

// Order is the schema of the tests; its DDL is testdata/order.sql.
type Order struct{ Schema }

func (Order) Fields() []Field {
	return []Field{
		String("number").MaxLen(100).Filter(),
		Int("total").Optional().Filter(),
		Bool("paid").Optional().Filter(),
		Time("placed_at").Optional().Filter(),
		Email("contact").Optional().Filter(),
		Phone("phone").Optional(),
		URL("website").Optional(),
		Domain("domain").Optional(),
	}
}

func handlerFor(t *testing.T, schemas []Interface, opts ...Option) http.Handler {
	t.Helper()
	rs, err := resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(rs, testdb.NewStore(t, rs...), newConfig(opts))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func call(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	h.ServeHTTP(w, req)
	return w
}

func TestPostThenGet(t *testing.T) {
	t.Parallel()
	h := handlerFor(t, []Interface{Order{}})
	w := call(h, "POST", "/orders", `{"number":"A1"}`)
	if w.Code != 201 {
		t.Fatalf("POST: %d %s", w.Code, w.Body)
	}
	loc := w.Header().Get("Location")
	if g := call(h, "GET", loc, ""); g.Code != 200 || !strings.Contains(g.Body.String(), `"A1"`) {
		t.Fatalf("GET %s: %d %s", loc, g.Code, g.Body)
	}
	if w := call(h, "POST", "/orders", `{}`); w.Code != 422 && w.Code != 400 {
		t.Errorf("a required field left out: %d", w.Code)
	}
}

func TestOpenAPIIsServed(t *testing.T) {
	t.Parallel()
	w := call(handlerFor(t, []Interface{Order{}}), "GET", "/openapi.json", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/orders") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestTheExplorerIsOnUnlessRemoved(t *testing.T) {
	t.Parallel()
	on := call(handlerFor(t, []Interface{Order{}}), "GET", "/_explorer", "")
	if on.Code != 200 || !strings.HasPrefix(on.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("%d %q", on.Code, on.Header().Get("Content-Type"))
	}
	if w := call(handlerFor(t, []Interface{Order{}}, WithoutExplorer()), "GET", "/_explorer", ""); w.Code != 404 {
		t.Errorf("without the explorer: %d", w.Code)
	}
}

func TestWithBasePath(t *testing.T) {
	t.Parallel()
	h := handlerFor(t, []Interface{Order{}}, WithBasePath("/api"))
	w := call(h, "GET", "/", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/api/orders") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// What the DDL of the tests' schema is.
func TestDDLGolden(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{Order{}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/order.sql"
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("DDL differs from %s; rerun with -update and review the diff", golden)
	}
}

type nilField struct{ Schema }

func (nilField) Fields() []Field { return []Field{nil} }

type badValues struct{ Schema }

func (badValues) Fields() []Field { return []Field{String("a").Values("x")} }

type bareEnum struct{ Schema }

func (bareEnum) Fields() []Field { return []Field{Enum("a")} }

func TestABadSchemaIsRefusedByName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		schema Interface
		want   string
	}{
		{nilField{}, `"nil_field"`}, {badValues{}, `"bad_values"`}, {bareEnum{}, `"bare_enum"`}, {nil, "<nil>"},
	} {
		if _, err := resources([]Interface{tc.schema}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%T: %v", tc.schema, err)
		}
	}
	if _, err := resources(nil); err == nil || !strings.Contains(err.Error(), "z0.New(schema.All)") {
		t.Errorf("an empty list: %v", err)
	}
}

type (
	APIKey         struct{ Schema }
	HTTPServer     struct{ Schema }
	UserID         struct{ Schema }
	XMLHTTPRequest struct{ Schema }
	PDFs           struct{ Schema }
	OAuth2Token    struct{ Schema }
	V2Order        struct{ Schema }
	URLs           struct{ Schema }
	Pdfs           struct{ Schema }
	HTTPSServer    struct{ Schema }
	UserIDs        struct{ Schema }
	IDs            struct{ Schema }
	S3Bucket       struct{ Schema }
	EC2Instance    struct{ Schema }
	Order2Line     struct{ Schema }
	B2BCustomer    struct{ Schema }
	SHA256Sum      struct{ Schema }
	AWSIAMRole     struct{ Schema }
	GPUs           struct{ Schema }
	SKUs           struct{ Schema }
	FAQs           struct{ Schema }
	MyAPIs         struct{ Schema }
	URLsMap        struct{ Schema }
	UUIDv4Record   struct{ Schema }
	ABCd           struct{ Schema }
	Category       struct{ Schema }
	Address        struct{ Schema }
	Status         struct{ Schema }
	Box            struct{ Schema }
	Analysis       struct{ Schema }
	Quiz           struct{ Schema }
	Person         struct{ Schema }
	Child          struct{ Schema }
	Vertex         struct{ Schema }
	News           struct{ Schema }
)

func (APIKey) Fields() []Field         { return []Field{String("a")} }
func (HTTPServer) Fields() []Field     { return []Field{String("a")} }
func (UserID) Fields() []Field         { return []Field{String("a")} }
func (XMLHTTPRequest) Fields() []Field { return []Field{String("a")} }
func (PDFs) Fields() []Field           { return []Field{String("a")} }
func (OAuth2Token) Fields() []Field    { return []Field{String("a")} }
func (V2Order) Fields() []Field        { return []Field{String("a")} }
func (URLs) Fields() []Field           { return []Field{String("a")} }
func (Pdfs) Fields() []Field           { return []Field{String("a")} }
func (HTTPSServer) Fields() []Field    { return []Field{String("a")} }
func (UserIDs) Fields() []Field        { return []Field{String("a")} }
func (IDs) Fields() []Field            { return []Field{String("a")} }
func (S3Bucket) Fields() []Field       { return []Field{String("a")} }
func (EC2Instance) Fields() []Field    { return []Field{String("a")} }
func (Order2Line) Fields() []Field     { return []Field{String("a")} }
func (B2BCustomer) Fields() []Field    { return []Field{String("a")} }
func (SHA256Sum) Fields() []Field      { return []Field{String("a")} }
func (AWSIAMRole) Fields() []Field     { return []Field{String("a")} }
func (GPUs) Fields() []Field           { return []Field{String("a")} }
func (SKUs) Fields() []Field           { return []Field{String("a")} }
func (FAQs) Fields() []Field           { return []Field{String("a")} }
func (MyAPIs) Fields() []Field         { return []Field{String("a")} }
func (URLsMap) Fields() []Field        { return []Field{String("a")} }
func (UUIDv4Record) Fields() []Field   { return []Field{String("a")} }
func (ABCd) Fields() []Field           { return []Field{String("a")} }
func (Category) Fields() []Field       { return []Field{String("a")} }
func (Address) Fields() []Field        { return []Field{String("a")} }
func (Status) Fields() []Field         { return []Field{String("a")} }
func (Box) Fields() []Field            { return []Field{String("a")} }
func (Analysis) Fields() []Field       { return []Field{String("a")} }
func (Quiz) Fields() []Field           { return []Field{String("a")} }
func (Person) Fields() []Field         { return []Field{String("a")} }
func (Child) Fields() []Field          { return []Field{String("a")} }
func (Vertex) Fields() []Field         { return []Field{String("a")} }
func (News) Fields() []Field           { return []Field{String("a")} }

// A name or a plural is a table: a library upgrade must not rename one.
func TestNamesAndPluralsAreFixed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		schema       Interface
		name, plural string
	}{
		{APIKey{}, "api_key", "api_keys"}, {HTTPServer{}, "http_server", "http_servers"}, {UserID{}, "user_id", "user_ids"},
		{HTTPSServer{}, "https_server", "https_servers"}, {UserIDs{}, "user_ids", "user_ids"}, {IDs{}, "ids", "ids"},
		{Pdfs{}, "pdfs", "pdfs"}, {OAuth2Token{}, "oauth2token", "oauth2tokens"}, {XMLHTTPRequest{}, "xmlhttp_request", "xmlhttp_requests"},
		{V2Order{}, "v2order", "v2orders"}, {S3Bucket{}, "s3bucket", "s3buckets"}, {EC2Instance{}, "ec2instance", "ec2instances"},
		{Order2Line{}, "order2line", "order2lines"}, {B2BCustomer{}, "b2b_customer", "b2b_customers"}, {SHA256Sum{}, "sha256sum", "sha256sums"},
		{AWSIAMRole{}, "awsiam_role", "awsiam_roles"}, {Category{}, "category", "categories"}, {Address{}, "address", "addresses"},
		{Status{}, "status", "statuses"}, {Box{}, "box", "boxes"}, {Analysis{}, "analysis", "analyses"}, {Quiz{}, "quiz", "quizzes"},
		{Person{}, "person", "people"}, {Child{}, "child", "children"}, {Vertex{}, "vertex", "vertices"}, {News{}, "news", "news"},
	} {
		r, _, err := resourceOf(tc.schema)
		if err != nil || r.Name != tc.name || r.Plural != tc.plural {
			t.Errorf("%T: %q %q %v, want %q %q", tc.schema, r.Name, r.Plural, err, tc.name, tc.plural)
		}
	}
}

// A type name that snake reads only by a guess (a run of three capitals or more and one lower-case letter) is refused, with the
// spelling that reads without one (and the table it gives).
func TestAnAmbiguousTypeNameIsRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		schema Interface
		want   string
	}{
		{PDFs{}, "write Pdfs (pdfs)"}, {URLs{}, "write Urls (urls)"}, {GPUs{}, "write Gpus (gpus)"}, {SKUs{}, "write Skus (skus)"},
		{FAQs{}, "write Faqs (faqs)"}, {MyAPIs{}, "write MyApis (my_apis)"}, {URLsMap{}, "write UrlsMap (urls_map)"},
		{UUIDv4Record{}, "write Uuidv4Record (uuidv4record)"}, {ABCd{}, "write Abcd (abcd)"},
	} {
		_, _, err := resourceOf(tc.schema)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%T: %v, want a refusal that says %q", tc.schema, err, tc.want)
		}
		fix := nameFix(reflect.TypeOf(tc.schema).Name())
		if nameFix(fix) != fix {
			t.Errorf("%T: the fix %s is refused in turn", tc.schema, fix)
		}
	}
	for _, s := range []Interface{APIKey{}, HTTPServer{}, UserID{}, HTTPSServer{}, UserIDs{}, IDs{}, Pdfs{}, OAuth2Token{}, V2Order{}, XMLHTTPRequest{},
		S3Bucket{}, EC2Instance{}, B2BCustomer{}, AWSIAMRole{}} {
		if _, _, err := resourceOf(s); err != nil {
			t.Errorf("%T: %v", s, err)
		}
	}
}

type Octopus struct{ Schema }

func (Octopus) Fields() []Field { return []Field{String("a")} }
func (Octopus) Plural() string  { return "octopodes" }

func TestPluralCanBeOverridden(t *testing.T) {
	t.Parallel()
	if r, _, err := resourceOf(Octopus{}); err != nil || r.Plural != "octopodes" {
		t.Errorf("%q %v", r.Plural, err)
	}
}

// safeBuffer is read by a test while run writes it.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *safeBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func env(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }

func TestRunExitCodes(t *testing.T) {
	t.Parallel()
	var out, errb bytes.Buffer
	ctx := context.Background()
	if c := run(ctx, []string{"migrate"}, env(nil), nil, &out, &errb, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...); c != 2 {
		t.Errorf("an unknown command: %d", c)
	}
	if c := run(ctx, nil, pgEnv(t, nil), nil, &out, &errb, nil, allowAllSeed(nil)...); c != 1 {
		t.Errorf("an empty list: %d", c)
	}
	if c := run(ctx, nil, pgEnv(t, []Interface{nilField{}}), nil, &out, &errb, []Interface{nilField{}}, allowAllSeed([]Interface{nilField{}})...); c != 1 {
		t.Errorf("a bad schema: %d", c)
	}
	errb.Reset()
	if c := run(ctx, nil, env(nil), nil, &out, &errb, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...); c != 2 || !strings.Contains(errb.String(), "no store: set DATABASE_URL") {
		t.Errorf("no store: %d %q", c, errb.String())
	}
}

func TestRunServesAndStopsCleanly(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	var out, errb safeBuffer
	code := make(chan int, 1)
	go func() {
		code <- run(ctx, []string{"serve"}, pgEnv(t, []Interface{Order{}}, "PORT", "0"), nil, &out, &errb, []Interface{Order{}}, allowAllSeed([]Interface{Order{}})...)
	}()
	for !strings.Contains(out.String(), "serving on") {
		select {
		case c := <-code:
			t.Fatalf("exit %d: %s", c, errb.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if c := <-code; c != 0 {
		t.Errorf("a clean shutdown: %d %s", c, errb.String())
	}
}

type kindSchema struct{ Schema }

func (kindSchema) Fields() []Field {
	nfd := "cafe" + string(rune(0x301))
	return []Field{Enum("kind").Values(nfd, "plain").Default(nfd).Optional()}
}

// A Default and the Values of an Enum written as e and an accent are held and shown as one letter.
func TestEnumAndDefaultAreNFC(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{kindSchema{}})
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(rs, testdb.NewStore(t, rs...), newConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	nfc := "caf" + string(rune(0xe9))
	for _, body := range []string{`{}`, `{"kind":"` + nfc + `"}`, `{"kind":"cafe` + string(rune(0x301)) + `"}`} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/kind_schemas", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(w, req)
		if w.Code != 201 || !strings.Contains(w.Body.String(), `"kind":"`+nfc+`"`) {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}

type Bounded struct{ Schema }

func (Bounded) Fields() []Field {
	return []Field{
		String("code").MinLen(2).MaxLen(4),
		Int("qty").Min(1).Max(10),
	}
}

// The limits a field declares are the limits of a write: a value on the bound passes, one past it answers 400 and names the field.
func TestMinLenMaxLenMinAndMaxBoundAWrite(t *testing.T) {
	t.Parallel()
	h := handlerFor(t, []Interface{Bounded{}})
	for name, c := range map[string]struct {
		body  string
		code  int
		field string
	}{
		"on the lower bounds": {`{"code":"ab","qty":1}`, 201, ""},
		"on the upper bounds": {`{"code":"abcd","qty":10}`, 201, ""},
		"code too short":      {`{"code":"a","qty":5}`, 400, "/code"},
		"code too long":       {`{"code":"abcde","qty":5}`, 400, "/code"},
		"qty below Min":       {`{"code":"ab","qty":0}`, 400, "/qty"},
		"qty above Max":       {`{"code":"ab","qty":11}`, 400, "/qty"},
	} {
		w := call(h, "POST", "/boundeds", c.body)
		if w.Code != c.code || (c.field != "" && !strings.Contains(w.Body.String(), `"field":"`+c.field+`"`)) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

// ---- types ----

// Entry has one field of each of Text, Date, Decimal, IP and CIDR; its DDL is testdata/entry.sql.
type Entry struct{ Schema }

func (Entry) Fields() []Field {
	return []Field{
		Text("memo").Optional(),
		Date("day").Filter().Sort(),
		Decimal("price", 10, 2).Filter().Sort(),
		IP("addr").Optional().Filter(),
		CIDR("net").Optional().Filter(),
	}
}

func TestEntryDDLGolden(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{Entry{}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/entry.sql"
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("DDL differs from %s; rerun with -update and review the diff", golden)
	}
}

func TestTheNewTypesThroughTheAPI(t *testing.T) {
	t.Parallel()
	h := handlerFor(t, []Interface{Entry{}})
	entry := func(extra string) string { return `{"day":"2026-02-28","price":"1.00"` + extra + `}` }
	for _, c := range []struct {
		what, body string
		code       int
	}{
		{"a Text of 1 MiB", entry(`,"memo":"` + strings.Repeat("x", 1<<20) + `"`), 201},
		{"a Text of 1 MiB and one more", entry(`,"memo":"` + strings.Repeat("x", 1<<20+1) + `"`), 400},
		{"a Text with newlines", entry(`,"memo":"a\nb\tc"`), 201},
		{"a Text with a NUL", entry(`,"memo":"a\u0000b"`), 400},
		{"a day", `{"day":"2026-02-28","price":"1"}`, 201},
		{"a day that is not there", `{"day":"2026-02-29","price":"1"}`, 400},
		{"a day with a time", `{"day":"2026-02-28T00:00:00Z","price":"1"}`, 400},
		{"a day with a zone", `{"day":"2026-02-28+07:00","price":"1"}`, 400},
		{"a day of year 0", `{"day":"0000-01-01","price":"1"}`, 400},
		{"a price at the precision", `{"day":"2026-02-28","price":"99999999.99"}`, 201},
		{"a price over the precision", `{"day":"2026-02-28","price":"100000000.00"}`, 400},
		{"a price over the scale", `{"day":"2026-02-28","price":"12.505"}`, 400},
		{"a price with zeros over the scale", `{"day":"2026-02-28","price":"12.500"}`, 201},
		{"a price as a number", `{"day":"2026-02-28","price":12.5}`, 400},
		{"a price in exponent form", `{"day":"2026-02-28","price":"1e2"}`, 400},
		{"a mapped address", entry(`,"addr":"::ffff:1.2.3.4"`), 201},
		{"an address", entry(`,"addr":"10.0.0.1"`), 201},
		{"an address with a prefix", entry(`,"addr":"10.0.0.1/8"`), 400},
		{"an address with a zone", entry(`,"addr":"fe80::1%eth0"`), 400},
		{"a network", entry(`,"net":"10.0.0.0/8"`), 201},
		{"a network with host bits", entry(`,"net":"10.0.0.1/8"`), 400},
		{"a network that is an address", entry(`,"net":"10.0.0.1"`), 400},
	} {
		if w := call(h, "POST", "/entries", c.body); w.Code != c.code {
			t.Errorf("%s: %d %.200s, want %d", c.what, w.Code, w.Body, c.code)
		}
	}

	// the forms that come back
	w := call(h, "POST", "/entries", `{"day":"2026-03-01","price":"-0","addr":"2001:DB8:0:0::1","net":"2001:DB8::/32"}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"price": "0.00", "addr": "2001:db8::1", "net": "2001:db8::/32", "day": "2026-03-01"} {
		if got[k] != want {
			t.Errorf("%s came back as %v, want %q", k, got[k], want)
		}
	}
	if w := call(h, "POST", "/entries", `{"day":"2026-03-01","price":"12.5"}`); !strings.Contains(w.Body.String(), `"12.50"`) {
		t.Errorf("a price of 12.5 comes back as %s, want 12.50", w.Body)
	}

	// filters and sort
	count := func(query string) int {
		t.Helper()
		w := call(h, "GET", "/entries?"+query, "")
		if w.Code != 200 {
			t.Fatalf("GET ?%s: %d %.200s", query, w.Code, w.Body)
		}
		var doc struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return len(doc.Items)
	}
	if n := count("price_gt=12"); n != 3 { // 99999999.99, 12.500 (12.50) and the 12.50 of the last create
		t.Errorf("price_gt=12: %d records", n)
	}
	if n := count("price=12.5"); n != 2 {
		t.Errorf("price=12.5: %d records", n)
	}
	if n := count("day_lt=2026-03-01"); n != 8 { // the day 2026-02-28 of every create but the last two
		t.Errorf("day_lt=2026-03-01: %d records", n)
	}
	if n := count("addr=::ffff:1.2.3.4"); n != 1 {
		t.Errorf("addr=::ffff:1.2.3.4: %d records", n)
	}
	if n := count("net=10.0.0.0/8"); n != 1 {
		t.Errorf("net=10.0.0.0/8: %d records", n)
	}
	for _, q := range []string{"day_lt=2026-03-01T00:00:00Z", "price_gt=1e2", "price_gt=abc", "addr_gt=10.0.0.1", "net=10.0.0.1/8", "memo=x"} {
		if w := call(h, "GET", "/entries?"+q, ""); w.Code != 400 {
			t.Errorf("?%s: %d, want 400", q, w.Code)
		}
	}
	for _, q := range []string{"sort=price", "sort=-price", "sort=day", "sort=-day"} {
		if w := call(h, "GET", "/entries?"+q, ""); w.Code != 200 {
			t.Errorf("?%s: %d %.200s", q, w.Code, w.Body)
		}
	}
}

//testhygiene:serial writes oneField, package state other tests share
func TestATextHasNoIndex(t *testing.T) {
	for _, f := range []Field{Text("a").Unique(), Text("a").Sort(), Text("a").MaxLen(2 << 20).Unique(), Decimal("a", 0, 0), Decimal("a", 5, 6), Decimal("a", 1001, 0), String("a").Min(1).MaxLen(5)} {
		oneField = f
		if _, err := resources([]Interface{one{}}); err == nil {
			t.Errorf("%#v: no error", f)
		}
	}
	for _, f := range []Field{Text("a").Filter(), Decimal("a", 5, 5), Decimal("a", 1, 0)} {
		oneField = f
		if _, err := resources([]Interface{one{}}); err != nil {
			t.Errorf("%v: %v", f, err)
		}
	}
}

// one is a schema of one field.
// one is a schema of oneField; resources makes a value of it, so the field comes by a variable.
type one struct{ Schema }

var oneField Field

func (one) Fields() []Field { return []Field{oneField} }

// ---- embed ----

type mixA struct{}

func (mixA) Edges() []Edge  { return nil }
func (mixA) Plural() string { return "as" }

type mixB struct{}

func (mixB) Edges() []Edge  { return nil }
func (mixB) Plural() string { return "bs" }

type twoMixins struct {
	Schema
	mixA
	mixB
}

func (twoMixins) Fields() []Field { return []Field{String("a")} }

type holder struct {
	mixA
	mixB
}

type nestedMixins struct {
	Schema
	holder
}

func (nestedMixins) Fields() []Field { return []Field{String("a")} }

type oneMixin struct {
	Schema
	mixA
}

func (oneMixin) Fields() []Field { return []Field{String("a")} }

type ownOverTwoMixins struct {
	Schema
	mixA
	mixB
}

func (ownOverTwoMixins) Fields() []Field { return []Field{String("a")} }
func (ownOverTwoMixins) Edges() []Edge   { return nil }
func (ownOverTwoMixins) Plural() string  { return "owns" }

// Two embedded types that both have Edges or Plural leave the resource with none (Go selects neither): that is
// refused, not opened. One embedded type alone, or a method of the resource itself, still works.
func TestAnAmbiguousEmbeddedMethodIsRefused(t *testing.T) {
	t.Parallel()
	for _, s := range []Interface{twoMixins{}, nestedMixins{}} {
		_, err := resources([]Interface{s})
		if err == nil {
			t.Fatalf("%T: no error", s)
		}
		for _, m := range []string{"Edges", "Plural"} {
			if want := m + " is hidden or ambiguous, embedded z0.mixA and z0.mixB have it and Go selects none: define func ("; !strings.Contains(err.Error(), want) {
				t.Errorf("%T %s: %v", s, m, err)
			}
		}
	}
	for _, s := range []Interface{oneMixin{}, ownOverTwoMixins{}} {
		if _, err := resources([]Interface{s}); err != nil {
			t.Errorf("%T: %v", s, err)
		}
	}
	rs, _ := resources([]Interface{oneMixin{}})
	if rs[0].Plural != "as" {
		t.Errorf("a single embedded mixin is found: %+v", rs[0])
	}
	rs, _ = resources([]Interface{ownOverTwoMixins{}})
	if rs[0].Plural != "owns" {
		t.Errorf("the resource's own method wins: %+v", rs[0])
	}
}

// A field of the resource with the name of a method hides the embedded one: refused with the same words, not opened.
type hiddenPlural struct {
	Schema
	mixA
	Plural int
}

func (hiddenPlural) Fields() []Field { return []Field{String("a")} }

func TestAFieldThatHidesAnEmbeddedMethodIsRefused(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{hiddenPlural{}})
	if err == nil || !strings.Contains(err.Error(), "Plural is hidden or ambiguous, embedded z0.mixA have it") {
		t.Errorf("%v", err)
	}
}

// The embedded fields are read only through reflection; this reads them once so that the linter sees them used.
var _ = []any{twoMixins{}.mixA, twoMixins{}.mixB, nestedMixins{}.holder, holder{}.mixA, holder{}.mixB, oneMixin{}.mixA, hiddenPlural{}.mixA, ownOverTwoMixins{}.mixA, ownOverTwoMixins{}.mixB}

// ---- closed ----

// Unruled has a named move and no Policy: the case of a move on a resource nothing rules.
type Unruled struct{ Schema }

func (Unruled) Fields() []Field {
	return []Field{Enum("status").Values("new", "done").Default("new"), String("n").MaxLen(10).Optional()}
}
func (Unruled) Actions() []Action { return []Action{Act("finish").Sets("status", "done").From("new")} }

// withOpenRules opens core's two decision resources to every request: an allow-all table each, put beside the seeds the options before it
// gave (WithSeed concatenates; the app's own resources are opened by allowAllSeed).
func withOpenRules() Option {
	return func(c *config) {
		var ts []map[string]any
		for _, r := range []string{"decision", "decision_version"} {
			ts = append(ts, map[string]any{"name": "allow-" + r, "resource": r, "table": tableOf("[" + allowRow + "]")})
		}
		b, _ := json.Marshal(ts)
		WithSeed(b)(c)
	}
}

// coreClosed names core's own resources, which every app has and which are closed until a table of theirs is in force: the two decision
// resources and the seven flow resources.
const coreClosed = "decisions, decision_versions, flows, flow_versions, flow_runs, flow_steps, flow_waits, flow_scans, flow_tasks, approval_requests, approvals"

// coreNote is the start line of an app without WithRules whose own resources all have a rule: core's resources are closed
// until a table of theirs is in force.
const coreNote = "z0: closed, no table: " + coreClosed + "\n  every request to them is refused, until an owner " +
	"puts a permission table in force for each (docs/policy.md, \"Closed by default\"; `<app> init --owner OWNER` declares the owner, and opens z0's own)\n"

// serveNote is coreNote of a served app: serve runs the flow engine, a handler, so core's outbox_message resource is listed first of core's.
const serveNote = "z0: closed, no table: outbox_messages, " + coreClosed + "\n  every request to them is refused, until an owner " +
	"puts a permission table in force for each (docs/policy.md, \"Closed by default\"; `<app> init --owner OWNER` declares the owner, and opens z0's own)\n"

// TestAnAppWithNoRuleStartsClosedAndSaysHowToOpenIt: it starts (serve and mcp too), says on stderr which resources are closed and how
// to give them a rule, and nothing is refused at start any more.
func TestAnAppWithNoRuleStartsClosedAndSaysHowToOpenIt(t *testing.T) {
	t.Parallel()
	var e syncBuffer
	a, err := newApp(context.Background(), resourcesOf(t, Bare{}, Bare2{}), envOf(), &e, newConfig([]Option{pgStore(t, []Interface{Bare{}, Bare2{}})}))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, want := range []string{"z0: closed, no table: bares, bare2s, " + coreClosed + "\n", "permission table", "init --owner", "docs/policy.md"} {
		if got := e.String(); strings.Count(got, want) != 1 {
			t.Errorf("the start line lacks %q once: %q", want, got)
		}
	}
	if code, _, e := do(t, pgEnv(t, []Interface{Bare{}}), []Interface{Bare{}}, "ddl"); code != 0 {
		t.Errorf("ddl: exit %d: %s", code, e)
	}
}

// TestTheClosedNoteNamesWhatNoTableRules: an app is told at start, after the seed, every resource with no table in force; with no seed (no
// owner, no WithSeed) that is all of them, whatever their Go Policy.
func TestTheClosedNoteNamesWhatNoTableRules(t *testing.T) {
	t.Parallel()
	var e syncBuffer
	a, err := newApp(context.Background(), resourcesOf(t, Alpha{}, Bare{}), envOf(), &e, newConfig([]Option{pgStore(t, []Interface{Alpha{}, Bare{}})}))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if want := "z0: closed, no table: alphas, bares, " + coreClosed + "\n"; strings.Count(e.String(), want) != 1 {
		t.Errorf("the start line is not %q once: %q", want, e.String())
	}
}

// TestTheStartSaysWhoOpensWhatNobodyMayUse: in everyday words the start names the resources of the application itself that have no rule, and the page where an
// owner chooses who may use them; none of z0 or of a plugin, and nothing where there is no such page, no owner, or a rule for each. It is said as it is once the plugins have started, and an
// owner who was declared before this start is one.
func TestTheStartSaysWhoOpensWhatNobodyMayUse(t *testing.T) {
	t.Parallel()
	verify := func(context.Context, string) (Principal, error) { return Principal{}, ErrInvalidToken }
	_, pages := WithPlugin(Plugin{Name: "screens", Pages: func(http.Handler) http.Handler { return http.NotFoundHandler() }, PagesPrefix: "/app",
		Session: Session{Cookie: "__Host-s", Login: "/login", Verify: verify}, Routes: []Route{{Method: "GET", Path: "/login", ID: "get_login", Summary: "The login", Public: true, Handler: http.NotFoundHandler()}}})
	_, module := WithPlugin(Plugin{Name: "module", Schemas: []Interface{Bare2{}}})
	auth, schemas := WithAuth(authRes, verify, "https://idp.test"), []Interface{Alpha{}, Bare{}}
	all := []Interface{Alpha{}, Bare{}, Bare2{}}
	for name, c := range map[string]struct {
		owner string
		opts  []Option
		want  string
	}{
		"two of its own":      {"ann", []Option{pages, module, auth}, "z0: nobody may use alphas, bares yet: an owner opens /app and chooses who may\n"},
		"under a prefix":      {"ann", append(allowTables(Alpha{}), pages, module, auth, WithBasePath("/shop")), "z0: nobody may use bares yet: an owner opens /shop/app and chooses who may\n"},
		"a rule for each":     {"ann", append(allowTables(Alpha{}, Bare{}), pages, module, auth), ""},
		"no page":             {"ann", []Option{module, auth}, ""},
		"nobody who may open": {"", []Option{pages, module, auth}, ""},
	} {
		var e syncBuffer
		cfg := newConfig(append(c.opts, pgStore(t, all, c.opts...)))
		a, err := newApp(context.Background(), resourcesOf(t, append(slices.Clone(schemas), cfg.pluginSchemas...)...), envOf("Z0_OWNER", c.owner), &e, cfg)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		a.Close()
		if got := e.String(); strings.Count(got, "nobody may use") != strings.Count(c.want, "nobody may use") || !strings.Contains(got, c.want) || !strings.Contains(got, "z0: closed, no table: ") {
			t.Errorf("%s: the start says %q, want %q", name, got, c.want)
		}
	}

	opts := []Option{pages, module, auth}
	store := pgStore(t, all, opts...)
	start := func(owner string, more ...Option) string {
		t.Helper()
		var e syncBuffer
		cfg := newConfig(append(append(slices.Clone(opts), store), more...))
		a, err := newApp(context.Background(), resourcesOf(t, append(slices.Clone(schemas), cfg.pluginSchemas...)...), envOf("Z0_OWNER", owner), &e, cfg)
		if err != nil {
			t.Fatal(err)
		}
		a.Close()
		return e.String()
	}
	if got := start("ann"); !strings.Contains(got, "nobody may use alphas, bares yet") {
		t.Errorf("the start that declares the owner: %q", got)
	}
	if got := start(""); !strings.Contains(got, "nobody may use alphas, bares yet") {
		t.Errorf("a start after it that names no owner: %q", got)
	}
	_, opens := WithPlugin(Plugin{Name: "opens", Start: func(ctx context.Context) error {
		ann, ids := As(Principal{Actor: "ann", Kind: KindPerson}), [2]string{}
		if err := Do(ctx, ann, func(tx Tx) error {
			d, err := tx.Create("decision", map[string]any{"name": "bare", "resource": "bare"})
			if err != nil {
				return err
			}
			v, err := tx.Create("decision_version", map[string]any{"decision_id": d["id"], "table": tableOf("[" + allowRow + "]")})
			if err == nil {
				ids = [2]string{d["id"].(string), v["id"].(string)}
			}
			return err
		}); err != nil {
			return err
		}
		return Do(ctx, ann, func(tx Tx) error {
			_, err := tx.Action("decision", ids[0], "activate", map[string]any{"active_version_id": ids[1]})
			return err
		})
	}})
	if got := start("", opens); !strings.Contains(got, "nobody may use alphas yet") || strings.Contains(got, "bares") {
		t.Errorf("a start whose plugin puts a table in force: %q", got)
	}
	var e syncBuffer
	_, fails := WithPlugin(Plugin{Name: "fails", Start: func(context.Context) error { return errors.New("not today") }})
	cfg := newConfig(append(slices.Clone(opts), store, fails))
	if _, err := newApp(context.Background(), resourcesOf(t, append(slices.Clone(schemas), cfg.pluginSchemas...)...), envOf("Z0_OWNER", "ann"), &e, cfg); err == nil || strings.Contains(e.String(), "opens /app") {
		t.Errorf("a start that is refused sends nobody to its pages: %v, %q", err, e.String())
	}
}

// TestAnAppWithNoRuleOpensNothing: every road to a resource that nothing rules refuses, whatever the resource: REST (all operations), the
// batch (dry run or not), the named move, MCP and the explorer's data. A record cannot be made, so none is read either.
func TestAnAppWithNoRuleOpensNothing(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Bare{}, Unruled{}})
	id := "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	refused := func(what string, code int, body string) {
		t.Helper()
		if code != 403 && code != 404 || strings.Contains(body, `"id":"`) {
			t.Errorf("%s: %d %s, want a refusal", what, code, body)
		}
	}
	for _, plural := range []string{"bares", "unruleds"} {
		base := ts.URL + "/" + plural
		for _, c := range []struct{ method, path, body string }{
			{"GET", base, ""}, {"GET", base + "/" + id, ""}, {"POST", base, `{"n":"a"}`}, {"PUT", base + "/" + id, `{"n":"a"}`},
			{"PATCH", base + "/" + id, `{"n":"a"}`}, {"DELETE", base + "/" + id, ""}, {"POST", base + "/" + id + "/restore", ""},
		} {
			code, _, body := hdo(t, c.method, c.path, c.body, "If-Match", `"1"`)
			refused(c.method+" "+c.path, code, body)
		}
	}
	code, _, body := hdo(t, "PATCH", ts.URL+"/unruleds/"+id, `{"status":"done"}`, "If-Match", `"1"`)
	refused("the move finish", code, body)
	for _, dry := range []string{"true", "false"} {
		ops := `{"dry_run":` + dry + `,"operations":[{"resource":"bares","op":"create","body":{"n":"a"}},{"resource":"unruleds","op":"list"}]}`
		code, _, body = hdo(t, "POST", ts.URL+"/batch", ops)
		if code/100 == 2 && strings.Contains(body, `"status":20`) {
			t.Errorf("batch dry_run %s: %d %s", dry, code, body)
		}
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	for _, href := range []string{"/bares", "/unruleds", "/bares/" + id} {
		if text, isErr := tool(t, cs, "open", map[string]any{"href": href}); !isErr && !strings.Contains(text, "forbidden") && strings.Contains(text, `"id":"`) {
			t.Errorf("mcp open %s: %s", href, text)
		}
	}
	text, isErr := tool(t, cs, "run", map[string]any{"href": "", "control": "batch", "input": map[string]any{"operations": []any{
		map[string]any{"resource": "bares", "op": "create", "body": map[string]any{"n": "a"}}}}})
	if !isErr && strings.Contains(text, `"status":201`) {
		t.Errorf("mcp batch: %s", text)
	}
	if text, isErr = tool(t, cs, "run", map[string]any{"href": "/bares", "control": "create", "input": map[string]any{"n": "a"}}); !isErr && strings.Contains(text, `"status":201`) {
		t.Errorf("mcp create: %s", text)
	}
	code, _, body = hdo(t, "GET", ts.URL+"/", "", "Accept", "application/vnd.z0+json")
	if code == 200 && strings.Contains(body, `"_controls":{"create"`) {
		t.Errorf("the entry offers a create on a closed app: %s", body)
	}
	if code, _, _ = hdo(t, "GET", ts.URL+"/bares", ""); code != 403 {
		t.Errorf("the list answers %d, want 403", code)
	}
}

// TestNoPublicRoadReachesAResourceWithNoRule: a resource with no table in force is closed, whichever way the app is built through the
// public API: the options that touch the auth and the public paths, alone and together. Each refuses a list, a create and a delete.
func TestNoPublicRoadReachesAResourceWithNoRule(t *testing.T) {
	t.Parallel()
	verify := func(_ context.Context, tok string) (Principal, error) {
		return Principal{Actor: tok, Kind: KindPerson, Audience: []string{"http://localhost"}, Scopes: []string{"bares:read", "bares:create", "bares:delete"}}, nil
	}
	roads := map[string][]Option{
		"no option":           nil,
		"auth":                {WithAuth("http://localhost", verify, "https://idp.test")},
		"a public path":       {plugPublic(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), "/ping")},
		"no explorer, no MCP": {WithoutExplorer(), WithoutMCP()},
	}
	id := "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	for name, opts := range roads {
		t.Run(name, func(t *testing.T) {
			_, ts := postgresApp(t, []Interface{Bare{}}, opts...)
			for _, c := range []struct{ method, path, body string }{
				{"GET", "/bares", ""}, {"POST", "/bares", `{"n":"a"}`}, {"DELETE", "/bares/" + id, ""},
			} {
				code, _, body := hdo(t, c.method, ts.URL+c.path, c.body, "Authorization", "Bearer ann", "If-Match", `"1"`)
				if code != 403 && code != 401 && code != 404 || strings.Contains(body, `"id":"`) {
					t.Errorf("%s %s: %d %s, want a refusal", c.method, c.path, code, body)
				}
			}
		})
	}
}

// TestAResourceWithoutARuleStaysClosedInAnAppWithOne: the runtime rule is unchanged: a resource with no rule answers 403.
func TestAResourceWithoutARuleStaysClosedInAnAppWithOne(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Order{}, Bare{}}, allowTables(Order{})...)
	if code, _, body := hdo(t, "GET", ts.URL+"/bares", ""); code != 403 || !strings.Contains(body, "forbidden") {
		t.Errorf("a resource with no rule: %d %s", code, body)
	}
	if code, _, _ := hdo(t, "GET", ts.URL+"/orders", ""); code != 200 {
		t.Errorf("a resource with a rule: %d", code)
	}
}

// TestTheStartNamesTheClosedResources: an app with a rule on some resources prints one line naming those with none, once; nothing when
// every resource has a rule.
func TestTheStartNamesTheClosedResources(t *testing.T) {
	t.Parallel()
	start := func(opts []Option, schemas ...Interface) string {
		t.Helper()
		var e syncBuffer
		a, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf(), &e, newConfig(append(append([]Option(nil), opts...), pgStore(t, schemas, opts...))))
		if err != nil {
			t.Fatal(err)
		}
		a.Close()
		return e.String()
	}
	if got := start(allowTables(Order{}), Order{}, Bare{}, Bare2{}); strings.Count(got, "z0: closed, no table: bares, bare2s, "+coreClosed+"\n") != 1 || strings.Count(got, "closed") != 1 {
		t.Errorf("some without a rule: %q", got)
	}
	if got := start(allowTables(Order{}, Voucher{}), Order{}, Voucher{}); strings.Count(got, "z0: closed, no table: "+coreClosed+"\n") != 1 || strings.Count(got, "closed") != 1 {
		t.Errorf("every resource has a rule: %q", got)
	}
}

// TestThePolicyPageQuotesTheStartTexts: the texts docs/policy-reference.md shows are the ones the start prints (the resource is the
// page's example), so a change of the text fails here until the page follows.
func TestThePolicyPageQuotesTheStartTexts(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile("docs/policy-reference.md")
	if err != nil {
		t.Fatal(err)
	}
	stderr := func(schemas []Interface, opts ...Option) string {
		t.Helper()
		var e syncBuffer
		a, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf(), &e, newConfig(append(append([]Option(nil), opts...), pgStore(t, schemas, opts...))))
		if err != nil {
			return "z0: " + err.Error()
		}
		a.Close()
		return e.String()
	}
	for _, c := range []struct{ text, plural string }{
		{stderr([]Interface{Bare{}}), "invoices"},
		{stderr([]Interface{Order{}, Bare{}}, allowTables(Order{})...), "customers"},
	} {
		text := strings.TrimSpace(c.text)
		if c.plural != "" {
			text = strings.ReplaceAll(text, "bares", c.plural)
		}
		if !strings.Contains(string(page), text) {
			t.Errorf("docs/policy-reference.md lacks %q", text)
		}
	}
}

// ---- ddl_fixtures ----

// ddlFixtures are the schema files the tests build their databases from: every .sql file under a testdata directory of the repository, of
// any module, that creates one of core's tables, so each holds them as `ddl` prints them (found by a walk: a list by name
// misses some). The goldens are not among them: each is the whole
// output of `ddl` or of `migrate`, held byte for byte by its own test. A file of an older release on purpose (the outbox fixtures of
// internal/postgres) creates no table in `ddl`'s form; the identity example's migrations are no testdata and are held by its own drift test.
func ddlFixtures(t *testing.T) []string {
	t.Helper()
	goldens := map[string]bool{"testdata/order.sql": true, "testdata/entry.sql": true, "testdata/post_topic.sql": true, "testdata/order_app.sql": true,
		"internal/migrate/testdata/edges.sql": true}
	var files []string
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && p != "." && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")):
			return filepath.SkipDir
		case filepath.ToSlash(p) == "testdata/v0.7.0": // what the release v0.7.0 printed and left, to upgrade from: never what ddl prints now
			return filepath.SkipDir
		case d.IsDir() || filepath.Ext(p) != ".sql" || goldens[filepath.ToSlash(p)] || !slices.Contains(strings.Split(filepath.ToSlash(filepath.Dir(p)), "/"), "testdata"):
			return nil
		}
		b, err := os.ReadFile(p)
		if err == nil && strings.Contains(string(b), `CREATE TABLE "z0_`) {
			files = append(files, p)
		}
		return err
	})
	if err != nil || len(files) < 15 { // at least fifteen: six contribs' schema.sql, oidc's, ui's menu, four of apptest, three of the examples
		t.Fatalf("the schema fixtures: %v %v", files, err)
	}
	return files
}

// statements splits a DDL into its statements (a blank line ends one), the comment lines dropped.
func statements(ddl string) []string {
	var out []string
	for _, s := range strings.Split(ddl, "\n\n") {
		var lines []string
		for _, l := range strings.Split(s, "\n") {
			if l = strings.TrimRight(l, " \t"); l != "" && !strings.HasPrefix(l, "--") {
				lines = append(lines, l)
			}
		}
		if len(lines) > 0 {
			out = append(out, strings.Join(lines, "\n"))
		}
	}
	return out
}

var (
	createTable = regexp.MustCompile(`^CREATE TABLE "([a-z0-9_]+)"`)
	// subject is the table a statement is about: the one it creates or alters, or indexes
	subject = regexp.MustCompile(`^(?:CREATE TABLE|ALTER TABLE|CREATE (?:UNIQUE )?INDEX "[^"]+" ON) "([a-z0-9_]+)"`)
)

// names says the statement s is about one of tables: it creates, alters or indexes one, is a view or function that reads one, or a trigger on
// one and its function (the revision of the outbox, model.OutboxRevision).
func names(s string, tables []string) bool {
	if m := subject.FindStringSubmatch(s); m != nil {
		return slices.Contains(tables, m[1])
	}
	return slices.ContainsFunc(tables, func(tb string) bool {
		return strings.Contains(s, "FROM "+tb+";") || strings.Contains(s, "FROM "+tb+" ") || strings.Contains(s, " ON "+tb+" ") || strings.Contains(s, "FUNCTION "+tb+"_")
	})
}

// coreDDL is core's part of every DDL: the statements an app of Order and an app of Claim print alike, and the file tables a File field adds.
func coreDDL(t *testing.T) (core []string, tables []string) {
	t.Helper()
	var outs [2][]string
	for i, s := range []Interface{Order{}, Claim{}} {
		code, out, e := ddlOf([]Interface{s})
		if code != 0 {
			t.Fatalf("ddl: %d %s", code, e)
		}
		outs[i] = statements(out)
	}
	for _, s := range outs[1] {
		if slices.Contains(outs[0], s) || names(s, fileTables) {
			core = append(core, s)
			if m := createTable.FindStringSubmatch(s); m != nil {
				tables = append(tables, m[1])
			}
		}
	}
	if len(tables) < 10 {
		t.Fatalf("core's DDL has %d tables: %v", len(tables), tables)
	}
	return core, tables
}

// fileTables are the tables a File field adds to core's.
var fileTables = []string{"z0_files", "z0_file_chunks"}

// Core's tables in each schema file of the tests are what `ddl` prints now, statement for statement: none is missing, none
// differs, none is left over. go test -run TestTheSchemaFixturesHaveCoresDDL -update rewrites core's part of each file from the DDL.
func TestTheSchemaFixturesHaveCoresDDL(t *testing.T) {
	t.Parallel()
	core, tables := coreDDL(t)
	for _, f := range ddlFixtures(t) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		have := statements(string(b))
		withFiles := slices.ContainsFunc(have, func(s string) bool { return strings.HasPrefix(s, `CREATE TABLE "z0_files"`) })
		var want []string
		for _, s := range core {
			if withFiles || !names(s, fileTables) {
				want = append(want, s)
			}
		}
		if *update {
			var out []string
			done := false
			for _, s := range have {
				if !names(s, tables) {
					out = append(out, s)
				} else if !done {
					out, done = append(out, want...), true
				}
			}
			if !done {
				out = append(out, want...)
			}
			var head []string // the file's own comments, kept
			for _, l := range strings.Split(string(b), "\n") {
				if l != "" && !strings.HasPrefix(l, "--") {
					break
				}
				head = append(head, l)
			}
			if err := os.WriteFile(f, []byte(strings.TrimRight(strings.Join(head, "\n"), "\n")+"\n\n"+strings.Join(out, "\n\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		for _, s := range want {
			if !slices.Contains(have, s) {
				first, _, _ := strings.Cut(s, "\n")
				t.Errorf("%s: core's statement is missing or differs: %s", f, first)
			}
		}
		for _, s := range have {
			if names(s, tables) && !slices.Contains(want, s) {
				first, _, _ := strings.Cut(s, "\n")
				t.Errorf("%s: a statement of core's tables that ddl does not print: %s", f, first)
			}
		}
	}
}

// ---- tables_always ----

// The decision tables are on in every app (no option wires them); the owners come from Z0_OWNER alone; a schema declares the scope
// names no operation of it names (`Scopes() []string`).

// Tidbit declares a scope no operation names; Scrap declares none.
type Tidbit struct{ Schema }

// Fields lists the tidbit.
func (Tidbit) Fields() []Field { return []Field{String("text").MaxLen(50).Optional()} }

// Scopes declares tidbits:write.
func (Tidbit) Scopes() []string { return []string{"tidbits:write"} }

// Scrap is a resource that declares no scope.
type Scrap struct{ Schema }

// Fields lists the scrap.
func (Scrap) Fields() []Field { return []Field{String("text").MaxLen(50).Optional()} }

// badScopes declares the names it is given.
type badScopes struct {
	Schema
	names []string
}

// Fields lists the one field.
func (badScopes) Fields() []Field { return []Field{String("text").MaxLen(50).Optional()} }

// Scopes declares the names.
func (b badScopes) Scopes() []string { return b.names }

// An app given no option has the tables of a decision: z0_flow is registered, the table of the owners exists, and Z0_OWNER=ann declares ann.
func TestEveryAppHasTables(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	a, errs, err := ownerStart(t, u, "ann")
	if err != nil {
		t.Fatalf("an app with no option and Z0_OWNER=ann: %v (exit %d) %s", err, exitCode(err), errs)
	}
	if a.marks["z0_flow"] == nil {
		t.Error("an app given no option registers no z0_flow")
	}
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner WHERE owners = '["ann"]'`); n != 1 {
		t.Errorf("the declaration of ann: %d rows, want 1", n)
	}
	// the table is in the ddl of an app given no option (the database above may hold it from a seed)
	if code, out, e := ddlOf([]Interface{Scrap{}}); code != 0 || !strings.Contains(out, `"z0_owner"`) {
		t.Errorf("ddl of an app with no option: exit %d %q, want z0_owner in the output", code, e)
	}
}

// A `$request.scopes` cell names a scope a schema declares (tidbits:write): the version saves when the schema declares the name, and is the
// 400 unknown_name when none does; a token holding only the declared name is checked; z0.Scopes lists it.
func TestASchemaDeclaresAScope(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Tidbit{}, Scrap{}}
	if got, err := Scopes(schemas); err != nil || !slices.Contains(got, "tidbits:write") || slices.Contains(got, "scraps:write") {
		t.Fatalf("Scopes: %v %v, want tidbits:write listed and no scraps:write", got, err)
	}
	a, ts := postgresAppEnv(t, envOf("Z0_OWNER", tableOwner), schemas, append(allowTables(schemas...), WithAuth(authRes, scopeToken, "https://idp.example.com"))...)
	f := &scoped{ts.URL, a}
	cell := func(name string) string {
		return `[{"key":"w","when":{"field":"$request.scopes","has":"` + name + `"},"then":{"effect":"allow"}},` + allowRow + `]`
	}
	activate(t, a, ownerBearer, Tidbit{}, cell("tidbits:write")) // fails the test unless the version saves and activates
	_, _, b := f.call(tableOwner+"|", "GET", "/decisions?resource=scrap", "")
	var ds struct{ Items []struct{ ID string } }
	if err := json.Unmarshal([]byte(b), &ds); err != nil || len(ds.Items) != 1 {
		t.Fatalf("the decision of scrap: %v %s", err, b)
	}
	table, _ := json.Marshal(tableOf(cell("scraps:write")))
	c, _, b := f.call(tableOwner+"|", "POST", "/decision_versions", `{"decision_id":"`+ds.Items[0].ID+`","table":`+string(table)+`}`)
	if c != 422 || !strings.Contains(b, "unknown_name") || !strings.Contains(b, "scraps:write") || !strings.Contains(b, "is no value of $request.scopes") {
		t.Errorf("a cell naming a scope no schema declares: %d %s, want 422 hook_refused with unknown_name", c, b)
	}
	c, h, b := f.call("n-u|tidbits:write", "GET", "/tidbits", "")
	wantScope(t, "a token with the declared name only is checked", c, h, b, "tidbits:list")
}

// A scope name of a schema that is empty, holds a space, a quote, a backslash, a control or a non-ASCII character (RFC 6749 §3.3: the name
// is written unescaped in a WWW-Authenticate challenge), is longer than 255 bytes, or is one of an IdP's own (openid, profile, email,
// offline_access: a token that holds it would be checked against it and refused everywhere) is refused by the command (exit 2) naming the
// resource; `a:b` and `routes:x` are names.
func TestABadScopeNameIsRefused(t *testing.T) {
	t.Parallel()
	for name, sc := range map[string]string{"a space": "a b", "empty": "", "256 bytes": strings.Repeat("x", 256),
		"a quote": `a"b`, "a backslash": `a\b`, "a control": "a\x01b", "a tab": "a\tb", "a delete": "a\x7fb", "non-ASCII": "tên", "a no-break space": "a b",
		"openid": "openid", "profile": "profile", "email": "email", "offline_access": "offline_access"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var o, e syncBuffer
			code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{badScopes{names: []string{sc}}})
			if code != 2 || !strings.Contains(e.String(), `resource "bad_scopes"`) || !strings.Contains(e.String(), "Scopes()") {
				t.Errorf("Scopes() of %q: exit %d, %q, want exit 2 naming the resource", sc, code, e.String())
			}
		})
	}
	for _, sc := range []string{"a:b", "routes:x", "x" + strings.Repeat("y", 254), "a~b!c"} { // RFC 6749 §3.3: every printable ASCII but space, quote and backslash
		var o, e syncBuffer
		if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{badScopes{names: []string{sc}}}); code != 0 {
			t.Errorf("Scopes() of %q: exit %d, %q, want it kept", sc, code, e.String())
		}
	}
}

// ---- middleware ----

// trail records what the middlewares saw, from the goroutines of a server too.
type trail struct {
	mu  sync.Mutex
	got []string
}

func (tr *trail) add(s string) { tr.mu.Lock(); tr.got = append(tr.got, s); tr.mu.Unlock() }
func (tr *trail) all() string  { tr.mu.Lock(); defer tr.mu.Unlock(); return strings.Join(tr.got, ",") }

// stampUser is an authentication middleware: the user is the header X-User; it records its name, path and whether the deadline is set.
func stampUser(tr *trail, name string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := r.Context().Deadline(); !ok {
				tr.add("no deadline")
			}
			tr.add(name + " " + r.URL.Path)
			if u := r.Header.Get("X-User"); u != "" {
				r = r.WithContext(WithActor(r.Context(), u))
			}
			next.ServeHTTP(w, r)
		})
	}
}

type addUser struct{ user string }

func (a addUser) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-User", a.user)
	return http.DefaultTransport.RoundTrip(r)
}

// mcpSessionAs connects the SDK's client to url, sending X-User: user on every request.
func mcpSessionAs(t *testing.T, url, user string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	tp := &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: addUser{user}}}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, tp, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func newMiddlewareApp(t *testing.T, opts ...Option) *App {
	t.Helper()
	a, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return a
}

func TestWithMiddlewareRunsInsideTheGuardAndTheDeadline(t *testing.T) {
	t.Parallel()
	tr := &trail{}
	a := newMiddlewareApp(t, WithMiddleware(stampUser(tr, "mw")))
	bad := httptest.NewRequest("GET", "http://evil.example/orders", nil)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, bad)
	if w.Code != 403 || tr.all() != "" {
		t.Fatalf("a foreign Host: %d, the middleware saw %q", w.Code, tr.all())
	}
	for _, path := range []string{"/orders", "/healthz", "/openapi.json", "/_explorer"} {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		if w.Code != 200 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	if got, want := tr.all(), "mw /orders,mw /healthz,mw /openapi.json,mw /_explorer"; got != want {
		t.Errorf("the middleware saw %q, want %q", got, want)
	}
}

func TestTwoMiddlewaresTheFirstGivenIsOutermost(t *testing.T) {
	t.Parallel()
	tr := &trail{}
	a := newMiddlewareApp(t, WithMiddleware(stampUser(tr, "outer")), WithMiddleware(stampUser(tr, "inner")))
	a.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://localhost/orders", nil))
	if got, want := tr.all(), "outer /orders,inner /orders"; got != want {
		t.Errorf("order %q, want %q", got, want)
	}
}

func TestWithMiddlewareNilIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), WithMiddleware(nil))...); err == nil || exitCode(err) != 2 {
		t.Errorf("New: %v", err)
	}
	var e strings.Builder
	if code := run(context.Background(), []string{"serve"}, pgEnv(t, []Interface{Order{}}), strings.NewReader(""), io.Discard, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), WithMiddleware(nil))...); code != 2 || !strings.Contains(e.String(), "WithMiddleware") {
		t.Errorf("Run: exit %d %s", code, e.String())
	}
}

func TestTheMiddlewareActorStampsCreatedByOverRestAndMcpOnce(t *testing.T) {
	t.Parallel()
	tr := &trail{}
	a := newMiddlewareApp(t, WithMiddleware(stampUser(tr, "mw")))
	ts := httptest.NewServer(a)
	after(t, ts.Close)

	req, _ := http.NewRequest("POST", ts.URL+"/orders", strings.NewReader(`{"number":"A1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User", "alice")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != 201 || !strings.Contains(string(b), `"created_by":"alice"`) {
		t.Fatalf("rest: %d %s", res.StatusCode, b)
	}

	// The SDK client sends X-User on every request of the session.
	cs := mcpSessionAs(t, ts.URL+"/mcp", "bob")
	before := tr.all()
	text, isErr := tool(t, cs, "run", map[string]any{"href": "/orders", "control": "create", "input": map[string]any{"number": "B1"}})
	if isErr || !strings.Contains(text, `"created_by":"bob"`) {
		t.Fatalf("mcp: %v %s", isErr, text)
	}
	// What the call added is /mcp only: the hop to the API did not run the middleware again.
	if added := strings.TrimPrefix(tr.all(), before); strings.Contains(added, "/orders") || !strings.Contains(added, "mw /mcp") {
		t.Errorf("the middleware saw %q during the call", added)
	}
	if strings.Contains(tr.all(), "no deadline") {
		t.Error("a request reached the middleware without the deadline")
	}
}

func TestTheMcpCommandActsAsZ0Actor(t *testing.T) {
	t.Parallel()
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run","arguments":{"href":"/orders","control":"create","input":{"number":"A1"}}}}` + "\n"
	out, errs, code := mcpCommandRun(t, in, 2, pgEnv(t, []Interface{Order{}}, "Z0_ACTOR", "ann"))
	if code != 0 || !strings.Contains(out, `created_by\":\"ann`) {
		t.Fatalf("exit %d %s: %s", code, errs, out)
	}
	for _, bad := range []string{"a\x00b", "a\xffb"} {
		if _, errs, code := mcpCommandRun(t, "", 0, pgEnv(t, []Interface{Order{}}, "Z0_ACTOR", bad)); code != 2 || !strings.Contains(errs, "Z0_ACTOR") {
			t.Errorf("%q: exit %d %s", bad, code, errs)
		}
	}
}
