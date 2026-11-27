package z0

import (
	"bytes"
	"flag"
	"os"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata golden files")

var order = Resource{
	Name:   "order",
	Plural: "orders",
	Fields: []Field{
		{Name: "number", Type: String, Required: true},
		{Name: "total", Type: Int},
		{Name: "paid", Type: Bool},
		{Name: "placed_at", Type: Time},
		{Name: "contact", Type: Email},
		{Name: "phone", Type: Phone},
		{Name: "website", Type: URL},
		{Name: "domain", Type: Domain},
		{Name: "price", Type: Money},
	},
}

func TestOpenAPIGolden(t *testing.T) {
	got, err := OpenAPI([]Resource{order})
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
	other := Resource{Name: "invoice", Plural: "orders"} // plural collides with order
	cases := map[string][]Resource{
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

func TestEveryTypeHasSchema(t *testing.T) {
	for _, ty := range []Type{String, Int, Bool, Time, Email, Phone, URL, Domain, Money} {
		if typeSchemas[ty] == nil {
			t.Errorf("type %d has no schema", ty)
		}
	}
}
