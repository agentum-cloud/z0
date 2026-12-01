// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// Effect is what an [Operation] does to the world.
//
// Experimental: see docs/stability.md.
type Effect string

const (
	EffectRead       Effect = Effect(model.EffectRead)       // it changes nothing
	EffectWrite      Effect = Effect(model.EffectWrite)      // it changes records of the application
	EffectHighImpact Effect = Effect(model.EffectHighImpact) // a move declared HighImpact: it pays, deletes or sends outside
	EffectExternal   Effect = Effect(model.EffectExternal)   // reserved: a call that leaves the transaction and needs an idempotency key; the flow module and adapters set it
	EffectPure       Effect = Effect(model.EffectPure)       // reserved: no authority, no write, no outside call, no clock, the same output for the same input; the flow module sets it
)

// Operation is one thing the API can do, read as data: the same row the routes, the OpenAPI description and the hypermedia controls
// are made from.
//
// Experimental: see docs/stability.md.
type Operation struct {
	Resource   string   // the resource's name ("order"), "" for batch
	Name       string   // "update", "approve"; with the resource, the key "order.update"
	ID         string   // the operationId of OpenAPI
	Method     string   // "GET"
	Path       string   // "/orders/{id}/approve"
	Effect     Effect   // read, write or high_impact
	Scope      string   // the scope a token needs ("orders:approve"), "" for batch, which needs those of its operations
	From       []string // of a move: the values of its field it starts from, empty for a move from any value
	To         string   // of a move: the value it ends in, "" when the body chooses it
	Input      []string // of a move: the fields its body may set
	Idempotent bool     // takes an Idempotency-Key
	IfMatch    bool     // takes an If-Match
	Errors     []string // the codes of the problem documents it can answer, sorted
}

// Operations lists every operation of schemas, the batch included, ordered by path and method as the OpenAPI description lists
// them. The schemas are checked as [New] checks them, with the same errors.
//
// Experimental: see docs/stability.md.
func Operations(schemas []Interface) ([]Operation, error) {
	rs, err := resources(schemas)
	if err != nil {
		return nil, err
	}
	var out []Operation
	for _, r := range rs {
		for _, o := range model.Catalogue(r) {
			out = append(out, publicOperation(r.Name, "/"+r.Plural+o.Path, o))
		}
	}
	out = append(out, publicOperation("", "/batch", model.BatchOperation(rs)))
	slices.SortStableFunc(out, func(a, b Operation) int {
		return strings.Compare(a.Path+" "+a.Method, b.Path+" "+b.Method)
	})
	return out, nil
}

func publicOperation(resource, path string, o model.Operation) Operation {
	op := Operation{Resource: resource, Name: o.Name, ID: o.ID, Method: o.Method, Path: path, Effect: Effect(o.Effect), Scope: o.Scope,
		From: slices.Clone(o.From), To: o.To, Idempotent: o.Idempotent, IfMatch: o.Version, Errors: slices.Clone(o.Errors)}
	if o.Move != nil {
		op.Input = slices.Clone(o.Move.Input)
	}
	return op
}
