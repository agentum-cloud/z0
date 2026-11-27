package z0

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// product has Required sort fields, which order does not.
var product = Resource{
	Name:   "product",
	Plural: "products",
	Fields: []Field{
		{Name: "name", Type: String, Required: true, Filter: true},
		{Name: "price", Type: Int, Required: true, Filter: true, Sort: true},
		{Name: "listed_at", Type: Time, Required: true, Filter: true, Sort: true},
		{Name: "active", Type: Bool, Filter: true},
		{Name: "contact", Type: Email, Filter: true},
		{Name: "sku", Type: String, Unique: true},
		{Name: "login", Type: Email, Unique: true},
	},
}

func productServer(t *testing.T) http.Handler {
	t.Helper()
	h, err := Handler([]Resource{product}, NewMemoryStore([]Resource{product}))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		`{"name":"p1","price":10,"listed_at":"2026-11-05T08:00:00Z","active":true,"contact":"a@example.com"}`,
		`{"name":"p2","price":20,"listed_at":"2026-11-04T08:00:00Z","active":false}`,
		`{"name":"p3","price":20,"listed_at":"2026-11-03T08:00:00Z","active":true}`,
		`{"name":"p4","price":30,"listed_at":"2026-11-02T08:00:00Z"}`,
		`{"name":"p5","price":30,"listed_at":"2026-11-01T08:00:00Z","active":true}`,
	} {
		if w := do(h, "POST", "/products", p); w.Code != 201 {
			t.Fatalf("create %s: %d %s", p, w.Code, w.Body)
		}
	}
	return h
}

type page struct {
	Items []Record
	Next  string
}

func names(p page) string {
	var out []string
	for _, r := range p.Items {
		out = append(out, r["name"].(string))
	}
	return strings.Join(out, " ")
}

func get(t *testing.T, h http.Handler, query string) page {
	t.Helper()
	w := do(h, "GET", "/products?"+query, "")
	var p page
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != 200 {
		t.Fatalf("GET ?%s: %d %s", query, w.Code, w.Body)
	}
	return p
}

func TestListFiltersAndSort(t *testing.T) {
	h := productServer(t)
	for query, want := range map[string]string{
		"":                                    "p1 p2 p3 p4 p5",
		"price=20":                            "p2 p3",
		"price_gt=20":                         "p4 p5",
		"price_gte=20&price_lte=30":           "p2 p3 p4 p5",
		"price_lt=20":                         "p1",
		"active=true":                         "p1 p3 p5",
		"active=false":                        "p2",
		"name=p4":                             "p4",
		"contact=a%40example.com":             "p1",
		"listed_at_gte=2026-11-04T08:00:00Z":  "p1 p2",
		"created_at_gte=2000-01-01T00:00:00Z": "p1 p2 p3 p4 p5",
		"created_at_lt=2000-01-01T00:00:00Z":  "",
		"sort=-price&price_lte=20":            "p3 p2 p1", // ties come back in the order of the id, downwards: checked below
		"sort=listed_at":                      "p5 p4 p3 p2 p1",
		"sort=-listed_at":                     "p1 p2 p3 p4 p5",
		"sort=updated_at":                     "p1 p2 p3 p4 p5",
	} {
		got := names(get(t, h, query))
		if query == "sort=-price&price_lte=20" { // the two 20s are ordered by id, whatever it is
			if got != "p3 p2 p1" && got != "p2 p3 p1" {
				t.Errorf("?%s: %s", query, got)
			}
			continue
		}
		if got != want {
			t.Errorf("?%s: got %q, want %q", query, got, want)
		}
	}

	// pages by a sort key walk every record once, up and down
	for _, sort := range []string{"price", "-price", "listed_at", "-listed_at"} {
		var all []string
		q := "limit=2&sort=" + sort
		for n := 0; n < 10; n++ {
			p := get(t, h, q)
			all = append(all, strings.Fields(names(p))...)
			if p.Next == "" {
				break
			}
			q = "limit=2&sort=" + sort + "&cursor=" + p.Next
		}
		seen := map[string]bool{}
		for _, n := range all {
			seen[n] = true
		}
		if len(all) != 5 || len(seen) != 5 {
			t.Errorf("sort=%s in pages of 2: %v", sort, all)
		}
	}

	// a deleted record is listed only on request
	first := get(t, h, "limit=1").Items[0]["id"].(string)
	do(h, "DELETE", "/products/"+first, "")
	if got := names(get(t, h, "")); got != "p2 p3 p4 p5" {
		t.Errorf("after delete: %s", got)
	}
	if got := names(get(t, h, "include_deleted=true")); got != "p1 p2 p3 p4 p5" {
		t.Errorf("include_deleted: %s", got)
	}
	if got := names(get(t, h, "include_deleted=false&price=10")); got != "" {
		t.Errorf("include_deleted=false: %s", got)
	}
}

