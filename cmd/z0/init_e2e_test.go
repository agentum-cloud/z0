// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/pgtest"
)

const anInvoice = `{"customer":"A-1","issued":"2026-01-02","amount":"10.00"}`

// firstMinutes is what somebody does with a new application, at a, whose owner by the deploy is owner, and what others try: the owner gets in by the code
// of the mail and by nothing else, nobody signs up, and nobody may use the invoices, the owner neither, until she chooses a rule. Then z0 UI has the list. The
// owner writes an invoice and approves it; who comes by an invitation writes one too, does not see the owner's, and is refused the step that the rule keeps for an owner.
func firstMinutes(t *testing.T, a api, in inbox, owner string) (ann, bob person, invoice string) {
	t.Helper()
	const password = "a horse of battery staples"
	a.want(401, "", "POST", "/auth/login", `{"email":"`+owner+`","password":"none was chosen"}`)
	a.want(401, "", "POST", "/auth/login", `{"email":"`+owner+`","password":"password"}`)
	for _, client := range []string{``, `,"client_id":"web"`, `,"client_id":"z0"`} { // the address of the owner, by a stranger who is first
		a.want(404, "", "POST", "/auth/signup", `{"email":"`+owner+`","password":"`+password+`"`+client+`}`)
	}
	a.want(401, "", "GET", "/invoices", "")
	a.want(401, "", "GET", "/", "") // a program that opens the bare address; a person is led to the sign-in
	if door := a.page(person{}, "/"); !strings.Contains(door, "Sign in") {
		t.Errorf("the bare address, in a browser:\n%s", door)
	}
	a.want(403, "", "GET", "/healthz", "", "Host", "shop.example.com") // no name but that of PUBLIC_URL

	ann = a.owner(in, owner, password)
	for _, try := range [][2]string{{"GET", ""}, {"POST", anInvoice}} {
		if out := a.want(403, ann.token, try[0], "/invoices", try[1]); !strings.Contains(out, "no rule is in force for invoice") || strings.Contains(out, "No owner") {
			t.Errorf("the owner of a new application, before she chooses: %s", out)
		}
	}
	if page := a.page(ann, "/app"); !strings.Contains(page, `"closed":{"invoice":{`) {
		t.Errorf("the owner's page does not say that the invoices are closed:\n%s", page)
	}
	a.want(200, ann.token, "GET", "/users", "") // what the modules brought is open
	a.chooses(ann, "invoice", eachTheirOwn(t))
	if page := a.page(ann, "/app/invoices"); !strings.Contains(page, `"label":"Invoices"`) || !strings.Contains(page, `"name":"Shop"`) || !strings.Contains(page, owner) {
		t.Errorf("the page of the invoices, signed in:\n%s", page)
	}
	way := regexp.MustCompile(`under "(\w+)" in the menu, open \*\*(\w+)\*\*`).FindStringSubmatch(text(t, "../..", "docs/start.md"))
	if way == nil {
		t.Fatal("docs/start.md does not say where in the menu an invitation is made")
	}
	invites := regexp.MustCompile(`"group":"` + way[1] + `"[^\]]*"label":"` + way[2] + `"`)
	if page := a.page(ann, "/app"); !invites.MatchString(page) {
		t.Errorf("the owner does not find %q under %q:\n%s", way[2], way[1], page)
	}
	invoice = "/invoices/" + member(t, a.want(201, ann.token, "POST", "/invoices", anInvoice), "id")
	if out := a.want(200, ann.token, "POST", invoice+"/approve", `{}`, "If-Match", `"1"`); member(t, out, "status") != "approved" {
		t.Errorf("the owner approves: %s", out)
	}
	a.want(200, ann.token, "GET", "/settings", "")
	a.want(200, ann.token, "GET", "/decision_versions", "")

	bob = a.joins(in, ann, "bob."+owner, password)
	his := "/invoices/" + member(t, a.want(201, bob.token, "POST", "/invoices", strings.Replace(anInvoice, "A-1", "B-1", 1)), "id")
	if out := a.want(403, bob.token, "POST", his+"/approve", `{}`, "If-Match", `"1"`); !strings.Contains(out, `"row":"only-an-owner"`) {
		t.Errorf("another row refuses Bob: %s", out)
	}
	if list := a.want(200, bob.token, "GET", "/invoices", ""); strings.Contains(list, "A-1") || !strings.Contains(list, "B-1") {
		t.Errorf("what Bob sees: %s", list)
	}
	// the page of his invoice says whose step the next one is, in the words of the rule, and nobody but an owner is told who did what
	if doc := a.want(200, bob.token, "GET", his, "", "Accept", "application/vnd.z0+json"); !strings.Contains(doc, `"_refused":[{"decision":"who-may-use-invoices","name":"approve","row":"only-an-owner","sets":"status"}]`) {
		t.Errorf("Bob's invoice does not say whose step it is: %s", doc)
	}
	if doc := a.want(200, ann.token, "GET", invoice, "", "Accept", "application/vnd.z0+json"); strings.Contains(doc, `"patch":`) || strings.Contains(doc, `"delete":`) || strings.Contains(doc, `"_refused"`) {
		t.Errorf("an approved invoice offers what the rules refuse: %s", doc)
	}
	if out := a.want(200, ann.token, "GET", "/audits?resource=invoice&record_id="+strings.TrimPrefix(invoice, "/invoices/")+"&sort=-created_at", ""); !regexp.MustCompile(`"action":"approve".*"op":"create"`).MatchString(out) {
		t.Errorf("what the owner reads of the trail: %s", out)
	}
	if page := a.page(bob, "/app"); strings.Contains(page, `"system":true`) || strings.Contains(page, "audit") {
		t.Errorf("the menu of Bob has the group of the system, or his page speaks of the trail:\n%s", page)
	}
	if page := a.page(bob, "/app"); invites.MatchString(page) {
		t.Errorf("Bob is offered what he may not open:\n%s", page)
	}
	a.want(404, bob.token, "GET", invoice, "")
	for _, closed := range []string{"/invitations", "/decision_versions", "/settings", "/audits"} {
		a.want(403, bob.token, "GET", closed, "")
	}
	a.want(200, ann.token, "POST", his+"/approve", `{}`, "If-Match", `"1"`)
	a.opens(in, ann, bob, "mai."+owner, password)
	return ann, bob, invoice
}

