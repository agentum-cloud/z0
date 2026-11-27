package z0

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

var update = flag.Bool("update", false, "rewrite testdata golden files")

var order = model.Resource{
	Name:   "order",
	Plural: "orders",
	Fields: []model.Field{
		{Name: "number", Type: model.String, Required: true, Filter: true},
		{Name: "total", Type: model.Int, Filter: true},
		{Name: "paid", Type: model.Bool, Filter: true},
		{Name: "placed_at", Type: model.Time, Filter: true},
		{Name: "contact", Type: model.Email, Filter: true},
		{Name: "phone", Type: model.Phone},
		{Name: "website", Type: model.URL},
		{Name: "domain", Type: model.Domain},
	},
}

func call(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	h.ServeHTTP(w, req)
	return w
}

// The names the root keeps for a user work: a Handler over a memory store answers a GET, and OpenAPI describes the same resource.
func TestThePublicNamesStillWork(t *testing.T) {
	h, err := Handler([]Resource{order}, NewMemoryStore(order), WithBasePath("/api"))
	if err != nil {
		t.Fatal(err)
	}
	if w := call(h, "GET", "/orders", ""); w.Code != 200 {
		t.Fatalf("GET /orders: %d %s", w.Code, w.Body)
	}
	if spec, err := OpenAPI([]Resource{order}, WithBasePath("/api")); err != nil || len(spec) == 0 {
		t.Fatalf("OpenAPI: %v", err)
	}
}
