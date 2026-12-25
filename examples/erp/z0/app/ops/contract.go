// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/master"
)

// Contract is an agreement with a customer (case 12). Staff write it while it is a draft and submit it; a staff member who wrote none of it
// approves it in person, after a legal review (a second person's vote) when it is non-standard or over 50,000. The flow ops-contract has it
// e-signed; ops-renew flags it for renewal 60 days before it ends.
type Contract struct{ z0.Schema }

// Fields of a contract.
func (Contract) Fields() []z0.Field {
	return []z0.Field{
		z0.String("subject").MaxLen(200).Optional().Title().Comment("What is agreed, in a few words: the contract is called by it."),
		z0.Decimal("value", 14, 2).Check(`{"field":"value","gte":0}`),
		z0.Bool("non_standard").Label("Terms of its own").Default(false).Comment("Terms off the company's template: the approval needs a legal review."),
		z0.Time("ends_at").Filter(),
		z0.Enum("status").Values("draft", "submitted", "approved", "signed").Default("draft").Strict().Filter(),
		z0.Enum("renewal").Values("no", "due").Default("no").Strict().Filter(),
	}
}

// Edges: the customer.
func (Contract) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", master.Customer{})} }

// Writers: the four-eyes row and the legal review read who wrote the contract.
func (Contract) Writers() bool { return true }

// Actions of a contract.
func (Contract) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("submit").Sets("status", "submitted").From("draft"),
		z0.Act("approve").Sets("status", "approved").From("submitted"),
		z0.Act("sign").Sets("status", "signed").From("approved"),
		z0.Act("flag_renewal").Sets("renewal", "due").From("no"),
	}
}

// SignatureRequest is the envelope of a contract at the e-signature service: the handler ops sends it and marks it sent with the service's
// reference; the service signs it when the customer has signed.
type SignatureRequest struct{ z0.Schema }

// Fields of a signature request.
func (SignatureRequest) Fields() []z0.Field {
	return []z0.Field{
		z0.String("ref").Label("Reference").MaxLen(64).Optional().Strict(),
		z0.Enum("status").Values("pending", "sent", "signed").Default("pending").Strict().Filter(),
	}
}

// Edges: the contract, one request each.
func (SignatureRequest) Edges() []z0.Edge { return []z0.Edge{z0.To("contract", Contract{}).Unique()} }

// Actions of a signature request.
func (SignatureRequest) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("mark_sent").Sets("status", "sent").From("pending").Input("ref"),
		z0.Act("sign").Sets("status", "signed").From("sent"),
	}
}
