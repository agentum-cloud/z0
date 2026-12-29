// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/pgtest"
)

// shell is one sh that runs the blocks of a page as a reader does: what one block sets, the next one has.
type shell struct {
	t    *testing.T
	in   io.Writer
	out  *bufio.Scanner
	kill func()
}

const ended = "-- the block has ended --"

// blockPatience is the longest one block may take before its shell is ended, for a block that waits for what never comes: on a slow machine a block builds the
// application for more than a minute.
const blockPatience = 5 * pgtest.Patience

func newShell(t *testing.T, dir string) shell {
	t.Helper()
	sh := exec.CommandContext(t.Context(), "sh")
	sh.Dir, sh.Env, sh.Stderr = dir, append(os.Environ(), "GOPROXY=off", "GOFLAGS="), os.Stderr
	in, err := sh.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := sh.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := sh.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sh.Process.Kill(); _ = sh.Wait() })
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	return shell{t, in, lines, func() { _ = sh.Process.Kill() }}
}

// run gives what a block prints.
func (s shell) run(block string) string {
	s.t.Helper()
	if _, err := io.WriteString(s.in, block+"\nprintf '\\n%s\\n' '"+ended+"'\n"); err != nil {
		s.t.Fatal(err)
	}
	defer time.AfterFunc(blockPatience, s.kill).Stop()
	var printed []string
	for s.out.Scan() {
		if s.out.Text() == ended {
			return strings.TrimSpace(strings.Join(printed, "\n"))
		}
		printed = append(printed, s.out.Text())
	}
	s.t.Fatalf("the shell ended in:\n%s\nafter\n%s", block, strings.Join(printed, "\n"))
	return ""
}

// theDatabaseLearns is the two commands of the page that Docker runs, here in the words of the page: TestAStrangerStartsAnApplication runs them so.
const theDatabaseLearns = `cat z0/migrations/*_cancel*.sql | docker compose exec -T trial-db psql -U migrator -d app -v ON_ERROR_STOP=1 -1 &&
docker compose up --build --force-recreate --detach app`

// blocksOf is the fenced blocks of a page: the language and the text of each.
func blocksOf(page string) [][2]string {
	var blocks [][2]string
	for _, m := range regexp.MustCompile("(?s)```(\\w+)\n(.*?)\n```").FindAllStringSubmatch(page, -1) {
		blocks = append(blocks, [2]string{m[1], m[2]})
	}
	return blocks
}

