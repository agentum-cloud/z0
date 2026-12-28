package relations_test

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/ownertest"
)

// rules is what the owner of these tests puts in force: owner-only tables for the four edge resources, and two others for Client and Job.
//
//go:embed testdata/rules.json
var rules []byte

const hypermedia = "application/vnd.z0+json"

// client drives an app with requests; ids are fixed so that the output is the same on every run.
type client struct{ app *z0.App }

// newClient is an app on a PostgreSQL of its own, for which ann, who owns it with bob, has put the rules in force.
func newClient(t *testing.T) client {
	t.Helper()
	app, err := z0.New(all(), postgres(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ann := func(r *http.Request) *http.Request { return r.WithContext(z0.WithActor(r.Context(), "ann")) }
	if err := ownertest.PutInForce(app, ann, rules); err != nil {
		t.Fatal(err)
	}
	return client{app}
}

// collect gathers the lines of the output the page shows; the check compares them with the Output comment of the function.
func collect() (func(a ...any), func(t *testing.T, name string)) {
	var lines []string
	return func(a ...any) { lines = append(lines, strings.TrimSuffix(fmt.Sprintln(a...), "\n")) }, func(t *testing.T, name string) {
		t.Helper()
		src, err := os.ReadFile("example_test.go")
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile("(?s)func " + name + `\(.*?// Output:\n(.*?)\n}\n`).FindSubmatch(src)
		if m == nil {
			t.Fatal("no Output comment in", name)
		}
		if want := regexp.MustCompile(`(?m)^\t// ?`).ReplaceAllString(string(m[1]), ""); strings.Join(lines, "\n") != want {
			t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), want)
		}
	}
}

