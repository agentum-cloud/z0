//go:build e2e

// The end-to-end run of the example: it builds the app, starts it on a database of its own and reads its mail from a real inbox, then walks
// every flow of contrib/identity with HTTP and MCP. Run it with: go test -tags e2e -count=1 -v . (bin/check does; the test fails when no PostgreSQL answers)
// Z0_TEST_PG is a PostgreSQL where the test may make and drop a database (default postgres://z0:z0@127.0.0.1:5464/postgres). The app sends its mail to a Mailpit
// (Z0_TEST_SMTP, default 127.0.0.1:1025; its API Z0_TEST_MAILPIT, default http://127.0.0.1:8025; `docker compose -p z0-identity-example up -d mailpit`):
// the tests are skipped when none answers, and fail when Z0_REQUIRE_MAIL is set (bin/check sets it).
package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
)

// inbox reads the mail of a Mailpit (its API at api) that one app sent: a Mailpit is shared and keeps its mail until it stops, so each app of the tests has a
// sender of its own.
type inbox struct {
	api, from string
	seen      map[string]bool
}

// newInbox finds the Mailpit; server is its SMTP address.
func newInbox(t *testing.T) (in *inbox, server string) {
	t.Helper()
	in = &inbox{api: cmp.Or(os.Getenv("Z0_TEST_MAILPIT"), "http://127.0.0.1:8025"), from: fmt.Sprintf("%s%d@example.test", strings.ToLower(t.Name()), time.Now().UnixNano()), seen: map[string]bool{}}
	res, err := http.Get(in.api + "/api/v1/info")
	if err != nil {
		if os.Getenv("Z0_REQUIRE_MAIL") != "" {
			t.Fatalf("no Mailpit at %s: %v", in.api, err)
		}
		t.Skipf("no Mailpit at %s: %v", in.api, err)
	}
	_ = res.Body.Close()
	return in, cmp.Or(os.Getenv("Z0_TEST_SMTP"), "127.0.0.1:1025")
}

func (in *inbox) get(t *testing.T, path string, v any) {
	t.Helper()
	res, err := http.Get(in.api + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if err := json.NewDecoder(res.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

// take waits up to pgtest.Patience for a mail to the address with the subject that no step has read yet, and returns its text.
func (in *inbox) take(t *testing.T, to, subject string) string {
	t.Helper()
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		var list struct {
			Messages []struct{ ID, Subject string }
		}
		in.get(t, "/api/v1/search?query="+url.QueryEscape("from:"+in.from+" to:"+to), &list)
		for _, m := range list.Messages {
			if m.Subject != subject || in.seen[m.ID] {
				continue
			}
			in.seen[m.ID] = true
			var msg struct{ Text string }
			in.get(t, "/api/v1/message/"+m.ID, &msg)
			return msg.Text
		}
	}
	t.Fatalf("FAIL  no mail %q to %s in Mailpit", subject, to)
	return ""
}

// code is the one 8-digit run of the text of the next mail with the subject.
func (in *inbox) code(t *testing.T, to, subject string) string {
	t.Helper()
	return codeIn(t, in.take(t, to, subject))
}

func codeIn(t *testing.T, text string) string {
	t.Helper()
	found := regexp.MustCompile(`\b\d{8}\b`).FindAllString(text, -1)
	if len(found) != 1 {
		t.Fatalf("%d codes in the mail:\n%s", len(found), text)
	}
	return found[0]
}

type bearer struct{ tok string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

// logbuf is what the app wrote to its stderr and stdout, safe to read while it is still writing.
type logbuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logbuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logbuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// startApp makes a database of its own, applies the migrations, builds the app and starts it, and has its owner open it; it returns the app's address, the client
// that people sign up through, the inbox of its mail, what it logged and the database. Everything is undone when t ends.
func startApp(t *testing.T) (base, client string, mail *inbox, logs *logbuf, db *pgx.Conn) {
	t.Helper()
	mail, server := newInbox(t)
	ctx := context.Background()
	dbURL := pgtest.Scratch(t, "")
	var err error

	// the migrations as the README applies them: every file of z0/migrations, in the order of their names
	db, err = pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(ctx) })
	files, _ := filepath.Glob("z0/migrations/*.sql")
	for _, f := range files {
		sql, _ := os.ReadFile(f)
		if _, err := db.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}

	// the app, built and started as a user would
	dir := t.TempDir()
	bin := filepath.Join(dir, "app")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	base = "http://" + addr
	app := exec.Command(bin)
	app.Env = append(os.Environ(), "DATABASE_URL="+dbURL, "Z0_LISTEN="+addr, "Z0_RESOURCE="+base, "APP_KEK="+strings.Repeat("5a", 32),
		"SMTP_URL=smtp://"+server+"?tls=off", "MAIL_FROM=Notes <"+mail.from+">")
	logs = &logbuf{}
	app.Stdout, app.Stderr = logs, logs
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Process.Kill(); _ = app.Wait() })
	for end := time.Now().Add(pgtest.Patience); ; time.Sleep(100 * time.Millisecond) {
		if res, err := http.Get(base + "/healthz"); err == nil {
			_ = res.Body.Close()
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the app did not start:\n%s", logs.String())
		}
	}
	return base, ownerOpens(t, base, mail), mail, logs, db
}

