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
}

// Reads visits both sides of each atom, in source order, including the conditions of nested reads.
func (n *Node) Reads(at string, visit func(ReadSite)) {
	switch n.Op {
	case model.All, model.Any:
		for i := range n.Subs {
			n.Subs[i].Reads(at+"/"+string(n.Op)+"/"+strconv.Itoa(i), visit)
		}
	case model.Not:
		n.Subs[0].Reads(at+"/not", visit)
	default:
		if n.Field != "" {
			visit(ReadSite{Pointer: at + "/field", Name: n.Field, Tested: true})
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
		v.Where.Reads(at+"/"+v.Fn+"/where", visit)
	}
	for i := range v.Args {
		p := at + "/" + model.PointerToken(v.Fn)
		switch {
		case v.Kind == Path:
			p = at + "/path/from"
		case v.Kind == SetVal && v.Fn == "size":
		default:
			p += "/" + strconv.Itoa(i)
		}
		v.Args[i].Reads(p, visit)
	}
}