// opens is the choice of the owner by which anybody makes an account, and what it is for the others: Bob may not make it, a customer comes in by the code of her
// mail once it is made, and nobody new does when it is taken back.
func (a api) opens(in inbox, ann, bob person, customer, password string) {
	a.t.Helper()
	var apps struct{ Items []struct{ ID string } }
	if err := json.Unmarshal([]byte(a.want(200, ann.token, "GET", "/oauth_clients", "")), &apps); err != nil || len(apps.Items) != 1 {
		a.t.Fatalf("the clients an owner sees: %+v, %v", apps, err)
	}
	door := "/oauth_clients/" + apps.Items[0].ID
	choose := func(mode string) {
		a.t.Helper()
		_, _, etag := a.do(ann.token, "GET", door, "")
		a.want(200, ann.token, "PATCH", door, `{"signup_mode":"`+mode+`"}`, "If-Match", etag)
	}
	signup := func(want int, email string) string {
		a.t.Helper()
		return a.want(want, "", "POST", "/auth/signup", `{"client_id":"web","email":"`+email+`","password":"`+password+`"}`)
	}
	a.want(403, bob.token, "GET", "/oauth_clients", "")
	if code, out, _ := a.do(bob.token, "PATCH", door, `{"signup_mode":"open"}`, "If-Match", `"1"`); code/100 != 4 {
		a.t.Errorf("somebody who is no owner opens the application: %d %s", code, out)
	}
	signup(404, customer)
	choose("open")
	challenge := member(a.t, signup(202, customer), "challenge")
	a.want(200, "", "POST", "/auth/otp/verify", `{"challenge":"`+challenge+`","email":"`+customer+`","purpose":"verify","code":"`+in.find(a.t, customer, aCode)+`"}`)
	mai := a.signIn(customer, password)
	if list := a.want(200, mai.token, "GET", "/invoices", ""); strings.Contains(list, "A-1") || strings.Contains(list, "B-1") {
		a.t.Errorf("what a customer sees: %s", list)
	}
	choose("invitation_only")
	signup(404, "late."+customer)
}

// ownerOf is an address that no other test gives, for they share an inbox.
func ownerOf(t *testing.T) string {
	return strings.ToLower(regexp.MustCompile(`\W`).ReplaceAllString(t.Name(), "-")) + "-" + randomHex(4) + "@example.test"
}