// ownerOpens is what the README has the owner do in a new app: choose a password by a code of the inbox, say who may use the notes, and make the client that anybody
// may sign up through, whose client_id it returns.
func ownerOpens(t *testing.T, base string, mail *inbox) string {
	t.Helper()
	post := func(token, path, body string, want int) map[string]any {
		t.Helper()
		r, _ := http.NewRequest("POST", base+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		var out map[string]any
		if err := json.Unmarshal(b, &out); err != nil || res.StatusCode != want {
			t.Fatalf("the owner sends %s: %d %s, want %d", path, res.StatusCode, b, want)
		}
		return out
	}
	asked := post("", "/auth/otp", `{"email":"`+ownerMail+`","purpose":"reset"}`, 202)
	proof, _ := json.Marshal(map[string]any{"challenge": asked["challenge"], "email": ownerMail, "purpose": "reset", "code": mail.code(t, ownerMail, "Reset your password"), "password": userSecret})
	token, _ := post("", "/auth/otp/verify", string(proof), 200)["access_token"].(string)
	to, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	app := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(to) }}
	if err := ownertest.PutInForce(app, ownertest.Bearer(token), rules); err != nil {
		t.Fatal(err)
	}
	client, _ := post(token, "/oauth_clients", `{"name":"Notes","redirect_uris":["http://localhost:3000/callback"],"allowed_scopes":"openid","signup_mode":"open"}`, 201)["client_id"].(string)
	return client
}

