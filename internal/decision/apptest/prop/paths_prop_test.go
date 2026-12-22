// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package prop

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/decision/apptest"
)

// pathPending are the operations whose paths develop still tells apart, with the story that closes it; a listed one must still differ (the
// test fails when it no longer does: delete the line), an unlisted one never. Each is a line "paths <op>" of testdata/pending.txt, which
// only shrinks (TestPendingOnlyShrinks).
var pathPending = map[string]string{}

// TestOneWriteAnswersAlikeOnEveryPath is the path equivalence of OverridePaths (mcp_as_rest, batch_as_alone; z0-laws main) and Replay's one
// dispatch, as a property: one write (a create, a patch, the action submit) sent by REST, by MCP tools/call run and as the one item of a
// /batch, under a random table and as a random caller, commits on all three or on none; REST and /batch refuse with the same status and code;
// and the records the three leave are alike. MCP is compared for an agent's and a service's token (MCP judges a person's as an agent's) where
// the caller can open the document that would offer the control (a document it may not read offers none). The action goes through /batch as
// its own operation (`"op": "submit"`) and is compared on every trial. An override is not drawn: a module's runs on its route and on MCP,
// never in /batch (docs/plugins.md), and override_paths_test.go draws it on each path. Seeded; a failure prints the seed and the trial.
func TestOneWriteAnswersAlikeOnEveryPath(t *testing.T) {
	t.Parallel()
	const seed, trials = 20261216, 300
	w := apptest.NewPooledWorldMCP(t)
	rng := rand.New(rand.NewPCG(seed, trials))
	told := map[string]string{}
	committed, refused, viaMCP := 0, 0, 0
	for trial := range trials {
		table := apptest.Render(apptest.RandomTable(rng))
		if apptest.CheckOnly(w.Cat, "item", table) != nil {
			continue
		}
		w.Install(table)
		tok := []string{"ann", "bob", "cat", "bot", "bot", "svc", "svc"}[rng.IntN(7)] // agents and services are the ones MCP compares
		op := []string{"create", "patch", "submit"}[rng.IntN(3)]
		at := fmt.Sprintf("[seed %d, trial %d] %s as %s", seed, trial, op, tok)
		why, ok, mcp := onePath(w, rng, tok, op)
		switch {
		case why != "":
			why = fmt.Sprintf("%s: %s\n%s", at, why, table)
			if _, pending := pathPending[op]; !pending {
				t.Fatal(why)
			}
			told[op] = why
		case ok:
			committed++
		default:
			refused++
		}
		if mcp {
			viaMCP++
		}
	}
	for op, story := range pathPending {
		if told[op] == "" {
			t.Errorf("the paths of %s answer alike now: delete it from pathPending (%s)", op, story)
		}
	}
	if committed < trials/10 || refused < trials/6 || viaMCP < trials/15 {
		t.Fatalf("the draw is too thin: %d committed, %d refused, %d compared on MCP", committed, refused, viaMCP)
	}
	t.Logf("%d committed, %d refused, %d compared on MCP", committed, refused, viaMCP)
}