// TestTheFirstMinutes: the application of z0 init, on the migrations it wrote and with the variables of its .env, is used as firstMinutes says; the start
// finds nothing to warn of but the owner who has not come yet, who changed what is kept, and a second start has the same people and records.
func TestTheFirstMinutes(t *testing.T) {
	t.Parallel()
	m, owner := madeShop(t), ownerOf(t)
	dsn, over := m.database(t), map[string]string{"Z0_OWNER": owner}
	site, stop := m.start(t, m.exe(), dsn, "", over)
	a := api{t, site}
	ann, _, invoice := firstMinutes(t, a, gateInbox(), owner)
	id := a.idOf(ann, owner)
	log := stop()
	if want := "z0: nobody may use invoices yet: an owner opens /app and chooses who may\n"; strings.Count(log, want) != 1 {
		t.Errorf("the first start does not say who opens the invoices:\n%s", log)
	}
	for _, bad := range []string{"differ", "does not match", "no owner", "no user in", owner + ": ", "drift"} {
		if strings.Contains(log, bad) {
			t.Errorf("the start says %q:\n%s", bad, log)
		}
	}
	db, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(context.WithoutCancel(t.Context())) }()
	var trail string
	if err := db.QueryRow(t.Context(), `SELECT string_agg(op || coalesce(':' || action, ''), ' ' ORDER BY record_version) FROM audits WHERE resource = 'invoice' AND record_id = $1 AND created_by = $2`,
		strings.TrimPrefix(invoice, "/invoices/"), id).Scan(&trail); err != nil || trail != "create patch:approve" {
		t.Errorf("the trail of the invoice: %q, %v", trail, err)
	}
	site, stop = m.start(t, m.exe(), dsn, strings.TrimPrefix(site, "http://localhost:"), over)
	defer func() {
		if log := stop(); strings.Contains(log, "nobody may use") {
			t.Errorf("a start with a rule in force says that nobody may use the invoices:\n%s", log)
		}
	}()
	again := api{t, site}
	if out := again.want(200, again.signIn(owner, ann.password).token, "GET", invoice, ""); member(t, out, "status") != "approved" {
		t.Errorf("after a second start: %s", out)
	}
}

// TestTheMigrationOfInitIsTheGenerators: the files that init wrote reach the declarations of this checkout, the triggers of the trail aside, and the
// generator has nothing to add.
func TestTheMigrationOfInitIsTheGenerators(t *testing.T) {
	t.Parallel()
	m := madeShop(t)
	for command, want := range map[string]string{"migrate check": "", "migrate diff more": "no changes", "migrate lint": ""} {
		c := exec.Command(m.exe(), strings.Fields(command)...)
		c.Dir, c.Env = m.dir, m.environment(t, "", map[string]string{"Z0_DEV_DATABASE_URL": pgtest.Scratch(t, "")})
		if out, code := said(c); code != 0 || strings.TrimSpace(out) != want {
			t.Errorf("%s: exit %d, %q, want %q", command, code, out, want)
		}
	}
	m.goRun(t, "vet", "./...")
	m.goRun(t, "tool", "z0", "generate", "-check", "./z0/schema")
}

