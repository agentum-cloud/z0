// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"

	"github.com/agentum-cloud/z0/internal/model"
)

// Edge is a reference from the resource that declares it to another. It is made by [To] only.
type Edge interface {
	build() (model.Field, pos, error)
}

// EdgeBuilder is an edge and what it allows; every method returns it. An edge is required unless [EdgeBuilder.Optional] says so.
type EdgeBuilder struct {
	f   model.Field
	err error
	pos pos
}

// To is an edge from the resource that declares it, which holds the key, to the resource target. The edge named "customer" gives the
// record a field customer_id, the id of a live record of the target; the target gets the link back, named for the plural of the
// resource that holds the key. A schema declares its edges with a method Edges() []Edge.
//
//	func (Order) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", Customer{})} }
func To(name string, target Interface) *EdgeBuilder {
	b := &EdgeBuilder{f: model.Field{Name: name + "_id", Type: model.Ref, Filter: true}}
	if _, file, line, ok := runtime.Caller(1); ok {
		b.pos = pos{file, line}
	}
	switch n, ok := nameOf(target); {
	case name == "":
		b.err = errors.New("an edge needs a name")
	case !ok:
		b.err = fmt.Errorf("the target of edge %q must be a named type that embeds z0.Schema", name)
	default:
		b.f.Target = n
	}
	return b
}

func (b *EdgeBuilder) build() (model.Field, pos, error) {
	if b == nil {
		return model.Field{}, pos{}, errors.New("a nil edge")
	}
	return b.f, b.pos, b.err
}

// Ref names the link back on the target; it is needed when two edges of one resource name the same target.
func (b *EdgeBuilder) Ref(name string) *EdgeBuilder { b.f.Inverse = name; return b }

// Optional lets a write leave the edge out or null.
func (b *EdgeBuilder) Optional() *EdgeBuilder { b.f.Optional = true; return b }

// Unique allows one live record of the resource for each record of the target: a one-to-one edge.
func (b *EdgeBuilder) Unique() *EdgeBuilder { b.f.Unique = true; return b }

// Immutable fixes the edge at the create: a PUT or a PATCH that moves it is refused with 400 immutable.
func (b *EdgeBuilder) Immutable() *EdgeBuilder { b.f.Immutable = true; return b }

// Strict makes the edge change only by the route of an action whose Input holds it, as [FieldBuilder.Strict]. An edge has no Default,
// so a Strict edge must be [EdgeBuilder.Optional] (else the schema is refused at start) and a record starts with none. Experimental.
func (b *EdgeBuilder) Strict() *EdgeBuilder { b.f.Strict = true; return b }

// HookSet makes the edge one no client body writes: the Hook of the resource sets it, as [FieldBuilder.HookSet] (a body that names it is
// 400 generated on every route, unless a replace or a patch repeats the stored value). The token is asked no read scope of its target, since
// no body names it; the rows of the target judge it all the same. Experimental.
func (b *EdgeBuilder) HookSet() *EdgeBuilder { b.f.HookSet = true; return b }

// Part says the record is a part of the record the edge names, as a line is of an order: every write of it (create, update, patch,
// delete, restore) bumps the version and updated_at of that record in the same transaction, so an If-Match of the whole is stale
// once a part changed. The bump is a write of the target in the transaction of the part: no hook, no rule, no outbox message, and
// one for each write (a /batch of three lines of one order raises its version by three). The target is not deleted with its parts.
func (b *EdgeBuilder) Part() *EdgeBuilder { b.f.Part = true; return b }

// Cascade says a delete of the target deletes the live records that name it, each by its own delete (docs/schema.md, "Edges", says how:
// its rows, its scope, its bound). Without Cascade a delete of the target is refused 409 referenced while a live record names it
// (restrict, the default). Experimental.
func (b *EdgeBuilder) Cascade() *EdgeBuilder { b.f.Cascade = true; return b }

// nameOf is the resource name of a schema type, as resourceOf makes it.
func nameOf(s Interface) (string, bool) {
	t := reflect.TypeOf(s)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Name() == "" {
		return "", false
	}
	return snake(t.Name()), true
}
