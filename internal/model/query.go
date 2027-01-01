// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

// Where is one condition of a list: the field, a comparison and a value in its
// Record form (a string, a json.Number or a bool). It is TRUE, FALSE or NULL, as in SQL, and a list keeps what is TRUE: a comparison
// with a NULL on either side is NULL. A value of an in list may be nil, SQL's NULL.
//
// A Where of Cmp Any, All, Not or Unless is a node of a scope's tree, not a comparison: Sub holds its conditions (Any: at least one
// holds, none is false; All: every one holds, none is true; Unless: two, the allow side and the deny side, and a record is kept when
// the first holds and the second is definitely false, a NULL on the deny side denying). A Store reads them from the table of Cmps for a comparison
// and from this doc for a node; a client's filter is a node only for _ne, an Any that names its Field (Param.Where). The tree is bounded (see MaxScopeDepth, MaxScopeNodes).
type Where struct {
	Field    string
	Type     Type
	Cmp      Cmp
	Value    any
	Sub      []Where
	Resource string
	// Left is the expression a comparison tests instead of Field; nil tests the column. A Value, or an element of a list, may be an *Expr.
	Left *Expr
	// ByID, of an In, a NotIn, an Eq or a Ne with an *Expr on a side, says one side is who wrote a record (a String: created_by, updated_by) and the other ids
	// (a Ref), Type being the left's: the text names a record when, in lower case, it is its id. Any other text names none, and is not left out of a list.
	ByID bool
	// Fold, of a Contains, is the Fold the Value was made with: [Matches] folds the stored value with it. PostgreSQL reads the column
	// <Field>_fold, which was written with the same Fold, and ignores it. It is no part of a cursor's digest.
	Fold TextFold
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

// The nodes of a scope's tree. They are not rows of Cmps (a filter parameter and an OpenAPI description never offer them), and
// are not typed Cmp, which the stability test reads as a suffix of the wire.
const (
	Any    = Cmp("any")
	All    = Cmp("all")
	Unless = Cmp("unless") // its two Sub are the allow side and the deny side: a record is kept when the first holds and the second is definitely false
	Not    = Cmp("not")    // its one Sub, negated as Kleene's logic does: TRUE and FALSE swap, NULL stays NULL
)

// The comparisons only a tree has, written by a Condition. Like the nodes they are not rows of Cmps: a Store judges Ne and NotIn as the
// not of Eq and In (see Base), IsNull and NotNull ask whether the field is empty (never NULL themselves), and Null is the constant NULL
// (TRUE is an All of none, FALSE an Any of none).
const (
	Ne      = Cmp("ne")
	NotIn   = Cmp("not_in")
	IsNull  = Cmp("is_null")
	NotNull = Cmp("not_null")
	Null    = Cmp("null")
	// Contains is the comparison of ?name_contains=: the stored value, folded, holds the Value, a folded text that is not empty, at any
	// place. A NULL value never does. It is no row of Cmps (no list of values, no range): a Store reads it here.
	Contains = Cmp("contains")
)

// Base is the row of Cmps a comparison is judged by, and whether its answer is negated: ne is the not of eq, not_in of in. IsNull and
// NotNull take a field as Eq does.
func (c Cmp) Base() (row Cmp, neg bool) {
	switch c {
	case Ne:
		return Eq, true
	case NotIn:
		return In, true
	case IsNull, NotNull:
		return Eq, false
	}
	return c, false
}

// The bounds of a scope's tree (tuning, not promised): a flat OR of ANDs of the same rule grows past 65,000 terms against 52 nodes of
// a tree, so a rule's tree is cut off at a depth and a size, and a read of the transaction (a write asks it of the record in hand) that
// names the record judged, or reads one that does, runs once per record, so it is counted on its own; a read of nothing but the actor
// and the request is one InitPlan a statement and adds only its nodes. An aggregate or a list read in several places is counted once (Expr.Canon): it is asked and
// compiled once. The size is a cost bound, not derived from the 65,535 parameters of a statement: 327 nodes of a 200-value `in` plan in
// 17 to 96 ms and cost 11 us a record; the parameters of a whole statement are counted before it is sent (too_many_parameters).
const (
	MaxScopeDepth      = 4   // nested Any, All, Not and Unless
	MaxScopeNodes      = 327 // every condition of the tree, leaves and nodes
	MaxScopeAggregates = 16  // reads of the tree that name the record judged, or read one that does
)

// CmpInfo says what a Cmp means: its SQL operator, the words of an OpenAPI description, and whether a Compare result c of
// (record value, filter value) satisfies it. For a Cmp with List the Where holds a []any and a record satisfies it
// when Holds is true for one of its values.
type CmpInfo struct {
	SQL, Words string
	Holds      func(c int) bool
	List       bool
}

// Allows says whether the Cmp can be asked of a field of type t, an Enum or not, a stamp (IsStamp) or not:
// a list of values (In) only of an id, a Ref, an Enum or a stamp. Both places that take a Cmp from outside, the filter
// parameters and the scope of a rule, ask it here.
func (o CmpInfo) Allows(t Type, enum, stamp bool) bool { return !o.List || t == Ref || enum || stamp }

// AllowsInRule is Allows for a condition of a rule, which also takes a list of plain strings or of Emails (each literal read as its
// normal form): the same as an Any of Eq, written shorter. The filter parameters keep Allows, since a client's list of strings would be
// unbounded work.
func (o CmpInfo) AllowsInRule(t Type, enum, stamp bool) bool {
	return o.Allows(t, enum, stamp) || t == String || t == Email
}

var Cmps = map[Cmp]CmpInfo{
	Eq:  {"=", "equal to", func(c int) bool { return c == 0 }, false},
	Gt:  {">", "greater than", func(c int) bool { return c > 0 }, false},
	Gte: {">=", "greater than or equal to", func(c int) bool { return c >= 0 }, false},
	Lt:  {"<", "less than", func(c int) bool { return c < 0 }, false},
	Lte: {"<=", "less than or equal to", func(c int) bool { return c <= 0 }, false},
	In:  {"IN", "equal to one of", func(c int) bool { return c == 0 }, true},
}

// Position is where a page ended: the sort value and the id of its last record. The value is nil when the sort field is masked on it.
type Position struct {
	Value any
	ID    string
}

// Query is what a Store needs to find one page of a list. The order is
// (SortField, id), both ascending or both descending, so it is total and a page
// can continue after a Position even when the record there changed or was deleted.
type Query struct {
	ControlOnly bool // restrict requests and votes read by a Match inside a control write
	Filters     []Where
	SortField   string // created_at, updated_at, or a field with Sort
	SortType    Type
	// SortMask, when not nil, is where the sort field is shown (draft §6): the sort value of a record it does not hold TRUE on is NULL,
	// which sorts last ascending and first descending (PostgreSQL's default), and a Position may hold it.
	SortMask []Where
	// Mask is the field mask of a read (draft §6): each field it names is hidden on a record its filters do not hold TRUE on. A Store
	// returns each record without its hidden fields, judged on the record as stored, and weighs it so for the page bound: the length
	// of a page never depends on a hidden value, and PostgreSQL selects a hidden value as NULL, so it is never read into memory.
	Mask           map[string][]Where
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
// between two others does not change a digest, so a cursor in flight stays valid. It reads the scoped filters: an Expr's Conds, which
// Scope clears, are not part of it.
// A value JSON cannot hold (a NaN, a channel) is an error, never a digest that every such list shares.
func FilterDigest(fs []Where) (string, error) {
	if len(fs) == 0 {
		return "", nil
	}
	b, err := json.Marshal(digestWire(fs))
	if err != nil {
		return "", fmt.Errorf("the filters of the list cannot be digested: %w", err)
	}
	sum := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(sum[:12]), nil
}

type wire struct { // the keys are written here, so renaming a Go field cannot change a digest
	Field string `json:"field"`
	Type  string `json:"type"`
	Op    Cmp    `json:"op"`
	Value any    `json:"value"`
	Sub   []wire `json:"sub,omitempty"` // a node's conditions; a comparison writes none, so its digest is what it was before nodes
	Res   string `json:"res,omitempty"`
	Left  *Expr  `json:"left,omitempty"`
}

func digestWire(fs []Where) []wire {
	ws := make([]wire, len(fs))
	for i, f := range fs {
		ws[i] = wire{f.Field, Types[f.Type].Name, f.Cmp, f.Value, digestWire(f.Sub), f.Resource, f.Left}
	}
	return ws
}

func EncodeCursor(key string, desc bool, fs []Where, last Record) (string, error) {
	digest, err := FilterDigest(fs)
	if err != nil {
		return "", err
	}
	return EncodeToken(CursorToken{key, desc, last[key], last["id"].(string), digest}), nil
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
// form is in it; a null value is the position of a record whose sort field is masked (Query.SortMask). A cursor is a position in the
// data, not a secret, so the check is of its shape; one whose id was changed to another id is still a position.
func DecodeCursor(s, key string, t Type, desc bool, fs []Where) (*Position, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	var c CursorToken
	if err == nil {
		err = Unmarshal(raw, &c)
	}
	if err != nil || CanonicalID(c.I) != c.I || c.V != nil && (!Types[t].Check(c.V) || !canonicalValue(t, c.V)) {
		return nil, errors.New("cursor is not valid")
	}
	if EncodeToken(c) != s { // data after the object, a member that is not one, base64 that is not canonical: none is what was issued
		return nil, errors.New("cursor is not valid")
	}
	if c.K != key || c.D != desc {
		return nil, errors.New("cursor was made for another sort")
	}
	digest, err := FilterDigest(fs)
	if err != nil {
		return nil, err
	}
	if c.F != digest {
		return nil, errors.New("cursor was made for other filters")
	}
	return &Position{c.V, c.I}, nil
}
