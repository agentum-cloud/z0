// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/duties"
	"github.com/agentum-cloud/z0/pgtest"
)

// dockerOfTheTest answers the commands of docs/deploy.md: an image is the program that `go build` makes of the same files, a container a process of it with
// the variables of the file alone, read as Docker reads one, on the port that is published. The tools of PostgreSQL are those of its real image, which $DOCKER
// runs on the network of this machine, where the database of a test is. A flag that it does not know ends it.
const dockerOfTheTest = `#!/bin/sh
set -eu
is() { echo "$STUB/$1" | tr : -; }
command=$1; shift
case $command in
build)
	[ "$1 $3" = "--tag ." ]
	exec go build -o "$(is "$2")" . ;;
stop)
	[ "$1 $2" = "-t 120" ]
	pid=$(cat "$(is "$3").pid")
	kill -TERM "$pid"
	while kill -0 "$pid" 2>/dev/null; do sleep 0.1; done ;;
run)
	detach= name= at=127.0.0.1:0 stdin=
	while :; do
		case $1 in
		--rm) shift ;;
		--interactive) stdin=$1; shift ;;
		--detach) detach=1; shift ;;
		--name) name=$2; shift 2 ;;
		--restart) [ "$2" = unless-stopped ]; shift 2 ;;
		--publish) at=${2%:8080}; shift 2 ;;
		--env-file)
			while IFS= read -r line; do export "$line"; done <"$2"
			shift 2 ;;
		--*) echo "docker run $1?" >&2; exit 125 ;;
		*) break ;;
		esac
	done
	if [ "$1" = postgres:18 ]; then
        shift
        if pg_dump --version 2>/dev/null | grep -q 'PostgreSQL) 18[.]'; then exec "$@"; fi
        exec "$DOCKER" run --rm $stdin --network host --env DATABASE_URL --env Z0_INSTALLER_DATABASE_URL --env Z0_MIGRATOR_DATABASE_URL postgres:18.7 "$@"
    fi
	image=$(is "$1"); shift
	export Z0_LISTEN="$at"
	[ -n "$detach" ] || exec "$image" "$@"
	"$image" "$@" >"$(is "$name").log" 2>&1 &
	echo $! >"$(is "$name").pid" ;;
*) exit 125 ;;
esac
`

// putRules puts the table of the invoice in force with the rows that change makes of those there are.
func (a api) putRules(p person, change func(rows []any) []any) {
	a.t.Helper()
	a.putTable(p, func(table map[string]any) {
		rows, _ := table["rows"].([]any)
		table["rows"] = change(rows)
	})
}

// putTable puts the table of the invoice in force as change leaves it.
func (a api) putTable(p person, change func(table map[string]any)) {
	a.t.Helper()
	var list struct {
		Items []struct {
			Active string `json:"active_version_id"`
		}
	}
	if err := json.Unmarshal([]byte(a.want(200, p.token, "GET", "/decisions?resource=invoice", "")), &list); err != nil || len(list.Items) != 1 {
		a.t.Fatalf("the decisions of the invoice: %+v, %v", list, err)
	}
	var version struct{ Table map[string]any }
	if err := json.Unmarshal([]byte(a.want(200, p.token, "GET", "/decision_versions/"+list.Items[0].Active, "")), &version); err != nil {
		a.t.Fatal(err)
	}
	change(version.Table)
	table, err := json.Marshal(version.Table)
	if err != nil {
		a.t.Fatal(err)
	}
	a.chooses(p, "invoice", string(table))
}

