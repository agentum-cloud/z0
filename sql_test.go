package z0

import (
	"os"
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
