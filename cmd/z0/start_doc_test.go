// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
)

// TestTheStartPageRuns: an app made by z0 init becomes the app of docs/start.md from the blocks of the page alone (the Go file, the seed, the
// three rows and the flow), and answers what the page says at each step: the writer is refused by the row not-your-own with the body shown, the
// other approves, a new version of the table stops a change of an approved invoice with no restart, the flow cancels what nobody approves once
// its row is in force, and no agent approves after people-approve. Its first commands are those of docs/schema.md, which this package runs. It
// needs a PostgreSQL, and the network when the module cache is empty.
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
	block := regexp.MustCompile("(?s)```(\\w+)\n(.*?)```")
	blocks := map[string][]string{}
	for _, m := range block.FindAllStringSubmatch(string(page), -1) {
		blocks[m[1]] = append(blocks[m[1]], m[2])
	}
	comment := regexp.MustCompile(`(?m)  #.*$`)
	if first := comment.ReplaceAllString(block.FindStringSubmatch(string(reference))[2], ""); blocks["sh"][0] != first {
		t.Errorf("the first commands of docs/start.md are not those of docs/schema.md:\n%s\nwant\n%s", blocks["sh"][0], first)
	}
	if len(blocks["go"]) != 1 {
		t.Fatalf("docs/start.md has %d Go blocks, want the resource alone", len(blocks["go"]))
	}
	rows := map[string]json.RawMessage{}
	var seed, flow, refusal string
	for _, b := range blocks["json"] {
		var row struct{ Key, Code string }
		_ = json.Unmarshal([]byte(b), &row) // an answer that is a string, and the seed, are no such object
		switch {
		case row.Key != "":
			rows[row.Key] = json.RawMessage(b)
		case row.Code != "":
			refusal = strings.TrimSpace(b)
		case strings.HasPrefix(b, "["):
			seed = b
		case strings.Contains(b, `"trigger"`):
			flow = b
		}
	}
	if len(rows) != 3 || seed == "" || flow == "" || refusal == "" {
		t.Fatalf("docs/start.md has %d rows, a seed: %t, a flow: %t, a refusal: %t", len(rows), seed != "", flow != "", refusal != "")
	}

	dir, gocmd := initShop(t)
	for name, content := range map[string]string{"z0/schema/invoice.go": blocks["go"][0], "policy/seed.json": seed} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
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
	a := api{t, url}
	type rec struct{ ID, Status string }
	one := func(body string) (r rec) {
		t.Helper()
		if err := json.Unmarshal([]byte(body), &r); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		return r
	}
	invoice := func(number string) string {
		t.Helper()
		return "/invoices/" + one(a.want(201, "ann", "POST", "/invoices", `{"number":"`+number+`","issued":"2026-01-15","amount":"150.00"}`)).ID
	}

	// 3: who may approve
	first := invoice("A-1")
	if got := strings.TrimSpace(a.want(403, "ann", "POST", first+"/approve", `{}`, "If-Match", `"1"`)); got != refusal {
		t.Errorf("ann's refusal is\n%s\nthe page shows\n%s", got, refusal)
	}
	a.want(200, "bob", "POST", first+"/approve", `{}`, "If-Match", `"1"`)

	// 4: a rule changes while the app runs
	var tables struct{ Items []rec }
	if err := json.Unmarshal([]byte(a.want(200, "ann", "GET", "/decisions?name=invoices", "")), &tables); err != nil || len(tables.Items) != 1 {
		t.Fatalf("the table by its name: %+v, %v", tables, err)
	}
	decision := tables.Items[0].ID
	var entries []struct{ Table map[string]any }
	if err := json.Unmarshal([]byte(seed), &entries); err != nil {
		t.Fatal(err)
	}
	useRow := func(row json.RawMessage) {
		t.Helper()
		table := entries[0].Table
		table["rows"] = append([]any{row}, table["rows"].([]any)...)
		body, err := json.Marshal(map[string]any{"decision_id": decision, "table": table})
		if err != nil {
			t.Fatal(err)
		}
		version := one(a.want(201, "ann", "POST", "/decision_versions", string(body))).ID
		_, _, etag := a.do("ann", "GET", "/decisions/"+decision, "")
		a.want(200, "ann", "POST", "/decisions/"+decision+"/activate", `{"active_version_id":"`+version+`"}`, "If-Match", etag)
	}
	a.want(200, "ann", "PATCH", first, `{"amount":"900.00"}`, "If-Match", `"2"`)
	useRow(rows["approved-stays"])
	if out := a.want(403, "ann", "PATCH", first, `{"amount":"1.00"}`, "If-Match", `"3"`); !strings.Contains(out, `"row":"approved-stays"`) {
		t.Errorf("a change of an approved invoice: %s", out)
	}

	// 6, before the flow, which would cancel these in a second: an agent is offered what its person may do, and approves nothing once only people may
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
	next := invoice("A-3")
	if approves("ann", next) || !approves("bob", next) {
		t.Error("the agent of ann approves her invoice, or the agent of bob does not")
	}
	useRow(rows["people-approve"])
	next = invoice("A-4")
	if approves("bob", next) {
		t.Error("an agent approves after people-approve")
	}
	a.want(200, "bob", "POST", next+"/approve", `{}`, "If-Match", `"1"`)

	// 5: the flow, with a wait of a second instead of the page's 20
	flowID := one(a.want(201, "ann", "POST", "/flows", `{"name":"cancel-late","title":"Cancel what nobody approves"}`)).ID
	short := strings.Replace(flow, `"timeout": "20s"`, `"timeout": "1s"`, 1)
	if short == flow {
		t.Fatal("the flow of docs/start.md does not wait 20s")
	}
	version := one(a.want(201, "ann", "POST", "/flow_versions", `{"flow_id":"`+flowID+`","definition":`+short+`}`)).ID
	a.want(200, "ann", "POST", "/flows/"+flowID+"/activate", `{"active_version_id":"`+version+`"}`, "If-Match", `"1"`)
	useRow(json.RawMessage(strings.Replace(string(rows["cancel-late"]), "THE-ID-OF-THE-FLOW", flowID, 1)))
	late := invoice("A-2")
	for end := time.Now().Add(pgtest.Patience); ; time.Sleep(50 * time.Millisecond) {
		if status := one(a.want(200, "ann", "GET", late, "")).Status; status == "cancelled" {
			break
		} else if time.Now().After(end) {
			t.Fatalf("nobody approved the invoice and it is %q, want cancelled", status)
		}
	}
}