// TestTheDeployPageRuns: the commands of docs/deploy.md, in their order, take what z0 init makes to a server, a second version with a new field in its place,
// and a third without a field that a rule names. Beside the page it asks that nobody is shut out: at each step the version that is to serve takes an
// invoice, also the old one on the tables of the new. Docker is dockerOfTheTest. PostgreSQL runs the commands of the page.
func TestTheDeployPageRuns(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	page := text(t, "../..", "docs/deploy.md")
	m, owner := madeShop(t), ownerOf(t)
	dsn, get := deployDatabase(t, page)
	stub := t.TempDir()
	m.add(t, "Z0_DEV_DATABASE_URL="+pgtest.Scratch(t, ""))
	db, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(t.Context()) }()

	ports := []string{freePort(t), freePort(t), freePort(t)}
	at := func(version int) api { return api{t, "http://localhost:" + ports[version-1]} }
	server := map[string]string{"DATABASE_URL": get("DATABASE_URL"), "Z0_CONTROL_DATABASE_URL": get("Z0_CONTROL_DATABASE_URL"), "PUBLIC_URL": at(1).base, "TRUSTED_PROXIES": "", "Z0_OWNER": owner, "APP_KEK": randomHex(32),
		"SMTP_URL": "smtp://127.0.0.1:1025?tls=off", "MAIL_FROM": "Shop <noreply@example.test>"}
	if smtp := os.Getenv("Z0_TEST_SMTP"); smtp != "" {
		server["SMTP_URL"] = "smtp://" + smtp + "?tls=off"
	}
	var lines []string
	_, listed, _ := strings.Cut(text(t, m.dir, ".env.example"), "a server sets these, and DATABASE_URL")
	table, _, _ := strings.Cut(page, "```sh")
	for _, v := range append(regexp.MustCompile(`(?m)^(\w+)=`).FindAllStringSubmatch(listed, -1), []string{"", "DATABASE_URL"}, []string{"", "Z0_CONTROL_DATABASE_URL"}) {
		value, ok := server[v[1]]
		if !ok || !strings.Contains(table, "`"+v[1]+"`") {
			t.Errorf("the page or this test does not know the variable %s of a server", v[1])
		}
		lines = append(lines, v[1]+"="+value)
	}
	put(t, filepath.Join(m.dir, ".env.server"), strings.Join(lines, "\n")+"\n")
	if out, err := exec.Command("git", "init", "--quiet", m.dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	hides := func(file string) { // a file with everything in it is taken by neither git nor the image
		t.Helper()
		if out, err := exec.Command("git", "-C", m.dir, "check-ignore", file).CombinedOutput(); err != nil {
			t.Errorf("git takes %q: %v %s", file, err, out)
		}
		if !slices.ContainsFunc(strings.Fields(text(t, m.dir, ".dockerignore")), func(p string) bool { ok, _ := filepath.Match(p, file); return ok }) {
			t.Errorf("the image takes %q", file)
		}
	}
	hides(".env.server")
	put(t, filepath.Join(m.dir, ".env.installer"), "Z0_INSTALLER_DATABASE_URL="+get("Z0_INSTALLER_DATABASE_URL")+"\nZ0_MIGRATOR_DATABASE_URL="+get("Z0_MIGRATOR_DATABASE_URL")+"\n")
	hides(".env.installer")
	put(t, filepath.Join(m.dir, ".env.migrator"), "Z0_MIGRATOR_DATABASE_URL="+get("Z0_MIGRATOR_DATABASE_URL")+"\n")
	hides(".env.migrator")
	if err := os.WriteFile(filepath.Join(stub, "docker"), []byte(dockerOfTheTest), 0o700); err != nil { // #nosec G306 -- a script of this test
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pids, _ := filepath.Glob(filepath.Join(stub, "*.pid"))
		for _, f := range pids {
			var pid int
			if _, err := fmt.Sscan(text(t, "", f), &pid); err == nil {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
			}
		}
	})
	sh := newShell(t, m.dir)
	docker, _ := exec.LookPath("docker")
	sh.run(`export DOCKER="` + docker + `" PATH="` + stub + `:$PATH" STUB="` + stub + `"`)

	var ann person
	made := 0
	sells := func(version int) { // the owner makes an invoice on the version, and finds it
		t.Helper()
		made++
		body := fmt.Sprintf(`{"customer":"D-%d","issued":"2026-01-02","amount":"10.00"}`, made)
		at(version).want(200, ann.token, "GET", "/invoices/"+member(t, at(version).want(201, ann.token, "POST", "/invoices", body), "id"), "")
	}
	// changes is what the page takes as done: the resource is changed, and its migration written by the commands of the README of the application
	changes := func(name, old, new string) {
		t.Helper()
		file := filepath.Join(m.dir, "z0", "schema", "invoice.go")
		was := text(t, "", file)
		if strings.Count(was, old) != 1 {
			t.Fatalf("the invoice of z0 init has no %q", old)
		}
		put(t, file, strings.Replace(was, old, new, 1))
		write, _ := m.commandsOf(t, name)
		if out := sh.run("{ " + write + "\n} 2>&1; echo exit=$?"); !strings.HasSuffix(out, "exit=0") {
			t.Fatalf("the migration %s: %s", name, out)
		}
	}
	const note, due = "		z0.Text(\"note\").Optional(),\n", "		z0.Date(\"due\").Optional(),\n"
	here := strings.NewReplacer("8081", ports[0], "8082", ports[1], "8083", ports[2])
	migration := regexp.MustCompile(`^cat (\S+) \| docker run --rm --interactive --env-file \.env\.migrator postgres:18 sh -c 'psql "\$Z0_MIGRATOR_DATABASE_URL" -v ON_ERROR_STOP=1 -1'$`)
	uuid := regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
	printed, backups, applied, checks := "", 0, 0, map[string]int{}
	for _, b := range blocksOf(page) {
		kind, block := b[0], b[1]
		switch files := migration.FindStringSubmatch(block); {
		case kind == "sql":
			continue // deployDatabase ran these as the two logins
		case kind == "text":
			if got, _, _ := strings.Cut(printed, "\nz0: check: 1 found"); uuid.ReplaceAllString(strings.TrimSuffix(got, "\nexit=0"), "") != uuid.ReplaceAllString(block, "") { // (the rest is on stderr)
				t.Errorf("the page shows\n%s\nand the command before it printed\n%s", block, printed)
			}
			continue
		case files != nil:
			if backups != applied { // (the first makes a new database, which has nothing to keep)
				t.Errorf("%d backups before migration %d of the page", backups, applied+1)
			}
			applied++
			paths, err := filepath.Glob(filepath.Join(m.dir, files[1]))
			if err != nil || len(paths) < 2 {
				t.Fatalf("%s: %q, %v", files[1], paths, err)
			}
			if out := sh.run("{ " + block + "\n} 2>&1; echo exit=$?"); !strings.HasSuffix(out, "exit=0") {
				t.Fatal(out)
			}
			if ann.token != "" { // the version that is up works on the new tables
				sells(applied - 1 + applied/3) // the first on the tables of the second, and the third when the column has gone
			}
			continue
		case strings.Contains(block, "pg_dump"):
			backups++
			_, file, _ := strings.Cut(block, `' > ../`) // beside the directory of the application, and named as git and the image leave out
			hides(file)
			if out := sh.run("{ " + block + "\n} 2>&1; echo exit=$?"); !strings.HasSuffix(out, "exit=0") {
				t.Fatal(out)
			}
			continue
		case strings.Contains(block, "build --tag shop:2"):
			changes("due", note, note+due)
		case strings.Contains(block, "build --tag shop:3"):
			at(2).putRules(ann, func(rows []any) []any { // a rule that an owner made since
				return append([]any{map[string]any{"key": "no-held", "then": map[string]any{"effect": "deny"}, "when": map[string]any{"all": []any{
					map[string]any{"field": "$request.action", "eq": "approve"}, map[string]any{"field": "note", "eq": "held"}}}}}, rows...)
			})
			sells(2)
			changes("drop_note", note, "")
		case strings.HasSuffix(block, "shop:3 check"):
			at(2).putRules(ann, func(rows []any) []any { return rows[1:] })
			sells(2)
		case strings.Contains(block, "stop -t 120"):
			sells(2)
		}
		printed = sh.run("{ " + here.Replace(block) + "\n} 2>&1; echo exit=$?")
		want := "exit=0"
		if image := regexp.MustCompile(`(shop:\d) check$`).FindStringSubmatch(block); image != nil {
			checks[image[1]]++
			if strings.Contains(block, "build") { // a rule that names what is gone
				want = "exit=1"
			}
		}
		if !strings.HasSuffix(printed, want) {
			logs, _ := filepath.Glob(filepath.Join(stub, "*.log"))
			t.Fatalf("%s\nprinted\n%s\nwant %s\n%s", block, printed, want, text(t, "", logs[len(logs)-1]))
		}
		// the second version is asked before its migration, after it, and on the way back, when a field of it is gone
		if strings.HasSuffix(block, "shop:2 check") && strings.Contains(printed, "the tables are not those of this program") != (checks["shop:2"] != 2) {
			t.Errorf("the check number %d of the second version says of the tables: %s", checks["shop:2"], printed)
		}
		switch {
		case strings.Contains(block, "--name shop-1"):
			ann = at(1).owner(gateInbox(), owner, "a horse of battery staples")
			at(1).want(403, ann.token, "GET", "/invoices", "")
			at(1).chooses(ann, "invoice", eachTheirOwn(t))
			sells(1)
		case strings.Contains(block, "--name shop-2"):
			sells(1) // both are up
			sells(2)
			at(2).want(201, ann.token, "POST", "/invoices", `{"customer":"with-due","issued":"2026-01-02","amount":"10.00","due":"2026-02-02"}`)
		case strings.Contains(block, "--name shop-3"):
			sells(2)
			sells(3)
			at(3).want(400, ann.token, "POST", "/invoices", `{"customer":"with-note","issued":"2026-01-02","amount":"10.00","note":"n"}`)
		case strings.Contains(block, "stop -t 120 shop-1"):
			if answered(at(1).base + "/healthz") {
				t.Error("the first version still answers")
			}
			sells(2)
		}
	}
	for _, version := range []string{"1", "2", "3"} { // (the third serves before its migration, whose trigger then knows a field more)
		log := text(t, stub, "shop-"+version+".log")
		if strings.Contains(log, "out of the trail") {
			t.Errorf("unexpected coverage warning: %s", log)
		}
		if strings.Contains(log, "the audit trail") {
			t.Errorf("the trail of version %s is not whole:\n%s", version, log)
		}
	}
	if applied != 3 || backups != 2 || checks["shop:2"] != 3 || checks["shop:3"] != 2 {
		t.Errorf("the page has %d migrations, %d backups and the checks %v; does this test still read it?", applied, backups, checks)
	}
	var columns []string
	if err := db.QueryRow(t.Context(), `SELECT array_agg(column_name::text) FROM information_schema.columns WHERE table_name = 'invoices'`).Scan(&columns); err != nil ||
		slices.Contains(columns, "note") || !slices.Contains(columns, "due") {
		t.Errorf("the columns of the invoice: %q, %v", columns, err)
	}
}