// TestTheStartPageRuns: what z0 init makes becomes the app of docs/start.md, and then that of docs/by-hand.md, which goes on from there, by the blocks of the two pages
// alone, in their order: the Go file, the migration, the key of an agent, the rule, each command, each row where the page adds it, the flow; and each answer a page
// shows is the one the command before it printed. The agent of the first page has that key, and no token of a person. Five
// things differ: Docker is not asked (TestAStrangerStartsAnApplication does), what the page does on the screen is done by the API (TestTheFirstMinutesInABrowser
// has the first choice, and TestTheRulesOfThePagesAreThoseOfTheScreen of contrib/ui holds the rule to the screen), the app has another
// address and other people, the wait of the flow is a second in place of 20, and the agent of the page is a call of the MCP server. Beside the page it
// asks that what the page calls closed is closed. It needs a PostgreSQL, an inbox, curl and jq.
func TestTheStartPageRuns(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the app has a schema of its own
	hand := text(t, "../..", "docs/by-hand.md")
	blocks := append(blocksOf(text(t, "../..", "docs/start.md")), blocksOf(hand)...)
	m, owner, in := madeShop(t), ownerOf(t), gateInbox()
	dsn, over := m.database(t), map[string]string{"Z0_OWNER": owner}
	m.add(t, "Z0_DEV_DATABASE_URL="+pgtest.Scratch(t, ""))

	// step 1: the owner's first sign-in and first invoice, by the sentences of the page
	url, stop := m.start(t, m.exe(), dsn, "", over)
	passwords := regexp.MustCompile(`\(sign_in (\S+) '([^']+)'\)`).FindAllStringSubmatch(hand, -1)
	if len(passwords) != 2 {
		t.Fatalf("docs/by-hand.md signs in %d people, want Ann and Bob", len(passwords))
	}
	a := api{t, url}
	ann := a.owner(in, owner, passwords[0][2])
	bob := a.joins(in, ann, "bob."+owner, passwords[1][2])
	a.want(403, ann.token, "GET", "/invoices", "")
	a.chooses(ann, "invoice", eachTheirOwn(t))
	invoice := func(number string) string {
		t.Helper()
		return "/invoices/" + member(t, a.want(201, ann.token, "POST", "/invoices", `{"customer":"`+number+`","issued":"2026-01-15","amount":"150.00"}`), "id")
	}
	a.want(200, ann.token, "POST", invoice("S-1")+"/approve", `{}`, "If-Match", `"1"`)
	stop()

	sh := newShell(t, m.dir)
	// agent is what an agent with the token or the key gets for a run of the MCP server
	agent := func(token, arguments string) string {
		t.Helper()
		return a.want(200, token, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run","arguments":`+arguments+`}}`, "Accept", "application/json, text/event-stream")
	}
	approves := func(token, invoice string) bool {
		t.Helper()
		out := agent(token, `{"href":"`+invoice+`","control":"approve","input":{},"version":"1"}`)
		if !strings.Contains(out, "not offered now") && !strings.Contains(out, `\"status\":200`) {
			t.Fatalf("the agent: %s", out)
		}
		return !strings.Contains(out, "not offered now")
	}
	here := strings.NewReplacer("localhost:8080", strings.TrimPrefix(url, "http://"), "owner@example.test", owner, "bob@example.test", "bob."+owner, `"20s"`, `"1s"`,
		"sleep 30", `until [ "$(as $ANN 'localhost:8080/invoices?customer=Bakery' | jq -r '.items[0].status')" = cancelled ]; do sleep 0.1; done`)
	var other string
	printed, rows, answers, saves, learnt := "", 0, 0, false, false
	for _, b := range blocks[1:] { // the first is the three commands
		kind, text := b[0], here.Replace(here.Replace(b[1])) // (twice: what stands for the sleep has the address too)
		var row struct{ Key string }
		_ = json.Unmarshal([]byte(text), &row) // an answer that is a string is no such object
		switch {
		case kind == "go":
			if strings.HasPrefix(text, "// Package schema") {
				put(t, filepath.Join(m.dir, "z0", "schema", "invoice.go"), text+"\n")
			}
		case b[1] == theDatabaseLearns:
			learnt = true
			files, err := filepath.Glob(filepath.Join(m.dir, "z0", "migrations", "*_cancel*.sql"))
			if err != nil || len(files) != 2 {
				t.Fatalf("the page wrote the migrations %q (%v) and said %q", files, err, printed)
			}
			aSecondApart(t, files)
			login, _ := runtimeLogins.Load(dsn)
			db, err := pgx.Connect(t.Context(), login.(func(string) string)("Z0_MIGRATOR_DATABASE_URL"))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				sql, err := os.ReadFile(f)
				if err == nil {
					_, err = db.Exec(t.Context(), string(sql))
				}
				if err != nil {
					t.Fatalf("%s: %v", f, err)
				}
			}
			_ = db.Close(t.Context())
			exe := filepath.Join(m.dir, "app")
			m.goRun(t, "build", "-o", exe, ".")
			_, stop = m.start(t, exe, dsn, url[strings.LastIndex(url, ":")+1:], over)
			defer stop()
		case strings.HasPrefix(text, `{"hit"`):
			a.chooses(ann, "invoice", text) // on the screen
			put(t, filepath.Join(m.dir, "rule.json"), text)
		case kind == "sh":
			if regexp.MustCompile(`(?m)(^|\s)#`).MatchString(text) {
				t.Errorf("a comment in a block that is pasted into zsh, which takes none there:\n%s", text)
			}
			if printed = sh.run(text); strings.HasSuffix(text, "save_rule && put_in_force") && !strings.Contains(printed, `"active_version_id"`) {
				t.Fatalf("the rule is not in force: %s", printed)
			}
			saves = saves || strings.Contains(text, "save_rule()")
		case strings.Contains(text, `"trigger"`):
			// Keep an invoice by Bob from before the flow. Ann can start a run
			// on it without the trigger racing her or a writer in its chain.
			other = "/invoices/" + member(t, a.want(201, bob.token, "POST", "/invoices", `{"customer":"A-7","issued":"2026-01-15","amount":"150.00"}`), "id")
			put(t, filepath.Join(m.dir, "flow.json"), text)
		case row.Key != "":
			rows++
			if row.Key == "cancel-late" { // the flow has no row of its own, and may not even read the invoice
				if out := a.want(422, ann.token, "POST", "/flow_runs", `{"flow_id":"`+sh.run("echo $FLOW")+`","record_id":"`+strings.TrimPrefix(invoice("A-0"), "/invoices/")+`"}`); !strings.Contains(out, `"flow_not_allowed"`) {
					t.Errorf("a flow with no row: %s", out)
				}
			}
			put(t, filepath.Join(m.dir, "row.json"), text)
			sh.run(`jq --slurpfile row row.json '.rows |= $row + .' rule.json > rule.new && mv rule.new rule.json`)
		default:
			answers++
			if !strings.HasSuffix("\n"+printed, "\n"+text) {
				t.Errorf("the page shows\n%s\nand the command before it printed\n%s", text, printed)
			}
		}
	}
	if rows != 2 || answers != 4 || !learnt || !saves {
		t.Errorf("docs/start.md and docs/by-hand.md have %d rows and %d answers, want 2 and 4, the way to save a rule, and the commands that apply the migration: %t; does this test still read it?", rows, answers, learnt)
	}

	if flow := sh.run("jq -c .steps[0].wait.timeout flow.json"); flow != `"72h"` {
		t.Errorf("the flow cancels what the agent makes: it waits %s", flow)
	}
	last := invoice("A-4")
	// The browser setup in the guide is personal. Exercise its independent key alternative without putting a credential in a command.
	key := member(t, a.want(201, ann.token, "POST", "/api_keys", `{"name":"My agent","kind":"agent","audience":"`+url+`/mcp","scopes":"invoices:list invoices:read invoices:approve"}`), "digest")
	his := "/invoices/" + member(t, a.want(201, bob.token, "POST", "/invoices", `{"customer":"A-6","issued":"2026-01-15","amount":"6.00"}`), "id")
	if out := agent(key, `{"href":"/invoices","control":"search","input":{"customer":"A-6"}}`); !strings.HasPrefix(key, "z0k_") || !strings.Contains(out, strings.TrimPrefix(his, "/invoices/")) {
		t.Errorf("the agent does not read Bob's invoice by its key %.4s: %s", key, out)
	}
	if approves(key, last) || approves(key, his) || approves(bob.token, last) {
		t.Error("an agent approves, and the page says that only a person does")
	}
	a.want(401, key, "GET", "/invoices", "")
	a.want(403, bob.token, "POST", last+"/cancel", `{}`, "If-Match", `"1"`)
	a.want(403, bob.token, "DELETE", last, "", "If-Match", `"1"`)
	if out := a.want(403, bob.token, "PATCH", last, `{"amount":"900.00","status":"approved"}`, "If-Match", `"1"`); !strings.Contains(out, `"approved-by-the-step-alone"`) {
		t.Errorf("bob changes the amount and approves in one request: %s", out)
	}
	if got := sh.run(`jq --arg r "$RULE" '{decision_id: $r, table: .}' rule.json | as $BOB ` + url + `/decision_versions -d @- | jq .status`); got != "403" {
		t.Errorf("bob saves a version of the rules: %s", got)
	}
	a.want(200, bob.token, "POST", last+"/approve", `{}`, "If-Match", `"1"`)

	// the flow may cancel, and no more: the same flow, which its owner has approve in the place of cancel, is refused that step by the row that keeps it for a person
	put(t, filepath.Join(m.dir, "flow.json"), `{"trigger": {"type": "invoice.create"}, "steps": [{"stepId": "approval", "operationId": "approve_invoice", "parameters": {"id": "$input.id"}}]}`)
	sh.run("use_flow")
	// A read is allowed now. Wait for the actual refusal of the approval
	// step before checking the invoice.
	run := member(t, a.want(201, ann.token, "POST", "/flow_runs", `{"flow_id":"`+sh.run("echo $FLOW")+`","record_id":"`+strings.TrimPrefix(other, "/invoices/")+`"}`), "id")
	db := connect(t, dsn)
	defer func() { _ = db.Close(t.Context()) }()
	for deadline := time.Now().Add(pgtest.Patience); ; time.Sleep(50 * time.Millisecond) {
		var denied bool
		if err := db.QueryRow(t.Context(), `SELECT EXISTS (
            SELECT 1 FROM flow_runs r JOIN flow_steps s ON s.flow_run_id = r.id
            WHERE r.id = $1 AND r.status = 'incident'
            AND s.node = 'approval' AND s.status = 'failed'
            AND s.outcome->'no'->>'status' = '403' AND s.outcome->'no'->>'row' = 'a-person-decides'
        )`, run).Scan(&denied); err != nil {
			t.Fatal(err)
		}
		if denied {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a-person-decides did not refuse the approval of %s by run %s", other, run)
		}
	}
	if out := a.want(200, ann.token, "GET", other, ""); member(t, out, "status") != "new" {
		t.Errorf("the flow has approved: %s", out)
	}
}