// TestTheStartIsRefused: with a variable missing, or with a value of the trial at an address that is not this machine's, the program ends before it asks
// for a database, and names the variable; a deployment whose values are its own goes on to the database.
func TestTheStartIsRefused(t *testing.T) {
	t.Parallel()
	m := madeShop(t)
	server := map[string]string{"PUBLIC_URL": "https://shop.example.com", "SMTP_URL": "smtps://u:p@smtp.example.com", "MAIL_FROM": "Shop <noreply@example.com>", "Z0_OWNER": "lan@example.com"}
	const unproxied = "TRUSTED_PROXIES is empty"
	for name, c := range map[string]struct {
		over map[string]string // beside .env, or beside server
		at   map[string]string
		want []string
	}{
		"no address":                       {map[string]string{"PUBLIC_URL": ""}, nil, []string{"PUBLIC_URL is"}},
		"an address that is a name":        {map[string]string{"PUBLIC_URL": "shop.example.com"}, nil, []string{"PUBLIC_URL is"}},
		"an address with a slash":          {map[string]string{"PUBLIC_URL": "http://localhost:8080/"}, nil, []string{"PUBLIC_URL is", "no slash"}},
		"an address with a path":           {map[string]string{"PUBLIC_URL": "http://localhost:8080/shop"}, nil, []string{"PUBLIC_URL is"}},
		"an address with a user":           {map[string]string{"PUBLIC_URL": "https://a@shop.example.com"}, server, []string{"PUBLIC_URL is"}},
		"another name beside it":           {map[string]string{"Z0_ALLOWED_HOSTS": "shop.example.com,www.example.com"}, server, []string{"Z0_ALLOWED_HOSTS", "deploy.go"}},
		"no key":                           {map[string]string{"APP_KEK": ""}, nil, []string{"APP_KEK"}},
		"half a key":                       {map[string]string{"APP_KEK": strings.Repeat("0", 32)}, nil, []string{"APP_KEK"}},
		"half a key of before":             {map[string]string{"APP_KEK_PREVIOUS": strings.Repeat("0", 32)}, nil, []string{"APP_KEK_PREVIOUS is not a key"}},
		"no mail server":                   {map[string]string{"SMTP_URL": ""}, nil, []string{"SMTP server"}},
		"the .env of the trial":            {map[string]string{"PUBLIC_URL": "https://shop.example.com", "SMTP_URL": "smtp://trial-inbox:1025?tls=off"}, nil, []string{"SMTP_URL (tls=off), MAIL_FROM (@example.test), Z0_OWNER (@example.test)"}},
		"the inbox of the trial":           {map[string]string{"SMTP_URL": "smtp://trial-inbox:1025?tls=off"}, server, []string{"still there: SMTP_URL (tls=off)\n"}},
		"the sender of the trial":          {map[string]string{"MAIL_FROM": "Shop <noreply@example.test>"}, server, []string{"still there: MAIL_FROM"}},
		"the owner of the trial":           {map[string]string{"Z0_OWNER": "lan@example.com, owner@example.test"}, server, []string{"still there: Z0_OWNER"}},
		"the trial, at a name like it":     {map[string]string{"PUBLIC_URL": "https://localhost.example.com"}, nil, []string{"value of the trial"}},
		"plain http to another machine":    {map[string]string{"PUBLIC_URL": "http://shop.example.com"}, server, []string{"PUBLIC_URL begins with https"}},
		"a proxy by its name":              {map[string]string{"TRUSTED_PROXIES": "10.0.0.5, proxy"}, server, []string{"TRUSTED_PROXIES", `"proxy"`}},
		"a deployment, with a database":    {nil, server, []string{"connect", unproxied}},
		"a deployment, behind a proxy":     {map[string]string{"TRUSTED_PROXIES": "10.0.0.5, 10.1.0.0/16,fd00::1", "Z0_ALLOWED_HOSTS": "shop.example.com"}, server, []string{"connect"}},
		"this machine by its number, also": {map[string]string{"PUBLIC_URL": "http://127.0.0.1:8080"}, nil, []string{"connect"}},
	} {
		over := map[string]string{}
		for _, more := range []map[string]string{c.at, c.over} {
			for k, v := range more {
				over[k] = v
			}
		}
		cmd := exec.Command(m.exe())
		cmd.Dir, cmd.Env = m.dir, m.environment(t, "postgres://nobody@127.0.0.1:1/none?connect_timeout=5", over)
		out, code := said(cmd)
		if code == 0 || slices.ContainsFunc(c.want, func(want string) bool { return !strings.Contains(out, want) }) {
			t.Errorf("%s: exit %d, want a refusal that says %q:\n%s", name, code, c.want, out)
		}
		if strings.Contains(out, unproxied) != slices.Contains(c.want, unproxied) {
			t.Errorf("%s: what the start says of the proxy:\n%s", name, out)
		}
		if key := variables(t, m.dir)["APP_KEK"]; strings.Contains(out, key) {
			t.Errorf("%s: the refusal shows the key", name)
		}
	}
}

// TestBehindAProxy: the application knows its visitors apart when TRUSTED_PROXIES names the proxy, so a stranger who tries passwords is told to wait and
// nobody else is. Without it they are one visitor, which is why the start says so.
func TestBehindAProxy(t *testing.T) {
	t.Parallel()
	m := madeShop(t)
	for proxies, want := range map[string]int{"127.0.0.1": 401, "": 429} {
		site, stop := m.start(t, m.exe(), m.database(t), "", map[string]string{"Z0_OWNER": ownerOf(t), "TRUSTED_PROXIES": proxies})
		if got := (api{t, site}).crowd(); got != want {
			t.Errorf("TRUSTED_PROXIES=%q: after the wrong passwords of a stranger somebody else is answered %d, want %d", proxies, got, want)
		}
		stop()
	}
}

