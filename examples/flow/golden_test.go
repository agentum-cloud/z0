package flow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
	"github.com/agentum-cloud/z0/examples/flow"
	"github.com/agentum-cloud/z0/lifecycle"
)

// verify maps a token to a principal of each kind: the three people of the example, a person with no role, an agent, a service, an
// unknown caller, and the actor of the handlers presented as a token.
func verify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Audience: []string{flow.API}, Scopes: []string{"orders:read", "orders:create", "orders:update", "orders:delete", "orders:pay", "orders:ship", "orders:cancel", "orders:reopen", "ledgers:read", "ledgers:create"}}
	switch tok {
	case flow.Clerk, flow.Manager, flow.Admin, "ann":
		p.Kind = z0.KindPerson
	case "bot":
		p.Kind = z0.KindAgent
	case "svc":
		p.Kind = z0.KindService
	case "unk", flow.Bot:
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

type gold struct {
	t    *testing.T
	base string
}

func (g gold) call(tok, method, path, body, ifMatch string) (int, string, http.Header) {
	g.t.Helper()
	r, _ := http.NewRequest(method, g.base+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		g.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return resp.StatusCode, b.String(), resp.Header
}

// version is the ETag of the order as the clerk reads it.
func (g gold) version(id string) string {
	_, _, h := g.call(flow.Clerk, "GET", "/orders/"+id, "", "")
	return h.Get("ETag")
}

// fresh makes an order as creator and brings it to the status: new, paid (the manager pays) or cancelled.
func (g gold) fresh(creator, status string) string {
	g.t.Helper()
	code, b, _ := g.call(creator, "POST", "/orders", `{"number":"PO-1","total":100}`, "")
	var o struct{ ID string }
	if code != 201 || json.Unmarshal([]byte(b), &o) != nil {
		g.t.Fatalf("create as %s: %d %s", creator, code, b)
	}
	switch status {
	case "paid":
		if c, b, _ := g.call(flow.Manager, "POST", "/orders/"+o.ID+"/pay", "", g.version(o.ID)); c/100 != 2 && creator != flow.Manager {
			g.t.Fatalf("pay: %d %s", c, b)
		}
	case "cancelled":
		if c, b, _ := g.call(flow.Clerk, "POST", "/orders/"+o.ID+"/cancel", `{"cancel_reason":"x"}`, g.version(o.ID)); c/100 != 2 {
			g.t.Fatalf("cancel: %d %s", c, b)
		}
	}
	return o.ID
}

// scenario runs the same requests for every kind of caller and returns one line for each answer.
func scenario(t *testing.T, base string) []string {
	g := gold{t, base}
	var lines []string
	say := func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
	callers := []string{flow.Clerk, flow.Manager, flow.Admin, "ann", "bot", "svc", "unk", flow.Bot, ""}
	name := func(c string) string {
		if c == "" {
			return "visitor"
		}
		return c
	}
	for _, c := range callers {
		code, _, _ := g.call(c, "POST", "/orders", `{"number":"PO-9","total":1}`, "")
		say("%s create order: %d", name(c), code)
		code, _, _ = g.call(c, "POST", "/ledgers", `{"note":"n"}`, "")
		say("%s create ledger: %d", name(c), code)
	}
	for _, c := range callers {
		code, _, _ := g.call(c, "GET", "/orders/"+g.fresh(flow.Clerk, "new"), "", "")
		say("%s get order: %d", name(c), code)
		code, _, _ = g.call(c, "GET", "/orders", "", "")
		say("%s list orders: %d", name(c), code)
		code, _, _ = g.call(c, "GET", "/ledgers", "", "")
		say("%s list ledgers: %d", name(c), code)
		for _, creator := range []string{flow.Clerk, flow.Manager} {
			id := g.fresh(creator, "new")
			code, _, _ = g.call(c, "POST", "/orders/"+id+"/pay", "", g.version(id))
			say("%s pay an order of %s: %d", name(c), creator, code)
		}
		id := g.fresh(flow.Clerk, "paid")
		code, _, _ = g.call(c, "POST", "/orders/"+id+"/ship", "", g.version(id))
		say("%s ship: %d", name(c), code)
		id = g.fresh(flow.Clerk, "new")
		code, _, _ = g.call(c, "POST", "/orders/"+id+"/cancel", `{"cancel_reason":"y"}`, g.version(id))
		say("%s cancel: %d", name(c), code)
		id = g.fresh(flow.Clerk, "cancelled")
		code, _, _ = g.call(c, "POST", "/orders/"+id+"/reopen", `{"status":"new"}`, g.version(id))
		say("%s reopen: %d", name(c), code)
		id = g.fresh(flow.Clerk, "new")
		code, _, _ = g.call(c, "PATCH", "/orders/"+id, `{"receipt":"r-1"}`, g.version(id))
		say("%s patch the receipt: %d", name(c), code)
		code, _, _ = g.call(c, "PATCH", "/orders/"+id, `{"total":5}`, g.version(id))
		say("%s patch the total: %d", name(c), code)
		code, _, _ = g.call(c, "PATCH", "/orders/"+id, `{"receipt":"r-2","total":6}`, g.version(id))
		say("%s patch the receipt and the total: %d", name(c), code)
		code, _, _ = g.call(c, "DELETE", "/orders/"+id, "", g.version(id))
		say("%s delete: %d", name(c), code)
	}
	return lines
}

// newApp is the app the golden runs against.
func newApp(t *testing.T) string {
	t.Helper()
	schemas, err := flow.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	opts := append(policy.Options(policy.WithPopulation(func(context.Context) ([]lifecycle.Present, error) {
		return []lifecycle.Present{{Actor: flow.Admin, Kind: z0.KindPerson}}, nil
	})), z0.WithAuth(flow.API, verify, "https://idp.example.com"), z0.WithAnonymous(), postgres(t))
	app, err := z0.New(schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return ts.URL
}

// TestAnswersAreThoseOfTheGoldenFile: every kind of caller gets the answers recorded from the Go rules this app had before its policy
// moved to policy/seed.json. Z0_GOLDEN=1 records.
func TestAnswersAreThoseOfTheGoldenFile(t *testing.T) {
	got := strings.Join(scenario(t, newApp(t)), "\n") + "\n"
	if os.Getenv("Z0_GOLDEN") != "" {
		if err := os.WriteFile("testdata/golden.txt", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile("testdata/golden.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		gl, wl := strings.Split(got, "\n"), strings.Split(string(want), "\n")
		for i := range gl {
			if i >= len(wl) || gl[i] != wl[i] {
				t.Fatalf("line %d: got %q, want %q", i+1, gl[i], wl[min(i, len(wl)-1)])
			}
		}
		t.Fatalf("got %d lines, want %d", len(gl), len(wl))
	}
}
