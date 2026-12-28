package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The demo: testdata/rules.json lets every person read and pay an order, and its row not-by-who-wrote-it refuses the payment to whoever wrote the order,
// or had an agent write it. Each path to the payment meets the same row. The row paid-stays then refuses every edit and the delete.

const hyper = "application/vnd.z0+json"

// newOrder is a new order of token's (with a customer of its own); it returns the id and the ETag.
func newOrder(a trial, token string) (id, etag string, err error) {
	code, body, _ := a.do(here, token, "POST", "/customers", `{"name":"Acme"}`)
	var rec struct{ ID string }
	if code != 201 || json.Unmarshal([]byte(body), &rec) != nil {
		return "", "", fmt.Errorf("customer: %d %s", code, body)
	}
	code, body, etag = a.do(here, token, "POST", "/orders", `{"number":"SO-`+rec.ID[:8]+`","customer_id":"`+rec.ID+`"}`)
	if code != 201 || json.Unmarshal([]byte(body), &rec) != nil {
		return "", "", fmt.Errorf("order: %d %s", code, body)
	}
	return rec.ID, etag, nil
}

// offered says whether token's document of the order holds the control, and the order's ETag.
func offered(t *testing.T, a trial, token, id, control string) (bool, string) {
	t.Helper()
	code, body, etag := a.do(here, token, "GET", "/orders/"+id, "", "Accept", hyper)
	var d struct {
		Controls map[string]json.RawMessage `json:"_controls"`
	}
	if code != 200 || json.Unmarshal([]byte(body), &d) != nil {
		t.Fatalf("%s gets the order: %d %s", token, code, body)
	}
	_, ok := d.Controls[control]
	return ok, etag
}