// TestAnApplicationMovesToAnotherAddress: the lines that docs/identity.md gives for a move, put where it says, make the application of z0 init answer at both
// of its names, before PUBLIC_URL is the new one and after: the file that the browsers read says what the page shows, and the sign-in offers the passkeys of
// the old address. Any other name is refused as before, and the start says which file has to answer. On this machine the same program offers no passkey.
func TestAnApplicationMovesToAnotherAddress(t *testing.T) {
	t.Parallel()
	_, page, _ := strings.Cut(text(t, "../..", "docs/identity.md"), "\n#### An application that moves to another address\n")
	page, _, _ = strings.Cut(page, "\n#### ")
	blocks := blocksOf(page)
	if len(blocks) != 4 || blocks[0][0] != "go" || blocks[1][0] != "go" || blocks[2] != [2]string{"sh", "curl https://lan-shop.example.app/.well-known/webauthn"} || blocks[3][0] != "json" {
		t.Fatalf("the blocks of the page: %q", blocks)
	}
	m := madeShop(t)
	for file, change := range map[string][2]string{
		"main.go":   {"identity.WithAppName(name),", "identity.WithAppName(name), " + blocks[0][1] + ","},
		"deploy.go": {`return d, os.Setenv("Z0_ALLOWED_HOSTS", u.Hostname())`, blocks[1][1]},
	} {
		was := text(t, m.dir, file)
		if strings.Count(was, change[0]) != 1 {
			t.Fatalf("%s of z0 init has no %q", file, change[0])
		}
		put(t, filepath.Join(m.dir, file), strings.Replace(was, change[0], change[1], 1))
	}
	m.goRun(t, "build", "-o", "moved", ".")
	exe, dsn := filepath.Join(m.dir, "moved"), m.database(t)
	const before, after = "https://lan-shop.example.app", "https://lanshop.com"
	for _, address := range []string{before, after} {
		site, stop := m.start(t, exe, dsn, "", map[string]string{"PUBLIC_URL": address, "SMTP_URL": "smtps://u:p@smtp.example.com", "MAIL_FROM": "Shop <noreply@example.com>", "Z0_OWNER": "lan@example.com"})
		a := api{t, site}
		for _, name := range []string{"lan-shop.example.app", "lanshop.com"} {
			if file := a.want(200, "", "GET", "/.well-known/webauthn", "", "Host", name); strings.TrimSpace(file) != blocks[3][1] {
				t.Errorf("PUBLIC_URL %s, the file at %s: %s, and the page shows %s", address, name, file, blocks[3][1])
			}
			if login := a.want(200, "", "GET", "/login?return=/app", "", "Host", name); !strings.Contains(login, `id="passkey_form"`) {
				t.Errorf("PUBLIC_URL %s: the sign-in at %s offers no passkey", address, name)
			}
			if options := a.want(200, "", "POST", "/auth/login/passkey/options", "{}", "Host", name); member(t, options, "rpId") != "lan-shop.example.app" {
				t.Errorf("PUBLIC_URL %s: the options at %s: %s", address, name, options)
			}
		}
		a.want(403, "", "GET", "/.well-known/webauthn", "", "Host", "www.lanshop.com")
		if out := stop(); !strings.Contains(out, before+"/.well-known/webauthn") {
			t.Errorf("the start does not say which file has to answer:\n%s", out)
		}
	}
	site, stop := m.start(t, exe, dsn, "", nil)
	if login := (api{t, site}).want(200, "", "GET", "/login?return=/app", ""); strings.Contains(login, `id="passkey_form"`) {
		t.Error("a passkey is offered on this machine, whose address is not named")
	}
	stop()
}

