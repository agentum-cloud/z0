package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/ownertest"
)

const secret = "hosts-b-secret" // the value of the Redacted setting no caller but carol (whom the hide row spares) may learn

type rig struct {
	t   *testing.T
	url string
	dsn string // the database of the test
	n   int
}

// rules is what alice, an owner, puts in force: in the place of the first tables of a setting, of an approval request and of an approval.
//
//go:embed testdata/rules.json
var rules []byte

func newRig(t *testing.T) *rig { return newRigWith(t, rules) }

// newRigWith is a rig whose owner put these tables in force.
func newRigWith(t *testing.T, rules []byte) *rig {
	t.Helper()
	pool, dsn := database(t)
	app, err := z0.New(nil, append(options(), z0.WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := ownertest.PutInForce(app, ownertest.Bearer("alice"), rules); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return &rig{t: t, url: ts.URL, dsn: dsn}
}

func (g *rig) do(tok, method, path, body string, hdr ...string) (int, string, http.Header) {
	g.t.Helper()
	r, _ := http.NewRequest(method, g.url+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		g.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var b strings.Builder
	_, _ = fmt.Fprint(&b, readAll(resp))
	return resp.StatusCode, b.String(), resp.Header
}

func readAll(r *http.Response) string {
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			return sb.String()
		}
	}
}

// set stores value for key as tok and answers the status and the record.
func (g *rig) set(tok, key, value string) (int, map[string]any) {
	g.t.Helper()
	code, body, _ := g.do(tok, "POST", "/settings", fmt.Sprintf(`{"key":%q,"value":%q}`, key, value))
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	return code, m
}

// get is the record at path as alice reads it.
func (g *rig) get(path string) map[string]any {
	g.t.Helper()
	_, body, _ := g.do("alice", "GET", path, "")
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	return m
}

// value is the stored value of the setting id.
func (g *rig) value(id string) string {
	g.t.Helper()
	v, _ := g.get("/settings/" + id)["value"].(string)
	return v
}

// patch is a write to a record with the ETag it has.
func (g *rig) patch(tok, id, body string) int {
	g.t.Helper()
	_, _, h := g.do("alice", "GET", "/settings/"+id, "")
	code, _, _ := g.do(tok, "PATCH", "/settings/"+id, body, "If-Match", h.Get("ETag"))
	return code
}

// ask has tok make an approval_request to run the operation op (an operationId) on the record, "" for a create, with input as its body,
// and answers its id. The request ends in an hour.
func (g *rig) ask(tok, op, record, input string) string {
	g.t.Helper()
	rec := ""
	if record != "" {
		rec = fmt.Sprintf(`"record_id":%q,`, record)
	}
	code, body, _ := g.do(tok, "POST", "/approval_requests", fmt.Sprintf(`{"operation":%q,%s"input":%s,"expires_at":%q}`, op, rec, input, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	id, _ := m["id"].(string)
	if code != 201 || id == "" {
		g.t.Fatalf("%s asks to run %s: %d %s", tok, op, code, body)
	}
	return id
}

// vote has tok vote to approve the request r.
func (g *rig) vote(tok, r string) (int, string) {
	g.t.Helper()
	code, body, _ := g.do(tok, "POST", "/approvals", fmt.Sprintf(`{"approval_request_id":%q,"verdict":"approve"}`, r))
	return code, body
}

// mustVote is a vote that has to be accepted.
func (g *rig) mustVote(tok, r string) {
	g.t.Helper()
	if c, b := g.vote(tok, r); c != 201 {
		g.t.Fatalf("%s votes: %d %s", tok, c, b)
	}
}

// cited is a write of tok that cites the request r ("" cites none). A patch, a put and a delete carry the ETag the record has now.
func (g *rig) cited(tok, method, path, body, r string) (int, string) {
	g.t.Helper()
	var hdr []string
	if r != "" {
		hdr = append(hdr, "Approval-Request", r)
	}
	if method != "POST" {
		_, _, h := g.do("alice", "GET", path, "")
		hdr = append(hdr, "If-Match", h.Get("ETag"))
	}
	code, b, _ := g.do(tok, method, path, body, hdr...)
	return code, b
}

// status is the status of the approval_request r.
func (g *rig) status(r string) string {
	g.t.Helper()
	s, _ := g.get("/approval_requests/" + r)["status"].(string)
	return s
}

// listed makes shop.api.page hold value, by the one way a listed key can: alice asks to create it, bob votes, alice creates it citing the
// request.
func (g *rig) listed(value string) (id string) {
	g.t.Helper()
	body := fmt.Sprintf(`{"key":"shop.api.page","value":%q}`, value)
	r := g.ask("alice", "create_setting", "", body)
	g.mustVote("bob", r)
	code, b := g.cited("alice", "POST", "/settings", body, r)
	var m map[string]any
	_ = json.Unmarshal([]byte(b), &m)
	if code != 201 {
		g.t.Fatalf("create the listed key: %d %s", code, b)
	}
	return m["id"].(string)
}

// refused is a write that the row of the policy names must refuse.
func refused(t *testing.T, what string, code int, body, row string) {
	t.Helper()
	if code != 403 || !strings.Contains(body, `"row":"`+row) {
		t.Errorf("%s: %d %s, want 403 by the row %s", what, code, body, row)
	}
}

// A key no row lists applies at once; a listed key changes only by a request that cites an approval_request another person voted on (the
// rows say four eyes, and only a person votes).
func TestAListedKeyChangesOnlyByARequestAnotherPersonVotedOn(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	if code, m := g.set("alice", "shop.api.max", "100"); code != 201 || m["status"] != "active" {
		t.Fatalf("a key that is not listed: %d %v", code, m)
	}
	id := g.listed("30")
	body := `{"value":"60"}`
	r := g.ask("alice", "patch_setting", id, body)
	c, b := g.cited("alice", "PATCH", "/settings/"+id, body, "")
	refused(t, "a patch citing no request", c, b, "needs-approval")
	c, b = g.cited("alice", "PATCH", "/settings/"+id, body, r)
	refused(t, "a patch citing a request nobody voted on", c, b, "needs-approval")
	g.mustVote("alice", r) // the requester is an author of it: the vote counts nothing
	c, b = g.cited("alice", "PATCH", "/settings/"+id, body, r)
	refused(t, "a patch citing a request only its requester voted on", c, b, "needs-approval")
	if c, b := g.vote("viewer", r); c != 403 {
		t.Errorf("a reader votes: %d %s", c, b)
	}
	g.mustVote("bob", r)
	if v := g.value(id); v != "30" {
		t.Fatalf("applied before it was approved: %q", v)
	}
	if c, b := g.cited("alice", "PATCH", "/settings/"+id, `{"value":"99"}`, r); c != 409 || !strings.Contains(b, "approval_refused") {
		t.Errorf("the run of another body than the request holds: %d %s", c, b)
	}
	if c, b := g.cited("alice", "PATCH", "/settings/"+id, body, r); c != 200 {
		t.Fatalf("the run the request holds: %d %s", c, b)
	}
	if v := g.value(id); v != "60" || g.status(r) != "used" {
		t.Errorf("after the run: value %q, request %s, want 60 and used", v, g.status(r))
	}
	if c, b := g.cited("alice", "PATCH", "/settings/"+id, body, r); c != 409 {
		t.Errorf("a second run of one request: %d %s", c, b)
	}
}

// An AI asks and a person votes; the agent never votes, alone or through a person's name, and the person who stands behind it does not
// count as a second one: the authors of a request are the actor and the agents it acts through.
func TestAnAgentAsksAndAPersonVotes(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	id := g.listed("30")
	r := g.ask("bot", "patch_setting", id, `{"value":"40"}`)
	if c, b := g.vote("bot", r); c != 403 || !strings.Contains(b, "approve-person-only") {
		t.Errorf("an agent votes: %d %s", c, b)
	}
	if c, b := g.vote("viabot", r); c != 403 || !strings.Contains(b, "approve-person-only") {
		t.Errorf("a person through an agent votes: %d %s", c, b)
	}
	g.mustVote("alice", r) // she made no part of the agent's request
	if c, b := g.cited("bot", "PATCH", "/settings/"+id, `{"value":"40"}`, r); c != 200 {
		t.Fatalf("the agent runs the approved request: %d %s", c, b)
	}
	if v := g.value(id); v != "40" {
		t.Errorf("value %q", v)
	}
	// alice through bot: both are authors of what she asks, so her own vote counts nothing
	r2 := g.ask("viabot", "patch_setting", id, `{"value":"41"}`)
	g.mustVote("alice", r2)
	c, b := g.cited("viabot", "PATCH", "/settings/"+id, `{"value":"41"}`, r2)
	refused(t, "a person through the agent that asked", c, b, "needs-approval")
	g.mustVote("bob", r2)
	if c, b := g.cited("viabot", "PATCH", "/settings/"+id, `{"value":"41"}`, r2); c != 200 {
		t.Errorf("a second person's vote: %d %s", c, b)
	}
}

// The value of a Redacted setting reaches no caller but carol, whom the hide row spares, by REST (list, get, filter, sort, a write), /batch
// and MCP (the tool open), and carol reads it.
func TestARedactedValueIsInvisibleExceptToTheActorTheHideRowSpares(t *testing.T) {
	t.Parallel()
	redactedIsInvisible(t, false)
}

// The table refuses a writer on a Redacted key as it refuses a reader: alice, whom the hide row does not spare, cannot create the key or
// delete carol's row (the deny row hide, 403 on a create), and the answer holds no value. Carol writes.
func TestTheTableRefusesAWriterOnARedactedKey(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	code, m := g.set("carol", "shop.net.hosts", `"`+secret+`"`)
	if code != 201 {
		t.Fatalf("carol stores it: %d %v", code, m)
	}
	id := m["id"].(string)
	_, _, h := g.do("carol", "GET", "/settings/"+id, "")
	c, b, _ := g.do("alice", "POST", "/settings", `{"key":"shop.net.hosts@eu","value":"\"`+secret+`\""}`)
	refused(t, "alice creates a qualified row of the Redacted key", c, b, "hide")
	if strings.Contains(b, secret) {
		t.Errorf("the refusal holds the value: %s", b)
	}
	c, b, _ = g.do("alice", "DELETE", "/settings/"+id, "", "If-Match", h.Get("ETag"))
	if c < 400 || strings.Contains(b, secret) {
		t.Errorf("alice deletes carol's row: %d %s", c, b)
	}
	if c, _ := g.set("carol", "shop.net.hosts@eu", `"a"`); c != 201 {
		t.Errorf("carol writes the qualified row: %d", c)
	}
}

// The same when the row says redacted=false for a key the release now declares Redacted (a row written by an older release in a rolling
// deploy): the hide row reads the stamp, so the row is seen, but core hides its value from every caller, carol too, by this release's
// declaration (it can only hide more), and the value is no filter or sort key.
func TestAStaleRedactedFlagHidesNothingLess(t *testing.T) {
	t.Parallel()
	redactedIsInvisible(t, true)
}

// A caller who may not read a setting cannot tell by a request whether it exists: a request to change a Redacted setting, by a caller
// the hide row does not spare, is refused as the request for an id that is not there is, and carol, who may read it, makes it.
func TestARequestForARedactedSettingIsNoOracle(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	code, m := g.set("carol", "shop.net.hosts", `"`+secret+`"`)
	if code != 201 {
		t.Fatalf("carol stores it: %d %v", code, m)
	}
	id := m["id"].(string)
	ask := func(tok, record string) (int, string) {
		c, b, _ := g.do(tok, "POST", "/approval_requests", fmt.Sprintf(`{"operation":"patch_setting","record_id":%q,"input":{"value":"\"a\""},"expires_at":%q}`,
			record, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
		return c, b
	}
	cu, bu := ask("bob", "00000000-0000-4000-8000-000000000000")
	if cu != 422 || !strings.Contains(bu, "unknown_reference") {
		t.Fatalf("a request for an id that is not there: %d %s", cu, bu)
	}
	if c, b := ask("bob", id); c != cu || !strings.Contains(b, "unknown_reference") || strings.Contains(b, secret) {
		t.Errorf("a request for a setting the caller cannot read: %d %s, want the answer for an id that is not there", c, b)
	}
	if c, b := ask("carol", id); c != 201 {
		t.Errorf("carol, who may read it, asks: %d %s", c, b)
	}
}

// A request for a Redacted setting holds no value: bob, whom the hide row does not spare, and so gets a 404 on the setting, reads the request as it
// is stored and learns nothing of the value, nor its digest. The run of the value passes; another value is a 409.
func TestARequestForARedactedSettingHoldsNoValue(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	code, m := g.set("carol", "shop.net.hosts", `"a"`)
	if code != 201 {
		t.Fatalf("carol stores it: %d %v", code, m)
	}
	id := m["id"].(string)
	r := g.ask("carol", "patch_setting", id, `{"value":"\"`+secret+`\""}`)
	digest := sha256.Sum256([]byte(`"\"` + secret + `\""`))
	for _, tok := range []string{"bob", "carol", "alice"} {
		for _, path := range []string{"/approval_requests/" + r, "/approval_requests"} {
			c, b, _ := g.do(tok, "GET", path, "")
			if c != 200 || strings.Contains(b, secret) || strings.Contains(b, hex.EncodeToString(digest[:])) {
				t.Errorf("%s reads %s: %d %s, want 200 with no value and no digest", tok, path, c, b)
			}
		}
	}
	if stored := g.scalar(`SELECT input::text || secrets::text FROM approval_requests WHERE id = $1`, r); strings.Contains(stored, secret) {
		t.Errorf("the stored request holds the value: %s", stored)
	}
	g.mustVote("bob", r)
	_, _, h := g.do("carol", "GET", "/settings/"+id, "")
	run := func(value string) (int, string) {
		c, b, _ := g.do("carol", "PATCH", "/settings/"+id, `{"value":"\"`+value+`\""}`, "Approval-Request", r, "If-Match", h.Get("ETag"))
		return c, b
	}
	if c, b := run("a"); c != 409 || !strings.Contains(b, "approval_refused") {
		t.Errorf("a run of another value: %d %s, want 409", c, b)
	}
	if c, b := run(secret); c != 200 {
		t.Errorf("the run of the value the request holds: %d %s", c, b)
	}
}

func redactedIsInvisible(t *testing.T, stale bool) {
	g := newRig(t)
	code, m := g.set("carol", "shop.net.hosts", `"`+secret+`"`)
	if code != 201 {
		t.Fatalf("carol stores it: %d %v", code, m)
	}
	id := m["id"].(string)
	if stale {
		g.sql(`UPDATE settings SET redacted = false WHERE id = $1`, id)
	}
	g.set("alice", "shop.api.max", "100")
	if stale { // a row stamped open whose key this release declares Redacted shows its value to no caller
		if code, body, _ := g.do("carol", "GET", "/settings/"+id, ""); code != 200 || strings.Contains(body, secret) {
			t.Fatalf("carol reads the stale row: %d %s", code, body)
		}
		if b := g.mcpOpen("carol", "/settings/"+id); strings.Contains(b, secret) {
			t.Fatalf("carol opens the stale row through MCP and gets the value: %s", b)
		}
	} else {
		if code, body, _ := g.do("carol", "GET", "/settings/"+id, ""); code != 200 || !strings.Contains(body, secret) {
			t.Fatalf("carol reads it: %d %s", code, body)
		}
		if b := g.mcpOpen("carol", "/settings/"+id); !strings.Contains(b, secret) {
			t.Fatalf("carol, whom the hide row spares, opens it through MCP and gets no value: %s", b)
		}
	}
	seen := func(body string) bool { return !stale && strings.Contains(body, "shop.net.hosts") } // the stale row's key is seen, not its value
	for _, tok := range []string{"alice", "viewer", "bot"} {
		if code, body, _ := g.do(tok, "GET", "/settings/"+id, ""); !stale && code != 404 || strings.Contains(body, secret) {
			t.Errorf("%s gets the redacted row: %d %s", tok, code, body)
		}
		code, body, _ := g.do(tok, "GET", "/settings", "")
		if code != 200 || strings.Contains(body, secret) || seen(body) || !strings.Contains(body, "shop.api.max") {
			t.Errorf("%s lists: %d %s", tok, code, body)
		}
		for _, q := range []string{"?key=shop.net.hosts", "?base=shop.net.hosts", "?redacted=true", "?value=" + secret, "?sort=value", "?expand=value"} {
			valueKey := q == "?value="+secret || q == "?sort=value" // the value is no filter or sort key, stale or not
			if code, body, _ := g.do(tok, "GET", "/settings"+q, ""); strings.Contains(body, secret) || code == 200 && (valueKey || !stale) && strings.Contains(body, `"shop.net.hosts"`) {
				t.Errorf("%s filters %s: %d %s", tok, q, code, body)
			}
		}
		if c := g.patch(tok, id, `{"value":"\"a\""}`); c < 400 {
			t.Errorf("%s patches the redacted row: %d", tok, c)
		}
		g.n++
		bt := `{"operations":[{"resource":"settings","op":"create","body":{"key":"shop.net.hosts@eu","value":"\"` + secret + `\""}}]}`
		if code, body, _ := g.do(tok, "POST", "/batch", bt, "Idempotency-Key", fmt.Sprintf("k-%s-%d", tok, g.n)); code < 400 || strings.Contains(body, secret) {
			t.Errorf("%s batch-writes a redacted key: %d %s", tok, code, body)
		}
		// the control: open answers a record this caller may read, so an answer without the value is not an answer that cannot be had
		if b := g.mcpOpen(tok, "/settings"); !strings.Contains(b, "shop.api.max") {
			t.Errorf("%s: MCP open of the list answers no setting: %s", tok, b)
		}
		for _, href := range []string{"/settings", "/settings/" + id, "/settings?key=shop.net.hosts"} {
			if b := g.mcpOpen(tok, href); strings.Contains(b, secret) || !stale && strings.Contains(b, `"key\":\"shop.net.hosts`) {
				t.Errorf("%s: MCP open %s answers the redacted setting: %s", tok, href, b)
			}
		}
	}
}

// sql runs a statement on the database of the test, outside the API.
func (g *rig) sql(q string, args ...any) {
	g.t.Helper()
	ctx := context.Background()
	c, err := pgx.Connect(ctx, g.dsn)
	if err != nil {
		g.t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	if tag, err := c.Exec(ctx, q, args...); err != nil || tag.RowsAffected() != 1 {
		g.t.Fatalf("%s: %v %v", q, tag, err)
	}
}

// bearer signs an MCP client in as a token.
type bearer struct{ tok string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

// mcpOpen calls the tool open of the MCP server as tok on href and returns the whole answer, a problem included.
func (g *rig) mcpOpen(tok, href string) string {
	g.t.Helper()
	ctx := context.Background()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: g.url + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}}, nil)
	if err != nil {
		g.t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "open", Arguments: map[string]any{"href": href}})
	if err != nil {
		g.t.Fatalf("%s: open %s: %v", tok, href, err)
	}
	b, _ := json.Marshal(res)
	return string(b)
}
