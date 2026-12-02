package schema

import "github.com/agentum-cloud/z0"

// Product is one product of the catalog.
type Product struct {
	z0.Schema
	Owned
}

// Fields lists the fields of a product.
func (Product) Fields() []z0.Field {
	return []z0.Field{
		z0.String("sku").MaxLen(100).Unique().Filter(),
		z0.String("title"),
		z0.Int("price").Min(0),
		z0.Bool("in_stock").Optional().Filter(),
	}
}