// The provider provisions a dedicated administrator. That role makes the database
// and installs the platform without superuser rights.
func deployDatabase(t *testing.T, page string) (string, func(string) string) {
	t.Helper()
	ctx := t.Context()
	provider := connect(t, pgtest.DSN())
	name := "z0_shop_" + randomHex(8)
	var statements []string
	for _, b := range blocksOf(page) {
		if b[0] == "sql" {
			statements = append(statements, strings.ReplaceAll(b[1], "shop", name))
		}
	}
	if len(statements) != 2 {
		t.Fatal(statements)
	}
	if _, err := provider.Exec(ctx, statements[0]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		defer func() { _ = provider.Close(ctx) }()
		for _, sql := range []string{"DROP DATABASE IF EXISTS " + name + " WITH (FORCE)", "DROP ROLE IF EXISTS " + name + "biz," + name + "ctl," + name + "mig," + name} {
			if _, err := provider.Exec(ctx, sql); err != nil {
				t.Error(err)
			}
		}
	})
	u, err := url.Parse(pgtest.DSN())
	if err != nil {
		t.Fatal(err)
	}
	password := randomHex(24)
	if err = pgx.BeginFunc(ctx, provider, func(tx pgx.Tx) error { return duties.RolePassword(ctx, tx, name, password, false) }); err != nil {
		t.Fatal(err)
	}
	admin := *u
	admin.User = url.UserPassword(name, password)
	installer := connect(t, admin.String())
	defer func() { _ = installer.Close(ctx) }()
	if _, err = installer.Exec(ctx, statements[1]); err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	admin.Path = u.Path
	env := map[string]string{"Z0_INSTALLER_DATABASE_URL": admin.String()}
	for k, suffix := range map[string]string{"DATABASE_URL": "biz", "Z0_CONTROL_DATABASE_URL": "ctl", "Z0_MIGRATOR_DATABASE_URL": "mig"} {
		login := *u
		login.User = url.UserPassword(name+suffix, randomHex(24))
		env[k] = login.String()
	}
	return u.String(), func(k string) string { return env[k] }
}
