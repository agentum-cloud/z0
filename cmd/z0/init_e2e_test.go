// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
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
	if out := a.want(403, bob.token, "POST", his+"/approve", `{}`, "If-Match", `"1"`); !strings.Contains(out, `"row":"default"`) {
		t.Errorf("expected a default refusal for Bob: %s", out)
	}
	if list := a.want(200, bob.token, "GET", "/invoices", ""); strings.Contains(list, "A-1") || !strings.Contains(list, "B-1") {
		t.Errorf("what Bob sees: %s", list)
	}
	// the page of his invoice says which step is refused, and nobody but an owner is told who did what
	if doc := a.want(200, bob.token, "GET", his, "", "Accept", "application/vnd.z0+json"); !strings.Contains(doc, `"_refused":[{"decision":"who-may-use-invoices","name":"approve","row":"default","sets":"status"}]`) {
		t.Errorf("Bob's invoice does not say the step is refused: %s", doc)
	}
	if doc := a.want(200, ann.token, "GET", invoice, "", "Accept", "application/vnd.z0+json"); strings.Contains(doc, `"patch":`) || strings.Contains(doc, `"delete":`) || strings.Contains(doc, `"_refused"`) {
		t.Errorf("an approved invoice offers what the rules refuse: %s", doc)
	}
	if out := a.want(200, ann.token, "GET", "/audits?resource=invoice&record_id="+strings.TrimPrefix(invoice, "/invoices/")+"&sort=-created_at", ""); !regexp.MustCompile(`"action":"approve".*"op":"create"`).MatchString(out) {
		t.Errorf("what the owner reads of the trail: %s", out)
	}
	// The scope picker carries the same codes as public discovery, including audits:read.
	// Only that exact list may mention the trail on Bob's page.
	var discovery struct {
		Scopes json.RawMessage `json:"scopes_supported"`
	}
	doc := a.want(200, "", "GET", "/.well-known/oauth-authorization-server", "")
	if err := json.Unmarshal([]byte(doc), &discovery); err != nil || len(discovery.Scopes) == 0 {
		t.Fatalf("missing public scopes in discovery: %v", err)
	}
	page := a.page(bob, "/app")
	before, after, found := strings.Cut(page, `"scopes":`+string(discovery.Scopes))
	if !found || strings.Contains(page, `"system":true`) || strings.Contains(before+after, "audit") {
		t.Error("Bob's page must show the public scope list and no system menu or other mention of the trail")
	}
	if invites.MatchString(page) {
		t.Error("Bob is offered what he may not open")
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
	// The only client is the sign-in page, which is not an assistant.
	var staff struct{ Items []struct{ ID string } }
	if err := json.Unmarshal([]byte(a.want(200, bob.token, "GET", "/oauth_clients", "")), &staff); err != nil || staff.Items == nil || len(staff.Items) != 0 {
		a.t.Errorf("clients visible to staff: %+v, %v", staff, err)
	}
	a.want(404, bob.token, "GET", door, "")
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

// ownerOf is an address that no other test gives, for they share an inbox. (The x: eight random digits by themselves are read as the code of a mail.)
func ownerOf(t *testing.T) string {
	return strings.ToLower(regexp.MustCompile(`\W`).ReplaceAllString(t.Name(), "-")) + "-x" + randomHex(4) + "@example.test"
}

// The activity report stays closed when the owner opens invoices.
func shopNotice(t *testing.T, log, resources string) {
	t.Helper()
	want := "z0: nobody may use " + resources + " yet: an owner opens /app and chooses who may\n"
	if strings.Count(log, "z0: nobody may use ") != 1 || !strings.Contains(log, want) {
		t.Errorf("want %q in the start log:\n%s", want, log)
	}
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
	shopNotice(t, log, "invoices, mcp_activities")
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
	defer func() { shopNotice(t, stop(), "mcp_activities") }()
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
	for command, want := range map[string]string{"migrate check": "", "migrate diff more": "no changes", "migrate lint": "z0: lint does not read a DO block or a function body."} {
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

// controls is what the database dsn holds of the rules and the flows, who may do what and what happens by itself, one line each, an id for an id: each start draws its own.
func controls(t *testing.T, dsn string) (all string) {
	t.Helper()
	db, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(context.WithoutCancel(t.Context())) }()
	if err := db.QueryRow(t.Context(), `SELECT string_agg(regexp_replace(line, '\m[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}\M', 'id', 'g'), E'\n' ORDER BY line) FROM (
		SELECT format('rule %s of %s, in force %s, taken away %s: %s %s', d.name, d.resource, v.id = d.active_version_id, d.deleted_at IS NOT NULL OR v.deleted_at IS NOT NULL, v.reason, v."table")
			FROM decisions d LEFT JOIN decision_versions v ON v.decision_id = d.id
		UNION ALL SELECT format('flow %s, in force %s, taken away %s: %s', f.name, v.id = f.active_version_id, f.deleted_at IS NOT NULL OR v.deleted_at IS NOT NULL, v.definition)
			FROM flows f LEFT JOIN flow_versions v ON v.flow_id = f.id
		UNION ALL SELECT format('%s runs, %s requests of an approval, %s keys', (SELECT count(*) FROM flow_runs), (SELECT count(*) FROM approval_requests), (SELECT count(*) FROM api_keys))
		) f(line)`).Scan(&all); err != nil || strings.Count(all, "\nrule ") < 5 {
		t.Fatalf("the rules and the flows of the database: %v\n%s", err, all)
	}
	return all
}

// TestAgentsMDIsWhatAnInitAppRuns: the AGENTS.md init writes leads to the guide of the z0 the app uses, and an agent that follows the guide on a new application,
// already in use, gets what it says: its resource, the quick check, the migration that holds that table alone, and its test, which passes. The next start has the
// resource closed, and the rules and the flows of the application are those of one that nobody touched. Once the owner has chosen, the steps are those that were declared.
func TestAgentsMDIsWhatAnInitAppRuns(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the migration changes the schema
	m, untouched := madeShop(t), madeShop(t)
	guide, blocks := text(t, m.guide(t), "AGENTS.md"), map[string][]string{}
	for _, b := range blocksOf(guide) {
		blocks[b[0]] = append(blocks[b[0]], b[1]+"\n")
	}
	if len(blocks["go"]) != 2 || len(blocks["sh"]) != 2 || len(blocks) != 2 {
		t.Fatalf("the guide has the blocks %q, want a resource and its test, the quick check and how a page is read", blocks)
	}
	quick := func() (string, int) {
		c := exec.Command("sh", "-c", blocks["sh"][0])
		c.Dir, c.Env = m.dir, append(os.Environ(), "GOFLAGS=", "GOPROXY=off")
		return said(c)
	}

	dsn, dev, owner := m.database(t), pgtest.Scratch(t, ""), ownerOf(t)
	over := map[string]string{"Z0_OWNER": owner, "Z0_DEV_DATABASE_URL": dev}
	site, stop := m.start(t, m.exe(), dsn, "", over)
	a := api{t, site}
	const password = "a horse of battery staples"
	a.owner(gateInbox(), owner, password)
	stop()

	schema := filepath.Join(m.dir, "z0", "schema", "repair.go")
	put(t, schema, strings.Replace(blocks["go"][0], `.From("repairing")`, `.From("mended")`, 1))
	if out, code := quick(); code == 0 || !strings.Contains(out, "mended") {
		t.Errorf("the quick check lets a step begin at a state that is none: exit %d\n%s", code, out)
	}
	put(t, schema, blocks["go"][0])
	put(t, filepath.Join(m.dir, "repair_test.go"), blocks["go"][1])
	if out, code := quick(); code != 0 {
		t.Fatalf("the quick check of the resource of the guide: exit %d\n%s", code, out)
	}
	m.add(t, "Z0_DEV_DATABASE_URL="+dev)
	files := m.writes(t, "repair")
	file, trail := text(t, "", files[0]), text(t, "", files[1])
	if n := strings.Count(file, "CREATE TABLE"); n != 1 || !strings.Contains(file, `CREATE TABLE "repairs"`) {
		t.Fatalf("the migration after the first makes %d tables, want repairs alone:\n%s", n, file)
	}
	db, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	login, ok := runtimeLogins.Load(dsn)
	if !ok {
		t.Fatal("missing the migrator of the generated application")
	}
	migrator := connect(t, login.(func(string) string)("Z0_MIGRATOR_DATABASE_URL"))
	defer func() { _ = migrator.Close(t.Context()) }()
	if _, err = migrator.Exec(t.Context(), file+trail); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(m.dir, "app")
	m.goRun(t, "build", "-o", exe, ".")
	for _, command := range []string{"migrate lint", "migrate check"} {
		c := exec.Command(exe, strings.Fields(command)...)
		c.Dir, c.Env = m.dir, m.environment(t, dsn, over)
		if out, code := said(c); code != 0 {
			t.Fatalf("%s: exit %d\n%s", command, code, out)
		}
	}
	test := exec.Command("go", "test", "-count=1", ".")
	test.Dir, test.Env = m.dir, append(os.Environ(), "Z0_TEST_PG="+pgtest.DSN(), "GOPROXY=off", "GOFLAGS=")
	if out, err := test.CombinedOutput(); err != nil {
		t.Fatalf("guide test: %v %s", err, out)
	}

	_, stop = m.start(t, exe, dsn, site[strings.LastIndex(site, ":")+1:], over)
	defer stop()
	other := untouched.database(t)
	_, stopOther := untouched.start(t, untouched.exe(), other, "", over)
	stopOther()
	if got, want := controls(t, dsn), controls(t, other); got != want {
		t.Errorf("the application of the agent has the rules and the flows\n%s\nand one that nobody touched has\n%s", got, want)
	}
	ann := a.signIn(owner, password)
	const repair = `{"code":"R-1","description":"screen"}`
	if out := a.want(403, ann.token, "POST", "/repairs", repair); !strings.Contains(out, "until an owner chooses in the application who may use it: nothing in the code has to change") {
		t.Errorf("the closed resource says %s", out)
	}
	a.chooses(ann, "repair", `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}]}`)
	ticket := "/repairs/" + member(t, a.want(201, ann.token, "POST", "/repairs", repair), "id")
	var creates int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM audits WHERE resource = 'repair' AND op = 'create' AND record_id = $1`, strings.TrimPrefix(ticket, "/repairs/")).Scan(&creates); err != nil || creates != 1 {
		t.Errorf("the trail has %d creates for %s, want one: %v", creates, ticket, err)
	}
	if code, out, _ := a.do(ann.token, "POST", ticket+"/finish", `{}`, "If-Match", `"1"`); code/100 != 4 {
		t.Errorf("a ticket is finished that nobody has begun: %d %s", code, out)
	}
	if code, out, _ := a.do(ann.token, "PATCH", ticket, `{"status":"finished"}`, "If-Match", `"1"`); code/100 != 4 {
		t.Errorf("the status changes without an action: %d %s", code, out)
	}
	a.want(200, ann.token, "POST", ticket+"/start", `{}`, "If-Match", `"1"`)
	if out := a.want(200, ann.token, "POST", ticket+"/finish", `{}`, "If-Match", `"2"`); member(t, out, "status") != "finished" {
		t.Errorf("the ticket is finished: %s", out)
	}
	if found := a.want(200, ann.token, "GET", "/repairs?code=R-1", ""); strings.Count(found, `"code":"R-1"`) != 1 {
		t.Errorf("the ticket by its code: %s", found)
	}
}

// aPayment is a resource beside the invoice of z0 init, whoMayPay a rule of it, by which whoever is signed in works with their own, and notYourOwnRefund two rows more:
// nobody refunds a payment they wrote, and the one who is named refunds that of another.
const (
	aPayment = `package schema

import "github.com/agentum-cloud/z0"

type Payment struct{ z0.Schema }

func (Payment) Fields() []z0.Field {
	return []z0.Field{
		z0.Decimal("amount", 10, 2).Check("{\"field\": \"amount\", \"gt\": 0}"),
		z0.Enum("status").Values("received", "refunded").Default("received").Strict().Filter(),
	}
}

func (Payment) Edges() []z0.Edge { return []z0.Edge{z0.To("invoice", Invoice{}).Immutable()} }

func (Payment) Actions() []z0.Action {
	return []z0.Action{z0.Act("refund").Sets("status", "refunded").From("received").HighImpact()}
}

func (Payment) Writers() bool { return true }
`
	whoMayPay = `{"hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}], "default": {"effect": "deny"}, "rows": [
		{"key": "refunded-stays", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.status", "eq": "refunded"}]}},
		{"key": "own", "then": {"effect": "allow"}, "when": {"all": [{"field": "$request.action", "in": ["get", "list", "create", "patch", "delete", "refund"]},
			{"field": "created_by", "eq": {"ref": "$actor.id"}}]}}]}`
	notYourOwnRefund = `[{"key": "not-your-own", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "refund"},
		{"field": "$request.writers", "intersects": {"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}}]}},
		{"key": "refunds", "then": {"effect": "allow"}, "when": {"all": [{"field": "$actor.id", "eq": "bob"}, {"field": "$request.action", "in": ["get", "refund"]}]}}]`
)

// TestAnAgentsDraftWaitsForAYes: the task that docs/mcp.md has for an AI, apart from the code. By a key of its own, of the kind that the page names and good for /mcp alone,
// an agent finds a resource closed, saves a rule for it, may not put it in force, and is left with nothing else; the yes of the owner opens the resource. Then the
// rows that docs/policy-reference.md adds to such a rule do what the page says of them.
func TestAnAgentsDraftWaitsForAYes(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the schema is another one than that of the other tests
	m, owner, in := madeShop(t), ownerOf(t), gateInbox()
	_, section, _ := strings.Cut(text(t, "../..", "docs/policy-reference.md"), "\n### The record in an aggregate\n")
	section, _, _ = strings.Cut(section, "\n#")
	notMine := slices.DeleteFunc(blocksOf(section), func(b [2]string) bool { return b[0] != "json" || !strings.Contains(b[1], `"not-my-invoice"`) })
	if len(notMine) != 1 {
		t.Fatalf("%d blocks of the section on the record in an aggregate add to a rule, want 1", len(notMine))
	}
	put(t, filepath.Join(m.dir, "z0", "schema", "payment.go"), aPayment)
	m.add(t, "Z0_DEV_DATABASE_URL="+pgtest.Scratch(t, ""))
	m.writes(t, "payment")
	exe, dsn := filepath.Join(m.dir, "app"), m.database(t)
	m.goRun(t, "build", "-o", exe, ".")
	site, stop := m.start(t, exe, dsn, "", map[string]string{"Z0_OWNER": owner})
	defer stop()
	a := api{t, site}
	const password = "a horse of battery staples"
	ann := a.owner(in, owner, password)
	a.chooses(ann, "invoice", eachTheirOwn(t))
	bob := a.joins(in, ann, "bob."+owner, password)

	_, page, _ := strings.Cut(text(t, "../..", "docs/mcp.md"), "\n## An AI that operates an application\n")
	for _, says := range []string{"`decisions` and `decision_versions`", "each with `:list`, `:read` and `:create`", "of the kind `agent`, with the same scopes but `offline_access`, and the address of `/mcp` as its audience", "same conversation", "only when the person asks", "report the refusal and stop"} {
		if !strings.Contains(page, says) {
			t.Errorf("docs/mcp.md does not say %q any more", says)
		}
	}
	key := member(t, a.want(201, ann.token, "POST", "/api_keys", `{"name":"operator","kind":"agent","audience":"`+site+`/mcp",
		"scopes":"decisions:list decisions:read decisions:create decision_versions:list decision_versions:read decision_versions:create payments:list"}`), "digest")
	call := func(want int, tool string, args map[string]any) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		if err != nil {
			t.Fatal(err)
		}
		return a.want(want, key, "POST", "/mcp", string(body), "Accept", "application/json, text/event-stream")
	}
	mcp := func(tool string, args map[string]any) string {
		t.Helper()
		var out struct {
			Result struct{ Content []struct{ Text string } }
		}
		if answer := call(200, tool, args); json.Unmarshal([]byte(answer), &out) != nil || len(out.Result.Content) == 0 {
			t.Fatalf("%s %v: %s", tool, args, answer)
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
	var table map[string]any
	if err := json.Unmarshal([]byte(whoMayPay), &table); err != nil {
		t.Fatal(err)
	}
	closed("before there is a rule")
	a.want(401, key, "GET", "/decisions", "")                                                            // the key opens /mcp, and no API
	if out := mcp("open", map[string]any{"href": "/decisions"}); !strings.Contains(out, `"_items":[{`) { // where an agent looks for a rule first
		t.Errorf("the agent opens the rules: %.300s", out)
	}
	if out := mcp("open", map[string]any{"href": "/decisions?resource=payment"}); !strings.Contains(out, `"_items":[]`) {
		t.Errorf("the payment has a rule before the agent makes one: %s", out)
	}
	rule := made("/decisions", map[string]any{"name": "who-may-use-payments", "resource": "payment"})
	version := made("/decision_versions", map[string]any{"decision_id": rule, "table": table})
	closed("with the rule saved")
	activate := map[string]any{"href": "/decisions/" + rule, "control": "activate", "input": map[string]any{"active_version_id": version}, "version": "1"}
	if out := mcp("run", activate); !strings.Contains(out, "not offered now") { // its scopes leave it out
		t.Errorf("the agent puts its rule in force: %s", out)
	}
	key = member(t, a.want(201, ann.token, "POST", "/api_keys", `{"name":"more","kind":"agent","audience":"`+site+`/mcp","scopes":"decisions:read decisions:activate decision_versions:read payments:list"}`), "digest")
	if out := mcp("run", activate); !strings.Contains(out, "waits for the approval of others") && !strings.Contains(out, "a-person-confirms") {
		t.Errorf("an agent with the scope puts a rule in force: %s", out)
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
	var more struct{ Inputs, Rows []any }
	invoiceTable, refunds := map[string]any{}, []any{}
	if err := errors.Join(json.Unmarshal([]byte(eachTheirOwn(t)), &invoiceTable), json.Unmarshal([]byte(notMine[0][1]), &more),
		json.Unmarshal([]byte(strings.ReplaceAll(notYourOwnRefund, `"bob"`, `"`+a.idOf(ann, owner)+`"`)), &refunds)); err != nil {
		t.Fatal(err)
	}
	pay(201, bob, bob)
	addTo("payment", table, more.Inputs, more.Rows)
	if refused := pay(403, bob, bob); !strings.Contains(refused, `"not-my-invoice"`) {
		t.Errorf("another row refused the payment: %s", refused)
	}
	pay(400, bob, ann) // unknown_reference: he cannot read her invoice
	addTo("invoice", invoiceTable, nil, []any{map[string]any{"key": "read", "then": map[string]any{"effect": "allow"},
		"when": map[string]any{"field": "$request.action", "eq": "get"}}})
	pay(201, bob, ann) // the rule is about the invoice named, though bob has written others
	pay(403, ann, ann)

	// whoever wrote the payment does not refund it
	pay(201, bob, ann)
	refund := func(want int, who person) string {
		t.Helper()
		id := member(t, a.want(201, bob.token, "POST", "/payments", `{"amount":"10.00","invoice_id":"`+lastInvoice+`"}`), "id")
		return a.want(want, who.token, "POST", "/payments/"+id+"/refund", `{}`, "If-Match", `"1"`)
	}
	refund(200, bob)
	addTo("payment", table, nil, refunds)
	refund(200, ann) // the row that lets another person refund
	his := "/payments/" + member(t, a.want(201, bob.token, "POST", "/payments", `{"amount":"10.00","invoice_id":"`+lastInvoice+`"}`), "id")
	a.want(403, ann.token, "PATCH", his, `{"amount":"99.00","status":"refunded"}`, "If-Match", `"1"`) // and changes nothing of it in the same request
	if refused := refund(403, bob); !strings.Contains(refused, `"not-your-own"`) {
		t.Errorf("another row refused the refund: %s", refused)
	}
}

// psqlOfTheTrial answers the commands of the README of an application that are for its compose file: what goes to psql of the database there goes to the real psql, which
// $DOCKER runs on the network of this machine, at the database $TRIAL of the test. The start of the new program is the test's own.
const psqlOfTheTrial = `#!/bin/sh
case "$1 $2 $3 $4 $5 $6 $7" in
"compose exec -T trial-db psql -U migrator") shift 9; exec "$DOCKER" run --rm --interactive --network host postgres:18.7 psql "$TRIAL" "$@" ;;
"compose up --build --force-recreate --detach app ") exit 0 ;;
esac
exit 125
`

// TestTheReadmesPromptRuns: what the README of z0 asks a coding agent for, done by hand in an application in use: a field that is optional and filtered, and its migration
// by the words of the application's README alone, which say what to do with an index that is built beside the writes. An invoice from before still loads, one is
// found by its number, and the rule that the owner chose is as it was.
func TestTheReadmesPromptRuns(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	if os.Getenv("Z0_TEST_DOCKER") == "" {
		t.Skip("Z0_TEST_DOCKER is not set: bin/check sets it")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("no Docker")
	}
	_, prompt, _ := strings.Cut(text(t, "../..", "README.md"), "\n> Read AGENTS.md. ")
	prompt, _, _ = strings.Cut(prompt, "\n\n")
	prompt = strings.ReplaceAll(prompt, "\n> ", " ")
	const asks = "Add an optional reference number to invoices. Show it in the list and on the page of an invoice, let me filter by the exact number, and prove that an invoice from before the migration still loads."
	if prompt != asks {
		t.Fatalf("the README asks for\n%s\nand this test does\n%s", prompt, asks)
	}
	m, owner := madeShop(t), ownerOf(t)
	dsn, over := m.database(t), map[string]string{"Z0_OWNER": owner}
	site, stop := m.start(t, m.exe(), dsn, "", over)
	a := api{t, site}
	ann := a.owner(gateInbox(), owner, "a horse of battery staples")
	a.chooses(ann, "invoice", eachTheirOwn(t))
	before := "/invoices/" + member(t, a.want(201, ann.token, "POST", "/invoices", anInvoice), "id")
	stop()
	rules := controls(t, dsn)

	file := filepath.Join(m.dir, "z0", "schema", "invoice.go")
	const note = "		z0.Text(\"note\").Optional(),\n"
	was := text(t, "", file)
	if strings.Count(was, note) != 1 {
		t.Fatalf("the invoice of z0 init has no %q", note)
	}
	put(t, file, strings.Replace(was, note, note+"		z0.String(\"reference\").MaxLen(40).Optional().Filter(),\n", 1))
	_, apply := m.commandsOf(t, "reference")
	m.add(t, "Z0_DEV_DATABASE_URL=postgres://nobody@127.0.0.1:1/none?connect_timeout=5")
	if out, code := m.writesOrNot(t, "nowhere"); code == 0 || len(out) != 0 { // with no scratch database: it stops there, and leaves no file behind
		t.Errorf("the commands go on after a failure: exit %d, %q", code, out)
	}
	m.add(t, "Z0_DEV_DATABASE_URL="+pgtest.Scratch(t, ""))
	files := m.writes(t, "reference")
	if first := text(t, "", files[0]); !strings.HasPrefix(first, "-- atlas:txmode none\n") || !strings.Contains(first, "CREATE INDEX CONCURRENTLY") {
		t.Fatalf("the migration builds no index beside the writes: is the sentence of the README on it still true?\n%s", first)
	}
	stub := t.TempDir()
	if err := os.WriteFile(filepath.Join(stub, "docker"), []byte(psqlOfTheTrial), 0o700); err != nil { // #nosec G306 -- a script of this test
		t.Fatal(err)
	}
	runs := func(commands string) (string, int) {
		c := exec.Command("sh", "-c", `PATH="`+stub+`:$PATH"; `+commands)
		c.Dir, c.Env = m.dir, append(os.Environ(), "DOCKER="+docker, "TRIAL="+dsn)
		return said(c)
	}
	if out, code := runs(apply); code == 0 || !strings.Contains(out, "cannot run inside a transaction block") {
		t.Errorf("with the -1: exit %d\n%s", code, out)
	}
	if readme := text(t, m.dir, "README.md"); !strings.Contains(readme, "If one of them begins with\n`-- atlas:txmode none`, as where a field with `Filter()` is added, leave out the `-1`:") || strings.Count(apply, " -1 &&\n") != 1 {
		t.Fatalf("the README does not say what to do then:\n%s", readme)
	}
	if out, code := runs(strings.Replace(apply, " -1 &&\n", " &&\n", 1)); code != 0 {
		t.Fatalf("the migration by the words of the README: exit %d\n%s", code, out)
	}

	exe := filepath.Join(m.dir, "app")
	m.goRun(t, "build", "-o", exe, ".")
	_, stop = m.start(t, exe, dsn, site[strings.LastIndex(site, ":")+1:], over)
	defer stop()
	ann = a.signIn(owner, ann.password)
	if out := a.want(200, ann.token, "GET", before, ""); member(t, out, "customer") != "A-1" || strings.Contains(out, `"reference":"`) {
		t.Errorf("the invoice from before the migration: %s", out)
	}
	a.want(201, ann.token, "POST", "/invoices", strings.Replace(anInvoice, `{`, `{"reference":"R-7",`, 1))
	if found := a.want(200, ann.token, "GET", "/invoices?reference=R-7", ""); strings.Count(found, `"customer"`) != 1 || !strings.Contains(found, `"reference":"R-7"`) {
		t.Errorf("the invoice by its number: %s", found)
	}
	if doc := a.want(200, ann.token, "GET", before, "", "Accept", "application/vnd.z0+json"); !strings.Contains(doc, `"name":"reference"`) { // what the screens are drawn from
		t.Errorf("the page of the invoice does not know the number: %s", doc)
	}
	if after := controls(t, dsn); after != rules {
		t.Errorf("the rules and the flows were\n%s\nand are\n%s", rules, after)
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

func TestANewApplicationHasNoClientForAnAgent(t *testing.T) {
	t.Parallel()
	m := madeShop(t)
	dsn := m.database(t)
	_, stop := m.start(t, m.exe(), dsn, "", map[string]string{"Z0_OWNER": ownerOf(t)})
	defer stop()
	db := connect(t, dsn)
	defer func() { _ = db.Close(t.Context()) }()
	var n, web int
	if err := db.QueryRow(t.Context(), `SELECT count(*), count(*) FILTER (WHERE client_id='web' AND kind_ceiling='person' AND allowed_scopes='openid' AND signup_mode='invitation_only' AND NOT trusted AND pkce_required) FROM oauth_clients`).Scan(&n, &web); err != nil || n != 1 || web != 1 {
		t.Fatalf("clients: %d of which %d for the pages, want only web: %v", n, web, err)
	}
}
