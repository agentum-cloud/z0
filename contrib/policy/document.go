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
	MaxRows   = 64
	MaxTables = 8 // per resource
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

// A Document is the decision tables of an app read in one piece: what the tests and the start check hold many tables in. Schema is 1; every
// member the decoder does not know is refused, at any depth.
type Document struct {
	Schema int
	Tables []Table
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