// bearer sends a user's token on every request of an MCP client.
type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// mcpRun runs a control of the order over MCP as token (the tool run, the version given) and returns the text of the answer.
func mcpRun(t *testing.T, url, token, id, control, version string, input map[string]any) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tp := &mcp.StreamableClientTransport{Endpoint: url + "/mcp", HTTPClient: &http.Client{Transport: bearer(token)}}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "demo", Version: "0"}, nil).Connect(ctx, tp, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	args := map[string]any{"href": "/orders/" + id, "control": control, "version": version}
	if input != nil {
		args["input"] = input
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "run", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(*mcp.TextContent).Text
}

// refused checks that token cannot pay the order on any path: no control pay in its document, 403 on the route and on the PATCH that
// makes the same step, and over MCP a pay that is not offered and a patch that is refused 403; the order stays new.
func refused(t *testing.T, a trial, url, token, id string) {
	t.Helper()
	ok, etag := offered(t, a, token, id, "pay")
	if ok {
		t.Errorf("%s: the document offers pay", token)
	}
	if c, b, _ := a.do(here, token, "POST", "/orders/"+id+"/pay", "", "If-Match", etag); c != 403 {
		t.Errorf("%s POST pay: %d %s", token, c, b)
	}
	if c, b, _ := a.do(here, token, "PATCH", "/orders/"+id, `{"status":"paid"}`, "If-Match", etag, "Content-Type", "application/merge-patch+json"); c != 403 {
		t.Errorf("%s PATCH status paid: %d %s", token, c, b)
	}
	if text := mcpRun(t, url, token, id, "pay", etag, nil); !strings.Contains(text, "not offered now") {
		t.Errorf("%s MCP run pay: %s", token, text)
	}
	if text := mcpRun(t, url, token, id, "patch", etag, map[string]any{"status": "paid"}); !strings.Contains(text, `"status":403`) {
		t.Errorf("%s MCP run patch status paid: %s", token, text)
	}
	if _, b, _ := a.do(here, "alice", "GET", "/orders/"+id, ""); !strings.Contains(b, `"status":"new"`) {
		t.Errorf("after %s's tries the order is not new: %s", token, b)
	}
}

// pays checks that token is offered pay and pays the order.
func pays(t *testing.T, a trial, token, id string) {
	t.Helper()
	ok, etag := offered(t, a, token, id, "pay")
	if !ok {
		t.Errorf("%s: the document does not offer pay", token)
	}
	if c, b, _ := a.do(here, token, "POST", "/orders/"+id+"/pay", "", "If-Match", etag); c != 200 || !strings.Contains(b, `"status":"paid"`) {
		t.Errorf("%s POST pay: %d %s", token, c, b)
	}
}

func demo(t *testing.T) (trial, string) {
	t.Helper()
	a := newTrial(t, "1")
	ts := httptest.NewServer(a.app)
	t.Cleanup(ts.Close)
	return a, ts.URL
}

// T1: alice may not pay the order she wrote, on any of the four paths; bob may.
func TestNobodyPaysTheirOwnOrder(t *testing.T) {
	t.Parallel()
	a, url := demo(t)
	id, _, err := newOrder(a, "alice")
	if err != nil {
		t.Fatal(err)
	}
	refused(t, a, url, "alice", id)
	_, etag := offered(t, a, "bob", id, "pay")
	if c, b, _ := a.do(here, "bob", "PATCH", "/orders/"+id, `{"total":1,"status":"paid"}`, "If-Match", etag, "Content-Type", "application/merge-patch+json"); c != 403 {
		t.Errorf("bob changes the total and pays in one request: %d %s", c, b)
	}
	pays(t, a, "bob", id)
}

// T2: alice's agent writes as alice, so it may not pay her order; and alice may not pay the order she had her agent write. Bob pays both.
func TestTheAgentOfTheCreatorIsRefusedToo(t *testing.T) {
	t.Parallel()
	a, url := demo(t)
	mine, _, err := newOrder(a, "alice")
	if err != nil {
		t.Fatal(err)
	}
	refused(t, a, url, "alice-agent", mine)
	drafted, _, err := newOrder(a, "alice-agent")
	if err != nil {
		t.Fatal(err)
	}
	refused(t, a, url, "alice", drafted)
	refused(t, a, url, "alice-agent", drafted)
	pays(t, a, "bob", mine)
	pays(t, a, "bob", drafted)
}

// withoutFourEyes is the rows of the orders table but the one that refuses a payment to whoever wrote the order.
func withoutFourEyes(rows []any) []any {
	return slices.DeleteFunc(rows, func(r any) bool { return r.(map[string]any)["key"] == "not-by-who-wrote-it" })
}

// alice's agent may ask for another rule and put none in force by itself: not its own version and not one of alice's, not with a request nobody has
// answered, not by a vote of its own, and not once bob has rejected the request. The rule of before holds all the while. After a yes of bob it puts that one
// version in force, by the request he approved, and no other.
func TestWhatTheAgentAsksForWaitsForAPerson(t *testing.T) {
	t.Parallel()
	a, url := demo(t)
	order, _, err := newOrder(a, "alice")
	if err != nil {
		t.Fatal(err)
	}
	version := func(who string) (decision, id string) {
		t.Helper()
		decision, c, b := draft(t, a, who, "order", withoutFourEyes)
		var v struct{ ID string }
		if c != 201 || json.Unmarshal([]byte(b), &v) != nil {
			t.Fatalf("%s drafts the orders table without not-by-who-wrote-it: %d %s", who, c, b)
		}
		return decision, v.ID
	}
	put := func(decision, version, request string) (int, string) {
		t.Helper()
		_, _, etag := a.do(here, "alice-agent", "GET", "/decisions/"+decision, "")
		hdr := []string{"If-Match", etag}
		if request != "" {
			hdr = append(hdr, "Approval-Request", request)
		}
		c, b, _ := a.do(here, "alice-agent", "POST", "/decisions/"+decision+"/activate", `{"active_version_id":"`+version+`"}`, hdr...)
		return c, b
	}
	waits := func(when, decision, version, request string) {
		t.Helper()
		if c, b := put(decision, version, request); c != 403 || !strings.Contains(b, `"row":"a-person-confirms"`) || !strings.Contains(b, `"approvable":true`) {
			t.Errorf("%s, alice-agent puts the version in force: %d %s", when, c, b)
		}
	}
	ask := func(decision, version string) (request string) {
		t.Helper()
		c, b, _ := a.do(here, "alice-agent", "POST", "/approval_requests", fmt.Sprintf(`{"operation":"activate_decision","record_id":%q,"input":{"active_version_id":%q},"expires_at":%q}`,
			decision, version, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
		var r struct{ ID string }
		if c != 201 || json.Unmarshal([]byte(b), &r) != nil {
			t.Fatalf("alice-agent asks: %d %s", c, b)
		}
		return r.ID
	}
	vote := func(who, request, verdict string) (int, string) {
		c, b, _ := a.do(here, who, "POST", "/approvals", `{"approval_request_id":"`+request+`","verdict":"`+verdict+`"}`)
		return c, b
	}

	decision, alices := version("alice")
	waits("of alice's version", decision, alices, "")
	decision, its := version("alice-agent")
	waits("with no request", decision, its, "")
	request := ask(decision, its)
	waits("with a request nobody has answered", decision, its, request)
	if c, b := vote("alice-agent", request, "approve"); c != 403 || !strings.Contains(b, `"row":"approve-person-only"`) {
		t.Errorf("alice-agent votes: %d %s", c, b)
	}
	if c, b := vote("bob", request, "reject"); c != 201 {
		t.Fatalf("bob rejects: %d %s", c, b)
	}
	waits("after bob's no", decision, its, request)
	refused(t, a, url, "alice", order)
	refused(t, a, url, "alice-agent", order)

	request = ask(decision, its)
	if c, b := vote("bob", request, "approve"); c != 201 {
		t.Fatalf("bob approves: %d %s", c, b)
	}
	if c, b := put(decision, alices, request); c != 409 {
		t.Errorf("alice-agent puts another version in force than the one bob read: %d %s", c, b)
	}
	if c, b := put(decision, its, request); c != 200 {
		t.Fatalf("after bob's yes: %d %s", c, b)
	}
	pays(t, a, "alice", order)
}

// The scopes of alice's agent: all of the application's own resources and no more of the policy than agentScopes, each of which the app has.
func TestTheScopesOfTheAgent(t *testing.T) {
	t.Parallel()
	p, err := trialVerify(t.Context(), agent)
	if err != nil {
		t.Fatal(err)
	}
	var policy []string
	for _, s := range p.Scopes {
		if resource, _, _ := strings.Cut(s, ":"); !slices.Contains([]string{"customers", "orders", "products"}, resource) {
			policy = append(policy, s)
		}
	}
	slices.Sort(policy)
	if want := slices.Sorted(slices.Values(agentScopes)); !slices.Equal(policy, want) || !slices.Contains(p.Scopes, "orders:pay") {
		t.Errorf("the agent holds of the policy %q, want %q; in all %q", policy, want, p.Scopes)
	}
	if p.Kind != z0.KindAgent || p.Actor != "alice" || p.Via != agent {
		t.Errorf("the agent is %+v", p)
	}
}

// What bob paid stays: once an order is paid, alice, who wrote it, and her agent are refused every edit of it (an edit beside the step ship
// too) and its delete, and neither control is offered; ship still works. The save of the table warns of no write after the deciding state.
func TestAPaidOrderStaysAsItWasPaid(t *testing.T) {
	t.Parallel()
	a, _ := demo(t)
	for _, token := range []string{"alice", "alice-agent"} {
		id, _, err := newOrder(a, token)
		if err != nil {
			t.Fatal(err)
		}
		_, _, etag := a.do(here, token, "GET", "/orders/"+id, "")
		if c, b, _ := a.do(here, token, "PATCH", "/orders/"+id, `{"total":1}`, "If-Match", etag, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Fatalf("%s edits a new order: %d %s", token, c, b)
		}
		pays(t, a, "bob", id)
		_, paid, etag := a.do(here, token, "GET", "/orders/"+id, "")
		var rec struct {
			Number     string
			CustomerID string `json:"customer_id"`
		}
		if err := json.Unmarshal([]byte(paid), &rec); err != nil {
			t.Fatal(err)
		}
		put := func(status string) string {
			return `{"number":"` + rec.Number + `","customer_id":"` + rec.CustomerID + `","status":"` + status + `","total":1000000}`
		}
		for _, try := range [][2]string{
			{"PATCH", `{"total":1000000}`}, {"PATCH", `{"status":"shipped","total":1000000}`},
			{"PUT", put("paid")}, {"PUT", put("shipped")}, {"DELETE", ""},
		} {
			hdr := []string{"If-Match", etag}
			if try[0] == "PATCH" {
				hdr = append(hdr, "Content-Type", "application/merge-patch+json")
			}
			if c, b, _ := a.do(here, token, try[0], "/orders/"+id, try[1], hdr...); c != 403 || !strings.Contains(b, `"row":"paid-stays"`) {
				t.Errorf("%s %s %s on a paid order: %d %s", token, try[0], try[1], c, b)
			}
		}
		for _, control := range []string{"patch", "delete"} {
			if ok, _ := offered(t, a, token, id, control); ok {
				t.Errorf("%s: the document of a paid order offers %s", token, control)
			}
		}
		if _, b, _ := a.do(here, token, "GET", "/orders/"+id, ""); b != paid {
			t.Errorf("after %s's tries the paid order is %s, was %s", token, b, paid)
		}
		if c, b, _ := a.do(here, token, "POST", "/orders/"+id+"/ship", "", "If-Match", etag); c != 200 || !strings.Contains(b, `"status":"shipped"`) {
			t.Errorf("%s ships the paid order: %d %s", token, c, b)
		}
	}
	if _, c, b := draft(t, a, "alice", "order", func(rows []any) []any { return rows }); c != 201 || strings.Contains(b, "write_after_decided") {
		t.Errorf("the save of the orders table: %d %s", c, b)
	}
}

// No write of an order takes its creator around pay: the status is Strict, so a create that is not new, a PATCH to shipped or to null, and
// ship before pay are each a 400, for alice and for her agent. Once bob has paid, alice ships, and shipped never goes back to paid.
func TestTheCreatorHasNoDetourToPaid(t *testing.T) {
	t.Parallel()
	a, _ := demo(t)
	id, _, err := newOrder(a, "alice")
	if err != nil {
		t.Fatal(err)
	}
	patch := func(token, body string) (int, string) {
		_, _, etag := a.do(here, token, "GET", "/orders/"+id, "")
		c, b, _ := a.do(here, token, "PATCH", "/orders/"+id, body, "If-Match", etag, "Content-Type", "application/merge-patch+json")
		return c, b
	}
	for _, token := range []string{"alice", "alice-agent"} {
		_, b, _ := a.do(here, token, "POST", "/customers", `{"name":"Acme"}`)
		var cust struct{ ID string }
		_ = json.Unmarshal([]byte(b), &cust)
		if c, b, _ := a.do(here, token, "POST", "/orders", `{"number":"SO-paid-`+token+`","customer_id":"`+cust.ID+`","status":"paid"}`); c != 400 {
			t.Errorf("%s creates a paid order: %d %s", token, c, b)
		}
		for _, body := range []string{`{"status":"shipped"}`, `{"status":null}`} {
			if c, b := patch(token, body); c != 400 {
				t.Errorf("%s PATCH %s: %d %s", token, body, c, b)
			}
		}
		_, _, etag := a.do(here, token, "GET", "/orders/"+id, "")
		if c, b, _ := a.do(here, token, "POST", "/orders/"+id+"/ship", "", "If-Match", etag); c != 400 {
			t.Errorf("%s ships a new order: %d %s", token, c, b)
		}
	}
	if _, b, _ := a.do(here, "alice", "GET", "/orders/"+id, ""); !strings.Contains(b, `"status":"new"`) {
		t.Fatalf("after the detours the order is not new: %s", b)
	}
	pays(t, a, "bob", id)
	_, _, etag := a.do(here, "alice", "GET", "/orders/"+id, "")
	if c, b, _ := a.do(here, "alice", "POST", "/orders/"+id+"/ship", "", "If-Match", etag); c != 200 || !strings.Contains(b, `"status":"shipped"`) {
		t.Fatalf("alice ships the paid order: %d %s", c, b)
	}
	if c, b := patch("alice", `{"status":"paid"}`); c != 403 { // paid-stays, before the 400 of a Strict field
		t.Errorf("alice PATCH shipped back to paid: %d %s", c, b)
	}
}

// T3: the answers of three refusals of a payment, as a client reads them: alice pays her own order (403, the row that decided), bob pays
// with a version that is no longer the order's (412), and with none (428). The README shows this output.
func Example_refusals() {
	pool, drop, err := newDatabase()
	if err != nil {
		fmt.Println(err)
		return
	}
	defer drop()
	app, err := openedApp(pool, "1")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer app.Close()
	a := trial{app: app}
	id, etag, err := newOrder(a, "alice")
	if err != nil {
		fmt.Println(err)
		return
	}
	show := func(code int, body, _ string) {
		var b bytes.Buffer
		body = strings.TrimSpace(body)
		if json.Indent(&b, []byte(body), "", "  ") != nil {
			b.WriteString(body)
		}
		fmt.Println(code, b.String())
	}
	show(a.do(here, "alice", "POST", "/orders/"+id+"/pay", "", "If-Match", etag))
	a.do(here, "alice", "PATCH", "/orders/"+id, `{"total":5}`, "If-Match", etag, "Content-Type", "application/merge-patch+json")
	show(a.do(here, "bob", "POST", "/orders/"+id+"/pay", "", "If-Match", etag))
	show(a.do(here, "bob", "POST", "/orders/"+id+"/pay", ""))
	// Output:
	// 403 {
	//   "code": "forbidden",
	//   "decision": "orders",
	//   "detail": "a policy refused the request",
	//   "row": "not-by-who-wrote-it",
	//   "status": 403,
	//   "title": "Forbidden"
	// }
	// 412 {
	//   "code": "precondition_failed",
	//   "detail": "the record changed since the If-Match version; fetch it again",
	//   "status": 412,
	//   "title": "Precondition Failed"
	// }
	// 428 {
	//   "code": "precondition_required",
	//   "detail": "a write names the version it read, and no option turns this off: read the record, send its ETag as If-Match (* is not accepted)",
	//   "status": 428,
	//   "title": "Precondition Required"
	// }
}
