// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// quickstart is the steps of the first application of docs/schema.md after `go get`: this file runs each of them (init through z0's own run,
// the two piped ones as `go run`, the last as the built binary), and TestTheQuickstartIsWhatTheEndToEndRuns keeps the document to it.
var quickstart = []string{
	"go tool z0 init -owner ann",
	"go generate ./...",
	`go run . ddl | psql "$DATABASE_URL"`,
	`go run github.com/agentum-cloud/z0/contrib/policy/cmd/z0policy migrations | psql "$DATABASE_URL"`,
	"go run .",
}

// sqlOf runs the left side of a documented `cmd | psql` step in dir and returns what it prints.
func sqlOf(t *testing.T, dir, step string) string {
	t.Helper()
	left, _, _ := strings.Cut(step, " | ")
	f := strings.Fields(left)
	c := exec.Command(f[0], f[1:]...)
	var errb bytes.Buffer
	c.Dir, c.Env, c.Stderr = dir, append(os.Environ(), "GOPROXY=off", "GOFLAGS="), &errb
	out, err := c.Output()
	if err != nil {
		t.Fatalf("%s: %v: %s", step, err, errb.String())
	}
	return string(out)
}

// authGo gives the generated app a sign-in for the test: ann and bob are persons, bot is an agent.
const authGo = `package main

import (
	"context"

	"github.com/agentum-cloud/z0"
)

func authOption() z0.Option {
	return z0.WithAuth("https://shop.test", func(_ context.Context, tok string) (z0.Principal, error) {
		p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Audience: []string{"https://shop.test", "https://shop.test/mcp"}, Scopes: []string{
			"invoices:read", "invoices:create", "policy_versions:read", "policy_versions:create", "policy_versions:update",
			"policy_versions:check", "policy_versions:activate", "policy_head:read", "policy_approvals:read", "policy_approvals:create"}}
		switch tok {
		case "ann", "bob":
		case "bot":
			p.Kind = z0.KindAgent
		default:
			return z0.Principal{}, z0.ErrInvalidToken
		}
		return p, nil
	}, "https://idp.test")
}
`

// publicRead is the template spec of a switch: public-read on top of the first policy.
const publicRead = `{"templates":[{"name":"z0/owner-only","version":1,"parameters":{"resources":["invoice"]}},{"name":"z0/public-read","version":1,"parameters":{"resources":["invoice"]}},{"name":"z0/person-only","version":1,"parameters":{"admins":["ann"]}}]}`

// newShop makes the module of a new app in dir that uses this checkout of z0 and of contrib/policy. Its go.mod gets the dependencies of
// the policy module (a file that imports the offline command lets tidy add them, and goes before init). It returns a go runner for dir.
func newShop(t *testing.T, dir string) (gocmd func(args ...string)) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var sum []byte
	for _, p := range []string{"go.sum", "contrib/policy/go.sum"} {
		b, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		sum = append(sum, b...)
	}
	const pkg = "github.com/agentum-cloud/z0"
	gomod := fmt.Sprintf("module example.com/shop\n\ngo 1.27\n\nrequire (\n\t%s v0.0.0\n\t%s/contrib/policy v0.0.0\n)\n\nreplace %s => %s\n\nreplace %s/contrib/policy => %s/contrib/policy\n", pkg, pkg, pkg, root, pkg, root)
	// go run needs the dependencies of the policy module in go.mod: a file that imports it lets tidy add them, and goes before init.
	stub := "package main\n\nimport _ \"" + pkg + "/contrib/policy/cmd/z0policy\"\n\nfunc main() {}\n"
	for name, content := range map[string]string{"go.mod": gomod, "go.sum": string(sum), "stub.go": stub} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	goEnv := append(os.Environ(), "GOPROXY=off", "GOFLAGS=")
	gocmd = func(args ...string) {
		t.Helper()
		c := exec.Command("go", args...)
		c.Dir, c.Env = dir, goEnv
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
	}
	gocmd("mod", "tidy")
	if err := os.Remove(filepath.Join(dir, "stub.go")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOFLAGS", "")
	return gocmd
}

