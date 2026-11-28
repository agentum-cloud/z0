// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/base64"
	"encoding/json"
	"errors"
)

// Filter is one condition of a list: the field, a comparison and a value in its
// Record form (a string, a json.Number or a bool). A NULL never matches.
type Filter struct {
	Field string
	Type  Type
	Op    Op
	Value any
}

// Op is the comparison of a Filter. Ops is its one table: a Store, the filter parameters and OpenAPI all read it, so a
// new Op is a row there and a constant here. A Store given an Op that is not a row fails; it never guesses.
type Op string

const (
	Eq  Op = "eq"
	Gt  Op = "gt"
	Gte Op = "gte"
	Lt  Op = "lt"
	Lte Op = "lte"
)

// OpInfo says what an Op means: its SQL operator, the words of an OpenAPI description, and whether a Compare result c of
// (record value, filter value) satisfies it.
type OpInfo struct {
	SQL, Words string
	Holds      func(c int) bool
}

var Ops = map[Op]OpInfo{
	Eq:  {"=", "equal to", func(c int) bool { return c == 0 }},
	Gt:  {">", "greater than", func(c int) bool { return c > 0 }},
	Gte: {">=", "greater than or equal to", func(c int) bool { return c >= 0 }},
	Lt:  {"<", "less than", func(c int) bool { return c < 0 }},
	Lte: {"<=", "less than or equal to", func(c int) bool { return c <= 0 }},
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
	Filters        []Filter
	SortField      string // created_at, updated_at, or a field with Sort
	SortType       Type
	Desc           bool
	After          *Position // nil for the first page
	Limit          int
	IncludeDeleted bool
}

// The cursor of a page is a token that holds where the page ended and which
// sort it belongs to. ponytail: it does not bind the filters, a cursor used with
// other filters just continues from that position.
type CursorToken struct {
	K string `json:"k"`
	D bool   `json:"d,omitempty"`
	V any    `json:"v"`
	I string `json:"i"`
}

func EncodeCursor(key string, desc bool, last Record) string {
	return EncodeToken(CursorToken{key, desc, last[key], last["id"].(string)})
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
func DecodeCursor(s, key string, t Type, desc bool) (*Position, error) {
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
	return &Position{c.V, c.I}, nil
}