// onePath sends op as tok on each path, to a record of its own (three alike, made by ann with every request allowed) or as three creates of one
// body. A send that lost its retries is no answer and is sent again (Setup). It returns why the paths differ ("" when they agree), whether the write committed, and whether MCP was compared.
func onePath(w *apptest.World, rng *rand.Rand, tok, op string) (string, bool, bool) {
	w.T.Helper()
	_, bodies := apptest.RandomRecords(rng, 1)
	var recs [3]*twin
	href, control, input, batch := "/items", "create", bodies[0], ""
	if op != "create" {
		w.Spy("item", allowAll)
		for i := range recs {
			code, out := w.Setup("ann", "POST", "/items", bodies[0]) // a create that only makes the record the paths then write to
			if code != 201 {
				w.T.Fatalf("create: %d %s", code, out)
			}
			rec := decode(out)
			recs[i] = &twin{rec["id"].(string), fmt.Sprint(rec["version"])}
		}
		w.Spy("item", nil)
		control, input = "patch", `{"label":"p"}`
		if rng.IntN(2) == 0 {
			input = `{"amount":` + fmt.Sprint(rng.IntN(12)) + `,"flag":true}`
		}
		if op == "submit" {
			control, input = "submit", `{}`
		}
	}
	// REST
	var code int
	var out []byte
	switch op {
	case "create":
		code, out = w.Setup(tok, "POST", "/items", input)
	case "patch":
		code, out = w.Setup(tok, "PATCH", "/items/"+recs[0].id, input, "If-Match", `"`+recs[0].version+`"`, "Content-Type", "application/merge-patch+json")
	default:
		code, out = w.Setup(tok, "POST", "/items/"+recs[0].id+"/submit", input, "If-Match", `"`+recs[0].version+`"`)
	}
	rest := answerOf(code, out)
	restID := idOf(op, recs[0], out)
	// /batch: the same operation, the action by its own op (MaskWrite M-3: only the action's route, Tx.Action or its /batch op moves stage)
	switch op {
	case "create":
		batch = fmt.Sprintf(`{"operations":[{"resource":"items","op":"create","body":%s}]}`, input)
	case "patch":
		batch = fmt.Sprintf(`{"operations":[{"resource":"items","op":"patch","id":%q,"if_match":%s,"body":%s}]}`, recs[1].id, recs[1].version, input)
	default:
		batch = fmt.Sprintf(`{"operations":[{"resource":"items","op":"submit","id":%q,"if_match":%s}]}`, recs[1].id, recs[1].version)
	}
	code, out = w.Setup(tok, "POST", "/batch", batch)
	bat := answerOf(code, out)
	batchID := idOf(op, recs[1], out)
	if (rest.status/100 == 2) != (bat.status/100 == 2) || rest.status/100 != 2 && (rest.status != bat.status || problemCode(rest) != problemCode(bat)) {
		return fmt.Sprintf("REST answers %d %s, /batch %d %s", rest.status, rest.what, bat.status, bat.what), false, false
	}
	if rest.status/100 == 2 {
		if a, b := kept(w, restID), kept(w, batchID); a != b {
			return fmt.Sprintf("REST leaves %s, /batch %s", a, b), false, false
		}
	}
	// MCP, where the caller may open the document that would hold the control. An MCP client acts at most as an agent (a person's token is
	// judged as an agent's there, by design), so only an agent's and a service's writes are the same request on every path.
	if op != "create" {
		href = "/items/" + recs[2].id
	}
	if tok != "bot" && tok != "svc" {
		return "", rest.status/100 == 2, false
	}
	c, doc := w.Setup(tok, "GET", href, "")
	if c != 200 || op != "create" && masked(w, recs[2], doc) {
		return "", rest.status/100 == 2, false
	}
	args := map[string]any{"href": href, "control": control, "input": json.RawMessage(input)}
	if op != "create" {
		args["version"] = recs[2].version
	}
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "run", "arguments": args}})
	var reply map[string]any
	var status int64
	for end := time.Now().Add(time.Minute); ; {
		if code, out = w.Call(tok, "POST", "/mcp", string(raw), "Accept", "application/json, text/event-stream"); code != 200 {
			w.T.Fatalf("mcp run: %d %s", code, out)
		}
		reply = mcpReply(w, out)
		status, _ = reply["status"].(json.Number).Int64()
		if doc, _ := json.Marshal(reply["document"]); !apptest.LostRetries(int(status), doc) || time.Now().After(end) { // as Setup sends again
			break
		}
	}
	mcpOK := status/100 == 2
	if mcpOK != (rest.status/100 == 2) {
		return fmt.Sprintf("REST answers %d %s, MCP %v", rest.status, rest.what, reply), false, true
	}
	if mcpOK {
		id := recs[2]
		if op == "create" {
			loc, _ := reply["location"].(string)
			id = &twin{id: loc[strings.LastIndex(loc, "/")+1:]}
		}
		if a, b := kept(w, restID), kept(w, id); a != b {
			return fmt.Sprintf("REST leaves %s, MCP %s", a, b), false, true
		}
	}
	return "", mcpOK, true
}

func problemCode(a answer) string { return strings.SplitN(a.what, "[", 2)[0] }

// idOf is the record a write acted on: the one it was sent to, or the one a create made (by REST, its answer; by /batch, its one result).
func idOf(op string, t *twin, out []byte) *twin {
	if op != "create" {
		return t
	}
	m := decode(out)
	if rs, ok := m["results"].([]any); ok && len(rs) == 1 {
		r, _ := rs[0].(map[string]any)
		m, _ = r["record"].(map[string]any)
	}
	id, _ := m["id"].(string)
	return &twin{id: id}
}

// kept is the record t as ann reads it with every request allowed (the table in force is drawn), without its id and instants: what a path
// left.
func kept(w *apptest.World, t *twin) string {
	w.T.Helper()
	w.Spy("item", allowAll)
	defer w.Spy("item", nil)
	m := stored(w, t)
	for _, k := range []string{"id", "created_at", "updated_at"} {
		delete(m, k)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// masked says the caller's document of t hides a field: its controls are probed on the masked record (docs/policy.md, "The fields a read
// shows"), so a row that reads a hidden field offers as if it were empty, where the write itself reads the stored value.
func masked(w *apptest.World, t *twin, doc []byte) bool {
	w.T.Helper()
	w.Spy("item", allowAll)
	all := stored(w, t)
	w.Spy("item", nil)
	seen := decode(doc)
	for k := range all {
		if _, ok := seen[k]; !ok {
			return true
		}
	}
	return false
}

// mcpReply is the reply of a tools/call run: the program's own refusal ({"error": ...}, status 0) or the answer of the control it sent.
func mcpReply(w *apptest.World, out []byte) map[string]any {
	w.T.Helper()
	s := string(out)
	if i := strings.Index(s, "data: "); i >= 0 { // an event stream of one message
		s = s[i+len("data: "):]
	}
	var rpc struct {
		Result struct {
			Content []struct{ Text string }
		}
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(s)), &rpc); err != nil || len(rpc.Result.Content) != 1 {
		w.T.Fatalf("mcp answer: %v %s", err, out)
	}
	m := decode([]byte(rpc.Result.Content[0].Text))
	if _, ok := m["status"]; !ok {
		m["status"] = json.Number("0")
	}
	return m
}