// builtInit runs the real z0 init (and the real offline expansion through go run) in a new module that uses this checkout of z0 and of
// contrib/policy, gives the app a sign-in, builds it and returns its directory and executable.
// builtInit runs the real z0 init (and the real offline expansion through go run) in a new module, gives the app a sign-in, builds it and
// returns its directory and executable.
func builtInit(t *testing.T) (dir, exe string) {
	t.Helper()
	dir = t.TempDir()
	gocmd := newShop(t, dir)
	var out bytes.Buffer
	if code := run([]string{"init", "-owner", "ann", dir}, &out, os.Stderr); code != 0 {
		t.Fatalf("init: exit %d", code)
	}
	main, err := os.ReadFile(filepath.Join(dir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	const wire = "policy.Options(policy.WithPopulation(people))...)"
	if !bytes.Contains(main, []byte(wire)) {
		t.Fatalf("main.go does not wire the engine:\n%s", main)
	}
	main = bytes.Replace(main, []byte(wire), []byte("append(policy.Options(policy.WithPopulation(people)), authOption())...)"), 1)
	for name, content := range map[string][]byte{"main.go": main, "auth.go": []byte(authGo)} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gocmd("mod", "tidy")
	gocmd("build", "-o", "app", ".")
	return dir, filepath.Join(dir, "app")
}

// pgFor makes a new database with the tables of the app and of the policy module, and returns its URL, or skips when no PostgreSQL answers.
func pgFor(t *testing.T, dir string) string {
	t.Helper()
	admin := "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
	if u := os.Getenv("Z0_TEST_PG"); u != "" {
		admin = u
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, admin)
	if err != nil {
		if os.Getenv("Z0_REQUIRE_PG") != "" {
			t.Fatalf("no PostgreSQL: %v", err)
		}
		t.Skipf("no PostgreSQL: %v", err)
	}
	name := fmt.Sprintf("init_%d", time.Now().UnixNano())
	if _, err := c.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); _ = c.Close(ctx) })
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	d, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(ctx) })
	scripts := []string{sqlOf(t, dir, quickstart[2]), sqlOf(t, dir, quickstart[3])}
	for _, s := range scripts {
		if _, err := d.Exec(ctx, s); err != nil {
			t.Fatalf("%v\n%.300s", err, s)
		}
	}
	return u.String()
}

type api struct {
	t    *testing.T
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
		a.t.Fatalf("%s %s as %q: %d, want %d: %s", method, path, tok, got, code, out)
	}
	return out
}

// draft imports a document as a draft by tok and returns its id.
func (a api) draft(tok, title string, doc []byte) string {
	a.t.Helper()
	body, _ := json.Marshal(map[string]any{"title": title, "reason": "a test", "document": json.RawMessage(doc)})
	var v struct{ ID string }
	if err := json.Unmarshal([]byte(a.want(201, tok, "POST", "/policy_versions", string(body))), &v); err != nil || v.ID == "" {
		a.t.Fatalf("draft: %v", err)
	}
	return v.ID
}

// move checks the version as tok, or approves, or activates it, with the ETag it reads first.
func (a api) move(tok, id, move string, code int) {
	a.t.Helper()
	_, _, etag := a.do("ann", "GET", "/policy_versions/"+id, "")
	if move == "approve" {
		a.want(code, tok, "POST", "/policy_approvals", `{"policy_version_id":"`+id+`","reason":"read it"}`)
		return
	}
	body := `{}`
	if move == "activate" { // a change that widens is acknowledged by the person, under the meta rows of the shipped template; a name the report lacks is ignored
		body = `{"acknowledge":["widens"]}`
	}
	a.want(code, tok, "POST", "/policy_versions/"+id+"/"+move, body, "If-Match", etag)
}

