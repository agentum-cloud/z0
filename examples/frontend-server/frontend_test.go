package frontend

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/pgtest"
)

const (
	ann = "ann@example.com"
	// annID is the person the rows of seed.json let make the secret of a client.
	annID    = "00000000-0000-4000-8000-0000000000ad"
	password = "correct horse battery"
	// hash is the argon2id hash of password (the module's parameters), so a person is made without a sign-up.
	hash = "$argon2id$v=19$m=19456,t=2,p=1$lIr7li3o1NSjFaFh/3gIjQ$vd7Og4qayqw+Y4leCBO6lTUnIHkJgPLDr4pEZoXgXxo"
	// packages is where the workspace of contrib/ui has the SDK, its compiler and its types: the tests ask no registry.
	packages = "../../contrib/ui/web"
)

// TestMain prints the DDL of the app when the test binary is run as `ddl`: the database of a test is made from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("FRONTEND_DDL") != "" {
		lazy, err := pgxpool.New(context.Background(), "") // ddl reads the declarations only: the pool never connects
		if err != nil {
			panic(err)
		}
		schemas, opts, _, err := Options(context.Background(), lazy, "http://localhost")
		if err != nil {
			panic(err)
		}
		z0.Run(schemas, opts...) // exits
	}
	os.Exit(pgtest.Run(m))
}