func TestListRejectsBadQueries(t *testing.T) {
	h := productServer(t)
	byPrice := get(t, h, "limit=1&sort=price").Next
	for name, query := range map[string]string{
		"unknown parameter":            "prise=1",
		"a field that is not filtered": "price2=1",
		"range on text":                "name_gt=a",
		"text for an int":              "price=abc",
		"fraction for an int":          "price_gte=1.5",
		"bad bool":                     "active=yes",
		"bad time":                     "listed_at_gte=yesterday",
		"bad email":                    "contact=nope",
		"sort by a text field":         "sort=name",
		"sort by nothing":              "sort=-",
		"sort by an unknown field":     "sort=color",
		"parameter twice":              "price=1&price=2",
		"bad include_deleted":          "include_deleted=maybe",
		"cursor of another sort":       "sort=-price&cursor=" + byPrice,
		"cursor without its sort":      "cursor=" + byPrice,
		"cursor that is no token":      "sort=price&cursor=" + url.QueryEscape("not a cursor"),
	} {
		w := do(h, "GET", "/products?"+query, "")
		if w.Code != 400 || w.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s (?%s): %d %s", name, query, w.Code, w.Body)
		}
	}
}

// TestSpecParamsAreAccepted sends every query parameter the spec documents and
// requires the handler to take it, so the spec cannot promise a filter that does not exist.
func TestSpecParamsAreAccepted(t *testing.T) {
	raw, err := OpenAPI([]Resource{product})
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Parameters []struct {
			Name   string
			Schema struct {
				Type   any
				Format string
				Enum   []string
			}
		}
	}
	if err := json.Unmarshal(spec.Paths["/products"]["get"], &list); err != nil {
		t.Fatal(err)
	}
	h := productServer(t)
	documented := map[string]bool{}
	for _, p := range list.Parameters {
		documented[p.Name] = true
		if p.Name == "cursor" {
			continue
		}
		value := "x"
		switch {
		case len(p.Schema.Enum) > 0:
			value = p.Schema.Enum[len(p.Schema.Enum)-1] // a descending sort, the least used
		case p.Schema.Type == "integer":
			value = "1"
		case p.Schema.Type == "boolean":
			value = "true"
		case p.Schema.Format == "date-time":
			value = "2026-11-27T08:00:00Z"
		case p.Schema.Format == "email":
			value = "a@example.com"
		}
		if w := do(h, "GET", "/products?"+p.Name+"="+url.QueryEscape(value), ""); w.Code != 200 {
			t.Errorf("documented parameter %s=%s: %d %s", p.Name, value, w.Code, w.Body)
		}
	}
	for _, want := range []string{"limit", "cursor", "sort", "include_deleted", "name", "price", "price_gt", "price_gte",
		"price_lt", "price_lte", "listed_at_lte", "active", "contact", "created_at_gte", "updated_at_lt"} {
		if !documented[want] {
			t.Errorf("parameter %s is not in the spec", want)
		}
	}
	for _, not := range []string{"name_gt", "active_gte", "contact_lt"} { // no order on these types
		if documented[not] {
			t.Errorf("parameter %s should not be in the spec", not)
		}
	}
	for _, p := range list.Parameters {
		if p.Name == "sort" {
			enum := strings.Join(p.Schema.Enum, " ")
			if enum != "created_at -created_at updated_at -updated_at price -price listed_at -listed_at" {
				t.Errorf("sort enum: %s", enum)
			}
		}
	}
}