func id(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

// do sends a request as the actor and returns the status, the body and the ETag; headers are name, value pairs.
func (c client) do(actor, method, path, body string, headers ...string) (int, string, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	c.app.ServeHTTP(w, req.WithContext(z0.WithActor(req.Context(), actor)))
	return w.Code, w.Body.String(), w.Header().Get("ETag")
}

// code is the problem code of an error answer.
func code(body string) string {
	var p struct{ Code string }
	_ = json.Unmarshal([]byte(body), &p)
	return p.Code
}

// op is one operation of a batch.
func op(resource, op, body string) string {
	return fmt.Sprintf(`{"resource":%q,"op":%q,"body":%s}`, resource, op, body)
}

func batch(ops ...string) string { return `{"operations":[` + strings.Join(ops, ",") + `]}` }

// An order names its customer; a client reads across the edge, links two records with a join record, and writes a parent with
// its children in one request.
func TestTheExampleOfTheDoc(t *testing.T) {
	t.Parallel()
	say, output := collect()
	c := newClient(t)
	names := strings.NewReplacer(id(1), "<ada>", id(2), "<a1>", id(3), "<a2>", id(4), "<rush>", id(5), "<link>")
	c.do("ann", "POST", "/customers", `{"id":"`+id(1)+`","name":"Ada"}`)
	c.do("ann", "POST", "/orders", `{"id":"`+id(2)+`","number":"A-1","customer_id":"`+id(1)+`"}`)
	c.do("ann", "POST", "/orders", `{"id":"`+id(3)+`","number":"A-2","customer_id":"`+id(1)+`"}`)

	// The back link of the customer, and the order's customer read in one more request.
	st, body, _ := c.do("ann", "GET", "/orders?customer_id="+id(1), "")
	say("GET /orders?customer_id=<ada>:", st, strings.Count(body, `"number"`), "orders")
	st, body, _ = c.do("ann", "GET", "/customers?id_in="+id(1)+","+id(9), "")
	say("GET /customers?id_in=<ada>,<nobody>:", st, strings.Count(body, `"name"`), "customer")

	// One hop in the same request: hypermedia only.
	st, body, _ = c.do("ann", "GET", "/orders/"+id(2)+"?expand=customer", "", "Accept", hypermedia)
	var one struct {
		Number     string
		CustomerID string                                   `json:"customer_id"`
		Embedded   struct{ Customer struct{ Name string } } `json:"_embedded"`
	}
	_ = json.Unmarshal([]byte(body), &one)
	short, _ := json.Marshal(map[string]any{"number": one.Number, "customer_id": one.CustomerID, "_embedded": map[string]any{"customer": map[string]any{"name": one.Embedded.Customer.Name}}})
	say("GET /orders/<a1>?expand=customer:", st, names.Replace(string(short)))
	st, body, _ = c.do("ann", "GET", "/orders?expand=customer", "")
	say("the same in plain JSON:", st, code(body))

	// Many-to-many: link is a create, unlink a delete, the same pair twice a conflict.
	c.do("ann", "POST", "/tags", `{"id":"`+id(4)+`","name":"rush"}`)
	pair := `{"id":"` + id(5) + `","order_id":"` + id(2) + `","tag_id":"` + id(4) + `"}`
	st, _, _ = c.do("ann", "POST", "/order_tags", pair)
	say("link <a1> and <rush>:", st)
	st, body, _ = c.do("ann", "POST", "/order_tags", strings.Replace(pair, id(5), id(6), 1))
	say("link them again:", st, code(body))
	_, _, tag := c.do("ann", "GET", "/order_tags/"+id(5), "")
	st, _, _ = c.do("ann", "DELETE", "/order_tags/"+id(5), "", "If-Match", tag)
	say("unlink:", st)

	// A parent with its children, atomic: later operations see earlier ones.
	st, body, _ = c.do("ann", "POST", "/batch", batch(
		op("customers", "create", `{"id":"`+id(10)+`","name":"Bo"}`),
		op("orders", "create", `{"number":"B-1","customer_id":"`+id(10)+`"}`),
		op("orders", "create", `{"number":"B-2","customer_id":"`+id(10)+`"}`)))
	say("batch of a customer and two orders:", st, strings.Count(body, `"status":201`), "created")
	st, body, _ = c.do("ann", "POST", "/batch", batch(
		op("orders", "create", `{"number":"C-1","customer_id":"`+id(11)+`"}`),
		op("customers", "create", `{"id":"`+id(11)+`","name":"Cy"}`)))
	say("the order before its customer:", st, code(body))
	st, body, _ = c.do("ann", "POST", "/batch", batch(
		op("customers", "create", `{"id":"`+id(12)+`","name":"Di"}`),
		op("orders", "create", `{"customer_id":"`+id(12)+`"}`)))
	say("an order without a number:", st, code(body))
	st, _, _ = c.do("ann", "GET", "/customers/"+id(12), "")
	say("then GET of the customer in it:", st)
	var many []string
	for i := range 101 {
		many = append(many, op("tags", "create", fmt.Sprintf(`{"name":"t%d"}`, i)))
	}
	st, body, _ = c.do("ann", "POST", "/batch", batch(many...))
	say("101 operations:", st, code(body))

	// Deleting: a customer that an order names stays; delete the orders first, the customer then comes back without them.
	_, _, ver := c.do("ann", "GET", "/customers/"+id(1), "")
	st, body, _ = c.do("ann", "DELETE", "/customers/"+id(1), "", "If-Match", ver)
	say("delete <ada> while orders name her:", st, code(body))
	for _, o := range []int{2, 3} {
		_, _, v := c.do("ann", "GET", "/orders/"+id(o), "")
		c.do("ann", "DELETE", "/orders/"+id(o), "", "If-Match", v)
	}
	st, _, _ = c.do("ann", "DELETE", "/customers/"+id(1), "", "If-Match", ver)
	say("delete the orders, then <ada>:", st)
	st, body, _ = c.do("ann", "POST", "/orders/"+id(2)+"/restore", "", "If-Match", `"2"`)
	say("restore <a1> while <ada> is deleted:", st, code(body))
	st, _, _ = c.do("ann", "POST", "/customers/"+id(1)+"/restore", "", "If-Match", `"2"`)
	_, body, _ = c.do("ann", "GET", "/orders?customer_id="+id(1), "")
	say("restore <ada>:", st, "and her orders:", strings.Count(body, `"number"`))
	output(t, "TestTheExampleOfTheDoc")
	// Output:
	// GET /orders?customer_id=<ada>: 200 2 orders
	// GET /customers?id_in=<ada>,<nobody>: 200 1 customer
	// GET /orders/<a1>?expand=customer: 200 {"_embedded":{"customer":{"name":"Ada"}},"customer_id":"<ada>","number":"A-1"}
	// the same in plain JSON: 400 invalid_query
	// link <a1> and <rush>: 201
	// link them again: 409 unique_conflict
	// unlink: 204
	// batch of a customer and two orders: 200 3 created
	// the order before its customer: 400 unknown_reference
	// an order without a number: 400 invalid_batch
	// then GET of the customer in it: 404
	// 101 operations: 400 invalid_batch
	// delete <ada> while orders name her: 409 referenced
	// delete the orders, then <ada>: 204
	// restore <a1> while <ada> is deleted: 400 unknown_reference
	// restore <ada>: 200 and her orders: 0
}

// Tenancy through an edge: a scope cannot cross it, so every record carries its company and the rule of the child compares it
// with the company of the record its edge names. Ann is in acme and beta, Bob in beta only.
func TestTenancyThroughAnEdgeOfTheDoc(t *testing.T) {
	t.Parallel()
	say, output := collect()
	c := newClient(t)
	c.do("ann", "POST", "/clients", `{"id":"`+id(1)+`","company":"acme"}`)
	c.do("ann", "POST", "/clients", `{"id":"`+id(2)+`","company":"beta"}`)
	st, _, _ := c.do("ann", "POST", "/jobs", `{"company":"acme","client_id":"`+id(1)+`"}`)
	say("ann, a job of acme for a client of acme:", st)
	st, body, _ := c.do("ann", "POST", "/jobs", `{"company":"acme","client_id":"`+id(2)+`"}`)
	say("ann, a job of acme for a client of beta:", st, code(body))
	st, _, _ = c.do("bob", "POST", "/jobs", `{"id":"`+id(3)+`","company":"beta","client_id":"`+id(2)+`"}`)
	say("bob, a job of beta for a client of beta:", st)
	st, _, _ = c.do("bob", "POST", "/jobs", `{"company":"beta","client_id":"`+id(1)+`"}`)
	say("bob, a job of beta for a client of acme:", st)
	_, body, _ = c.do("bob", "GET", "/jobs", "")
	say("bob lists the jobs:", strings.Count(body, `"client_id"`))
	_, _, ver := c.do("ann", "GET", "/clients/"+id(1), "")
	st, body, _ = c.do("ann", "PATCH", "/clients/"+id(1), `{"company":"beta"}`, "If-Match", ver)
	say("ann moves the client of acme to beta:", st, code(body))
	output(t, "TestTenancyThroughAnEdgeOfTheDoc")
	// Output:
	// ann, a job of acme for a client of acme: 201
	// ann, a job of acme for a client of beta: 403 forbidden
	// bob, a job of beta for a client of beta: 201
	// bob, a job of beta for a client of acme: 403
	// bob lists the jobs: 1
	// ann moves the client of acme to beta: 400 invalid_record
}

// The rule of the first four resources is the owner's: a user who did not create a record does not see it, and no user is refused.
func TestTheOwnerRuleOfTheEdgeResources(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	for _, r := range []string{"customers", "orders", "tags", "order_tags"} {
		if st, _, _ := c.do("", "GET", "/"+r, ""); st != 403 {
			t.Errorf("%s with no user: %d", r, st)
		}
	}
	c.do("ann", "POST", "/customers", `{"id":"`+id(1)+`","name":"Ada"}`)
	if st, _, _ := c.do("bob", "GET", "/customers/"+id(1), ""); st != 404 {
		t.Errorf("another user's customer: %d", st)
	}
	if st, _, _ := c.do("ann", "GET", "/customers/"+id(1), ""); st != 200 {
		t.Errorf("own customer: %d", st)
	}
}

// A job of another company cannot be reached by a filter or an order, and a write that changes the company of a job is judged on the old and the new one.
func TestAJobOfAnotherCompanyIsNotReachableAndItsCompanyCannotBeChangedByAWrite(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	c.do("ann", "POST", "/clients", `{"id":"`+id(1)+`","company":"acme"}`)
	c.do("ann", "POST", "/clients", `{"id":"`+id(2)+`","company":"beta"}`)
	c.do("ann", "POST", "/jobs", `{"id":"`+id(3)+`","company":"acme","client_id":"`+id(1)+`"}`)
	c.do("ann", "POST", "/jobs", `{"id":"`+id(4)+`","company":"beta","client_id":"`+id(2)+`"}`)
	for _, q := range []string{"", "?company=acme", "?sort=created_at", "?sort=-updated_at"} {
		st, body, _ := c.do("bob", "GET", "/jobs"+q, "")
		if st != 200 || strings.Contains(body, id(3)) {
			t.Errorf("bob lists jobs through %q: %d %s", q, st, body)
		}
	}
	if st, _, _ := c.do("bob", "GET", "/jobs/"+id(3), ""); st != 404 {
		t.Errorf("bob gets a job of acme: %d", st)
	}
	_, _, v := c.do("bob", "GET", "/jobs/"+id(4), "")
	if st, _, _ := c.do("bob", "PATCH", "/jobs/"+id(4), `{"company":"acme"}`, "If-Match", v); st == 200 {
		t.Errorf("bob moves a job of beta to acme: %d", st)
	}
	if st, _, _ := c.do("ann", "PATCH", "/jobs/"+id(4), `{"company":"acme"}`, "If-Match", v); st == 200 { // acme is ann's, but the client is of beta
		t.Errorf("ann moves a job to a company other than its client's: %d", st)
	}
	if st, _, _ := c.do("", "GET", "/jobs", ""); st != 403 {
		t.Errorf("no user lists jobs: %d", st)
	}
}
