// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// MaxDocument is the largest document, in bytes: one compile, one cache entry.
const MaxDocument = 256 << 10

// The bounds of a document. A document over one is refused when it is saved.
const (
	MaxRows      = 64
	MaxTables    = 8 // per resource
	MaxCases     = 200
	maxClassNeed = 16
)

const (
	allow, deny = "allow", "deny"
	moveForm    = `^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`
	keyForm     = `^[a-z][a-z0-9_-]{0,63}$`
)

var (
	keyRe  = regexp.MustCompile(keyForm)
	moveRe = regexp.MustCompile(moveForm)
)

// A Document is one version of a policy: the decision tables of the resources and the meta rows that say who may change the document.
// Schema is 1; every member the decoder does not know is refused, at any depth.
type Document struct {
	Schema int
	Tables []Table
	Meta   Meta
	// HighImpact are the keys of the settings a person must confirm (the Hook of the settings module proposes a change of one of them instead of
	// applying it): data of the version, a set of keys without qualifier. Absent or empty: no key is high impact under this version.
	HighImpact []string
	Cases      []Case
}

// A Meta is the meta rows: who may decide a change of the document, and how. They are data like any row: the engine reads those of the
// version in force before a change to judge it, never those the change brings.
type Meta struct {
	Who        []string // the actors that may decide; nil: everyone; empty: no one
	Classes    map[string]ClassRule
	PersonOnly []string // the moves only a person makes ("policy.approve")
}

// Classes is the four classes of a change the server computes from the two documents, never from the request.
var Classes = []string{"ordinary", "narrows", "widens", "meta"}

// A ClassRule says how a change of one class is decided: Need distinct actors confirm it, Apart says none of them is its writer, and
// Moves are the moves that confirm it ("module.move").
type ClassRule struct {
	Need  int
	Apart bool
	Moves []string
}

// A Case is an example CI runs against the document: a request, and whether it is allowed.
type Case struct {
	Key, Title, Resource string
	Action, Kind, Actor  string
	Anonymous            bool
	Record               json.RawMessage
	Expect               string
}

// ParseDocument reads a document: JSON of at most 256 KB, "schema": 1, a member name nowhere twice, no member the format does not know
// at any depth, every bound of the format (columns, rows, tables, keys, lists as sets). Every fault is in the *[Error], each at its
// pointer. It does not look at the catalogue of the running app: see [Document.Validate].
func ParseDocument(data []byte) (Document, error) {
	var f faults
	if len(data) > MaxDocument {
		f.add("", FaultTooLong, "a document is at most %d bytes, this has %d", MaxDocument, len(data))
		return Document{}, f.err()
	}
	root, bad := readTree(data)
	if bad != nil {
		return Document{}, &Error{Faults: []Fault{*bad}}
	}
	var d Document
	o := object(&f, root, "")
	if o == nil {
		return d, f.err()
	}
	if v, p, ok := o.get("schema"); !ok {
		f.add(p, FaultRequired, `"schema" is required: this release reads schema 1`)
	} else if v.k != kNum || v.n.String() != "1" {
		f.add(p, FaultBadValue, "this release reads schema 1 only")
	}
	d.Schema = 1
	if v, p, ok := o.get("tables"); !ok {
		f.add(p, FaultRequired, `"tables" is required (it may be empty)`)
	} else if v.k != kArr {
		f.add(p, FaultWrongType, "an array is expected, not %s", v.k)
	} else {
		keys := map[string]bool{}
		for i, tv := range v.arr {
			d.Tables = append(d.Tables, readTable(&f, tv, fmt.Sprintf("%s/%d", p, i), keys))
		}
	}
	if v, p, ok := o.get("meta"); !ok {
		f.add(p, FaultRequired, `"meta" is required: a document without meta rows could never be changed`)
	} else {
		d.Meta = readMeta(&f, v, p)
	}
	d.HighImpact, _ = o.strs("high_impact", false, 200, 165)
	if v, p, ok := o.get("cases"); ok {
		d.Cases = readCases(&f, v, p)
	}
	o.done()
	return d, f.err()
}

