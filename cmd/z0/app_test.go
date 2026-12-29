// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"cmp"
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

	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
)

// shop is the application that `z0 init shop` makes of this checkout, once for all the tests, and built.
var shop struct {
	once sync.Once
	dir  string // the directory it was called in, for TestMain to take away
	said string // what init printed
	err  error
}

type made struct{ dir string }

// madeShop is a copy of that application for one test: init wrote it and nothing is added but its executable, app.
func madeShop(t *testing.T) made {
	t.Helper()
	shop.once.Do(func() {
		if shop.dir, shop.err = os.MkdirTemp("", "z0-shop-"); shop.err != nil {
			return
		}
		code := 0
		if shop.said, code = said(initIn(t, shop.dir, nil, "shop")); code != 0 {
			shop.err = fmt.Errorf("z0 init shop: exit %d\n%s", code, shop.said)
			return
		}
		build := exec.Command("go", "build", "-o", filepath.Join(shop.dir, "app"), ".")
		build.Dir, build.Env = filepath.Join(shop.dir, "shop"), append(os.Environ(), "GOFLAGS=", "GOPROXY=off")
		if out, err := build.CombinedOutput(); err != nil {
			shop.err = fmt.Errorf("go build: %w\n%s", err, out)
		}
	})
	if shop.err != nil {
		t.Fatal(shop.err)
	}
	dir := filepath.Join(t.TempDir(), "shop")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(shop.dir, "shop"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, ".env"), 0o600); err != nil { // (a copy has the mode of a new file; what init gave it is asked first)
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(shop.dir, "shop", ".env")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf(".env: %v, %v", info.Mode(), err)
	}
	return made{dir}
}

func (m made) exe() string { return filepath.Join(shop.dir, "app") }