func TestValidateListRules(t *testing.T) {
	with := func(f ...Field) Resource { return Resource{Name: "t", Plural: "ts", Fields: f} }
	for name, c := range map[string]struct {
		r       Resource
		wantErr bool
	}{
		"sorted required int":   {with(Field{Name: "a", Type: Int, Required: true, Sort: true}), false},
		"sorted required time":  {with(Field{Name: "a", Type: Time, Required: true, Sort: true}), false},
		"filtered text":         {with(Field{Name: "a", Type: String, Filter: true}), false},
		"filtered and sorted":   {with(Field{Name: "a", Type: Int, Required: true, Filter: true, Sort: true}), false},
		"sort not required":     {with(Field{Name: "a", Type: Int, Sort: true}), true},
		"sort text":             {with(Field{Name: "a", Type: String, Required: true, Sort: true}), true},
		"sort money":            {with(Field{Name: "a", Type: Money, Required: true, Sort: true}), true},
		"filter money":          {with(Field{Name: "a", Type: Money, Filter: true}), true},
		"reserved name":         {with(Field{Name: "limit", Type: Int, Filter: true}), true},
		"reserved cursor":       {with(Field{Name: "cursor", Type: String, Filter: true}), true},
		"a field called sort":   {with(Field{Name: "sort", Type: String}), false}, // not filterable, so no parameter
		"suffix collision":      {with(Field{Name: "a", Type: Int, Filter: true}, Field{Name: "a_gte", Type: Int, Filter: true}), true},
		"built-in collision":    {with(Field{Name: "created_at_gte", Type: Time, Filter: true}), true},
		"suffix without filter": {with(Field{Name: "a", Type: Int, Filter: true}, Field{Name: "a_gte", Type: Int}), false},
	} {
		if err := c.r.Validate(); (err != nil) != c.wantErr {
			t.Errorf("%s: Validate() = %v, wantErr %v", name, err, c.wantErr)
		}
	}
}

