// Command pos-mcp serves the resource schema. Policies and workflows are installed through MCP. The cashier rows the demo policies install
// are open to anyone on loopback (no WithAuth), as the README says: this setup is for a local trial.
package main

import (
	"crypto/subtle"
	"net/http"
	"os"

	"github.com/agentum-cloud/z0"
)

func main() { z0.Run(schemas(), options(os.Getenv("POS_OWNER_KEY"))...) }

// schemas are the seven resources of the app.
func schemas() []z0.Interface {
	return []z0.Interface{Product{}, Customer{}, Sale{}, SaleItem{}, LoyaltyCredit{}, Receipt{}, Expense{}}
}

// The MCP client drafts the tables and the flow. The owner puts them in force with a request bearing Pos-Owner-Key.
// This trial on loopback has one key for one owner. An app with people has a sign-in (contrib/identity).
func options(key string) []z0.Option {
	return []z0.Option{z0.WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if sent := r.Header.Get("Pos-Owner-Key"); key != "" && subtle.ConstantTimeCompare([]byte(sent), []byte(key)) == 1 {
				r = r.WithContext(z0.WithActor(r.Context(), owner))
			}
			next.ServeHTTP(w, r)
		})
	})}
}

// owner is the actor that init --owner makes the manager of the policy tables.
const owner = "pos-owner"

type Product struct{ z0.Schema }

func (Product) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(100),
		z0.String("sku").MaxLen(40).Unique(),
		z0.String("barcode").MaxLen(60).Unique().Filter(),
		z0.String("category").MaxLen(60),
		z0.Int("price_cents").Min(1).Max(100_000_000),
		z0.Int("cost_cents").Min(0).Max(100_000_000),
		z0.Int("stock_received").Min(0),
	}
}

type Customer struct{ z0.Schema }

func (Customer) Fields() []z0.Field {
	return []z0.Field{z0.String("name").MaxLen(100), z0.Email("email").Optional(), z0.String("phone").MaxLen(40).Optional()}
}

type Sale struct{ z0.Schema }

func (Sale) Fields() []z0.Field {
	return []z0.Field{
		z0.Date("day").Filter().Immutable(),
		z0.Enum("method").Values("cash", "card", "transfer").Immutable(),
		z0.Enum("status").Values("draft", "submitted", "paid").Default("draft").Strict().Filter(),
		z0.Int("subtotal_cents").Min(1).Immutable(),
		z0.Int("tax_cents").Min(0).Immutable(),
		z0.Int("total_cents").Min(1).Immutable(),
		z0.Int("cost_cents").Min(0).Immutable(),
		z0.Int("points").Min(0).Immutable(),
	}
}

func (Sale) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", Customer{}).Optional().Immutable()} }

func (Sale) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("submit").Sets("status", "submitted").From("draft"),
		z0.Act("pay").Sets("status", "paid").From("submitted"),
	}
}

type SaleItem struct{ z0.Schema }

func (SaleItem) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("quantity").Min(1).Max(1000),
		z0.Int("unit_price_cents").Min(1),
		z0.Int("unit_cost_cents").Min(0),
		z0.Int("subtotal_cents").Min(1),
		z0.Int("cost_cents").Min(0),
	}
}
func (SaleItem) Edges() []z0.Edge {
	return []z0.Edge{z0.To("sale", Sale{}).Immutable().Part(), z0.To("product", Product{}).Immutable()}
}
func (SaleItem) Indexes() []z0.Index { return []z0.Index{z0.Unique("sale", "product")} }
func (SaleItem) Immutable() bool     { return true }

type LoyaltyCredit struct{ z0.Schema }

func (LoyaltyCredit) Fields() []z0.Field { return []z0.Field{z0.Int("points").Min(0)} }
func (LoyaltyCredit) Edges() []z0.Edge {
	return []z0.Edge{z0.To("customer", Customer{}).Immutable(), z0.To("sale", Sale{}).Unique().Immutable()}
}
func (LoyaltyCredit) Immutable() bool { return true }

type Receipt struct{ z0.Schema }

func (Receipt) Fields() []z0.Field { return nil }
func (Receipt) Edges() []z0.Edge   { return []z0.Edge{z0.To("sale", Sale{}).Unique().Immutable()} }
func (Receipt) Immutable() bool    { return true }

type Expense struct{ z0.Schema }

func (Expense) Fields() []z0.Field {
	return []z0.Field{
		z0.Date("day").Filter(),
		z0.String("description").MaxLen(200),
		z0.String("category").MaxLen(60),
		z0.Int("amount_cents").Min(1),
	}
}