// goRun runs the go command in the application.
func (m made) goRun(t *testing.T, args ...string) string {
	t.Helper()
	c := exec.Command("go", args...)
	c.Dir, c.Env = m.dir, append(os.Environ(), "GOFLAGS=", "GOPROXY=off")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("go %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// commandsOf is what the README.md of the application says to run for a change of a resource that is called name: what writes the two files, and what gives them
// to the database and starts the new program. Each stops at the first that fails.
func (m made) commandsOf(t *testing.T, name string) (write, apply string) {
	t.Helper()
	_, section, _ := strings.Cut(text(t, m.dir, "README.md"), "\n## When a resource changes\n")
	blocks := blocksOf(section)
	if len(blocks) != 2 || !strings.HasPrefix(blocks[0][1], "go generate ./... &&\n") || !strings.HasPrefix(blocks[1][1], "cat z0/migrations/*_more*.sql | docker compose exec -T trial-db psql ") {
		t.Fatalf("the commands of README.md for a change: %q", blocks)
	}
	return strings.ReplaceAll(blocks[0][1], "more", name), strings.ReplaceAll(blocks[1][1], "more", name)
}

// writesOrNot runs the first of the commandsOf, and gives the files of that name, whatever came of it.
func (m made) writesOrNot(t *testing.T, name string) (files []string, code int) {
	t.Helper()
	write, _ := m.commandsOf(t, name)
	c := exec.Command("sh", "-c", write)
	c.Dir, c.Env = m.dir, append(os.Environ(), "GOFLAGS=", "GOPROXY=off")
	out, code := said(c)
	t.Logf("%s\n%s", write, out)
	files, err := filepath.Glob(filepath.Join(m.dir, "z0", "migrations", "*_"+name+"*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	return files, code
}

// writes is the two migrations of a change of a resource that is called name, by the README.md of the application.
func (m made) writes(t *testing.T, name string) []string {
	t.Helper()
	files, code := m.writesOrNot(t, name)
	if code != 0 || len(files) != 2 {
		t.Fatalf("the commands of README.md: exit %d, %q", code, files)
	}
	aSecondApart(t, files)
	return files
}

func text(t *testing.T, dir, file string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// variables is what .env gives a program, as a shell and docker compose read it: a line may name one that stands before it.
func variables(t *testing.T, dir string) map[string]string {
	t.Helper()
	env := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^(\w+)="?([^"\n]*)"?$`).FindAllStringSubmatch(text(t, dir, ".env"), -1) {
		env[m[1]] = os.Expand(m[2], func(name string) string { return env[name] })
	}
	return env
}

// add puts a line at the end of .env, where it stands before one of the same name.
func (m made) add(t *testing.T, line string) {
	t.Helper()
	put(t, filepath.Join(m.dir, ".env"), text(t, m.dir, ".env")+line+"\n")
}

// database is a new one with the migrations of the application, as the PostgreSQL of its compose file applies them.
func (m made) database(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(m.dir, "z0", "migrations", "*.sql"))
	if err != nil || len(files) < 2 {
		t.Fatalf("the migrations: %q, %v", files, err)
	}
	var sql []string
	for _, f := range files {
		sql = append(sql, text(t, filepath.Dir(f), filepath.Base(f)))
	}
	if variables(t, m.dir)["Z0_PROTECTED"] != "1" {
		return pgtest.FromDDL(t, sql...)
	}
	admin, get := testdb.Roles(t)
	command := exec.Command(m.exe(), "migrate", "platform")
	command.Dir = m.dir
	command.Env = m.environment(t, get("DATABASE_URL"), map[string]string{
		"Z0_INSTALLER_DATABASE_URL": get("Z0_INSTALLER_DATABASE_URL"), "Z0_CONTROL_DATABASE_URL": get("Z0_CONTROL_DATABASE_URL"), "Z0_MIGRATOR_DATABASE_URL": get("Z0_MIGRATOR_DATABASE_URL")})
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("platform: %v %s", err, out)
	}
	db, err := pgx.Connect(t.Context(), get("Z0_MIGRATOR_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(t.Context()) }()
	for _, file := range sql {
		if _, err = db.Exec(t.Context(), file); err != nil {
			t.Fatal(err)
		}
	}
	runtimeLogins.Store(admin, get)
	t.Cleanup(func() { runtimeLogins.Delete(admin) })
	return admin
}

var runtimeLogins sync.Map

// environment is .env as it is, but the database, the inbox and the owner of a test.
func (m made) environment(t *testing.T, dsn string, over map[string]string) []string {
	t.Helper()
	env := variables(t, m.dir)
	env["DATABASE_URL"] = dsn
	if v, ok := runtimeLogins.Load(dsn); ok {
		get := v.(func(string) string)
		env["DATABASE_URL"] = get("DATABASE_URL")
		env["Z0_CONTROL_DATABASE_URL"] = get("Z0_CONTROL_DATABASE_URL")
	}
	env["SMTP_URL"] = "smtp://" + cmp.Or(os.Getenv("Z0_TEST_SMTP"), "127.0.0.1:1025") + "?tls=off"
	maps.Copy(env, over)
	out := os.Environ()
	for name, value := range env {
		out = append(out, name+"="+value)
	}
	return out
}

// start serves exe, the program of the application, on a free port of this machine and waits until it answers: at once, for the test that restarts it on
// the same port.
func (m made) start(t *testing.T, exe, dsn, port string, over map[string]string) (site string, stop func() string) {
	t.Helper()
	if port == "" {
		port = freePort(t)
	}
	site = "http://localhost:" + port
	over = maps.Clone(over)
	if over == nil {
		over = map[string]string{}
	}
	over["PUBLIC_URL"], over["Z0_LISTEN"] = cmp.Or(over["PUBLIC_URL"], site), "127.0.0.1:"+port
	var stderr bytes.Buffer
	app := exec.Command(exe)
	app.Dir, app.Env, app.Stderr = m.dir, m.environment(t, dsn, over), &stderr
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	ended := sync.OnceFunc(func() { _ = app.Process.Kill(); _ = app.Wait() })
	t.Cleanup(ended)
	stop = func() string { ended(); return stderr.String() }
	answers(t, site, stop)
	return site, stop
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

// answers waits until site does.
func answers(t *testing.T, site string, why func() string) {
	t.Helper()
	for deadline := time.Now().Add(pgtest.Patience); ; time.Sleep(50 * time.Millisecond) {
		if resp, err := http.Get(site + "/healthz"); err == nil {
			_ = resp.Body.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the application did not answer: %s", why())
		}
	}
}

type api struct {
	t    testing.TB
	base string
}

// do sends one request as the bearer token tok ("" sends none) and returns the status, the body and the ETag.
func (a api) do(tok, method, path, body string, hdr ...string) (int, string, string) {
	a.t.Helper()
	req, err := http.NewRequest(method, a.base+path, strings.NewReader(body))
	if err != nil {
		a.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header.Get("ETag")
}

func (a api) want(code int, tok, method, path, body string, hdr ...string) string {
	a.t.Helper()
	got, out, _ := a.do(tok, method, path, body, hdr...)
	if got != code {
		a.t.Fatalf("%s %s: %d, want %d: %s", method, path, got, code, out)
	}
	return out
}

// member is a member of a JSON object.
func member(t testing.TB, body, name string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil || m[name] == nil {
		t.Fatalf("no %s in %s (%v)", name, body, err)
	}
	return fmt.Sprint(m[name])
}

// crowd is a stranger behind a proxy who tries passwords for people who are none, until they are told to wait: then somebody else, at another address
// behind the same proxy, signs in with a wrong password of their own, and crowd gives what that one is answered.
func (a api) crowd(hdr ...string) int {
	a.t.Helper()
	try := func(client, email string) int {
		code, _, _ := a.do("", "POST", "/auth/login", `{"email":"`+email+`","password":"not the password"}`, append([]string{"X-Forwarded-For", client}, hdr...)...)
		return code
	}
	for i := range 60 {
		if try("203.0.113.9", fmt.Sprintf("nobody-%d@example.com", i)) == http.StatusTooManyRequests {
			return try("198.51.100.7", "somebody@example.com")
		}
	}
	a.t.Fatal("60 wrong passwords from one address, and nobody is told to wait")
	return 0
}

// inbox is a Mailpit: the one of the gate, or that of a compose file.
type inbox string

func gateInbox() inbox { return inbox(cmp.Or(os.Getenv("Z0_TEST_MAILPIT"), "http://127.0.0.1:8025")) }

// find waits for a mail to the address that says what, and gives that part of it. The newest is asked first.
func (in inbox) find(t testing.TB, to, what string) string {
	t.Helper()
	pattern := regexp.MustCompile(what)
	get := func(path string, v any) {
		resp, err := http.Get(string(in) + path)
		if err != nil {
			t.Fatalf("no inbox at %s: %v", in, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			t.Fatal(err)
		}
	}
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		var list struct{ Messages []struct{ ID string } }
		get("/api/v1/search?query="+url.QueryEscape(`to:"`+to+`"`), &list)
		for _, m := range list.Messages {
			var mail struct{ Text string }
			get("/api/v1/message/"+m.ID, &mail)
			if found := pattern.FindString(mail.Text); found != "" {
				return found
			}
		}
	}
	t.Fatalf("no mail to %s that says %s", to, what)
	return ""
}

// count is how many mails to the address there are.
func (in inbox) count(t testing.TB, to string) int {
	t.Helper()
	resp, err := http.Get(string(in) + "/api/v1/search?query=" + url.QueryEscape(`to:"`+to+`"`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var list struct{ Messages []struct{ ID string } }
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	return len(list.Messages)
}

const (
	aCode   = `\b[0-9]{8}\b`
	aLetter = `http://localhost:[0-9]+/invitation\?\S+`
)

// person is somebody who has signed in: the token is that of a login by the API.
type person struct{ email, password, token string }

// signIn is a login with the password.
func (a api) signIn(email, password string) person {
	a.t.Helper()
	return person{email, password, member(a.t, a.want(200, "", "POST", "/auth/login", `{"email":"`+email+`","password":"`+password+`"}`), "access_token")}
}

// idOf is the id of the person with the address, whom an owner of the application may read.
func (a api) idOf(owner person, email string) string {
	a.t.Helper()
	var users struct{ Items []struct{ ID, Email string } }
	if err := json.Unmarshal([]byte(a.want(200, owner.token, "GET", "/users", "")), &users); err != nil {
		a.t.Fatal(err)
	}
	i := slices.IndexFunc(users.Items, func(u struct{ ID, Email string }) bool { return u.Email == email })
	if i < 0 {
		a.t.Fatalf("no user %s", email)
	}
	return users.Items[i].ID
}

// owner is the first sign-in of the owner that the deploy names: by the code of a mail, which lets them choose a password.
func (a api) owner(in inbox, email, password string) person {
	a.t.Helper()
	challenge := member(a.t, a.want(202, "", "POST", "/auth/otp", `{"email":"`+email+`","purpose":"reset"}`), "challenge")
	code := in.find(a.t, email, aCode)
	a.want(200, "", "POST", "/auth/otp/verify", `{"challenge":"`+challenge+`","email":"`+email+`","purpose":"reset","code":"`+code+`","password":"`+password+`"}`)
	return a.signIn(email, password)
}

// eachTheirOwn is the table that the screen makes of its rule "Each their own" for the invoice of z0 init (TestTheRulesOfThePagesAreThoseOfTheScreen of contrib/ui).
func eachTheirOwn(t testing.TB) string {
	t.Helper()
	b, err := os.ReadFile("testdata/each-their-own.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// chooses is an owner who puts a rule in force for a resource by the requests of the screen: the rule, where there is none yet, a version of it, and the yes.
func (a api) chooses(owner person, resource, table string) {
	a.t.Helper()
	var list struct {
		Items []struct {
			ID      string
			Version int
		}
	}
	if err := json.Unmarshal([]byte(a.want(200, owner.token, "GET", "/decisions?resource="+resource, "")), &list); err != nil {
		a.t.Fatal(err)
	}
	if len(list.Items) == 0 {
		made := a.want(201, owner.token, "POST", "/decisions", `{"name":"who-may-use-`+resource+`s","resource":"`+resource+`"}`)
		list.Items = append(list.Items, struct {
			ID      string
			Version int
		}{member(a.t, made, "id"), 1})
	}
	d := list.Items[0]
	version := member(a.t, a.want(201, owner.token, "POST", "/decision_versions", `{"decision_id":"`+d.ID+`","table":`+table+`}`), "id")
	a.want(200, owner.token, "POST", "/decisions/"+d.ID+"/activate", `{"active_version_id":"`+version+`"}`, "If-Match", fmt.Sprintf(`"%d"`, d.Version))
}

// joins is somebody whom by invites, and who takes the invitation by the link in the mail.
func (a api) joins(in inbox, by person, email, password string) person {
	a.t.Helper()
	a.want(201, by.token, "POST", "/invitations", `{"email":"`+email+`"}`)
	link, err := url.Parse(in.find(a.t, email, aLetter))
	if err != nil {
		a.t.Fatal(err)
	}
	a.want(204, "", "POST", "/auth/invitations/accept", `{"token":"`+link.Query().Get("token")+`","client_id":"`+link.Query().Get("client_id")+`","password":"`+password+`"}`)
	return a.signIn(email, password)
}

// page is what a browser shows p at path, after the sign-in page it was sent to, or that page for nobody.
func (a api) page(p person, path string) string {
	a.t.Helper()
	page, _ := a.browses(p, path)
	return page
}

// browses is page, with the cookies that the browser has then.
func (a api) browses(p person, path string) (page string, cookies map[string]string) {
	a.t.Helper()
	cookies = map[string]string{} // (a cookie jar of Go sends no Secure cookie to http://localhost, and a browser does)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	send := func(method, to string, form url.Values) string {
		for range 10 {
			if strings.HasPrefix(to, "/") {
				to = a.base + to
			}
			req, err := http.NewRequest(method, to, strings.NewReader(form.Encode()))
			if err != nil {
				a.t.Fatal(err)
			}
			if form != nil {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.Header.Set("Origin", a.base)
			}
			for name, value := range map[string]string{"Accept": "text/html", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document", "Sec-Fetch-Site": "same-origin"} {
				req.Header.Set(name, value) // as a browser says that a person opens a page
			}
			for name, value := range cookies {
				req.AddCookie(&http.Cookie{Name: name, Value: value})
			}
			resp, err := client.Do(req)
			if err != nil {
				a.t.Fatal(err)
			}
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			for _, c := range resp.Cookies() {
				cookies[c.Name] = c.Value
			}
			if to = resp.Header.Get("Location"); to == "" {
				if resp.StatusCode != 200 {
					a.t.Fatalf("the page: %d\n%s", resp.StatusCode, b)
				}
				return string(b)
			}
			method, form = "GET", nil
		}
		a.t.Fatal("the pages lead in a circle")
		return ""
	}
	form, door := url.Values{}, send("GET", path, nil)
	if p == (person{}) {
		return door, cookies
	}
	for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(door, -1) {
		form.Set(m[1], strings.NewReplacer("&amp;", "&", "&#43;", "+").Replace(m[2]))
	}
	form.Set("username", p.email)
	form.Set("password", p.password)
	return send("POST", "/login", form), cookies
}

func TestNewAppUsesRestrictedRoles(t *testing.T) {
	t.Parallel()
	m := madeShop(t)
	compose := text(t, m.dir, "compose.yaml")
	runtime, _, _ := strings.Cut(compose, "services:")
	_, app, _ := strings.Cut(compose, "\n  app:")
	app, _, _ = strings.Cut(app, "\n  trial-db:")
	for _, bad := range []string{"DB_PASSWORD", "INSTALLER", "MIGRATOR", "Z0_DEV_DATABASE_URL", "Z0_TEST_PG"} {
		if strings.Contains(runtime+app, bad) {
			t.Errorf("application receives %s", bad)
		}
	}
	if strings.Count(app, "env_file:") != 1 || !strings.Contains(app, "path: .env.app\n        required: false") || strings.Contains(compose, "public.invoices") || !strings.Contains(compose, "atlas:txmode none") {
		t.Error("the application needs its own variables and a replay independent of the example table")
	}
	if !strings.Contains(app, "*runtime") || !strings.Contains(runtime, "Z0_CONTROL_DATABASE_URL: postgres://control:") || !strings.Contains(runtime, "DATABASE_URL: postgres://business:") {
		t.Error("missing runtime login")
	}
	m.singleDatabase(t)
	dsn := m.database(t)
	command := exec.Command(m.exe(), "check")
	command.Dir = m.dir
	command.Env = m.environment(t, dsn, nil)
	if out, err := command.CombinedOutput(); err != nil || !strings.Contains(string(out), "protected database") {
		t.Fatalf("check: %v %s", err, out)
	}
	db := connect(t, dsn)
	defer func() { _ = db.Close(t.Context()) }()
	// Law: FirstRules.installed
	start := func() string {
		t.Helper()
		cmd := exec.Command(m.exe(), "init", "--owner", "owner@example.test")
		cmd.Dir, cmd.Env = m.dir, m.environment(t, dsn, nil)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("start: %v %s", err, out)
		}
		var id string
		if err := db.QueryRow(t.Context(), `SELECT b.flow_id::text FROM public.z0_platform_flows b JOIN public.flows f ON f.id=b.flow_id WHERE b.slot='identity_invitation' AND f.deleted_at IS NULL`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := start()
	// The live namesake must not take the place of a missing binding.
	if _, err := db.Exec(t.Context(), `DELETE FROM public.z0_platform_flows WHERE flow_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if next := start(); next == id || start() != next {
		t.Fatal("the start must fill a missing slot exactly once without taking over a namesake")
	}
	command = exec.Command(m.exe(), "check")
	command.Dir, command.Env = m.dir, m.environment(t, dsn, nil)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("check after restart: %v %s", err, out)
	}
}

// singleDatabase replays an init project on one login, as a builder's test does.
func (m made) singleDatabase(t *testing.T) string {
	t.Helper()
	// The test database of a builder replays the same files with the platform first.
	platform := exec.Command(m.exe(), "ddl", "--platform")
	platform.Dir = m.dir
	platform.Env = m.environment(t, "", nil)
	head, err := platform.CombinedOutput()
	if err != nil {
		t.Fatalf("ddl --platform: %v %s", err, head)
	}
	ddl := []string{string(head)}
	files, err := filepath.Glob(filepath.Join(m.dir, "z0", "migrations", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		ddl = append(ddl, text(t, filepath.Dir(file), filepath.Base(file)))
	}
	return pgtest.FromDDL(t, ddl...)

}

// A later release adds the trail and identity. Start twice, remove the
// modules and bring them back. Neither direction forgets an installed slot.
func TestAddIdentityAndTrailAfterTheFirstStart(t *testing.T) {
	t.Parallel()
	m := madeShop(t)
	old := filepath.Join(m.dir, "old")
	put(t, filepath.Join(m.dir, "before", "main.go"), `package main
import (
 "github.com/agentum-cloud/z0"
 "example.com/shop/z0/schema"
)
func main(){z0.Run(schema.All)}
`)
	m.goRun(t, "build", "-o", old, "./before")
	admin, get := testdb.Roles(t)
	installer := get("Z0_INSTALLER_DATABASE_URL")
	env := map[string]string{"Z0_INSTALLER_DATABASE_URL": installer, "Z0_CONTROL_DATABASE_URL": get("Z0_CONTROL_DATABASE_URL"), "Z0_MIGRATOR_DATABASE_URL": get("Z0_MIGRATOR_DATABASE_URL"), "Z0_OWNER": ""}
	run := func(exe string, args ...string) string {
		t.Helper()
		cmd := exec.Command(exe, args...)
		cmd.Dir = m.dir
		cmd.Env = m.environment(t, get("DATABASE_URL"), env)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	dir := t.TempDir()
	env["Z0_DEV_DATABASE_URL"] = pgtest.Scratch(t, "")
	run(old, "migrate", "platform")
	db := connect(t, env["Z0_MIGRATOR_DATABASE_URL"])
	defer func() { _ = db.Close(t.Context()) }()
	run(old, "migrate", "diff", "-dir", dir, "first")
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if _, err = db.Exec(t.Context(), text(t, "", files[0])); err != nil {
		t.Fatal(err)
	}
	run(old, "init", "--owner", "first")
	run(m.exe(), "migrate", "platform")
	run(m.exe(), "migrate", "diff", "-dir", dir, "accounts")
	files, err = filepath.Glob(filepath.Join(dir, "*_accounts*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		if _, err = db.Exec(t.Context(), text(t, "", file)); err != nil {
			t.Fatal(err)
		}
	}
	trail := m.goRun(t, "run", "./z0/trail")
	put(t, filepath.Join(dir, "29990101000000_trail.sql"), trail)
	run(m.exe(), "migrate", "hash", "-dir", dir)
	run(m.exe(), "migrate", "check", "-dir", dir)
	if _, err = db.Exec(t.Context(), trail); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "29990101000001_extra.sql"), "ALTER TABLE invoices ADD COLUMN extra text;\n")
	run(m.exe(), "migrate", "hash", "-dir", dir)
	for _, mode := range []string{"", "1"} {
		env["Z0_PROTECTED"] = mode
		run(m.exe(), "migrate", "down", "-dir", dir, "-allow-destructive", "undo"+mode)
		files, err := filepath.Glob(filepath.Join(dir, "down", "*_undo"+mode+".down.sql"))
		if err != nil || len(files) != 1 {
			t.Fatal(files, err)
		}
		if sql := text(t, "", files[0]); !strings.Contains(sql, "extra") || strings.Contains(sql, "audits") {
			t.Fatal(sql)
		}
	}
	if out := run(m.exe(), "check"); strings.Contains(out, "has no trigger") {
		t.Fatal(out)
	}
	// Even a required trail reports missing module triggers.
	required := filepath.Join(m.dir, "required")
	put(t, filepath.Join(m.dir, "main.go"), strings.Replace(text(t, m.dir, "main.go"), "audit.Of(schema.All)", "audit.Of(schema.All), audit.Required()", 1))
	m.goRun(t, "build", "-o", required, ".")
	if _, err = db.Exec(t.Context(), "DROP TRIGGER users_audit ON users"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"check"}, {"init", "--owner", "first"}} {
		if out := run(required, args...); !strings.Contains(out, "user has no trigger") || !strings.Contains(out, "z0/trail/main.go") {
			t.Errorf("%v: %s", args, out)
		}
	}
	if _, err = db.Exec(t.Context(), trail); err != nil {
		t.Fatal(err)
	}
	owner := "later@example.test"
	run(m.exe(), "init", "--owner", owner)
	run(old, "migrate", "platform")
	before := exec.Command(old, "check")
	before.Dir, before.Env = m.dir, m.environment(t, get("DATABASE_URL"), env)
	if out, err := before.CombinedOutput(); err == nil || !strings.Contains(string(out), `no resource "invitation"`) {
		t.Fatalf("removing identity did not name the affected resource: %v %s", err, out)
	}
	run(m.exe(), "migrate", "platform")
	run(m.exe(), "init", "--owner", owner)
	run(m.exe(), "check")
	q := connect(t, admin)
	defer func() { _ = q.Close(t.Context()) }()
	var n int
	if err = q.QueryRow(t.Context(), `SELECT count(*) FROM z0_platform_flows b JOIN flows f ON f.id=b.flow_id CROSS JOIN z0_installation i WHERE b.slot='identity_invitation' AND f.active_version_id IS NOT NULL AND i.structure ? 'audits' AND (SELECT relrowsecurity FROM pg_class WHERE oid='audits'::regclass)`).Scan(&n); err != nil || n != 1 {
		t.Fatal("missing active slot or trail", n, err)
	}
}
