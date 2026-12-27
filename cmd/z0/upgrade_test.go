// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/pgtest"
)

// TestAnApplicationOfV080KeepsItsRules: what z0 init of v0.8.0 made has its rules in a file, policy/seed.json. It is made and started by the program of the
// tag, used, and brought to this checkout by the commands of its own README. The rules in force are the ones that were, to the version, and so are the answers:
// with the file as it is, with a file that somebody has changed, which is offered and not in force, and with none, as a new application has. The start says
// nowhere that something is closed that was open.
func TestAnApplicationOfV080KeepsItsRules(t *testing.T) {
	t.Parallel()
	const tag = "v0.8.0"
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
	m := made{filepath.Join(here, "shop")}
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

	program, seed := text(t, m.dir, "main.go"), text(t, m.dir, "policy/seed.json")
	without := strings.NewReplacer("\t_ \"embed\"\n", "", "//go:embed policy/seed.json\nvar seed []byte\n", "", "z0.WithSeed(seed), ", "").Replace(program)
	if strings.Contains(without, "seed)") || strings.Contains(without, "embed") {
		t.Fatalf("the program without its file:\n%s", without)
	}
	for _, c := range []struct {
		when, program, seed string
		drafts              int
	}{
		{"after the upgrade", program, seed, 0},
		{"with the file changed", program, strings.Replace(seed, `"your-own"`, `"their-own"`, 1), 1},
		{"with no file", without, "", 1},
	} {
		put(t, filepath.Join(m.dir, "main.go"), c.program)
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
