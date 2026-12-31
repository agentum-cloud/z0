// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"strconv"

	"github.com/agentum-cloud/z0/internal/model"
)

// ReadSite is one use in a parsed condition or term, before binding folds its operands.
// Pointer identifies the use in the document. A tested field may be a bare name.
type ReadSite struct {
	Pointer, Name string
	Tested        bool
	Top           bool // a tested field of the outer record, never of a nested read
}

// Reads visits both sides of each atom, in source order, including the conditions of nested reads.
func (n *Node) Reads(at string, visit func(ReadSite)) {
	n.reads(at, true, visit)
}

func (n *Node) reads(at string, top bool, visit func(ReadSite)) {
	switch n.Op {
	case model.All, model.Any:
		for i := range n.Subs {
			n.Subs[i].reads(at+"/"+string(n.Op)+"/"+strconv.Itoa(i), top, visit)
		}
	case model.Not:
		n.Subs[0].reads(at+"/not", top, visit)
	default:
		if n.Field != "" {
			visit(ReadSite{Pointer: at + "/field", Name: n.Field, Tested: true, Top: top})
		}
		for i := range n.Vals {
			p := at + "/" + gram(n.Op)
			if isList(n.Op) && !n.Vals[i].List {
				p += "/" + strconv.Itoa(i)
			}
			n.Vals[i].Reads(p, visit)
		}
	}
}

// Reads visits the references in a term. String literals and names of columns never introduce a reference.
func (v *Value) Reads(at string, visit func(ReadSite)) {
	if v.Kind == Ref {
		visit(ReadSite{Pointer: at + "/ref", Name: v.RefText()})
		return
	}
	if v.Where != nil {
		v.Where.reads(at+"/"+v.Fn+"/where", false, visit)
	}
	v.arguments(at, func(x *Value, path string) { x.Reads(path, visit) })
}

// Walk visits each operand at its JSON pointer, including reads nested
// inside arithmetic or calls. A where contains no further reads.
func (v *Value) Walk(at string, visit func(*Value, string)) {
	visit(v, at)
	v.arguments(at, func(x *Value, path string) { x.Walk(path, visit) })
}

func (v *Value) arguments(at string, visit func(*Value, string)) {
	for i := range v.Args {
		p := at + "/" + model.PointerToken(v.Fn)
		switch {
		case v.Kind == Path:
			p = at + "/path/from"
		case v.Kind == SetVal && v.Fn == "size":
		default:
			p += "/" + strconv.Itoa(i)
		}
		visit(&v.Args[i], p)
	}
}
