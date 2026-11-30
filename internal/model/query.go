// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
)

// Where is one condition of a list: the field, a comparison and a value in its
// Record form (a string, a json.Number or a bool). A NULL never matches.
type Where struct {
	Field string
	Type  Type
	Cmp   Cmp
	Value any
}

// Cmp is the comparison of a Where. Cmps is its one table: a Store, the filter parameters and OpenAPI all read it, so a
// new Cmp is a row there and a constant here. A Store given a Cmp that is not a row fails; it never guesses.
type Cmp string

const (
	Eq  Cmp = "eq"
	Gt  Cmp = "gt"
	Gte Cmp = "gte"
	Lt  Cmp = "lt"
	Lte Cmp = "lte"
	In  Cmp = "in" // the value of its Where is a []any of one to MaxLimit values of the field
)

// CmpInfo says what a Cmp means: its SQL operator, the words of an OpenAPI description, and whether a Compare result c of
// (record value, filter value) satisfies it. For a Cmp with List the Where holds a []any and a record satisfies it
// when Holds is true for one of its values.
type CmpInfo struct {
	SQL, Words string
	Holds      func(c int) bool
	List       bool
}

// Allows says whether the Cmp can be asked of a field of type t, an Enum or not, an actor stamp (created_by, updated_by) or not:
// a list of values (In) only of an id, a Ref, an Enum or an actor stamp. Both places that take a Cmp from outside, the filter
// parameters and the scope of a rule, ask it here.
func (o CmpInfo) Allows(t Type, enum, stamp bool) bool { return !o.List || t == Ref || enum || stamp }

var Cmps = map[Cmp]CmpInfo{
	Eq:  {"=", "equal to", func(c int) bool { return c == 0 }, false},
	Gt:  {">", "greater than", func(c int) bool { return c > 0 }, false},
	Gte: {">=", "greater than or equal to", func(c int) bool { return c >= 0 }, false},
	Lt:  {"<", "less than", func(c int) bool { return c < 0 }, false},
	Lte: {"<=", "less than or equal to", func(c int) bool { return c <= 0 }, false},
	In:  {"IN", "equal to one of", func(c int) bool { return c == 0 }, true},
}

// Position is where a page ended: the sort value and the id of its last record.
type Position struct {
	Value any
	ID    string
}

// Query is what a Store needs to find one page of a list. The order is
// (SortField, id), both ascending or both descending, so it is total and a page
// can continue after a Position even when the record there changed or was deleted.
type Query struct {
	Filters        []Where
	SortField      string // created_at, updated_at, or a field with Sort
	SortType       Type
	Desc           bool
	After          *Position // nil for the first page
	Limit          int
	IncludeDeleted bool
	// Answer says the rows make an answer of the API: a Store leaves the Secret fields out of them (Hide) before it weighs them
	// for the page bound, so the length of a page never depends on a Secret. A read for a rule, or a write, does not set it.
	Answer bool
}

// The cursor of a page is a token that holds where the page ended, which sort it
// belongs to and which filters (F, a digest of them; none for a list with no filter).
type CursorToken struct {
	K string `json:"k"`
	D bool   `json:"d,omitempty"`
	V any    `json:"v"`
	I string `json:"i"`
	F string `json:"f,omitempty"`
}

// FilterDigest names the filters of a list, in the order given: the same filters in another order, or with the values of
// an In in another order, are another list. It hashes text that does not move with the code: the field name, the name
// of its type as the API says it ("int", not the number of the constant), the Op's text and the value. A new Type
// between two others does not change a digest, so a cursor in flight stays valid.
func FilterDigest(fs []Where) string {
	if len(fs) == 0 {
		return ""
	}
	type wire struct { // the keys are written here, so renaming a Go field cannot change a digest
		Field string `json:"field"`
		Type  string `json:"type"`
		Op    Cmp    `json:"op"`
		Value any    `json:"value"`
	}
	ws := make([]wire, len(fs))
	for i, f := range fs {
		ws[i] = wire{f.Field, Types[f.Type].Name, f.Cmp, f.Value}
	}
	b, _ := json.Marshal(ws)
	sum := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(sum[:12])
}

func EncodeCursor(key string, desc bool, fs []Where, last Record) string {
	return EncodeToken(CursorToken{key, desc, last[key], last["id"].(string), FilterDigest(fs)})
}

func EncodeToken(c CursorToken) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// canonicalValue says v is in the form a Record holds it: a time in UTC with microseconds, an email in lower case.
func canonicalValue(t Type, v any) bool {
	s, ok := v.(string)
	n := Types[t].Normalize
	return !ok || n == nil || n(s) == s
}

// DecodeCursor reads a cursor. It accepts only what EncodeCursor makes: the same bytes
// come back from encoding what was read, the id is in lower case and a value that has a canonical
// form is in it. A cursor is a position in the data, not a secret, so the check is of its shape;
// one whose id was changed to another id is still a position.
func DecodeCursor(s, key string, t Type, desc bool, fs []Where) (*Position, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	var c CursorToken
	if err == nil {
		err = Unmarshal(raw, &c)
	}
	if err != nil || CanonicalID(c.I) != c.I || c.V == nil || !Types[t].Check(c.V) || !canonicalValue(t, c.V) {
		return nil, errors.New("cursor is not valid")
	}
	if EncodeToken(c) != s { // data after the object, a member that is not one, base64 that is not canonical: none is what was issued
		return nil, errors.New("cursor is not valid")
	}
	if c.K != key || c.D != desc {
		return nil, errors.New("cursor was made for another sort")
	}
	if c.F != FilterDigest(fs) {
		return nil, errors.New("cursor was made for other filters")
	}
	return &Position{c.V, c.I}, nil
}
