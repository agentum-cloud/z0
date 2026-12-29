// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/pgtest"
)

// oldShop builds the tagged starter, the application it writes and a helper for its upgrade.
func oldShop(t *testing.T, tag string) (made, string, string, func(string, string, ...string) string) {
	t.Helper()
	old, here := t.TempDir(), t.TempDir()
	if out, err := exec.Command("git", "-C", "../..", "rev-parse", "--verify", "--quiet", tag+"^{commit}").CombinedOutput(); err != nil {
		t.Skipf("no git history with the tag %s (a shallow clone or an export): %v %s", tag, err, out)
	}
	sh := func(dir, line string, env ...string) string {
		t.Helper()
		c := exec.Command("sh", "-ec", line)
		c.Dir, c.Env = dir, append(append(os.Environ(), "GOFLAGS="), env...)
		out, code := said(c)
		if code != 0 {
			t.Fatalf("%s: exit %d\n%s", line, code, out)
		}
		return out
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	sh(root, `git archive `+tag+` | tar -x -C "$OLD"`, "OLD="+old)
	sh(old, `go test -c -o init.test ./cmd/z0`)
	sh(here, `"$OLD/init.test" shop`, "OLD="+old, "Z0_TEST_INIT="+old) // as TestMain has it, then and now
	return made{filepath.Join(here, "shop")}, old, root, sh
}

// The old file is no longer linked. Even a changed file brings no draft and
// removing it changes no rule in force or answer of the running application.
func TestAnApplicationOfV080KeepsItsRules(t *testing.T) {
	t.Parallel()
	const tag = "v0.8.0"
	m, old, root, sh := oldShop(t, tag)
	exe := filepath.Join(m.dir, "app")
	sh(m.dir, `go build -o app .`)

	pgtest.Own(t) // the migration changes the schema
	dsn, owner, in := m.database(t), ownerOf(t), gateInbox()
	over := map[string]string{"Z0_OWNER": owner}
	site, stop := m.start(t, exe, dsn, "", over)
	port := site[strings.LastIndex(site, ":")+1:]
	a := api{t, site}
	const password = "a horse of battery staples"
	bills := func(who person) string { // (an invoice had a number then, which no two have)
		t.Helper()
		return "/invoices/" + member(t, a.want(201, who.token, "POST", "/invoices", `{"number":"N-`+randomHex(6)+`","issued":"2026-01-02","amount":"10.00"}`), "id")
	}
	ann := a.owner(in, owner, password)
	bob := a.joins(in, ann, "bob."+owner, password)
	invoice := bills(ann)
	db := connect(t, dsn)
	defer func() { _ = db.Close(t.Context()) }()
	// rules are those in force, each with its version, and drafts how many versions the rule of the invoice has beside it
	rules := func() (inForce string, drafts int) {
		t.Helper()
		if err := db.QueryRow(t.Context(), `SELECT string_agg(resource || ' ' || active_version_id, ', ' ORDER BY resource),
			(SELECT count(*) - 1 FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'invoice')
			FROM decisions WHERE resource IN ('invoice', 'user', 'invitation', 'session', 'setting', 'audit', 'decision', 'decision_version')`).Scan(&inForce, &drafts); err != nil {
			t.Fatal(err)
		}
		return inForce, drafts
	}
	holds := func(when string) {
		t.Helper()
		ann, bob = a.signIn(owner, password), a.signIn(bob.email, password)
		his := bills(bob)
		if out := a.want(403, bob.token, "POST", his+"/approve", `{}`, "If-Match", `"1"`); !strings.Contains(out, `"row":"only-an-owner-approves"`) {
			t.Errorf("%s: another row refuses Bob: %s", when, out)
		}
		a.want(404, bob.token, "GET", invoice, "")
		a.want(200, ann.token, "POST", his+"/approve", `{}`, "If-Match", `"1"`)
	}
	holds("before the upgrade")
	was, none := rules()
	if strings.Count(was, ",") != 7 || none != 0 {
		t.Fatalf("the rules of %s: %s, and %d drafts of the invoice", tag, was, none)
	}
	stop()

	// the upgrade: this checkout in go.mod, and the migration by the commands of the README that the application has
	m.add(t, "Z0_DEV_DATABASE_URL="+pgtest.Scratch(t, ""))
	mod := strings.ReplaceAll(text(t, m.dir, "go.mod"), old, root)
	put(t, filepath.Join(m.dir, "go.mod"), mod)
	program, seed := text(t, m.dir, "main.go"), text(t, m.dir, "policy/seed.json")
	without := strings.NewReplacer("\t_ \"embed\"\n", "", "//go:embed policy/seed.json\nvar seed []byte\n", "", ", z0.WithSeed(seed), z0.WithSeed(d.client())", "").Replace(program)
	if strings.Contains(without, "WithSeed") || strings.Contains(without, "embed") {
		t.Fatalf("the program without its file:\n%s", without)
	}
	put(t, filepath.Join(m.dir, "main.go"), without)
	sh(m.dir, `go mod tidy`)
	_, commands, _ := strings.Cut(text(t, m.dir, "README.md"), "\ngo generate ./...\n")
	commands, docker, found := strings.Cut(commands, "\ncat ")
	if !found || !strings.HasPrefix(docker, "z0/migrations/*_more*.sql | docker compose exec") {
		t.Fatalf("the README of %s has no commands for a change", tag)
	}
	sh(m.dir, commands)
	files, err := filepath.Glob(filepath.Join(m.dir, "z0", "migrations", "*_more*.sql"))
	if err != nil || len(files) != 2 {
		t.Fatalf("the migrations of the upgrade: %q, %v", files, err)
	}
	if err := pgx.BeginFunc(t.Context(), db, func(tx pgx.Tx) error {
		for _, f := range files {
			if _, err := tx.Exec(t.Context(), text(t, "", f)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		when, seed string
		drafts     int
	}{
		{"after the upgrade", seed, 0},
		{"with the file changed", strings.Replace(seed, `"your-own"`, `"their-own"`, 1), 0},
		{"with no file", "", 0},
	} {
		if put(t, filepath.Join(m.dir, "policy", "seed.json"), c.seed); c.seed == "" {
			if err := os.RemoveAll(filepath.Join(m.dir, "policy")); err != nil {
				t.Fatal(err)
			}
		}
		sh(m.dir, `go build -o app .`)
		_, stop := m.start(t, exe, dsn, port, over)
		holds(c.when)
		if now, drafts := rules(); now != was || drafts != c.drafts {
			t.Errorf("%s the rules in force are\n%s\nand were\n%s\nwith %d drafts of the invoice, want %d", c.when, now, was, drafts, c.drafts)
		}
		if log := stop(); strings.Contains(log, "nobody may use") || strings.Contains(log, "no table: invoices") {
			t.Errorf("%s the start says that the invoices are closed:\n%s", c.when, log)
		}
	}
}

// The tagged starter runs with its own migration and a pending invitation.
// The first declaration after the upgrade must not change even a draft or
// queue an event. The same wait then ends once, when the person accepts.
func TestAnApplicationOfV0100KeepsItsRules(t *testing.T) {
	t.Parallel()
	m, old, root, sh := oldShop(t, "v0.10.0")
	pgtest.Own(t)
	exe := filepath.Join(m.dir, "app")
	sh(m.dir, `go build -o app .`)
	dsn, owner, in := m.database(t), ownerOf(t), gateInbox()
	over := map[string]string{"Z0_OWNER": owner}
	site, stop := m.start(t, exe, dsn, "", over)
	a := api{t, site}
	const password = "a horse of battery staples"
	ann := a.owner(in, owner, password)
	a.chooses(ann, "invoice", eachTheirOwn(t))
	invoice := "/invoices/" + member(t, a.want(201, ann.token, "POST", "/invoices", anInvoice), "id")
	email := "cy." + owner
	invitation := member(t, a.want(201, ann.token, "POST", "/invitations", `{"email":"`+email+`"}`), "id")
	link, err := url.Parse(in.find(t, email, aLetter))
	if err != nil {
		t.Fatal(err)
	}
	db := connect(t, dsn)
	defer func() { _ = db.Close(t.Context()) }()
	wait := func(status string) string {
		t.Helper()
		var id, got string
		for deadline := time.Now().Add(pgtest.Patience); ; time.Sleep(50 * time.Millisecond) {
			if err := db.QueryRow(t.Context(), `SELECT coalesce(string_agg(w.id::text, ','), ''), coalesce(string_agg(w.status || '/' || r.status, ','), '')
                FROM flow_waits w JOIN flow_runs r ON r.id = w.flow_run_id WHERE w.record_id = $1`, invitation).Scan(&id, &got); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(got, status) && !strings.Contains(got, ",") {
				return id
			}
			if time.Now().After(deadline) {
				t.Fatalf("the invitation has waits %q in %q, want %q", id, got, status)
			}
		}
	}
	waiting := wait("waiting/")
	stop()

	m.add(t, "Z0_DEV_DATABASE_URL="+pgtest.Scratch(t, ""))
	upgradeShop(t, m, old, root, sh)
	sh(m.dir, "set -a; . ./.env; go run . migrate diff sealed && go run . migrate lint -n 1 && go run . migrate check")
	files, err := filepath.Glob(filepath.Join(m.dir, "z0/migrations/*_sealed.sql"))
	if err != nil || len(files) != 1 {
		t.Fatalf("sealed migration: %v %v", files, err)
	}
	for _, f := range files {
		if _, err := db.Exec(t.Context(), text(t, "", f)); err != nil {
			t.Fatal(err)
		}
	}
	sh(m.dir, `go build -o app .`)
	rows := func(table string) string {
		t.Helper()
		var contents string
		if err := db.QueryRow(t.Context(), `SELECT jsonb_agg(to_jsonb(r) ORDER BY to_jsonb(r))::text FROM `+table+` r`).Scan(&contents); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		return contents
	}
	was := map[string]string{}
	for _, table := range []string{"decisions", "decision_versions", "flows", "flow_versions", "flow_runs", "flow_waits", "z0_owner", "oauth_clients", "z0_outbox"} {
		was[table] = rows(table)
	}
	init := exec.CommandContext(t.Context(), exe, "init", "--owner", owner)
	init.Dir, init.Env = m.dir, m.environment(t, dsn, map[string]string{"PUBLIC_URL": site, "Z0_OWNER": owner})
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("declare the same owner: %v: %s", err, out)
	}
	// Each new platform row is offered once, without touching the versions or pointers already there.
	var unchanged string
	var flows, clients int
	if err := db.QueryRow(t.Context(), `SELECT
		jsonb_agg(to_jsonb(v) ORDER BY to_jsonb(v)) FILTER (WHERE offer IS NULL)::text,
		count(*) FILTER (WHERE offer='flow_version'), count(*) FILTER (WHERE offer='oauth_client')
		FROM decision_versions v CROSS JOIN LATERAL (SELECT (
			SELECT d.resource FROM decisions d WHERE d.id=v.decision_id AND d.active_version_id<>v.id
			AND v.reason='offered by the start: the table of z0' AND v.deleted_at IS NULL
			AND ((d.resource='flow_version' AND v."table"::text LIKE '%"requirements"%')
				OR (d.resource='oauth_client' AND v."table"->'rows' @> '[{"key":"people-find-assistants"}]'::jsonb))
			AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements($1::jsonb) x WHERE x->>'id'=v.id::text)) AS offer) q`, was["decision_versions"]).Scan(&unchanged, &flows, &clients); err != nil || flows != 1 || clients != 1 || unchanged != was["decision_versions"] {
		t.Errorf("upgrade: %d flow offers, %d client offers, previous versions unchanged %t: %v", flows, clients, unchanged == was["decision_versions"], err)
	}
	was["decision_versions"] = rows("decision_versions")
	for table, before := range was {
		if rows(table) != before {
			t.Errorf("the upgrade changed %s", table)
		}
	}
	_, stop = m.start(t, exe, dsn, site[strings.LastIndex(site, ":")+1:], over)
	defer stop()
	a.want(200, ann.token, "GET", invoice, "")
	a.want(204, "", "POST", "/auth/invitations/accept", `{"token":"`+link.Query().Get("token")+`","client_id":"`+link.Query().Get("client_id")+`","password":"`+password+`"}`)
	if ended := wait("matched/completed"); ended != waiting {
		t.Fatalf("the wait %q ended as %q", waiting, ended)
	}
	a.want(404, a.signIn(email, password).token, "GET", invoice, "")
}

func withoutClientSeed(main string) string {
	return strings.NewReplacer("WithPagesClient", "WithOwnClient", ", z0.WithSeed(d.client())", "").Replace(main)
}

// Follow the changes in the changelog in the files the application already has.
func upgradeShop(t *testing.T, m made, old, root string, sh func(string, string, ...string) string) {
	t.Helper()
	put(t, filepath.Join(m.dir, "go.mod"), strings.ReplaceAll(text(t, m.dir, "go.mod"), old, root))
	main := withoutClientSeed(text(t, m.dir, "main.go"))
	put(t, filepath.Join(m.dir, "main.go"), main)
	deploy, client, _ := strings.Cut(text(t, m.dir, "deploy.go"), "// client is ")
	_, tail, ok := strings.Cut(client, "func must")
	if !ok {
		t.Fatal("cannot find the client's seed")
	}
	put(t, filepath.Join(m.dir, "deploy.go"), strings.Replace(deploy, `"encoding/json"`, "", 1)+"func must"+tail)
	sh(m.dir, "go mod tidy && go generate ./...")
}

func TestAnAddedColumnMustBeCopiedBeforeTheUpgrade(t *testing.T) {
	t.Parallel()
	m, old, root, sh := oldShop(t, "v0.10.0")
	m.add(t, "Z0_DEV_DATABASE_URL="+pgtest.Scratch(t, ""))
	file := filepath.Join(m.dir, "main.go")
	main := text(t, m.dir, "main.go")
	put(t, file, strings.Replace(main, "z0.Run(schema.All,", "z0.Run(append(schema.All, OAuthClient{}),", 1)+`
type OAuthClient struct{ identity.OAuthClient }
func (c OAuthClient) Fields() []z0.Field {
	return append(c.OAuthClient.Fields(), z0.String("contact").Optional())
}
`)
	const env = "set -a; . ./.env; "
	sh(m.dir, env+"go run . migrate diff contact")
	upgradeShop(t, m, old, root, sh)
	for _, cmd := range []string{"check", "ddl"} {
		out := sh(m.dir, env+"if go run . "+cmd+" 2>&1; then exit 1; fi")
		for _, word := range []string{"OAuthClient", "copy", "current version", "migrate lint -n 1"} {
			if !strings.Contains(out, word) {
				t.Errorf("%s: missing %q in %s", cmd, word, out)
			}
		}
	}
	// Without the embedding type the next file drops contact. Never apply it.
	put(t, file, withoutClientSeed(main))
	sh(m.dir, env+"go run . migrate diff sealed")
	out := sh(m.dir, env+"if go run . migrate lint -n 1 2>&1; then exit 1; fi")
	for _, word := range []string{"sealed.sql", "DS103", "contact"} {
		if !strings.Contains(out, word) {
			t.Errorf("lint: missing %q in %s", word, out)
		}
	}
}
