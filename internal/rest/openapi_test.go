package rest

import (
	"bytes"
	"flag"
	"os"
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

func TestOpenAPIGolden(t *testing.T) {
	got, err := OpenAPI([]model.Resource{order})
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/order.openapi.json"
	if *update {
		if err := os.WriteFile(golden, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(got, '\n'), want) {
		t.Fatalf("OpenAPI output differs from %s; rerun with -update and review the diff", golden)
	}
}

func TestOpenAPIRejects(t *testing.T) {
	other := model.Resource{Name: "invoice", Plural: "orders"} // plural collides with order
	cases := map[string][]model.Resource{
		"invalid resource": {{Name: "Bad"}},
		"duplicate name":   {order, order},
		"duplicate plural": {order, other},
	}
	for name, rs := range cases {
		if _, err := OpenAPI(rs); err == nil {
			t.Errorf("%s: want error, got nil", name)
		}
	}
}