// workspace is a folder with server.ts and the packages it imports. Like the web step of bin/check, a test that needs them is skipped where nobody
// ran pnpm install in contrib/ui/web, unless Z0_WEB=1 (CI sets it).
func workspace(t *testing.T) string {
	t.Helper()
	missing := t.Skipf
	if os.Getenv("Z0_WEB") == "1" {
		missing = t.Fatalf
	}
	if _, err := exec.LookPath("node"); err != nil {
		missing("no node: %v", err)
	}
	dir := t.TempDir()
	for link, target := range map[string]string{
		"node_modules/openapi-fetch":      packages + "/packages/sdk/node_modules/openapi-fetch",
		"node_modules/@types/node":        packages + "/node_modules/@types/node",
		"node_modules/typescript":         packages + "/node_modules/typescript",
		"node_modules/openapi-typescript": packages + "/packages/sdk/node_modules/openapi-typescript",
	} {
		target, err := filepath.Abs(target)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(target); err != nil {
			missing("run pnpm install --frozen-lockfile in contrib/ui/web: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(link)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"server.ts", "package.json", "tsconfig.json"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// the SDK as npm has it: the JavaScript its build makes
	sdk := filepath.Join(dir, "node_modules/@agentum-cloud/z0-sdk")
	if out, err := node(t, packages+"/packages/sdk", "../../node_modules/typescript/bin/tsc", "-p", "tsconfig.build.json", "--outDir", sdk+"/lib"); err != nil {
		t.Fatalf("build the SDK: %v\n%s", err, out)
	}
	if err := os.WriteFile(sdk+"/package.json", []byte(`{"name":"@agentum-cloud/z0-sdk","type":"module","exports":"./lib/index.js"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// node runs a script in dir and gives what it wrote.
func node(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "node", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// rig is the app and the front end's server, each on a port of this machine.
type rig struct {
	t        *testing.T
	pool     *pgxpool.Pool
	id       *identity.Identity
	app      *z0.App
	api, web string // their addresses
	dir      string
}

// start runs the app on a database of its own, as docs/frontend.md says to set it up: the client is a record of the seed, and a person makes its
// secret through the API. Then it runs server.ts with that secret.
func start(t *testing.T, more ...identity.Option) *rig {
	t.Helper()
	dir := workspace(t)
	ddl := exec.Command(os.Args[0], "ddl")
	ddl.Env = append(os.Environ(), "FRONTEND_DDL=1")
	tables, err := ddl.Output()
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, string(tables)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	listener, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	free, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = free.Close() // server.ts listens there in a moment
	port := func(l net.Listener) string { return fmt.Sprint(l.Addr().(*net.TCPAddr).Port) }
	r := &rig{t: t, pool: pool, api: "http://localhost:" + port(listener), web: "http://localhost:" + port(free), dir: dir}

	rows, err := os.ReadFile("../../contrib/identity/testdata/tables.json")
	if err != nil {
		t.Fatal(err)
	}
	var others []map[string]any // the tables of the module's resources but the two that seed.json has
	if err := json.Unmarshal(rows, &others); err != nil {
		t.Fatal(err)
	}
	others = slices.DeleteFunc(others, func(e map[string]any) bool { return e["name"] == "oauth_client" || e["name"] == "oauth_client_secret" })
	if rows, err = json.Marshal(others); err != nil {
		t.Fatal(err)
	}
	var kek [32]byte
	_, _ = rand.Read(kek[:])
	schemas, opts, id, err := Options(t.Context(), pool, r.api, more...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(id.Close)
	app, err := z0.New(schemas, append(opts, z0.WithSeed(rows), z0.WithSeed(bytes.ReplaceAll(Seed, []byte("http://localhost:3000"), []byte(r.web))), z0.WithKeyEncryptionKey(kek[:]))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	r.id, r.app = id, app
	server := &http.Server{Handler: app, ReadHeaderTimeout: time.Minute}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	user, err := id.CreateUser(app.Context(t.Context()), ann, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{`UPDATE users SET id = '` + annID + `' WHERE id = '` + user.ID + `'`, `INSERT INTO password (user_id, hash, changed_at) VALUES ('` + annID + `', '` + hash + `', now())`} {
		if _, err := pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	r.serve("CLIENT_SECRET=" + r.secret())
	return r
}

// login is a sign-in of ann at the API itself.
func (r *rig) login() (token string) {
	r.t.Helper()
	return r.json("", "POST", "/auth/login", `{"email":"`+ann+`","password":"`+password+`"}`, 200)["access_token"].(string)
}

// secret makes the secret of the client `web`, as a person whose row allows it does, once.
func (r *rig) secret() string {
	r.t.Helper()
	var row string
	if err := r.pool.QueryRow(r.t.Context(), `SELECT id::text FROM oauth_clients WHERE client_id = 'web'`).Scan(&row); err != nil {
		r.t.Fatal(err)
	}
	return r.json(r.login(), "POST", "/oauth_client_secrets", `{"oauth_client_id":"`+row+`"}`, 201)["secret"].(string)
}

// json is a call of the API with a token ("" for none), and the object it answers.
func (r *rig) json(token, method, path, body string, want int) (out map[string]any) {
	r.t.Helper()
	req, err := http.NewRequestWithContext(r.t.Context(), method, r.api+path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(raw, &out); err != nil || resp.StatusCode != want {
		r.t.Fatalf("%s %s: %d %s, want %d", method, path, resp.StatusCode, raw, want)
	}
	return out
}

// serve runs server.ts until the test ends, and waits for it to listen.
func (r *rig) serve(env ...string) {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "node", "server.ts")
	cmd.Dir = r.dir
	u, _ := url.Parse(r.web)
	cmd.Env = append(os.Environ(), append(env, "API_URL="+r.api, "FRONTEND_URL="+r.web, "PORT="+u.Port(), "CLIENT_ID=web")...)
	log := &output{ready: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = log, log
	cmd.WaitDelay = 5 * time.Second // a `node` that is a script leaves its child with the pipe
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { defer close(ended); _ = cmd.Wait() }()
	r.t.Cleanup(func() {
		<-ended // the context of the test is over, which stops the server
		if r.t.Failed() {
			r.t.Logf("server.ts said:\n%s", log.text.String())
		}
		if strings.Contains(log.text.String(), "z0at_") || strings.Contains(log.text.String(), "z0rt_") {
			r.t.Errorf("server.ts wrote a token to its log")
		}
	})
	select {
	case <-log.ready:
	case <-ended:
		r.t.Fatal("server.ts ended before it listened")
	case <-time.After(pgtest.Patience):
		r.t.Fatal("server.ts does not listen")
	}
}

// output is what server.ts writes; ready is closed when it says that it listens. One goroutine of exec writes it, and it is read when that has ended.
type output struct {
	text  bytes.Buffer
	ready chan struct{}
	said  bool
}

func (o *output) Write(p []byte) (int, error) {
	n, err := o.text.Write(p)
	if !o.said && strings.Contains(o.text.String(), "the front end listens") {
		o.said = true
		close(o.ready)
	}
	return n, err
}

// answer is what a browser got, and from where.
type answer struct {
	url    *url.URL
	status int
	header http.Header
	body   string
}

// browser keeps cookies by name alone, as one does for two ports of localhost. No cookie of the front end or the app is sent elsewhere: there
// are the two.
type browser struct {
	r       *rig
	mu      sync.Mutex
	cookies map[string]string
}

func (r *rig) browser() *browser { return &browser{r: r, cookies: map[string]string{}} }

func (b *browser) cookie(name string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cookies[name]
}

// do is one request; a redirect is an answer. What the front end's server answers never holds a token and is never stored.
func (b *browser) do(method, target string, form url.Values) answer {
	t := b.r.t
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, target, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	b.mu.Lock()
	for name, value := range b.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	b.mu.Unlock()
	resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range resp.Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
		site := map[string]http.SameSite{"__Host-login": http.SameSiteLaxMode, "__Host-session": http.SameSiteStrictMode}[c.Name]
		if strings.HasPrefix(target, b.r.web) && (site == 0 || c.SameSite != site || !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "") {
			t.Errorf("the front end sets the cookie %q", c)
		}
	}
	if strings.HasPrefix(target, b.r.web) {
		if seen := fmt.Sprint(resp.Header, string(body)); strings.Contains(seen, "z0at_") || strings.Contains(seen, "z0rt_") {
			t.Errorf("%s %s shows the browser a token", method, target)
		}
		if resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("%s %s: headers %v", method, target, resp.Header)
		}
	}
	return answer{req.URL, resp.StatusCode, resp.Header, string(body)}
}

// follow is do, and then each redirect as a GET, until a page.
func (b *browser) follow(method, target string, form url.Values) answer {
	b.r.t.Helper()
	a := b.do(method, target, form)
	for range 10 {
		if a.status != http.StatusSeeOther && a.status != http.StatusFound {
			return a
		}
		next, err := a.url.Parse(a.header.Get("Location"))
		if err != nil {
			b.r.t.Fatal(err)
		}
		a = b.do("GET", next.String(), nil)
	}
	b.r.t.Fatalf("%s %s goes round for ever", method, target)
	return a
}

// signIn begins at the front end, gives the password at the app's login page and stops at the redirect back: the address of the callback.
func (b *browser) signIn() (callback string) {
	b.r.t.Helper()
	page := b.follow("GET", b.r.web+"/login", nil)
	if page.url.Path != "/login" || !strings.HasPrefix(page.url.String(), b.r.api) {
		b.r.t.Fatalf("the sign-in begins at %s: %d %s", page.url, page.status, page.body)
	}
	a := b.do("POST", b.r.api+"/login", url.Values{"request": {page.url.Query().Get("request")}, "csrf": {b.cookie("__Host-z0_csrf")}, "username": {ann}, "password": {password}})
	for range 10 {
		next, err := a.url.Parse(a.header.Get("Location"))
		if err != nil || a.header.Get("Location") == "" {
			b.r.t.Fatalf("the login ends at %s: %d %s %v", a.url, a.status, a.body, err)
		}
		if strings.HasPrefix(next.String(), b.r.web) {
			return next.String()
		}
		a = b.do("GET", next.String(), nil)
	}
	b.r.t.Fatal("the login does not come back")
	return ""
}

// enter opens the callback, which answers a page that opens the next one (a Strict cookie is not sent after a redirect from another site), and
// gives the next one.
func (b *browser) enter(callback string) answer {
	b.r.t.Helper()
	if a := b.do("GET", callback, nil); a.status != 200 || !strings.Contains(a.body, `<meta http-equiv="refresh" content="0;url=/">`) {
		b.r.t.Fatalf("the callback: %d %s", a.status, a.body)
	}
	return b.do("GET", b.r.web+"/", nil)
}

var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// csrf is the token in the forms of a page.
func csrf(t *testing.T, page answer) string {
	t.Helper()
	m := csrfField.FindStringSubmatch(page.body)
	if m == nil {
		t.Fatalf("no form at %s: %d %s", page.url, page.status, page.body)
	}
	return m[1]
}

func (r *rig) count(sql string) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.t.Context(), sql).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

const liveTokens = `SELECT count(*) FROM token WHERE client_id = 'web' AND deleted_at IS NULL AND kind IN ('access', 'refresh')`

// TestAPersonSignsInWritesReadsAndSignsOut is the whole life of a session of the front end: the code with PKCE and no consent page, a write and a
// read by the API as the person, the forms that another site sends and the callbacks that are not this browser's, and the sign-out, here and at the app.
func TestAPersonSignsInWritesReadsAndSignsOut(t *testing.T) {
	t.Parallel()
	r := start(t)
	b := r.browser()
	if home := b.do("GET", r.web+"/", nil); home.status != 200 || !strings.Contains(home.body, `href="/login"`) || strings.Contains(home.body, "<form") {
		t.Fatalf("with no session: %d %s", home.status, home.body)
	}

	// the request for the code
	begun := b.do("GET", r.web+"/login", nil)
	ask, err := url.Parse(begun.header.Get("Location"))
	if err != nil || begun.status != 303 || !strings.HasPrefix(ask.String(), r.api+"/authorize?") {
		t.Fatalf("/login: %d %v", begun.status, begun.header)
	}
	if q := ask.Query(); q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || len(q.Get("state")) != 43 || strings.Contains(ask.String(), strings.Split(b.cookie("__Host-login"), ".")[1]) {
		t.Errorf("the request for the code: %s", ask)
	}

	// a callback that is not the answer to this browser's sign-in spends no code
	good := b.signIn()
	bad := func(what string, b *browser, change func(url.Values)) {
		t.Helper()
		u, _ := url.Parse(good)
		q := u.Query()
		change(q)
		u.RawQuery = q.Encode()
		one := r.browser() // as b is now: a refused answer ends the state, which is for one answer
		maps.Copy(one.cookies, b.cookies)
		if a := one.do("GET", u.String(), nil); a.status != 400 || one.cookie("__Host-session") != "" || one.cookie("__Host-login") != "" {
			t.Errorf("a callback with %s: %d %s", what, a.status, a.body)
		}
	}
	bad("the state of another sign-in", b, func(q url.Values) { q.Set("state", strings.Repeat("a", 43)) })
	bad("no state", b, func(q url.Values) { q.Del("state") })
	bad("another issuer", b, func(q url.Values) { q.Set("iss", "https://evil.example") })
	bad("no code", b, func(q url.Values) { q.Del("code"); q.Set("error", "access_denied") })
	bad("the cookie of no sign-in", r.browser(), func(url.Values) {})

	home := b.enter(good)
	for name, want := range map[string]string{
		"Content-Security-Policy": "default-src 'none'; form-action 'self' " + r.api + "; base-uri 'none'; frame-ancestors 'none'",
		"Referrer-Policy":         "no-referrer", "X-Content-Type-Options": "nosniff", "Cache-Control": "no-store",
	} {
		if got := home.header.Get(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if home.status != 200 || b.cookie("__Host-login") != "" {
		t.Fatalf("signed in: %d %s", home.status, home.body)
	}
	bad("a code that was used", b.r.browser(), func(url.Values) {})

	// a write, with the token of the form and without
	const text = `<b>milk</b> & "bread"`
	for what, form := range map[string]url.Values{"no token": {"text": {"x"}}, "a wrong token": {"text": {"x"}, "csrf": {strings.Repeat("a", 43)}}, "too large a body": {"text": {strings.Repeat("x", 20_000)}, "csrf": {csrf(t, home)}}} {
		if a := b.do("POST", r.web+"/notes", form); a.status != 403 {
			t.Errorf("a note with %s: %d %s", what, a.status, a.body)
		}
	}
	if n := r.count(`SELECT count(*) FROM notes`); n != 0 {
		t.Errorf("%d notes written by forms that were refused", n)
	}
	home = b.follow("POST", r.web+"/notes", url.Values{"text": {text}, "csrf": {csrf(t, home)}})
	if home.status != 200 || !strings.Contains(home.body, "<li>&#60;b&#62;milk&#60;/b&#62; &#38; &#34;bread&#34;</li>") {
		t.Errorf("after the write: %d %s", home.status, home.body)
	}
	if n := r.count(`SELECT count(*) FROM notes WHERE created_by = '` + annID + `' AND created_kind = 'person' AND created_via = 'web' AND text = '<b>milk</b> & "bread"'`); n != 1 {
		t.Errorf("%d notes of ann through the client, want 1", n)
	}
	if a := b.do("POST", r.web+"/notes", url.Values{"text": {strings.Repeat("x", 1001)}, "csrf": {csrf(t, home)}}); a.status != 400 || !strings.Contains(a.body, "Back") {
		t.Errorf("a note the API refuses: %d %s", a.status, a.body)
	}

	// a link from another site comes without the Strict cookie, and one click on "Sign in" is of this site again: no second session begins
	if a := b.do("GET", r.web+"/login", nil); a.status != 303 || a.header.Get("Location") != "/" || a.header.Get("Set-Cookie") != "" {
		t.Errorf("/login with a live session: %d %v", a.status, a.header)
	}

	// the sign-out
	if a := b.do("POST", r.web+"/logout", url.Values{}); a.status != 403 || r.count(liveTokens) == 0 {
		t.Errorf("a sign-out from another site: %d", a.status)
	}
	stolen := r.browser()
	stolen.cookies["__Host-session"] = b.cookie("__Host-session")
	out := b.follow("POST", r.web+"/logout", url.Values{"csrf": {csrf(t, home)}})
	if out.status != 200 || out.url.String() != r.web+"/" || !strings.Contains(out.body, `href="/login"`) || b.cookie("__Host-session") != "" {
		t.Errorf("the sign-out ends at %s: %d %s", out.url, out.status, out.body)
	}
	if a := stolen.do("GET", r.web+"/", nil); !strings.Contains(a.body, `href="/login"`) {
		t.Errorf("the cookie of before still opens the notes: %s", a.body)
	}
	if n := r.count(liveTokens); n != 0 {
		t.Errorf("%d tokens of the client live after the sign-out", n)
	}
	if again := b.follow("GET", r.web+"/login", nil); again.url.Path != "/login" { // the session at the app is over too: it asks for the password
		t.Errorf("after the sign-out the app sends the person on to %s", again.url)
	}
}

// TestTheServerRefreshesOnceForManyRequests: an access token that has ended is refreshed, one refresh for the requests that come together (a second
// use of the same refresh token would be refused, and end the session). A consent that is withdrawn ends the session, with a page and no loop.
func TestTheServerRefreshesOnceForManyRequests(t *testing.T) {
	t.Parallel()
	r := start(t, identity.WithAccessTTL(time.Second)) // shorter than the margin of server.ts: every page is due a refresh
	b := r.browser()
	b.enter(b.signIn())
	for range 3 {
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if a := b.do("GET", r.web+"/", nil); a.status != 200 || !strings.Contains(a.body, "Sign out") {
					t.Errorf("one of eight pages: %d %s", a.status, a.body)
				}
			})
		}
		wg.Wait()
	}
	if n := r.count(`SELECT count(*) FROM token WHERE client_id = 'web' AND kind = 'refresh'`); n < 4 {
		t.Errorf("%d refresh tokens, want the first and at least one for each round", n)
	}
	if _, err := r.id.RevokeGrant(r.app.Context(t.Context()), annID, "web"); err != nil {
		t.Fatal(err)
	}
	if a := b.follow("GET", r.web+"/", nil); a.status != 200 || !strings.Contains(a.body, `href="/login"`) {
		t.Errorf("after the consent is withdrawn: %d %s", a.status, a.body)
	}
}

// TestTheServerIsTypedByTheDocumentOfTheApp: server.ts compiles with the types made from the app's own OpenAPI document, a new optional field changes
// nothing, and a new required one stops the compiler at the line that writes a note (docs/frontend.md, "Types").
func TestTheServerIsTypedByTheDocumentOfTheApp(t *testing.T) {
	t.Parallel()
	r := start(t)
	doc := r.json(r.login(), "GET", "/openapi.json", "", 200)
	compile := func() (string, error) {
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.dir, "openapi.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"node_modules/openapi-typescript/bin/cli.js", "openapi.json", "-o", "api.d.ts", "--default-non-nullable", "false"}, // the script `types` of package.json
			{"node_modules/typescript/bin/tsc"},
		} {
			if out, err := node(t, r.dir, args...); err != nil {
				return out, err
			}
		}
		return "", nil
	}
	if out, err := compile(); err != nil {
		t.Fatalf("server.ts does not compile: %v\n%s", err, out)
	}
	create := doc["components"].(map[string]any)["schemas"].(map[string]any)["note_create"].(map[string]any)
	create["properties"].(map[string]any)["title"] = map[string]any{"type": "string"}
	if out, err := compile(); err != nil {
		t.Errorf("a new optional field: %v\n%s", err, out)
	}
	create["required"] = append(create["required"].([]any), "title")
	if out, err := compile(); err == nil || !strings.Contains(out, "server.ts") || !strings.Contains(out, "'title' is missing") {
		t.Errorf("a new required field: %v\n%s", err, out)
	}
}
