// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgxpool"
)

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