func TestE2E(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base, client, mail, _, db := startApp(t)

	do := func(method, path, token, ctype, body string) (int, string, http.Header) {
		t.Helper()
		// SHIM: the steps below were written for POST /auth/password and /auth/email, the routes before they became the overrides POST
		// /users/{id}/change_password and request_email_change. The old path is mapped to the new one, the id read from the token's own row (a key and
		// an unknown token have none: the nil uuid, which the route answers 403 or 404 as the step wants).
		if action, ok := strings.CutPrefix(path, "/auth/"); ok && method == "POST" && (action == "password" || action == "email") {
			sum := sha256.Sum256([]byte(token))
			var id string
			if err := db.QueryRow(ctx, `SELECT coalesce((SELECT actor_id::text FROM token WHERE digest = $1), '00000000-0000-0000-0000-000000000000')`, hex.EncodeToString(sum[:])).Scan(&id); err != nil {
				t.Fatal(err)
			}
			path = "/users/" + id + "/" + map[string]string{"password": "change_password", "email": "request_email_change"}[action]
		}
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		if ctype == "" {
			ctype = "application/json"
		}
		req.Header.Set("Content-Type", ctype)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b), res.Header
	}
	str := func(body, key string) string {
		var m map[string]any
		_ = json.Unmarshal([]byte(body), &m)
		s, _ := m[key].(string)
		return s
	}
	// is: one numbered check that prints PASS, or stops the run with FAIL and what the server said
	n := 0
	is := func(label string, got, want int, body string) {
		t.Helper()
		n++
		if got != want {
			t.Fatalf("FAIL  %02d %s: status %d, want %d: %s", n, label, got, want, body)
		}
		fmt.Printf("PASS  %02d %s (%d)\n", n, label, got)
	}
	has := func(label, body, want string) {
		t.Helper()
		n++
		if !strings.Contains(body, want) {
			t.Fatalf("FAIL  %02d %s: %q lacks %q", n, label, body, want)
		}
		fmt.Printf("PASS  %02d %s\n", n, label)
	}
	form := func(kv ...string) string {
		v := url.Values{}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v.Encode()
	}
	const email, pw1, pw2, pw3, pw4 = "ann@example.com", "correct horse battery", "second password 22", "third password 333", "fourth password 4444"
	login := func(label, password string, want int) (access, refresh string) {
		t.Helper()
		c, b, _ := do("POST", "/auth/login", "", "", fmt.Sprintf(`{"email":%q,"password":%q}`, email, password))
		is(label, c, want, b)
		return str(b, "access_token"), str(b, "refresh_token")
	}

	// sign up, the code by mail, the proof of the address, which is also a login
	c, b, _ := do("POST", "/auth/signup", "", "", fmt.Sprintf(`{"client_id":%q,"email":%q,"password":%q}`, client, email, pw1))
	is("signup answers 202 and a challenge", c, 202, b)
	has("signup has a challenge", b, `"challenge"`)
	challenge := str(b, "challenge")
	login("login before the address is proved: invalid_credentials", pw1, 401)
	c, b, _ = do("POST", "/auth/otp/verify", "", "", fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"verify","code":"00000000"}`, challenge, email))
	is("a wrong code is invalid_code", c, 401, b)
	has("invalid_code", b, "invalid_code")
	code := mail.code(t, email, "Verify your email address")
	c, b, _ = do("POST", "/auth/otp/verify", "", "", fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"verify","code":%q}`, challenge, email, code))
	is("the right code verifies the address and logs in", c, 200, b)
	acc, ref := login("login with the password", pw1, 200)
	has("the token is a z0at_ token", acc, "z0at_")

	// a protected resource
	c, b, _ = do("GET", "/notes", "", "", "")
	is("no token: 401", c, 401, b)
	c, b, _ = do("POST", "/notes", acc, "", `{"text":"buy milk"}`)
	is("a note is created with the token of the login", c, 201, b)
	me, noteID := str(b, "created_by"), str(b, "id")
	c, b, _ = do("GET", "/notes", acc, "", "")
	is("the list shows it", c, 200, b)
	has("the note is in the list", b, "buy milk")
	c, b, _ = do("GET", "/users/"+me, acc, "", "")
	is("a user reads their own record", c, 200, b)
	has("the record has the email", b, email)
	c, b, _ = do("GET", "/users", acc, "", "")
	is("nobody lists users", c, 403, b)
	// a second user sees none of it
	c, b, _ = do("POST", "/auth/signup", "", "", `{"client_id":"`+client+`","email":"bob@example.com","password":"bob has a long password"}`)
	is("a second user signs up", c, 202, b)
	c, b, _ = do("POST", "/auth/otp/verify", "", "", fmt.Sprintf(`{"challenge":%q,"email":"bob@example.com","purpose":"verify","code":%q}`, str(b, "challenge"), mail.code(t, "bob@example.com", "Verify your email address")))
	is("and proves the address", c, 200, b)
	bob := str(b, "access_token")
	c, b, _ = do("GET", "/notes", bob, "", "")
	is("the second user lists notes", c, 200, b)
	if strings.Contains(b, "buy milk") {
		t.Fatalf("FAIL  the second user sees a note of the first: %s", b)
	}
	c, b, _ = do("GET", "/notes/"+noteID, bob, "", "")
	is("the second user cannot get the note of the first", c, 404, b)
	c, b, _ = do("GET", "/users/"+me, bob, "", "")
	is("nor the record of the first user", c, 404, b)

	// a key for a script and for an agent: notes:read and notes:list (one scope for each operation), the API and /mcp
	c, b, _ = do("POST", "/api_keys", acc, "", fmt.Sprintf(`{"name":"agent","kind":"agent","scopes":"notes:read notes:list","audience":"%s %s/mcp"}`, base, base))
	is("POST /keys with the fresh login: 201", c, 201, b)
	key := str(b, "digest") // core answers the key once, in the member digest
	has("the key is a z0k_ key", key, "z0k_")
	c, b, _ = do("GET", "/notes", key, "", "")
	is("the key reads the notes", c, 200, b)
	c, b, _ = do("POST", "/notes", key, "", `{"text":"nope"}`)
	is("the key has no notes:create: 403", c, 403, b)
	c, b, _ = do("POST", "/api_keys", key, "", fmt.Sprintf(`{"name":"k2","kind":"agent","scopes":"notes:read","audience":%q}`, base))
	is("a key without api_keys:create cannot make a key: 403", c, 403, b)
	c, b, _ = do("POST", "/api_keys", acc, "", fmt.Sprintf(`{"name":"keymaker","kind":"agent","scopes":"api_keys:create api_keys:activate","audience":%q}`, base))
	is("a key that holds api_keys:create is made", c, 201, b)
	c, b, _ = do("POST", "/api_keys", str(b, "digest"), "", fmt.Sprintf(`{"name":"k3","kind":"agent","scopes":"api_keys:create","audience":%q}`, base))
	is("a key with api_keys:create still cannot make a key: 403 forbidden (a key is not a login)", c, 403, b)
	has("the row login-required refused it", b, `"login-required"`)
	c, b, _ = do("POST", "/auth/password", key, "", fmt.Sprintf(`{"new":%q}`, "never used password"))
	is("a key cannot change a password: 403", c, 403, b)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "0"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: base + "/mcp", HTTPClient: &http.Client{Transport: bearer{key}}}, nil)
	if err != nil {
		t.Fatalf("FAIL  MCP initialize with the key: %v", err)
	}
	n++
	fmt.Printf("PASS  %02d MCP initialize with the key\n", n)
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) == 0 {
		t.Fatalf("FAIL  MCP tools/list: %v", err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	has("MCP lists the tool open", strings.Join(names, " "), "open")
	has("MCP lists the tool run", " "+strings.Join(names, " ")+" ", " run ")
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "open", Arguments: map[string]any{"href": "/notes"}})
	if err != nil {
		t.Fatalf("FAIL  MCP open /notes: %v", err)
	}
	has("MCP open /notes shows the note", res.Content[0].(*mcp.TextContent).Text, "buy milk")
	_ = cs.Close()
	c, b, _ = do("POST", "/mcp", "", "", `{}`)
	is("/mcp with no token: 401", c, 401, b)
	c, b, _ = do("POST", "/api_keys", acc, "", fmt.Sprintf(`{"name":"api only","kind":"agent","scopes":"notes:read","audience":%q}`, base))
	is("a key for the API only", c, 201, b)
	c, b, _ = do("POST", "/mcp", str(b, "digest"), "", `{}`)
	is("a key whose audience lacks /mcp is refused there", c, 401, b)
	// the key-limit row of the seed: 100 live keys for one holder (three above are live); the 101st is refused
	for i := 4; i <= 100; i++ {
		c, b, _ = do("POST", "/api_keys", acc, "", fmt.Sprintf(`{"name":"k%d","kind":"agent","scopes":"notes:read","audience":%q}`, i, base))
		if c != 201 {
			t.Fatalf("FAIL  key %d is under the limit: status %d: %s", i, c, b)
		}
	}
	c, b, _ = do("POST", "/api_keys", acc, "", fmt.Sprintf(`{"name":"k101","kind":"agent","scopes":"notes:read","audience":%q}`, base))
	is("the 101st live key is refused by the key-limit row: 403", c, 403, b)

	// refresh rotation, revoke
	c, b, _ = do("POST", "/token", "", "application/x-www-form-urlencoded", form("grant_type", "refresh_token", "refresh_token", ref))
	is("refresh: a new pair", c, 200, b)
	acc2, ref2 := str(b, "access_token"), str(b, "refresh_token")
	c, b, _ = do("POST", "/token", "", "application/x-www-form-urlencoded", form("grant_type", "refresh_token", "refresh_token", ref))
	is("the used refresh token is refused", c, 400, b)
	has("invalid_grant", b, "invalid_grant")
	c, b, _ = do("POST", "/revoke", "", "application/x-www-form-urlencoded", form("token", ref2))
	is("revoke", c, 200, b)
	c, b, hdr := do("GET", "/notes", acc2, "", "")
	is("the revoked family's access token is dead", c, 401, b)
	has("unauthorized", b, `"unauthorized"`)
	has("the challenge says invalid_token", hdr.Get("WWW-Authenticate"), "invalid_token")
	c, b, _ = do("POST", "/token", "", "application/x-www-form-urlencoded", form("grant_type", "refresh_token", "refresh_token", ref2))
	is("the revoked refresh token is dead", c, 400, b)
	c, b, _ = do("GET", "/notes", key, "", "")
	is("a revoke does not stop a key", c, 200, b)
	accL, refL := login("a live session before the reset", pw1, 200) // the family the reset must end
	c, b, _ = do("GET", "/notes", accL, "", "")
	is("that session works", c, 200, b)

	// a forgotten password: the reset ends every token and key
	c, b, _ = do("POST", "/auth/otp", "", "", fmt.Sprintf(`{"email":%q,"purpose":"reset"}`, email))
	is("forgot password: 202", c, 202, b)
	challenge = str(b, "challenge")
	code = mail.code(t, email, "Reset your password")
	c, b, _ = do("POST", "/auth/otp/verify", "", "", fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"reset","code":%q,"password":"short"}`, challenge, email, code))
	is("a reset with a short password is refused (the code is not used up)", c, 400, b)
	c, b, _ = do("POST", "/auth/otp/verify", "", "", fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"reset","code":%q,"password":%q}`, challenge, email, code, pw2))
	is("the reset code sets the password and logs in", c, 200, b)
	accReset := str(b, "access_token")
	c, b, _ = do("GET", "/notes", accL, "", "")
	is("after the reset the access token of a live session is dead", c, 401, b)
	c, b, _ = do("POST", "/token", "", "application/x-www-form-urlencoded", form("grant_type", "refresh_token", "refresh_token", refL))
	is("after the reset its refresh token is dead", c, 400, b)
	has("invalid_grant after the reset", b, "invalid_grant")
	c, b, _ = do("GET", "/notes", acc, "", "")
	is("after the reset the first access token is dead", c, 401, b)
	c, b, _ = do("GET", "/notes", key, "", "")
	is("after the reset the key is dead", c, 401, b)
	login("after the reset the old password is dead", pw1, 401)
	c, b, _ = do("GET", "/notes", accReset, "", "")
	is("the token the reset answered works", c, 200, b)
	acc3, _ := login("login with the new password", pw2, 200)

	// POST /password: a fresh login needs no current password, a stale one does (the test ages the tokens: 10 minutes is too long to wait)
	// the throttle counts every login attempt, a good one too: 5 per 15 minutes for one email from one address. Start the count again.
	if _, err := db.Exec(ctx, `DELETE FROM attempt`); err != nil {
		t.Fatal(err)
	}
	accB, _ := login("a second session", pw2, 200)
	if _, err := db.Exec(ctx, `UPDATE token SET auth_time = now() - interval '1 hour' WHERE actor_id = $1`, me); err != nil {
		t.Fatal(err)
	}
	c, b, hdr = do("POST", "/auth/password", acc3, "", fmt.Sprintf(`{"new":%q}`, pw3))
	is("a stale session without the current password: 401", c, 401, b)
	has("insufficient_user_authentication", b, "insufficient_user_authentication")
	has("the step-up challenge", hdr.Get("WWW-Authenticate"), "insufficient_user_authentication")
	c, b, _ = do("POST", "/auth/password", acc3, "", fmt.Sprintf(`{"current":"wrong password!","new":%q}`, pw3))
	is("a stale session with a wrong current password is refused", c, 403, b)
	has("invalid_credentials", b, "invalid_credentials")
	c, b, _ = do("POST", "/auth/password", acc3, "", fmt.Sprintf(`{"current":%q,"new":%q}`, pw2, pw3))
	is("a stale session with the current password: 204", c, 204, b)
	mail.take(t, email, "Your password was changed")
	c, b, _ = do("GET", "/notes", accB, "", "")
	is("the other sessions are dead", c, 401, b)
	c, b, _ = do("GET", "/notes", acc3, "", "")
	is("the session that changed the password stays", c, 200, b)
	login("the old password is dead", pw2, 401)
	acc4, _ := login("login with the changed password", pw3, 200)
	c, b, _ = do("POST", "/auth/password", acc4, "", fmt.Sprintf(`{"current":"wrong password!","new":%q}`, pw4))
	is("a wrong current password is refused even for a fresh session", c, 403, b)
	has("invalid_credentials for a fresh session", b, "invalid_credentials")
	c, b, _ = do("POST", "/auth/password", acc4, "", fmt.Sprintf(`{"new":%q}`, pw4))
	is("a fresh session needs no current password: 204", c, 204, b)
	login("login with the password of the fresh change", pw4, 200)
	c, b, _ = do("POST", "/auth/email", acc4, "", `{"email":"ann2@example.com","current":"wrong password!"}`)
	is("POST /email with a wrong current password: 403", c, 403, b)
	has("invalid_credentials on /email", b, "invalid_credentials")
	c, b, _ = do("POST", "/auth/email", acc4, "", `{"email":"ann2@example.com"}`)
	is("POST /email from a fresh session: 202", c, 202, b)
	c, b, _ = do("POST", "/auth/otp/verify", "", "", fmt.Sprintf(`{"challenge":%q,"email":"ann2@example.com","purpose":"change","code":%q}`, str(b, "challenge"), mail.code(t, "ann2@example.com", "Confirm your new email address")))
	is("the code sent to the new address changes the address: 204", c, 204, b)
	mail.take(t, email, "Your email address was changed")

	// a token is stored as its digest only
	var n0 int
	sum := sha256.Sum256([]byte(acc4))
	if err := db.QueryRow(ctx, `SELECT count(*) FROM token WHERE digest = $1`, hex.EncodeToString(sum[:])).Scan(&n0); err != nil || n0 != 1 {
		t.Fatalf("FAIL  the digest of a token is not in token: %d %v", n0, err)
	}
	n++
	fmt.Printf("PASS  %02d a token is stored as its digest\n", n)
	fmt.Printf("e2e: %d checks passed\n", n)
}

