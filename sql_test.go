package z0

import (
	"os"
	"strings"
	"testing"
)

func TestSQLGolden(t *testing.T) {
	got, err := SQL([]Resource{order})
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

func TestSQLRules(t *testing.T) {
	got, err := SQL([]Resource{{Name: "t", Plural: "ts", Fields: []Field{
		{Name: "a", Type: Money, Required: true},
		{Name: "b", Type: Money},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"a_amount" bigint NOT NULL`, `"a_currency" char(3) NOT NULL`,
		`CHECK (("b_amount" IS NULL) = ("b_currency" IS NULL))`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, `CHECK (("a_amount"`) {
		t.Errorf("a required money needs no CHECK:\n%s", got)
	}
}

func TestSQLRejects(t *testing.T) {
	cases := map[string][]Resource{
		"column collision": {{Name: "t", Plural: "ts", Fields: []Field{
			{Name: "price", Type: Money}, {Name: "price_amount", Type: Int}}}},
		"invalid resource": {{Name: "Bad"}},
		"duplicate plural": {order, {Name: "invoice", Plural: "orders"}},
	}
	for name, rs := range cases {
		if _, err := SQL(rs); err == nil {
			t.Errorf("%s: want error, got nil", name)
		}
	}
}