func TestUniqueOverHTTP(t *testing.T) {
	h := productServer(t)
	post := func(sku string) *httptest.ResponseRecorder {
		return do(h, "POST", "/products", `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"`+sku+`"}`)
	}
	idOf := func(w *httptest.ResponseRecorder) string {
		var r Record
		json.Unmarshal(w.Body.Bytes(), &r)
		return r["id"].(string)
	}
	a := post("A")
	if a.Code != 201 {
		t.Fatalf("A: %d %s", a.Code, a.Body)
	}
	dup := post("A")
	if dup.Code != 409 || dup.Header().Get("Content-Type") != "application/problem+json" || !strings.Contains(dup.Body.String(), "sku") {
		t.Fatalf("a second A: %d %s", dup.Code, dup.Body)
	}
	b := post("B")
	// PUT and PATCH to a taken value, and to its own
	path := "/products/" + idOf(b)
	if w := do(h, "PUT", path, `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"A"}`); w.Code != 409 {
		t.Errorf("PUT to a taken sku: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", path, `{"sku":"A"}`); w.Code != 409 {
		t.Errorf("PATCH to a taken sku: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", path, `{"sku":"B"}`); w.Code != 200 {
		t.Errorf("PATCH to its own sku: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", path, `{"sku":null}`); w.Code != 200 { // a unique field may be empty
		t.Errorf("PATCH removing sku: %d %s", w.Code, w.Body)
	}
	// delete frees the value, restore of the old one then conflicts
	idA := idOf(a)
	do(h, "DELETE", "/products/"+idA, "")
	if w := post("A"); w.Code != 201 {
		t.Fatalf("A after delete: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/products/"+idA+"/restore", ""); w.Code != 409 {
		t.Errorf("restore while A is taken: %d %s", w.Code, w.Body)
	}
}

func TestSpecDocuments409OnlyWhereUniqueExists(t *testing.T) {
	has409 := func(r Resource) map[string]bool {
		raw, _ := OpenAPI([]Resource{r})
		var spec struct {
			Paths map[string]map[string]json.RawMessage
		}
		json.Unmarshal(raw, &spec)
		out := map[string]bool{}
		for path, item := range spec.Paths {
			for method, op := range item {
				if method != "parameters" {
					out[method+" "+path] = strings.Contains(string(op), `"409"`)
				}
			}
		}
		return out
	}
	with := has409(product)
	for _, op := range []string{"post /products", "put /products/{id}", "patch /products/{id}", "post /products/{id}/restore"} {
		if !with[op] {
			t.Errorf("%s should document 409", op)
		}
	}
	for _, op := range []string{"get /products", "get /products/{id}", "delete /products/{id}"} {
		if with[op] {
			t.Errorf("%s should not document 409", op)
		}
	}
	for op, got := range has409(order) {
		if got {
			t.Errorf("order has no Unique field, yet %s documents 409", op)
		}
	}
}

func TestUniqueRules(t *testing.T) {
	with := func(f Field) Resource { return Resource{Name: "t", Plural: "ts", Fields: []Field{f}} }
	if err := with(Field{Name: "a", Type: Money, Unique: true}).Validate(); err == nil {
		t.Error("Unique on Money should be refused")
	}
	if err := with(Field{Name: "a", Type: Email, Unique: true}).Validate(); err != nil {
		t.Errorf("Unique on Email: %v", err)
	}
	ddl, err := SQL([]Resource{product})
	if err != nil {
		t.Fatal(err)
	}
	want := `CREATE UNIQUE INDEX "products_u6" ON "products" ("sku") WHERE "deleted_at" IS NULL;`
	if !strings.Contains(ddl, want) {
		t.Errorf("missing %s in:\n%s", want, ddl)
	}
}

func TestEmailIsKeptInLowerCase(t *testing.T) {
	h := productServer(t)
	body := func(login, contact string) string {
		return `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","login":"` + login + `","contact":"` + contact + `"}`
	}
	w := do(h, "POST", "/products", body("Ann@Example.COM", "Bob@Example.com"))
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"login":"ann@example.com"`) ||
		!strings.Contains(w.Body.String(), `"contact":"bob@example.com"`) {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var rec Record
	json.Unmarshal(w.Body.Bytes(), &rec)
	path := "/products/" + rec["id"].(string)

	// another spelling of the same address is the same address
	for _, login := range []string{"ann@example.com", "ANN@EXAMPLE.COM", "aNn@Example.Com"} {
		if w := do(h, "POST", "/products", body(login, "c@example.com")); w.Code != 409 {
			t.Errorf("login %s: want 409, got %d %s", login, w.Code, w.Body)
		}
	}
	// the same in PUT, PATCH and in a filter
	other := do(h, "POST", "/products", body("zed@example.com", "d@example.com"))
	var o Record
	json.Unmarshal(other.Body.Bytes(), &o)
	otherPath := "/products/" + o["id"].(string)
	if w := do(h, "PATCH", otherPath, `{"login":"ANN@example.com"}`); w.Code != 409 {
		t.Errorf("PATCH to another spelling of a taken login: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", path, `{"contact":"NEW@Example.com"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"contact":"new@example.com"`) {
		t.Errorf("PATCH: %d %s", w.Code, w.Body)
	}
	for _, q := range []string{"contact=NEW%40Example.COM", "contact=new%40example.com"} {
		if got := names(get(t, h, q)); got != "x" {
			t.Errorf("?%s found %q, want the one record", q, got)
		}
	}
}