// key reads the "key" member: a name of the form of keyRe, new among keys.
func key(o *obj, f *faults, keys map[string]bool) string {
	k := o.str("key", true, 1, 64)
	_, p, _ := o.get("key")
	switch {
	case k == "":
	case !keyRe.MatchString(k):
		f.add(p, FaultBadValue, "a key is a lower-case letter, then lower-case letters, digits, - and _, at most 64 in all")
	case keys[k]:
		f.add(p, FaultDuplicateKey, "the key %q is used twice here", k)
	}
	keys[k] = true
	return k
}

func readMeta(f *faults, v jv, ptr string) (m Meta) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	m.Who, _ = o.strs("who", false, 1000, 255)
	m.PersonOnly, _ = o.strs("person_only", false, 64, 128)
	for _, mv := range m.PersonOnly {
		if !moveRe.MatchString(mv) {
			_, p, _ := o.get("person_only")
			f.add(p, FaultBadValue, "a move is module.move, like policy.approve: %q", mv)
		}
	}
	m.Classes = map[string]ClassRule{}
	cv, p, ok := o.get("classes")
	switch {
	case !ok:
		f.add(p, FaultRequired, `"classes" is required: the four classes %v each say how a change is decided`, Classes)
	default:
		if co := object(f, cv, p); co != nil {
			for _, name := range Classes {
				rv, rp, ok := co.get(name)
				if !ok {
					f.add(rp, FaultRequired, "the class %q is required: a class with no rule could never be decided", name)
					continue
				}
				m.Classes[name] = readClass(f, rv, rp)
			}
			co.done()
		}
	}
	o.done()
	return m
}

func readClass(f *faults, v jv, ptr string) (c ClassRule) {
	o := object(f, v, ptr)
	if o == nil {
		return
	}
	c.Need = o.integer("need", true, 0, maxClassNeed)
	if _, p, ok := o.get("apart"); !ok {
		f.add(p, FaultRequired, `"apart" is required`)
	}
	c.Apart = o.boolean("apart")
	c.Moves, _ = o.strs("moves", true, 16, 128)
	for _, mv := range c.Moves {
		if !moveRe.MatchString(mv) {
			_, p, _ := o.get("moves")
			f.add(p, FaultBadValue, "a move is module.move, like policy.approve: %q", mv)
		}
	}
	o.done()
	return c
}

func readCases(f *faults, v jv, ptr string) (out []Case) {
	if v.k != kArr {
		f.add(ptr, FaultWrongType, "an array is expected, not %s", v.k)
		return nil
	}
	if len(v.arr) > MaxCases {
		f.add(ptr, FaultTooMany, "at most %d cases are expected, not %d", MaxCases, len(v.arr))
	}
	keys := map[string]bool{}
	for i, cv := range v.arr {
		p := fmt.Sprintf("%s/%d", ptr, i)
		o := object(f, cv, p)
		if o == nil {
			continue
		}
		var c Case
		c.Key = key(o, f, keys)
		c.Title = o.str("title", true, 1, 120)
		c.Resource = o.str("resource", true, 1, 63)
		c.Action = o.str("action", true, 1, 63)
		c.Kind = o.str("kind", false, 0, 16)
		c.Actor = o.str("actor", false, 0, 255)
		c.Anonymous = o.boolean("anonymous")
		c.Expect = o.enum("expect", true, allow, deny)
		if rv, rp, ok := o.get("record"); ok {
			if rv.k != kObj {
				f.add(rp, FaultWrongType, "an object is expected, not %s", rv.k)
			} else {
				c.Record = rv.bytes()
			}
		}
		o.done()
		out = append(out, c)
	}
	return out
}

// bytes is the JSON of a value (the members in the order written).
func (v jv) bytes() []byte {
	b, _ := json.Marshal(v.any())
	return b
}

func (v jv) any() any {
	switch v.k {
	case kObj:
		m := make(map[string]any, len(v.mem))
		for _, e := range v.mem {
			m[e.name] = e.v.any()
		}
		return m
	case kArr:
		a := make([]any, len(v.arr))
		for i, e := range v.arr {
			a[i] = e.any()
		}
		return a
	case kStr:
		return v.s
	case kNum:
		return v.n
	case kBool:
		return v.b
	}
	return nil
}
