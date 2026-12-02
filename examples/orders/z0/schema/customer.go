package schema

import "github.com/agentum-cloud/z0"

// Customer is one customer; the orders name it.
type Customer struct {
	z0.Schema
	Owned
}

// Fields lists the fields of a customer.
func (Customer) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(100).Filter(),
		z0.Email("email").Optional(),
	}
}
