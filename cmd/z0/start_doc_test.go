// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
)

// shell is one sh that runs the blocks of a page as a reader does: what one block sets, the next one has.
type shell struct {
	t   *testing.T
	in  io.Writer
	out *bufio.Scanner
}

const ended = "-- the block has ended --"

func newShell(t *testing.T, dir string) shell {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), pgtest.Patience) // (a block that waits for what never comes)
	t.Cleanup(cancel)
	sh := exec.CommandContext(ctx, "sh")
	sh.Dir, sh.Stderr = dir, os.Stderr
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
	return shell{t, in, lines}
}

// run gives what a block prints.
func (s shell) run(block string) string {
	s.t.Helper()
	if _, err := io.WriteString(s.in, block+"\nprintf '\\n%s\\n' '"+ended+"'\n"); err != nil {
		s.t.Fatal(err)
	}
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

// TestTheStartPageRuns: an app made by z0 init becomes the app of docs/start.md by the blocks of the page alone, in their order: its Go file, its
// seed, each command, each row where the page adds it, the flow; and each answer the page shows is the one the command before it printed. Four
// things differ: the app is built and has a database made before (its first commands are those of docs/schema.md, which this package runs), its
// address, the wait of the flow is a second in place of 20, and the agent of the page is a call of the MCP server. Beside the page it asks that
// what the page calls closed is closed. It needs a PostgreSQL, curl and jq, and the network when the module cache is empty.
func TestTheStartPageRuns(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the app has a schema of its own
	page, err := os.ReadFile("../../docs/start.md")
	if err != nil {
		t.Fatal(err)
	}
	reference, err := os.ReadFile("../../docs/schema.md")
	if err != nil {
		t.Fatal(err)
	}
	fenced := regexp.MustCompile("(?s)```(\\w+)\n(.*?)\n```")
	blocks := fenced.FindAllStringSubmatch(string(page), -1)
	if first := regexp.MustCompile(`(?m)  #.*$`).ReplaceAllString(fenced.FindStringSubmatch(string(reference))[2], ""); blocks[0][2] != first {
		t.Errorf("the first commands of docs/start.md are not those of docs/schema.md:\n%s\nwant\n%s", blocks[0][2], first)
	}

	dir, gocmd := initShop(t)
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range blocks {
		if b[1] == "go" {
			write("z0/schema/invoice.go", b[2]+"\n")
		} else if b[1] == "json" && strings.HasPrefix(b[2], "[") {
			write("policy/seed.json", b[2])
		}
	}
	gocmd("build", "-o", "app", ".")
	exe, dsn := filepath.Join(dir, "app"), pgFor(t, dir)
	owner := exec.Command(exe, "init", "--owner", "ann")
	owner.Dir, owner.Env = dir, append(os.Environ(), "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=")
	if out, err := owner.CombinedOutput(); err != nil {
		t.Fatalf("init --owner ann: %v\n%s", err, out)
	}
	url, stop := startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=", "DEV_LOGIN=1")
	defer stop()
	a, sh := api{t, url}, newShell(t, dir)

	invoice := func(number string) string {
		t.Helper()
		var made struct{ ID string }
		if err := json.Unmarshal([]byte(a.want(201, "ann", "POST", "/invoices", `{"number":"`+number+`","issued":"2026-01-15","amount":"150.00"}`)), &made); err != nil {
			t.Fatal(err)
		}
		return "/invoices/" + made.ID
	}
	// approves: whether the agent of a person may approve an invoice
	approves := func(who, invoice string) bool {
		t.Helper()
		out := a.want(200, who, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run","arguments":{"href":"`+invoice+
			`","control":"approve","input":{},"version":"1"}}}`, "Accept", "application/json, text/event-stream")
		if strings.Contains(out, "not offered now") {
			return false
		}
		if !strings.Contains(out, `\"status\":200`) {
			t.Fatalf("the agent of %s: %s", who, out)
		}
		return true
	}
	here := strings.NewReplacer("localhost:8080", url, `"20s"`, `"1s"`,
		"sleep 30", `until [ "$(as ann 'localhost:8080/invoices?number=A-2' | jq -r '.items[0].status')" = cancelled ]; do sleep 0.1; done`)
	printed, rows, answers, useRules := "", 0, 0, false
	for _, b := range blocks[1:] {
		kind, text := b[1], here.Replace(here.Replace(b[2])) // (twice: what stands for the sleep has the address too)
		var row struct{ Key string }
		_ = json.Unmarshal([]byte(text), &row) // an answer that is a string is no such object
		switch {
		case kind == "go", strings.HasPrefix(text, "["), strings.Contains(text, "dropdb"), strings.HasPrefix(text, "claude "):
		case kind == "sh":
			if regexp.MustCompile(`(?m)(^|\s)#`).MatchString(text) {
				t.Errorf("a comment in a block that is pasted into zsh, which takes none there:\n%s", text)
			}
			printed = sh.run(text)
			useRules = useRules || strings.Contains(text, "use_rules()")
		case strings.Contains(text, `"trigger"`):
			write("flow.json", text)
		case row.Key != "":
			rows++
			if row.Key == "people-approve" {
				if made := invoice("A-3"); approves("ann", made) || !approves("bob", made) {
					t.Error("the agent of ann approves her invoice, or the agent of bob does not")
				}
			}
			if row.Key == "cancel-late" { // the flow has no row of its own, and may not even read the invoice
				if out := a.want(422, "ann", "POST", "/flow_runs", `{"flow_id":"`+sh.run("echo $FLOW")+`","record_id":"`+strings.TrimPrefix(invoice("A-0"), "/invoices/")+`"}`); !strings.Contains(out, `"flow_not_allowed"`) {
					t.Errorf("a flow with no row: %s", out)
				}
			}
			write("row.json", text)
			sh.run(`jq --slurpfile row row.json '.[0].table.rows |= $row + .' policy/seed.json > seed.new && mv seed.new policy/seed.json`)
			if useRules {
				if out := sh.run("use_rules"); !strings.Contains(out, `"active_version_id"`) {
					t.Fatalf("the row %s is not in force: %s", row.Key, out)
				}
			}
		default:
			answers++
			if !strings.HasSuffix("\n"+printed, "\n"+text) {
				t.Errorf("the page shows\n%s\nand the command before it printed\n%s", text, printed)
			}
		}
	}
	if rows != 3 || answers != 4 {
		t.Errorf("docs/start.md has %d rows and %d answers, want 3 and 4: does this test still read it?", rows, answers)
	}

	if flow := sh.run("jq -c .steps[0].wait.timeout flow.json"); flow != `"72h"` {
		t.Errorf("the flow cancels what the agent makes: it waits %s", flow)
	}
	last := invoice("A-4")
	if approves("bob", last) {
		t.Error("an agent approves after people-approve")
	}
	a.want(403, "ann", "POST", last+"/cancel", `{}`, "If-Match", `"1"`)
	a.want(403, "ann", "DELETE", last, "", "If-Match", `"1"`)
	if got := sh.run(`jq --arg t "$TABLE" '{decision_id: $t, table: .[0].table}' policy/seed.json | as bob ` + url + `/decision_versions -d @- | jq .status`); got != "403" {
		t.Errorf("bob saves a version of the rules: %s", got)
	}
	a.want(200, "bob", "POST", last+"/approve", `{}`, "If-Match", `"1"`)
}
