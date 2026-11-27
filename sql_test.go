package z0

import (
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

func TestSQLGolden(t *testing.T) {
	got, err := SQL([]model.Resource{order})
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/order.sql"
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("SQL output differs from %s; rerun with -update and review the diff", golden)
	}
}

func TestSQLRejects(t *testing.T) {
	cases := map[string][]model.Resource{
		"invalid resource": {{Name: "Bad"}},
		"duplicate plural": {order, {Name: "invoice", Plural: "orders"}},
	}
	for name, rs := range cases {
		if _, err := SQL(rs); err == nil {
			t.Errorf("%s: want error, got nil", name)
		}
	}
}

func TestZ0PrefixIsReservedAndTheKeyTableIsInTheDDL(t *testing.T) {
	if _, err := SQL([]model.Resource{{Name: "x", Plural: "z0_things"}}); err == nil {
		t.Error("a plural that starts with z0_ should be refused")
	}
	ddl, err := SQL([]model.Resource{order})
	if err != nil || !strings.Contains(ddl, `CREATE TABLE "z0_idempotency"`) {
		t.Errorf("the DDL has no table for the keys: %v", err)
	}
}

func TestTheUniqueIndexIsInTheDDL(t *testing.T) {
	ddl, err := SQL([]model.Resource{{Name: "product", Plural: "products", Fields: []model.Field{{Name: "sku", Type: model.String, Optional: true, Unique: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	want := `CREATE UNIQUE INDEX "products_sku_key" ON "products" ("sku") WHERE (deleted_at IS NULL);`
	if !strings.Contains(ddl, want) {
		t.Errorf("missing %s in:\n%s", want, ddl)
	}
}