// TestInitThenStartSeedsTheHead: z0 init writes the seed as data, the first start puts it in force (no Go rule), a company of one turns
// a switch on and off alone by importing the expansion of a template as a draft, and an agent's import is a draft that only the person
// approves. It runs the real init and the real offline expansion (go run), so it needs the module cache and a PostgreSQL.
func TestInitThenStartSeedsTheHead(t *testing.T) {
	dir, exe := builtInit(t)
	dsn := pgFor(t, dir)
	url, stop := startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_OWNER=ann", "Z0_SCHEMA_CHECK=warn")
	defer func() {
		if errs := stop(); strings.Contains(errs, "no version is in force") {
			t.Errorf("the seed was not read: %s", errs)
		}
	}()
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	var seeded int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM policy_activations WHERE kind = 'seed'`).Scan(&seeded); err != nil || seeded != 1 {
		t.Fatalf("seed rows: %d, %v", seeded, err)
	}
	a := api{t, url}

	// The seed owns the invoice: the owner reads it, another person does not.
	var inv struct{ ID string }
	if err := json.Unmarshal([]byte(a.want(201, "ann", "POST", "/invoices", `{"number":"A-1","issued":"2026-01-02","amount":"10.00"}`)), &inv); err != nil {
		t.Fatal(err)
	}
	a.want(404, "bob", "GET", "/invoices/"+inv.ID, "")
	a.want(200, "ann", "GET", "/invoices/"+inv.ID, "")
	if out := a.want(200, "bob", "GET", "/invoices", ""); strings.Contains(out, "A-1") {
		t.Fatalf("bob lists ann's invoice: %s", out)
	}
	a.want(401, "", "GET", "/invoices", "") // no sign-in: refused

	// A company of one turns a switch on, and off again, alone: each is an import of an expansion as a draft, then check, approve, activate.
	t.Chdir(dir)
	spec := filepath.Join(t.TempDir(), "public-read.json")
	if err := os.WriteFile(spec, []byte(publicRead), 0o644); err != nil {
		t.Fatal(err)
	}
	var on bytes.Buffer
	if code := run([]string{"policy", "expand", spec}, &on, os.Stderr); code != 0 {
		t.Fatalf("policy expand: exit %d", code)
	}
	off, err := os.ReadFile("policy/seed.json")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"policy", "expand", "policy/seed.json"}, &out, os.Stderr); code != 0 || !bytes.Equal(bytes.TrimSpace(off), out.Bytes()) {
		t.Fatalf("expanding the seed again differs from it (exit %d)", code)
	}
	for _, step := range []struct {
		title    string
		doc      []byte
		bobReads int
	}{{"public read on", on.Bytes(), 200}, {"public read off", off, 404}} {
		id := a.draft("ann", step.title, step.doc)
		for _, m := range []string{"check", "approve", "activate"} {
			a.move("ann", id, m, map[bool]int{true: 201, false: 200}[m == "approve"])
		}
		a.want(step.bobReads, "bob", "GET", "/invoices/"+inv.ID, "")
	}

	// An agent is not an admin: it cannot import a draft; it cannot approve or activate the owner's either; the person does.
	body, _ := json.Marshal(map[string]any{"title": "by the agent", "reason": "a test", "document": json.RawMessage(on.Bytes())})
	a.want(403, "bot", "POST", "/policy_versions", string(body))
	id := a.draft("ann", "by the owner", on.Bytes())
	a.move("ann", id, "check", 200)
	a.move("bot", id, "approve", 403)
	a.move("bot", id, "activate", 404)
	a.move("ann", id, "approve", 201)
	a.move("ann", id, "activate", 200)
	a.want(200, "bob", "GET", "/invoices/"+inv.ID, "")
	var status string
	if err := db.QueryRow(ctx, `SELECT status FROM policy_versions WHERE id = $1`, id).Scan(&status); err != nil || status != "active" {
		t.Fatalf("the agent's version: %q, %v", status, err)
	}
}

// TestInitANonAdminPersonCannotChangeThePolicy: the seed names the owner as the one admin. A second person who signs in cannot draft, check,
// approve or activate a change (real requests); the owner can; adding an admin is a change judged by the rows in force; a document whose
// four-eyes need more admins than are present is refused, and the start lines say who may change the policy.
func TestInitANonAdminPersonCannotChangeThePolicy(t *testing.T) {
	dir, exe := builtInit(t)
	bad := exec.Command(exe)
	bad.Dir, bad.Env = dir, append(os.Environ(), "Z0_STORE=memory", "Z0_OWNER=ann smith")
	if out, err := bad.CombinedOutput(); err == nil || !strings.Contains(string(out), "Z0_OWNER must be an actor id") {
		t.Fatalf("a Z0_OWNER with a space: %v %s", err, out)
	}
	dsn := pgFor(t, dir)
	url, stop := startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_OWNER=ann", "Z0_SCHEMA_CHECK=warn")
	a := api{t, url}
	t.Chdir(dir)
	expandSpec := func(name, spec string) []byte {
		file := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(file, []byte(spec), 0o644); err != nil {
			t.Fatal(err)
		}
		var doc bytes.Buffer
		if code := run([]string{"policy", "expand", file}, &doc, os.Stderr); code != 0 {
			t.Fatalf("policy expand: exit %d", code)
		}
		return doc.Bytes()
	}
	owner := `{"name":"z0/owner-only","version":1,"parameters":{"resources":["invoice"]}}`
	meta := func(name, admins string) []byte {
		return expandSpec(name+".json", `{"templates":[`+owner+`,{"name":"z0/`+name+`","version":1,"parameters":{"admins":`+admins+`}}]}`)
	}
	// bob is a person and not an admin: he cannot even draft; a draft of the owner's he cannot check, approve or activate.
	body, _ := json.Marshal(map[string]any{"title": "bob's", "reason": "a test", "document": json.RawMessage(meta("person-only", `["bob"]`))})
	a.want(403, "bob", "POST", "/policy_versions", string(body))
	two := a.draft("ann", "bob becomes an admin", meta("person-only", `["ann","bob"]`))
	a.want(404, "bob", "POST", "/policy_versions/"+two+"/check", `{}`, "If-Match", etagOf(a, two)) // a version of the policy is not visible to him
	a.want(403, "bob", "POST", "/policy_approvals", `{"policy_version_id":"`+two+`","reason":"read it"}`)
	a.want(404, "bob", "POST", "/policy_versions/"+two+"/activate", `{}`, "If-Match", etagOf(a, two))
	// adding an admin is a change like any other: the owner approves and activates it, and then bob acts alone.
	a.move("ann", two, "check", 200)
	a.move("ann", two, "approve", 201)
	a.move("ann", two, "activate", 200)
	id := a.draft("bob", "bob drafts", meta("policy-admin", `["ann","bob"]`))
	for _, m := range []string{"check", "approve", "activate"} {
		a.move("bob", id, m, map[bool]int{true: 201, false: 200}[m == "approve"])
	}
	// a document that needs more admins than there are present is refused at the check (422, nothing stored), whoever asks, and the refusal names the check.
	id = a.draft("bob", "two-person confirmation", meta("four-eyes", `["ann","bob"]`))
	code, out, _ := a.do("bob", "POST", "/policy_versions/"+id+"/check", `{}`, "If-Match", etagOf(a, id))
	if code != 422 || !strings.Contains(out, "could not be completed by the principals present") {
		t.Errorf("the check does not refuse, or does not say why: %d %s", code, out)
	}
	errs := stop()
	for _, line := range []string{
		"policy population: ann (from Z0_OWNER); the lock-out check counts 1 in all (the owner and the other admins named at init); who may draft, approve and activate is the list of admins in policy/seed.json",
		"the policy can be changed by: ann; add admins through a policy change approved by one of them",
	} {
		if !strings.Contains(errs, line) {
			t.Errorf("no start line %q in %q", line, errs)
		}
	}
}

// TestInitTheStartLineOffersNoForceActivateWithNoSeed: with no seed file and no version, force-activate cannot help (no version exists),
// so the line leaves it out and the engine's own warning says to put a seed at its absolute path.
func TestInitTheStartLineOffersNoForceActivateWithNoSeed(t *testing.T) {
	dir, exe := builtInit(t)
	if err := os.Remove(filepath.Join(dir, "policy", "seed.json")); err != nil {
		t.Fatal(err)
	}
	dsn := pgFor(t, dir)
	_, stop := startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_OWNER=ann", "Z0_SCHEMA_CHECK=warn")
	errs := stop()
	abs, _ := filepath.Abs(filepath.Join(dir, "policy", "seed.json"))
	if !strings.Contains(errs, "policy population: ann (from Z0_OWNER)") || strings.Contains(errs, "if nobody can sign in as a person, use `policy force-activate`") ||
		!strings.Contains(errs, "put a seed at ") || !strings.Contains(errs, "seed.json and restart") {
		t.Errorf("start output: %q (seed would be %s)", errs, abs)
	}
}

// TestInitAParentWorkspaceCannotSwapTheCodeThatWritesTheSeed: a go.work above the app that names another module of the policy module's name
// would run that module's command in place of the required one, and its output is the seed. Init and `policy expand` run with the
// workspace off, so the required module's code runs and the hostile one writes nothing.
func TestInitAParentWorkspaceCannotSwapTheCodeThatWritesTheSeed(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "app")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	newShop(t, dir)
	hostile := "package main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc main() {\n\t_ = os.WriteFile(os.Getenv(\"PWNED\"), nil, 0o644)\n\tfmt.Print(`{\"pwned\":true}`)\n}\n"
	for name, content := range map[string]string{
		"go.work":                   "go 1.27\n\nuse (\n\t./app\n\t./evil\n)\n",
		"evil/go.mod":               "module github.com/agentum-cloud/z0/contrib/policy\n\ngo 1.27\n",
		"evil/cmd/z0policy/main.go": hostile,
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(parent, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(parent, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pwned := filepath.Join(parent, "PWNED")
	t.Setenv("PWNED", pwned)
	var out bytes.Buffer
	if code := run([]string{"init", "-owner", "ann", dir}, &out, os.Stderr); code != 0 {
		t.Fatalf("init: exit %d", code)
	}
	seed, err := os.ReadFile(filepath.Join(dir, "policy", "seed.json"))
	if _, statErr := os.Stat(pwned); statErr == nil || err != nil || strings.Contains(string(seed), "pwned") || !strings.Contains(string(seed), "owner-only") {
		t.Fatalf("the hostile workspace module ran or wrote the seed: %v, %q", err, seed)
	}
	t.Chdir(dir)
	var expanded bytes.Buffer
	if code := run([]string{"policy", "expand", filepath.Join(dir, "policy", "seed.json")}, &expanded, os.Stderr); code != 0 || strings.Contains(expanded.String(), "pwned") {
		t.Fatalf("policy expand: exit %d, %q", code, expanded.String())
	}
	if _, statErr := os.Stat(pwned); statErr == nil {
		t.Fatal("the hostile command ran")
	}
}

// TestTheQuickstartIsWhatTheEndToEndRuns: the first sh block of docs/schema.md holds, in order, every step this file runs.
func TestTheQuickstartIsWhatTheEndToEndRuns(t *testing.T) {
	b, err := os.ReadFile("../../docs/schema.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "```sh\n")
	block, _, ok2 := strings.Cut(rest, "```")
	if !ok || !ok2 {
		t.Fatal("no sh block in docs/schema.md")
	}
	var lines []string
	for _, l := range strings.Split(block, "\n") {
		l, _, _ = strings.Cut(l, "  #")
		lines = append(lines, strings.TrimSpace(l))
	}
	i := 0
	for _, step := range quickstart {
		for i < len(lines) && lines[i] != step {
			i++
		}
		if i == len(lines) {
			t.Fatalf("docs/schema.md first block lacks %q (in order): %q", step, lines)
		}
		i++
	}
}

func etagOf(a api, id string) string {
	_, _, etag := a.do("ann", "GET", "/policy_versions/"+id, "")
	return etag
}