// TestMail runs sign up, verify, login and a reset, and reads the mails as a person does: what they say, and that no code of them is in the app's log.
func TestMail(t *testing.T) {
	t.Parallel()
	base, client, mail, logs, _ := startApp(t)
	const email = "ann@example.com"
	post := func(path, body string) (int, string) {
		t.Helper()
		res, err := http.Post(base+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	challenge := func(path, body string) string {
		t.Helper()
		c, b := post(path, body)
		var m struct{ Challenge string }
		_ = json.Unmarshal([]byte(b), &m)
		if c != 202 || m.Challenge == "" {
			t.Fatalf("%s: status %d, body %s", path, c, b)
		}
		return m.Challenge
	}
	// the text says what the code is for and ends with the line the docs ask for
	code := func(text, purpose string) string {
		t.Helper()
		if !strings.Contains(text, purpose) || !strings.HasSuffix(strings.TrimSpace(text), "If you did not ask for this, ignore this message.") {
			t.Fatalf("the mail does not say what the code is for, or lacks the closing line:\n%s", text)
		}
		return codeIn(t, text)
	}
	const pw1, pw2 = "correct horse battery", "a new password 123"
	login := func(password string) int {
		c, _ := post("/auth/login", fmt.Sprintf(`{"email":%q,"password":%q}`, email, password))
		return c
	}

	ch := challenge("/auth/signup", fmt.Sprintf(`{"client_id":%q,"email":%q,"password":%q}`, client, email, pw1))
	if c := login(pw1); c != 401 {
		t.Fatalf("login before the address is proved: %d, want 401", c)
	}
	codes := []string{code(mail.take(t, email, "Verify your email address"), "verify your email address")}
	if c, b := post("/auth/otp/verify", fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"verify","code":%q}`, ch, email, codes[0])); c != 200 {
		t.Fatalf("verify: %d %s", c, b)
	}
	if c := login(pw1); c != 200 {
		t.Fatalf("login after verify: %d, want 200", c)
	}

	ch = challenge("/auth/otp", fmt.Sprintf(`{"email":%q,"purpose":"reset"}`, email))
	text := mail.take(t, email, "Reset your password")
	if !strings.Contains(text, "Your passkeys, your authenticator app and your recovery codes stay") {
		t.Errorf("the mail of a reset does not say what stays:\n%s", text)
	}
	codes = append(codes, code(text, "reset your password"))
	if c, b := post("/auth/otp/verify", fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"reset","code":%q,"password":%q}`, ch, email, codes[1], pw2)); c != 200 {
		t.Fatalf("reset: %d %s", c, b)
	}
	if c := login(pw1); c != 401 {
		t.Fatalf("login with the old password after a reset: %d, want 401", c)
	}
	if c := login(pw2); c != 200 {
		t.Fatalf("login with the new password: %d, want 200", c)
	}
	time.Sleep(200 * time.Millisecond) // give a late write of the app's log a moment
	for _, c := range codes {
		if strings.Contains(logs.String(), c) {
			t.Fatalf("a code is in the app's log:\n%s", logs.String())
		}
	}
}
