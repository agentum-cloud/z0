package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0"
)

const secret = "hosts-b-secret" // the value of the Redacted setting no caller without settings:reveal may learn

type rig struct {
	t   *testing.T
	url string
	dsn string // the database of the test
	n   int
}

func newRig(t *testing.T) *rig { return newRigWith(t, "policy/seed.json") }

// newRigWith is a rig whose first tables are the file seed.
func newRigWith(t *testing.T, seed string) *rig {
	t.Helper()
	pool, dsn := database(t)
	all, opts, err := engineFrom(seed)
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(all, append(options(opts), z0.WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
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

// propose has tok propose value for key and answers the status and the record.
func (g *rig) propose(tok, key, value string) (int, map[string]any) {
	g.t.Helper()
	code, body, _ := g.do(tok, "POST", "/settings", fmt.Sprintf(`{"key":%q,"proposal":"set","proposed_value":%q}`, key, value))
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

// version is the version of the setting id now.
func (g *rig) version(id string) int {
	g.t.Helper()
	v, _ := g.get("/settings/" + id)["version"].(float64)
	return int(v)
}

// approve has tok approve version v of the setting id.
func (g *rig) approve(tok, id string, v int) (int, string) {
	g.t.Helper()
	code, body, _ := g.do(tok, "POST", "/setting_approvals", fmt.Sprintf(`{"setting_id":%q,"record_version":%d}`, id, v))
	return code, body
}

// mustApprove is an approval of the version in force that has to be accepted.
func (g *rig) mustApprove(tok, id string) {
	g.t.Helper()
	if c, b := g.approve(tok, id, g.version(id)); c != 201 {
		g.t.Fatalf("%s approves: %d %s", tok, c, b)
	}
}

// patch is a write to a record with the ETag it has.
func (g *rig) patch(tok, id, body string) int {
	g.t.Helper()
	_, _, h := g.do("alice", "GET", "/settings/"+id, "")
	code, _, _ := g.do(tok, "PATCH", "/settings/"+id, body, "If-Match", h.Get("ETag"))
	return code
}

func (g *rig) confirm(tok, id, v string) int {
	return g.patch(tok, id, `{"proposal":"none","proposed_value":"`+v+`"}`)
}

func (g *rig) state(id string) (proposal, value string) {
	g.t.Helper()
	_, body, _ := g.do("alice", "GET", "/settings/"+id, "")
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	proposal, _ = m["proposal"].(string)
	value, _ = m["value"].(string)
	return
}

// A key no row lists applies at once; a listed key is a proposal that a person other than who proposed it approves and confirms (the rows
// of the seed say four eyes, and only a person).
func TestAHighImpactProposalIsConfirmedByASecondPerson(t *testing.T) {
	g := newRig(t)
	if code, m := g.set("alice", "shop.api.max", "100"); code != 201 || m["proposal"] != "none" || m["status"] != "active" {
		t.Fatalf("a key that is not high impact: %d %v", code, m)
	}
	code, m := g.propose("alice", "shop.api.page", "30")
	if code != 201 || m["proposal"] != "set" || m["status"] == "active" {
		t.Fatalf("a high-impact key: %d %v", code, m)
	}
	id := m["id"].(string)
	if c := g.confirm("alice", id, "30"); c != 403 {
		t.Errorf("the proposer confirms her own change: %d", c)
	}
	if c := g.confirm("viewer", id, "30"); c != 403 {
		t.Errorf("a reader confirms: %d", c)
	}
	if p, v := g.state(id); p != "set" || v == "30" {
		t.Fatalf("applied before it was confirmed: %s %q", p, v)
	}
	g.mustApprove("bob", id)
	if c := g.confirm("bob", id, "30"); c != 200 {
		t.Fatalf("a second person confirms: %d", c)
	}
	if p, v := g.state(id); p != "none" || v != "30" {
		t.Errorf("after the confirm: %s %q", p, v)
	}
}

// eq_misses_middle, agg_row_fires: a proposal made through a chain that holds bob is bob's own: bob, in the middle of the chain, does not
// approve it (the old `proposed_via eq $actor.id` missed him), and a stranger does.
func TestAMiddleOfChainProposerCannotApprove(t *testing.T) {
	g := newRig(t)
	code, m := g.propose("viabot", "shop.api.page", "40")
	if code != 201 {
		t.Fatalf("propose: %d %v", code, m)
	}
	id := m["id"].(string)
	// a verifier cannot name a chain of two (the separator is refused), a flow's run makes one: stored as it would be, bob in the middle
	g.sql(`UPDATE settings SET proposed_via = 'x' || chr(30) || 'bob' || chr(30) || 'y' WHERE id = $1`, id)
	c, b := g.approve("bob", id, g.version(id))
	refused(t, "an approval by the middle of the chain", c, b, "own-proposal")
	if c, b := g.approve("carol", id, g.version(id)); c != 201 {
		t.Errorf("a stranger approves: %d %s", c, b)
	}
}

// An AI proposes and a person confirms; the agent never confirms or rejects, alone or through a person's name, and the person who stands behind it
// does not count as a second one.
func TestAnAgentProposesAndAPersonConfirms(t *testing.T) {
	g := newRig(t)
	code, m := g.propose("bot", "shop.api.page", "40")
	if code != 201 || m["proposal"] != "set" {
		t.Fatalf("the agent proposes: %d %v", code, m)
	}
	id := m["id"].(string)
	if c := g.confirm("bot", id, "40"); c != 403 {
		t.Errorf("an agent confirms: %d", c)
	}
	if c := g.confirm("viabot", id, "40"); c != 403 { // alice through the agent that proposed is not a second party
		t.Errorf("a person through the agent that proposed confirms: %d", c)
	}
	if c, b := g.approve("bot", id, g.version(id)); c != 403 {
		t.Errorf("an agent approves: %d %s", c, b)
	}
	g.mustApprove("alice", id)
	if c := g.confirm("alice", id, "40"); c != 200 {
		t.Fatalf("a person confirms: %d", c)
	}
	if _, v := g.state(id); v != "40" {
		t.Errorf("value %q", v)
	}
}

// The value of a Redacted setting reaches no caller without settings:reveal, by REST (list, get, filter, sort, a write), /batch and MCP (the
// tool open), and carol, who holds the scope, reads it.
func TestARedactedValueIsInvisibleWithoutTheRevealScope(t *testing.T) { redactedIsInvisible(t, false) }

// The same when the row says redacted=false for a key the release now declares Redacted (a row written by an older release in a rolling
// deploy): the reveal row reads the stamp, so the row is seen, but core hides its value from every caller, carol too, by this release's
// declaration (it can only hide more), and the value is no filter or sort key.
func TestAStaleRedactedFlagHidesNothingLess(t *testing.T) { redactedIsInvisible(t, true) }

// A caller who may not read a setting cannot tell by an approval whether it exists: the approval of a Redacted setting's current version, by a
// caller without settings:reveal, is refused as the approval of an id that is not there is (the same row), and carol, who may read it, makes it.
func TestAnApprovalOfARedactedSettingIsNoOracle(t *testing.T) {
	g := newRig(t)
	code, m := g.set("carol", "shop.net.hosts", `"`+secret+`"`)
	if code != 201 {
		t.Fatalf("carol stores it: %d %v", code, m)
	}
	id := m["id"].(string)
	body := func(setting string, v int) (int, string) {
		c, b, _ := g.do("bob", "POST", "/setting_approvals", fmt.Sprintf(`{"setting_id":%q,"record_version":%d}`, setting, v))
		return c, b
	}
	cu, bu := body("00000000-0000-4000-8000-000000000000", 1)
	refused(t, "an approval of an id that is not there", cu, bu, "stale-version")
	for _, v := range []int{1, 2} { // the stored version is 1: alice cannot read it, so g.version would not tell
		c, b := body(id, v)
		refused(t, "an approval of a setting the caller cannot read", c, b, "stale-version")
	}
	if c, b := g.approve("carol", id, 1); c != 201 {
		t.Errorf("carol, who may read it, approves it: %d %s", c, b)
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
	if stale { // S27 lead (sweep c9): a row stamped open whose key this release declares Redacted shows its value to no caller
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
			t.Fatalf("carol, who holds the reveal scope, opens it through MCP and gets no value: %s", b)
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
