// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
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
	"go tool z0 init",
	"go generate ./...",
	`go run . ddl | psql "$DATABASE_URL"`,
	"go run . init --owner ann",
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
			"invoices:read", "invoices:create", "decisions:read", "decision_versions:read"}}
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

// newShop makes the module of a new app in dir that uses this checkout of z0. Its go.mod gets the dependencies of z0 (a file that imports
// it lets tidy add them, and goes before init). It returns a go runner for dir.
func newShop(t *testing.T, dir string) (gocmd func(args ...string)) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	const pkg = "github.com/agentum-cloud/z0"
	gomod := fmt.Sprintf("module example.com/shop\n\ngo 1.27\n\nrequire %s v0.0.0\n\nreplace %s => %s\n", pkg, pkg, root)
	// the built app needs the dependencies of z0 in go.mod: a file that imports it lets tidy add them, and goes before init.
	stub := "package main\n\nimport _ \"" + pkg + "\"\n\nfunc main() {}\n"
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

// builtInit runs the real z0 init in a new module that uses this checkout of z0, gives the app a sign-in, builds it and returns its
// directory and executable.
func builtInit(t *testing.T) (dir, exe string) {
	t.Helper()
	dir = t.TempDir()
	gocmd := newShop(t, dir)
	var out bytes.Buffer
	if code := run([]string{"init", dir}, &out, os.Stderr); code != 0 {
		t.Fatalf("init: exit %d", code)
	}
	main, err := os.ReadFile(filepath.Join(dir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	const wire = "z0.Run(schema.All, z0.WithDecisionTables(nil))"
	if !bytes.Contains(main, []byte(wire)) {
		t.Fatalf("main.go does not wire the engine:\n%s", main)
	}
	main = bytes.Replace(main, []byte(wire), []byte("z0.Run(schema.All, z0.WithDecisionTables(nil), authOption())"), 1)
	for name, content := range map[string][]byte{"main.go": main, "auth.go": []byte(authGo)} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gocmd("mod", "tidy")
	if gomod, err := os.ReadFile(filepath.Join(dir, "go.mod")); err != nil || bytes.Contains(gomod, []byte("contrib/policy")) {
		t.Fatalf("the generated app requires contrib/policy (%v):\n%s", err, gomod)
	}
	gocmd("build", "-o", "app", ".")
	return dir, filepath.Join(dir, "app")
}

// pgFor makes a new database with the tables of the app, and returns its URL, or skips when no PostgreSQL answers.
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
	scripts := []string{sqlOf(t, dir, quickstart[2])}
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

// TestInitThenStartIsClosed: z0 init writes no policy document and names no owner, so the first start puts no table in force and says
// so (no Go rule); nobody reads the decision tables (an owner comes with init --owner), and the app's own resource is closed until a table
// names it. It runs the real init and the built app, so it needs the module cache and a PostgreSQL.
func TestInitThenStartIsClosed(t *testing.T) {
	dir, exe := builtInit(t)
	if _, err := os.Stat(filepath.Join(dir, "policy")); err == nil {
		t.Fatal("init wrote a policy directory")
	}
	dsn := pgFor(t, dir)
	url, stop := startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=warn")
	defer stop()
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	var seeded int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM decision_versions`).Scan(&seeded); err != nil || seeded != 0 {
		t.Fatalf("seeded versions with no owner: %d, %v", seeded, err)
	}
	a := api{t, url}
	for _, who := range []string{"ann", "bob"} {
		if code, _, _ := a.do(who, "GET", "/decision_versions", ""); code == 200 {
			t.Errorf("%s reads the decision tables, which have no owner", who)
		}
	}
	a.want(401, "", "GET", "/decision_versions", "")
	// no table names the invoice: it is closed, to its owner as well
	if code, _, _ := a.do("ann", "POST", "/invoices", `{"number":"A-1","issued":"2026-01-02","amount":"10.00"}`); code != 403 {
		t.Errorf("a create of an invoice with no table: %d, want 403", code)
	}
	if out := stop(); !strings.Contains(out, "no owner") {
		t.Errorf("the start does not say that the tables have no owner:\n%s", out)
	}
}

// TestInitOwnerThenStartServes: the app's own `init --owner ann` (the sub of ann's token, as given: the generated app has no user module)
// puts the first tables in force, so ann manages the decision tables and bob does not, and the start says nothing of a missing owner; the
// invoice stays closed until a table names it. It runs the built app, so it needs the module cache and a PostgreSQL.
func TestInitOwnerThenStartServes(t *testing.T) {
	dir, exe := builtInit(t)
	dsn := pgFor(t, dir)
	initApp := exec.Command(exe, "init", "--owner", "ann")
	initApp.Dir, initApp.Env = dir, append(os.Environ(), "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=warn")
	if out, err := initApp.CombinedOutput(); err != nil || !strings.Contains(string(out), "owner: ann") {
		t.Fatalf("init --owner ann: %v\n%s", err, out)
	}
	url, stop := startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=warn")
	defer stop()
	a := api{t, url}
	a.want(200, "ann", "GET", "/decision_versions", "")
	a.want(403, "bob", "GET", "/decision_versions", "")
	if code, _, _ := a.do("ann", "POST", "/invoices", `{"number":"A-1","issued":"2026-01-02","amount":"10.00"}`); code != 403 {
		t.Errorf("a create of an invoice with no table: %d, want 403", code)
	}
	if out := stop(); strings.Contains(out, "no owner") {
		t.Errorf("the start says the tables have no owner after init --owner:\n%s", out)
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