// TestAgentsMDIsWhatAnInitAppRuns: the AGENTS.md init writes leads to the guide of the z0 the app uses, and an agent that follows the guide, and its map, on
// a new application, already in use, gets what it says: its resource, the migration that holds that table alone, and its test, which passes; the next start
// has the resource closed. Over MCP the agent saves the rule of the test, may not put it in force, and stops; the owner's yes opens the resource.
func TestAgentsMDIsWhatAnInitAppRuns(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the migration changes the schema
	m := madeShop(t)
	at := m.guide(t)
	guide := text(t, at, "AGENTS.md")
	blocks := map[string][]string{}
	for _, b := range regexp.MustCompile("(?s)```(go|json)\n(.*?)```").FindAllStringSubmatch(guide, -1) {
		blocks[b[1]] = append(blocks[b[1]], b[2])
	}
	if len(blocks["go"]) != 2 || len(blocks["json"]) != 1 {
		t.Fatalf("the guide has %d Go and %d JSON blocks, want a resource, a test with the rules, and what a rule on the writers adds to them", len(blocks["go"]), len(blocks["json"]))
	}
	// what a rule on the invoice adds to them is in the section that the map of the guide names for it
	_, section, _ := strings.Cut(text(t, at, "docs/policy-reference.md"), "\n### The record in an aggregate\n")
	section, _, _ = strings.Cut(section, "\n#")
	notMine := slices.DeleteFunc(blocksOf(section), func(b [2]string) bool { return b[0] != "json" || !strings.Contains(b[1], `"not-my-invoice"`) })
	if len(notMine) != 1 || !strings.Contains(guide, "`policy-reference`: The record in an aggregate") {
		t.Fatalf("%d blocks of the section on the record in an aggregate add to the rules of the guide, want 1, and the map leads there", len(notMine))
	}
	_, rules, _ := strings.Cut(blocks["go"][1], "const rules = `")
	rules, _, _ = strings.Cut(rules, "`")
	var entries []struct {
		Resource string
		Table    map[string]any
	}
	if err := json.Unmarshal([]byte(rules), &entries); err != nil || len(entries) != 2 || entries[1].Resource != "payment" {
		t.Fatalf("the rules of the test of the guide: %+v, %v", entries, err)
	}

	dsn, dev, owner := m.database(t), pgtest.Scratch(t, ""), ownerOf(t)
	over := map[string]string{"Z0_OWNER": owner, "Z0_DEV_DATABASE_URL": dev}
	site, stop := m.start(t, m.exe(), dsn, "", over)
	a, in := api{t, site}, gateInbox()
	const password = "a horse of battery staples"
	ann := a.owner(in, owner, password)
	a.chooses(ann, "invoice", eachTheirOwn(t))
	stop()

	for name, content := range map[string]string{"z0/schema/payment.go": blocks["go"][0], "payment_test.go": blocks["go"][1]} {
		put(t, filepath.Join(m.dir, name), content)
	}
	// README.md of the application has the commands that take a change to the database, for one that is called more
	m.add(t, "Z0_DEV_DATABASE_URL="+dev)
	exe, done := filepath.Join(m.dir, "app"), false
	for _, b := range blocksOf(text(t, m.dir, "README.md")) {
		lines, docker, found := strings.Cut(strings.ReplaceAll(b[1], "more", "payment"), "\ncat ")
		if !found {
			continue
		}
		if done = true; !strings.HasPrefix(docker, "z0/migrations/*_payment*.sql | docker compose exec") {
			t.Fatalf("what the database gets: cat %s", docker)
		}
		newShell(t, m.dir).run("set -e\n" + lines)
	}
	files, err := filepath.Glob(filepath.Join(m.dir, "z0", "migrations", "*_payment*.sql"))
	if err != nil || len(files) != 2 || !done {
		t.Fatalf("the commands of README.md wrote %q, %v", files, err)
	}
	aSecondApart(t, files)
	m.goRun(t, "build", "-o", exe, ".")
	app := func(args ...string) string {
		t.Helper()
		c := exec.Command(exe, args...)
		c.Dir, c.Env = m.dir, m.environment(t, dsn, over)
		out, code := said(c)
		if code != 0 {
			t.Fatalf("%v: exit %d\n%s", args, code, out)
		}
		return strings.TrimSpace(out)
	}
	file, trail := text(t, "", files[0]), text(t, "", files[1])
	if n := strings.Count(file, "CREATE TABLE"); n != 1 || !strings.Contains(file, `CREATE TABLE "payments"`) {
		t.Fatalf("the migration after the first makes %d tables, want payments alone:\n%s", n, file)
	}
	db, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(context.WithoutCancel(t.Context())) }()
	if _, err := db.Exec(t.Context(), file+trail); err != nil {
		t.Fatal(err)
	}
	app("migrate", "lint")
	app("migrate", "check")
	m.goRun(t, "test", "-count=1", ".")

	_, stop = m.start(t, exe, dsn, site[strings.LastIndex(site, ":")+1:], over)
	defer stop()
	ann = a.signIn(owner, password)
	bob := a.joins(in, ann, "bob."+owner, password)

	// the rule by the way of the guide: an agent of the owner over MCP finds the resource closed, saves the rule, is refused what puts it in force, and stops
	mcp := func(tool string, args map[string]any) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Result struct{ Content []struct{ Text string } }
		}
		if err := json.Unmarshal([]byte(a.want(200, ann.token, "POST", "/mcp", string(body), "Accept", "application/json, text/event-stream")), &out); err != nil || len(out.Result.Content) == 0 {
			t.Fatalf("%s %v: %+v, %v", tool, args, out, err)
		}
		return out.Result.Content[0].Text
	}
	made := func(list string, input map[string]any) string {
		t.Helper()
		out := mcp("run", map[string]any{"href": list, "control": "create", "input": input})
		var answer struct{ Document struct{ ID string } }
		if err := json.Unmarshal([]byte(out), &answer); err != nil || answer.Document.ID == "" {
			t.Fatalf("the agent creates in %s: %s", list, out)
		}
		return answer.Document.ID
	}
	closed := func(when string) {
		t.Helper()
		if out := mcp("open", map[string]any{"href": "/payments"}); !strings.Contains(out, "no rule is in force for payment") {
			t.Errorf("%s: the agent opens the payments: %s", when, out)
		}
		a.want(403, ann.token, "GET", "/payments", "")
	}
	closed("before there is a rule")
	if out := mcp("open", map[string]any{"href": "/decisions"}); !strings.Contains(out, `"_items":[{`) || !strings.Contains(out, `"evaluate":{`) { // where an agent looks for a rule first
		t.Errorf("the agent opens the rules: %.300s", out)
	}
	if out := mcp("open", map[string]any{"href": "/decisions?resource=payment"}); !strings.Contains(out, `"_items":[]`) {
		t.Errorf("the payment has a rule before the agent makes one: %s", out)
	}
	rule := made("/decisions", map[string]any{"name": "who-may-use-payments", "resource": "payment"})
	version := made("/decision_versions", map[string]any{"decision_id": rule, "table": entries[1].Table})
	closed("with the rule saved")
	if out := mcp("run", map[string]any{"href": "/decisions/" + rule, "control": "activate", "input": map[string]any{"active_version_id": version}, "version": "1"}); !strings.Contains(out, "waits for the approval of others") && !strings.Contains(out, "a-person-confirms") {
		t.Errorf("the agent puts its rule in force: %s", out)
	}
	closed("after the agent tried")
	a.want(200, ann.token, "POST", "/decisions/"+rule+"/activate", `{"active_version_id":"`+version+`"}`, "If-Match", `"1"`) // on the screen: "Put in force"
	if out := mcp("open", map[string]any{"href": "/payments"}); strings.Contains(out, "no rule is in force") {
		t.Errorf("after the person's yes: %s", out)
	}
	a.want(200, ann.token, "GET", "/payments", "")

	// the JSON block of the section on the record in an aggregate, added to the table: whoever wrote the invoice records no payment of it
	invoices, lastInvoice := 0, ""
	pay := func(want int, payer, writer person) string {
		t.Helper()
		invoices++
		lastInvoice = member(t, a.want(201, writer.token, "POST", "/invoices", strings.Replace(anInvoice, "A-1", fmt.Sprintf("B-%d", invoices), 1)), "id")
		return a.want(want, payer.token, "POST", "/payments", `{"amount":"10.00","invoice_id":"`+lastInvoice+`"}`)
	}
	// addTo puts a table in force with these inputs and, before its own rows, these rows
	addTo := func(resource string, table map[string]any, inputs, rows []any) {
		t.Helper()
		more := maps.Clone(table)
		more["rows"] = append(rows, table["rows"].([]any)...)
		if inputs != nil {
			more["inputs"] = inputs
		}
		body, err := json.Marshal(more)
		if err != nil {
			t.Fatal(err)
		}
		a.chooses(ann, resource, string(body))
	}
	payment, invoiceTable := entries[1].Table, map[string]any{}
	if err := json.Unmarshal([]byte(eachTheirOwn(t)), &invoiceTable); err != nil {
		t.Fatal(err)
	}
	pay(201, bob, bob)
	var kept int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM audits WHERE resource = 'payment' AND op = 'create'`).Scan(&kept); err != nil || kept != 1 {
		t.Errorf("the trail of the new resource has %d rows (%v), want the payment", kept, err)
	}
	var more struct{ Inputs, Rows []any }
	if err := json.Unmarshal([]byte(notMine[0][1]), &more); err != nil {
		t.Fatal(err)
	}
	addTo("payment", payment, more.Inputs, more.Rows)
	if refused := pay(403, bob, bob); !strings.Contains(refused, `"not-my-invoice"`) {
		t.Errorf("another row refused the payment: %s", refused)
	}
	pay(400, bob, ann) // unknown_reference: he cannot read her invoice
	addTo("invoice", invoiceTable, nil, []any{map[string]any{"key": "read", "then": map[string]any{"effect": "allow"},
		"when": map[string]any{"field": "$request.action", "eq": "get"}}})
	pay(201, bob, ann) // the rule is about the invoice named, though bob has written others
	pay(403, ann, ann)

	// the check of the first Go block, and the JSON block of the guide: whoever wrote the payment does not refund it
	a.want(422, bob.token, "POST", "/payments", `{"amount":"0.00","invoice_id":"`+lastInvoice+`"}`)
	pay(201, bob, ann)
	refund := func(want int, who person) string {
		t.Helper()
		id := member(t, a.want(201, bob.token, "POST", "/payments", `{"amount":"10.00","invoice_id":"`+lastInvoice+`"}`), "id")
		return a.want(want, who.token, "POST", "/payments/"+id+"/refund", `{}`, "If-Match", `"1"`)
	}
	refund(200, bob)
	var writers struct{ Rows []any }
	if err := json.Unmarshal([]byte(strings.ReplaceAll(blocks["json"][0], `"bob"`, `"`+a.idOf(ann, owner)+`"`)), &writers); err != nil {
		t.Fatal(err)
	}
	addTo("payment", payment, nil, writers.Rows)
	refund(200, ann) // the row that lets another person refund
	his := "/payments/" + member(t, a.want(201, bob.token, "POST", "/payments", `{"amount":"10.00","invoice_id":"`+lastInvoice+`"}`), "id")
	a.want(403, ann.token, "PATCH", his, `{"amount":"99.00","status":"refunded"}`, "If-Match", `"1"`) // and changes nothing of it in the same request
	if refused := refund(403, bob); !strings.Contains(refused, `"not-your-own"`) {
		t.Errorf("another row refused the refund: %s", refused)
	}
}

// TestTheFirstMinutesInABrowser is the page's own way through firstMinutes, in Chromium on http://localhost (bin/check --web-e2e asks for it): the forgotten
// password, the code of the inbox, the sign-in, an invoice and its action, an invitation, what the invited person is not offered and is told, and a rule that waits.
func TestTheFirstMinutesInABrowser(t *testing.T) {
	t.Parallel()
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("a browser test: bin/check --web-e2e runs it")
	}
	m, owner := madeShop(t), ownerOf(t)
	site, _ := m.start(t, m.exe(), m.database(t), "", map[string]string{"Z0_OWNER": owner})
	project := "first"
	if os.Getenv("Z0_UI_PICTURES") != "" { // the folder that contrib/ui/web/scripts/pictures.sh names
		project = "first-pictures"
	}
	c := exec.CommandContext(t.Context(), "pnpm", "exec", "playwright", "test", "--project="+project)
	c.Dir = "../../contrib/ui/web"
	c.Env = append(os.Environ(), "Z0_E2E_URL="+site, "Z0_E2E_OWNER="+owner, "Z0_E2E_INBOX="+string(gateInbox()))
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		t.Fatalf("the browser test: %v", err)
	}
}

// threeCommands is the first block of a document: how an application begins.
func threeCommands(t *testing.T, doc string) []string {
	t.Helper()
	_, rest, ok := strings.Cut(text(t, "../..", doc), "```sh\n")
	block, _, ok2 := strings.Cut(rest, "\n```")
	lines := strings.Split(block, "\n")
	if !ok || !ok2 || len(lines) != 3 || !slices.Equal(lines[1:], []string{"cd shop", "docker compose up"}) {
		t.Fatalf("the first block of %s is not the three commands:\n%s", doc, block)
	}
	return lines
}

// TestThePagesBeginAlike: the pages that say how an application begins say the same.
func TestThePagesBeginAlike(t *testing.T) {
	t.Parallel()
	want := threeCommands(t, "docs/start.md")
	if want[0] != "go run "+tool+"@latest init shop" {
		t.Errorf("the first command is %q", want[0])
	}
	if got := threeCommands(t, "docs/schema.md"); !slices.Equal(got, want) {
		t.Errorf("docs/schema.md begins with %q, docs/start.md with %q", got, want)
	}
}
