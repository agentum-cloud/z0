package z0

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

var update = flag.Bool("update", false, "rewrite testdata golden files")

var order = model.Resource{
	Name:   "order",
	Plural: "orders",
	Fields: []model.Field{
		{Name: "number", Type: model.String, Filter: true},
		{Name: "total", Type: model.Int, Optional: true, Filter: true},
		{Name: "paid", Type: model.Bool, Optional: true, Filter: true},
		{Name: "placed_at", Type: model.Time, Optional: true, Filter: true},
		{Name: "contact", Type: model.Email, Optional: true, Filter: true},
		{Name: "phone", Type: model.Phone, Optional: true},
		{Name: "website", Type: model.URL, Optional: true},
		{Name: "domain", Type: model.Domain, Optional: true},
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

// The two functions of the root that only the stores of other packages call still forward: a new record is made, and a purge of a
// store with no Idempotency-Key forgets none.
func TestTheForwardingFuncsStillWork(t *testing.T) {
	if r := NewRecord(Record{"number": "A"}, Stamp{}); r["number"] != "A" {
		t.Fatalf("NewRecord: %v", r)
	}
	if n, err := PurgeKeys(context.Background(), NewMemoryStore(order), time.Now()); err != nil || n != 0 {
		t.Fatalf("PurgeKeys: %d %v", n, err)
	}
}
