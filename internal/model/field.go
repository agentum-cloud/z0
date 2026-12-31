// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Field struct {
	Name string
	Type Type
	// Optional lets a write leave the field out or null; the column then allows NULL.
	// A field is required unless it says so.
	Optional bool
	// Filter lets a list be filtered by this field (?name=value, and for a type
	// that is Ordered in Types also ?name_gt, _gte, _lt, _lte) and gives it an index.
	Filter bool
	// Search, on a String field that is Filter, adds the filter ?name_contains= (the values that hold the text at any place, after the Fold
	// of the resource) and the stored column name_fold that answers it, with an index.
	Search bool
	// Sort lets a list be sorted by this field (?sort=name or ?sort=-name) and
	// gives it an index. Only a required (not Optional) field of a type that is Ordered
	// in Types can be sorted, so the column is never NULL.
	Sort bool
	// Unique means no two live records have the same value here; a write that
	// would make one answers 409. A NULL is never equal to another.
	Unique bool
	// ponytail: Default, Enum, the length and the range are kept by the API and shown in
	// the OpenAPI document; the DDL has no DEFAULT or CHECK for them, so a write that does
	// not go through z0 can break them. An app that needs one in the database declares it (CheckExpr).
	// Default is the value a create or an update gives the field when the body
	// has none (or null). It is a Go value of the field's type: a string, a bool
	// or an int. A patch does not use it; an absent field is kept as it is.
	Default any
	// Enum lists the only values a String field may have.
	Enum []string
	// MinLength and MaxLength bound a text field, in characters (zero is no
	// bound); MaxLength never exceeds what the type itself allows.
	MinLength, MaxLength int
	// Pattern is an RE2 expression a text field's whole value must match (it is anchored: ^(?:Pattern)$); a value that does not is a
	// wrong_type with the pattern in its detail. The OpenAPI schema carries the anchored form, so a JSON Schema validator and Violation agree.
	Pattern string
	// Min and Max bound an Int or a Decimal field (a whole number, compared exactly with the decimal); nil is no bound. Go 1.26 writes one as
	// new(int64(0)).
	Min, Max *int64
	// Precision and Scale are the digits of a Decimal, in all and after the point: numeric(Precision, Scale).
	Precision, Scale int
	// Target is the name of the resource a Ref field names (an edge: the field is the edge's name and _id); it is "" for any other type.
	Target string
	// Comment is the description of the field for people and agents: 1 to MaxComment characters.
	Comment string
	// Immutable means a write may set the field when it creates the record and never change it after: the engine refuses a
	// replace or a patch that ends with another value (CodeImmutable).
	Immutable bool
	// Inverse is the name of the link back on the target, "" for the plural of the resource that holds the field.
	Inverse string
	// Secret means a write may set the field, a Rule and the code that owns the resource see it (Resource.OpenedBy), and no answer ever holds it (see Hide). A replace that
	// leaves it out keeps the stored value. Its column holds the seal of the value (Sealed, seal.go), unless it is a Digest or the
	// previous digest of one, which are cut the same way and stored as their digest.
	Secret bool
	// Generated means the database provides the value (a default, a trigger, a generated column): a client cannot write the field
	// (CodeGenerated), z0 leaves its column out of the INSERT and the UPDATE and reads the stored row back, and a replace or a
	// patch keeps it. It is Optional.
	Generated bool
	// GeneratedAs is the value of a Generated field as the grammar writes it (a JSON value over $record.f), "" for a field the database
	// gives by its own means (a trigger, a default). The root binds it at build: GeneratedSQL is then its SQL, the expression of a STORED
	// generated column; or, for the fold of one String field (fold has no SQL twin), FoldFrom names that field and z0 writes the column, as
	// it writes the folded text of a Search field.
	GeneratedAs, GeneratedSQL, FoldFrom string
	// CheckExpr is a condition of the grammar over the fields of the record ($record.f, the bare names), "" for none; CheckSQL is its SQL,
	// the CHECK constraint of the table that the root compiles at build. PostgreSQL alone judges it: a NULL passes, as in SQL.
	CheckExpr, CheckSQL string
	// HookSet means the client body never writes the field: the Hook of the resource (or the engine's queued writes) does. The check
	// of the body before the hook leaves it out, a body that names it is refused (CodeGenerated), and a replace or a patch keeps it.
	// Whether it may stay empty is as for any field: Optional may stay NULL, a Default is where it starts, neither is required after the hook.
	HookSet bool
	// Part, on a Ref field (an edge), says the record is a part of the record the edge names: every write of it (create, update,
	// patch, delete, restore) bumps the version of that record, in the same transaction.
	Part bool
	// Cascade, on a Ref field (an edge), says a delete of the target deletes the live records that name it, each judged as its own delete
	// with the target's delete as Outer (Inbound.Cascade; the engine's queueCascade). Without it the delete is refused while one names the target.
	Cascade bool
	// NotEdge, on a String whose name ends in _id, says it is no reference: a key of another system, a foreign record's id, a name that
	// z0 does not check. It needs a Comment that says which; the gate of the repository fails a String named x_id that has neither an edge nor this.
	NotEdge bool
	// Strict says the field changes only by its actions, and a record starts at the Default (empty for an Optional field with none). A
	// field an action Sets (an Enum) changes by a declared edge or, from a value that is no longer one of Enum, back to the Default; any
	// other (Resource.StrictIn) only by the action a route names whose Input holds it.
	Strict bool
	// MaxSize and Accept are for a File field: the most bytes of an upload, and the exact media types it takes.
	MaxSize int64
	Accept  []string
	// Digest means z0 generates the value, stores only its digest (lowercase hex SHA-256 of DigestPrefix and the value, 64 characters) and
	// shows the value once, in the answer of the operation that makes it. It is Secret, Unique, MaxLen 64 and Optional (a pending record
	// has none): the builder sets them, and a record that is a Digest field's with any other of these is refused when the schema is made.
	Digest       bool
	DigestPrefix string
	// HookDigest means the module's Hook (or its own SQL) sets the value: the lowercase hex SHA-256 of a value it made itself, which it
	// looks up by SQL (z0.String(name).Digest("").HookSet()). It is Secret (cut at every exit), HookSet, Optional, MaxLen 64 with the
	// Pattern DigestPattern, never Unique, and stored as written: never sealed, so an index (Fields) may hold it. z0 neither makes nor
	// shows its value: it has no activate, hint or previous digest.
	HookDigest bool
	// Hint, on a String field, names the Digest field whose value's first MaxLength characters (at most MaxHint) z0 puts here when it makes the
	// value. It is Optional (NULL while the record is pending), is never written by a client, and is no Secret.
	Hint string
	// PreviousOf, on an Optional String Secret of MaxLength DigestLen, names the Digest field whose digest before the last regenerate this holds;
	// Window is the setting of how long that older value still opens (a Previous member has one, no other field does). UntilOf, on an
	// Optional Time, names the Digest field whose window ends here. Both are written by the regenerate alone (ServerSet): no body, no Hook.
	PreviousOf string
	Window     func(context.Context) time.Duration
	UntilOf    string
	// Label is the name of the field in words for people (a form, a column head): "" for none, and the name of the field is all there is.
	// 1 to MaxComment characters on one line: no control character and no bidirectional override (ForbiddenLine).
	Label string
	// Title says the field names a record of the resource to a person (a list row, a link, a choice): at most one field of a resource has it,
	// and no Secret, JSON or File field.
	Title bool
	// Grammar is the JSON Schema of the document of a JSON field; set by core's own resources, never by an app. The OpenAPI document and the
	// catalogue carry it once, as an entry of components/schemas, and the schema of the field refers to it.
	Grammar *Grammar
}

// Grammar is a JSON Schema kept as data: Name is its entry in components/schemas and Schemas every entry it needs (its own, and those it
// refers to by #/components/schemas/<name>), so no entry refers to a $defs or to an $id.
type Grammar struct {
	Name    string
	Schemas map[string]any
}

// NewGrammar reads the files, each a JSON object of entries by name, into a Grammar of the entry name. A bad embed is a fault of the
// build, so it panics at start.
func NewGrammar(name string, files ...[]byte) *Grammar {
	g := &Grammar{Name: name, Schemas: map[string]any{}}
	for _, b := range files {
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			panic("model: the grammar " + name + " is not a JSON object: " + err.Error())
		}
		maps.Copy(g.Schemas, m)
	}
	if g.Schemas[name] == nil {
		panic("model: the grammar " + name + " has no entry of its name")
	}
	return g
}

// ServerSet says z0 itself gives the field its value: a Digest field, and the hint, the previous digest and the window end of one.
func (f Field) ServerSet() bool {
	return f.Digest || f.Hint != "" || f.PreviousOf != "" || f.UntilOf != ""
}

// Given says no body writes the field: the database gives it (Generated), the module (HookSet) or z0 (ServerSet).
func (f Field) Given() bool { return f.Generated || f.HookSet || f.ServerSet() }

// Patchable says a patch body may name the field to change it: not a Given one, not an Immutable one, and not a Strict one, which changes
// by its action.
func (f Field) Patchable() bool { return !f.Given() && !f.Immutable && !f.Strict }

// ImmutableText is the sentence the OpenAPI description of an Immutable field ends with.
const ImmutableText = "Immutable: set on create, never changed."

// HookSetText is the sentence the OpenAPI description of a HookSet field ends with.
const HookSetText = "Set by z0 or the module, never by a client."

// HintText is the sentence the OpenAPI description of a hint field ends with.
const HintText = "Set by z0 when it makes the value of the key, never by a client."

// RotationText is the sentence the OpenAPI description of a previous-digest or window-end member ends with.
const RotationText = "Set by z0 when the key is regenerated, never by a client."

// GeneratedText is the sentence the OpenAPI description of a Generated field ends with.
const GeneratedText = "Generated: set by the database, never by a client."

// MaxComment is the most characters a field's Comment may have.
const MaxComment = 500

// The most characters a String may have when its field sets no MaxLen, and the most an indexed String (Filter,
// Sort or Unique) may have: at 4 bytes a character, 500 stay under the 2,704 bytes that a PostgreSQL btree entry
// can hold, so a longer value answers 400 and never reaches the index to fail there with a 500.
const (
	MaxString  = 4000
	MaxIndexed = 500
)

// textLimit is the most characters a value of the field may have: its MaxLength, else the Cap of its type (4,000 for a
// String, 1,048,576 for a Text) when it is no Enum (its list bounds it), else 0 (the type gives its own bound, or none).
func textLimit(f Field) int {
	if f.MaxLength == 0 && f.Enum == nil {
		return Types[f.Type].Cap
	}
	return f.MaxLength
}

// indexedLong says the field is a String that an index holds (Filter, Sort or Unique) and may be longer than MaxIndexed
// characters; an Enum is as long as its longest value.
func (f Field) indexedLong() bool {
	if f.Type != String || (!f.Filter && !f.Sort && !f.Unique) {
		return false
	}
	n := textLimit(f)
	if f.Enum != nil {
		n = 0
		for _, v := range f.Enum {
			n = max(n, utf8.RuneCountInString(v))
		}
	}
	return n > MaxIndexed
}

// isOK is true for the answer of Violation that says there is none.
func isOK(code, _ string) bool { return code == "" }

// textual says the field holds a string, so it may have an Enum and a length.
func (f Field) textual() bool { i := Types[f.Type]; return i.Schema["type"] == "string" && !i.Strict }

// NormalizeValue is s in the one form a Record holds it for the field: the canonical form of its type, and for a
// Decimal the form at the scale of the field.
func NormalizeValue(f Field, s string) string {
	i := Types[f.Type]
	if i.Normalize != nil {
		s = i.Normalize(s)
	}
	if i.Fit != nil {
		s = i.Fit(f, s)
	}
	return s
}

// DefaultValue is Default in the form a Record holds.
func DefaultValue(f Field) any {
	switch d := f.Default.(type) {
	case int:
		return json.Number(strconv.Itoa(d))
	case int64:
		return json.Number(strconv.FormatInt(d, 10))
	case string:
		return NormalizeValue(f, d)
	}
	return f.Default
}

// AnchoredPattern is the pattern of a field as the whole value must match it: the form Violation tests and JSONSchema states.
func AnchoredPattern(p string) string { return "^(?:" + p + ")$" }

var patterns sync.Map // the compiled AnchoredPattern of each Pattern a field has used: patterns come from the schemas, so they are few

// compiledPattern is the expression of a field's Pattern, compiled once.
func compiledPattern(p string) (*regexp.Regexp, error) {
	if re, ok := patterns.Load(p); ok {
		return re.(*regexp.Regexp), nil
	}
	if _, err := regexp.Compile(p); err != nil { // on its own first: "[a-z]+)|(.*" breaks out of the anchors, and compiles only wrapped
		return nil, err
	}
	re, err := regexp.Compile(AnchoredPattern(p))
	if err == nil {
		patterns.Store(p, re)
	}
	return re, err
}

// matchesPattern says x matches p whole; a pattern that does not compile (a field the start refused) matches nothing.
func matchesPattern(p, x string) bool {
	re, err := compiledPattern(p)
	return err == nil && re.MatchString(x)
}

// patternFault is the fault of a Pattern that is no RE2 expression.
func (f Field) patternFault() error {
	if f.Pattern == "" {
		return nil
	}
	if _, err := compiledPattern(f.Pattern); err != nil {
		return fmt.Errorf("the Pattern %q is not an RE2 expression: %v", f.Pattern, err) //nolint:errorlint // %v on purpose: the text of the regexp error, not a wrapped one
	}
	return nil
}

// Violation says how v, a value that has the type of the field, breaks what the
// field declares, as a code and a phrase; the code is "" when it does not.
func Violation(f Field, v any) (code, why string) {
	switch x := v.(type) {
	case string:
		n, limit := utf8.RuneCountInString(x), textLimit(f)
		if rule := Types[f.Type].Rule; rule != nil {
			if code, why := rule(f, x); code != "" {
				return code, why
			}
		}
		switch {
		case f.MinLength > 0 && n < f.MinLength:
			return CodeTooShort, fmt.Sprintf("have at least %d characters", f.MinLength)
		case limit > 0 && n > limit:
			return CodeTooLong, fmt.Sprintf("have at most %d characters", limit)
		case f.Enum != nil && !slices.Contains(f.Enum, x):
			return CodeNotInEnum, "be one of " + strings.Join(f.Enum, ", ")
		case f.Pattern != "" && !matchesPattern(f.Pattern, x):
			return CodeWrongType, "match the pattern " + f.Pattern // the wrong_type of every type, with the pattern in the detail
		}
	case json.Number:
		n, _ := x.Int64()
		switch {
		case f.Min != nil && n < *f.Min:
			return CodeTooSmall, fmt.Sprintf("be at least %d", *f.Min)
		case f.Max != nil && n > *f.Max:
			return CodeTooLarge, fmt.Sprintf("be at most %d", *f.Max)
		}
	}
	return "", ""
}

// valueGiverFault is the fault of a field whose value is given by the Hook (HookSet) or by the database (Generated).
func (f Field) valueGiverFault() error {
	if f.Generated && f.Default != nil {
		return fmt.Errorf("a Generated field cannot have a Default: z0 would write it, and the database provides the value")
	}
	if f.GeneratedAs != "" && f.Type != String && f.Type != Text && f.Type != Int && f.Type != Decimal {
		return fmt.Errorf("a GeneratedAs field is a String, a Text, an Int or a Decimal: the grammar computes no other kind, and a value z0 " +
			"normalizes in Go (an Email, a Domain) would skip it")
	}
	if f.GeneratedAs != "" && (f.Enum != nil || f.Pattern != "" || f.MinLength != 0 || f.MaxLength != 0 || f.Min != nil || f.Max != nil) {
		return fmt.Errorf("a GeneratedAs field has no Enum, Pattern, MinLen, MaxLen, Min or Max: z0 checks them on a value a body writes, and " +
			"PostgreSQL would store a computed value they refuse (declare a Check on the fields it reads)")
	}
	return nil
}

// validateRules returns the first fault in what the field declares beyond its type.
func (f Field) validateRules() error {
	if err := f.digestFault(); err != nil {
		return err
	}
	if err := f.rotationFault(); err != nil {
		return err
	}
	if err := f.secretFault(); err != nil {
		return err
	}
	if err := f.fileFault(); err != nil {
		return err
	}
	if (f.Type == Ref) != (f.Target != "") || f.Inverse != "" && f.Type != Ref {
		return fmt.Errorf("a Target is for a Ref field, and a Ref field needs one")
	}
	if (f.Enum != nil || f.MinLength != 0 || f.MaxLength != 0 || f.Pattern != "") && !f.textual() {
		return fmt.Errorf("an Enum, MinLength, MaxLength or Pattern is for text fields")
	}
	if err := f.patternFault(); err != nil {
		return err
	}
	if (f.Precision != 0 || f.Scale != 0 || f.Type == Decimal) && (f.Type != Decimal || f.Precision < 1 || f.Precision > MaxDecimalDigits || f.Scale < 0 || f.Scale > f.Precision) {
		return fmt.Errorf("the Precision and Scale are for a Decimal field, 1 to %d digits and a Scale from 0 to the Precision", MaxDecimalDigits)
	}
	if (f.Min != nil || f.Max != nil) && f.Type != Int && f.Type != Decimal {
		return fmt.Errorf("a Min or Max is for an Int or a Decimal field")
	}
	switch {
	case f.MinLength < 0 || f.MaxLength < 0:
		return fmt.Errorf("a MinLength or MaxLength cannot be negative")
	case f.MaxLength > 0 && f.MinLength > f.MaxLength:
		return fmt.Errorf("the MinLength (%d) is more than the MaxLength (%d)", f.MinLength, f.MaxLength)
	case f.MaxLength == 0 && textLimit(f) > 0 && f.MinLength > textLimit(f):
		return fmt.Errorf("the MinLength (%d) is more than %d, the longest a %s without a MaxLength takes", f.MinLength, textLimit(f), f.Type)
	case f.Min != nil && (*f.Min < -MaxSafeInt || *f.Min > MaxSafeInt) || f.Max != nil && (*f.Max < -MaxSafeInt || *f.Max > MaxSafeInt):
		return fmt.Errorf("the Min and Max must be between -%d and %d", MaxSafeInt, MaxSafeInt)
	case f.Min != nil && f.Max != nil && *f.Min > *f.Max:
		return fmt.Errorf("the Min is more than the Max")
	case f.Enum != nil && len(f.Enum) == 0:
		return fmt.Errorf("the Enum is empty")
	}
	bare := f
	bare.Enum = nil // each value of Enum is held to the type and the length, not to Enum itself
	for i, v := range f.Enum {
		if !Types[f.Type].Check(v) || !isOK(Violation(bare, v)) || slices.Contains(f.Enum[:i], v) {
			return fmt.Errorf("the Enum value %q is repeated or not a valid value of the field", v)
		}
		if f.Filter && strings.Contains(v, ",") { // the _in parameter splits its value at commas
			return fmt.Errorf("the Enum value %q has a comma, and a filterable Enum is asked for by a list separated by commas", v)
		}
	}
	if err := f.strictFault(); err != nil {
		return err
	}
	if err := f.jsonFault(); err != nil {
		return err
	}
	if err := f.searchFault(); err != nil {
		return err
	}
	if err := f.valueGiverFault(); err != nil {
		return err
	}
	if f.Default != nil {
		d := DefaultValue(f)
		switch {
		case !Types[f.Type].Check(d):
			form := Types[f.Type].Form
			if f.Type == Time {
				form = "an RFC 3339 string with a zone, such as 2026-11-27T08:00:00Z (not a time.Time)"
			}
			return fmt.Errorf("the Default %#v is not a valid %s: it must be %s", f.Default, f.Type, form)
		case !isOK(Violation(f, d)):
			_, why := Violation(f, d)
			return fmt.Errorf("the Default %#v must %s", f.Default, why)
		case f.Unique:
			return fmt.Errorf("a Unique field cannot have a Default: every record would get the same value")
		}
	}
	return nil
}

// strictFault is the fault of a Strict field that is Immutable, Given (Generated, HookSet, a Digest or a hint) or Secret, or has no value
// to start at (neither a Default nor Optional). What an action does with it is the resource's to check (Resource.checkActions).
func (f Field) strictFault() error {
	switch {
	case !f.Strict:
	case f.Immutable || f.Given():
		return fmt.Errorf("a Strict field cannot be Immutable, Generated, HookSet, a Digest or a hint: it starts at its Default and changes only by its actions")
	case f.Secret: // as an Immutable one: the refusal of a changed value would say whether a guess is right
		return fmt.Errorf("a Strict field cannot be Secret: the refusal of a changed value would say whether a guess is right")
	case f.Default == nil && !f.Optional:
		return fmt.Errorf("a Strict field needs a Default or Optional(): the value a record starts with")
	}
	return nil
}

// searchFault is the fault of a Search field that is not a plain String Filter: the search is a filter of its value.
func (f Field) searchFault() error {
	if f.Search && (f.Type != String || f.Enum != nil || !f.Filter || f.Digest || f.Hint != "") {
		return fmt.Errorf("a Search field is a plain String that is Filter (not an Enum, a Digest or a hint): the search is a filter of its value")
	}
	if f.Search && f.Generated { // the fold is written with the value, and the database gives a Generated value after z0 has written
		return fmt.Errorf("the Search field %q cannot be Generated: z0 folds the value it writes, and the database gives this one after", f.Name)
	}
	return nil
}

// jsonFault is the fault of a JSON field that something else it declares would break: no list filters on its members, and a default
// value is a shape a Hook checks; and no JSON value names a record, so a JSON field is no Title.
func (f Field) jsonFault() error {
	switch {
	case f.Type != JSON:
	case f.Filter || f.Default != nil:
		return fmt.Errorf("a JSON field cannot be Filter or have a Default: a Hook checks its shape, and no list filters on its members")
	case f.Title:
		return errTitleType
	}
	return nil
}

// digestFault is the fault of a Digest field or a hint field that something else it declares would break.
func (f Field) digestFault() error {
	if f.Hint != "" {
		switch {
		case f.Type != String || f.Secret || f.Digest || f.Unique || f.Default != nil || f.Enum != nil || f.Pattern != "" || f.Generated || f.HookSet:
			return fmt.Errorf("a hint field is a plain String of the first characters of a Digest value: not Secret, Unique, Enum, Pattern, Generated or HookSet, and with no Default")
		case !f.Optional || f.MaxLength < 1 || f.MaxLength > MaxHint:
			return fmt.Errorf("a hint field is Optional (NULL while the record is pending) and its length is 1 to %d characters", MaxHint)
		}
		return nil
	}
	if f.HookDigest {
		switch {
		case f.Digest || f.DigestPrefix != "":
			return fmt.Errorf("a Digest the Hook sets has no prefix: the module makes the value, z0 neither makes nor shows it")
		case f.Type != String || !f.Secret || !f.HookSet || !f.Optional || f.Unique || f.MaxLength != DigestLen || f.Pattern != DigestPattern:
			return fmt.Errorf("a Digest the Hook sets is a Secret, HookSet, Optional String of MaxLen(%d) and the Pattern %s, never Unique: z0.String(name).Digest(\"\").HookSet() sets them", DigestLen, DigestPattern)
		case f.Filter || f.Sort || f.Default != nil || f.Enum != nil || f.Immutable || f.Generated || f.MinLength != 0:
			return fmt.Errorf("a Digest the Hook sets cannot be Filter, Sort, Immutable or Generated, or have a Default, an Enum or a MinLen")
		}
		return nil
	}
	if !f.Digest {
		if f.DigestPrefix != "" {
			return fmt.Errorf("a DigestPrefix is for a Digest field")
		}
		return nil
	}
	switch {
	case f.Type != String:
		return fmt.Errorf("a Digest field is a String")
	case !DigestPrefix.MatchString(f.DigestPrefix):
		return fmt.Errorf("the prefix of a Digest %q must match %s", f.DigestPrefix, DigestPrefix)
	case !f.Secret || !f.Unique || !f.Optional || f.MaxLength != DigestLen:
		return fmt.Errorf("a Digest field is Secret, Unique, Optional and MaxLen(%d): z0.String(name).Digest(prefix) sets them", DigestLen)
	case f.Filter || f.Sort || f.Default != nil || f.Enum != nil || f.Pattern != "" || f.Immutable || f.Generated || f.HookSet || f.MinLength != 0:
		return fmt.Errorf("a Digest field cannot be Filter, Sort, Immutable, Generated or HookSet, or have a Default, an Enum, a Pattern or a MinLen: z0 makes its value and nothing else may")
	}
	return nil
}

// rotationFault is the fault of a previous-digest member (PreviousOf, which has the Window) or a window-end member (UntilOf) that
// something else it declares would break: each is a plain field that z0 writes at a regenerate and nothing else may.
func (f Field) rotationFault() error {
	if f.PreviousOf == "" && f.UntilOf == "" {
		if f.Window != nil {
			return fmt.Errorf("a Window is for the PreviousOf member of a Digest field")
		}
		return nil
	}
	plain := f.Hint == "" && !f.Digest && !f.Unique && f.Default == nil && f.Enum == nil && f.Pattern == "" && !f.Generated && !f.HookSet && !f.Filter && !f.Sort && !f.Immutable && !f.Search && !f.Strict && !f.Title
	switch {
	case f.PreviousOf != "" && f.UntilOf != "":
		return fmt.Errorf("a field is the previous digest or the window end of a Digest field, not both")
	case !plain:
		return fmt.Errorf("a previous-digest or window-end field is plain: no Hint, Digest, Unique, Default, Enum, Pattern, Generated, HookSet, Filter, Sort, Immutable, Search, Strict or Title")
	case f.PreviousOf != "" && (f.Type != String || !f.Secret || !f.Optional || f.MaxLength != DigestLen || f.Window == nil):
		return fmt.Errorf("a PreviousOf field is an Optional Secret String of MaxLen(%d) with a window setting: z0.String(name).PreviousOf(digest, setting) sets them", DigestLen)
	case f.UntilOf != "" && (f.Type != Time || f.Secret || !f.Optional || f.Window != nil):
		return fmt.Errorf("an UntilOf field is an Optional Time that is no Secret")
	}
	return nil
}

// secretFault is the fault of a Secret field that something else it declares would show: a Filter, a Sort, a Unique, a Default
// and an Enum put its value or its kind in an answer; an Immutable would answer 400 to a guess of it; a Ref is an edge, which
// an expand follows and a join reads.
func (f Field) secretFault() error {
	switch {
	case !f.Secret:
		return nil
	case f.Filter || f.Sort || f.Unique && !f.Digest || f.Default != nil || f.Enum != nil: // a Digest is Unique: nobody presents a digest, so a clash says nothing
		return fmt.Errorf("a Secret field cannot be Filter, Sort, Unique, have a Default or Values: each would show its value")
	case f.Search:
		return fmt.Errorf("a Secret field cannot be Search: its folded text and the search would show its value")
	case f.Generated:
		return fmt.Errorf("a Secret field cannot be Generated: the database would provide a value no answer may hold")
	case f.Immutable:
		return fmt.Errorf("a Secret field cannot be Immutable: the refusal of a changed value would say whether a guess is right")
	case f.Type == Ref:
		return fmt.Errorf("a Secret field cannot be a Ref: an edge is followed by an expand and a join")
	case f.Title:
		return errTitleType
	}
	return nil
}

// errTitleType is the fault of a Title on a field whose value names no record to a person.
var errTitleType = errors.New("a Title field cannot be Secret, JSON or File: no answer holds a Secret, and the value of a JSON or File field names nothing")

// JSONSchema is the schema of the field: that of its type, with what the field
// declares added. A patch schema leaves Default out, since a patch does not use it.
func JSONSchema(f Field, patch bool) map[string]any {
	c := map[string]any{}
	if f.Grammar != nil && !patch { // a patch (RFC 7396) may hold part of the document or null: it keeps the generic schema
		c["$ref"], c["x-z0-kind"] = "#/components/schemas/"+f.Grammar.Name, "json"
	} else {
		maps.Copy(c, Types[f.Type].Schema)
	}
	if shape := Types[f.Type].Shape; shape != nil {
		maps.Copy(c, shape(f))
	}
	if f.MinLength > 0 {
		c["minLength"] = f.MinLength
	}
	if f.Pattern != "" {
		c["pattern"] = AnchoredPattern(f.Pattern)
	}
	if n := textLimit(f); n > 0 {
		if m, ok := c["maxLength"].(int); !ok || n < m {
			c["maxLength"] = n
		}
	}
	if f.Enum != nil {
		c["enum"] = f.Enum
	}
	if f.Min != nil {
		c["minimum"] = *f.Min
	}
	if f.Max != nil {
		c["maximum"] = *f.Max
	}
	if f.Label != "" {
		c["title"] = f.Label
	}
	if f.Strict {
		c["x-z0-strict"] = true
	}
	if f.Title {
		c["x-z0-title"] = true
	}
	if f.Type == File {
		c["x-z0-max-size"], c["x-z0-accept"] = f.MaxSize, slices.Clone(f.Accept)
	}
	if f.Comment != "" { // the author's words first; a type that describes its form keeps that in brackets
		if d, ok := c["description"].(string); ok {
			f.Comment += " (" + d + ")"
		}
		c["description"] = f.Comment
	}
	if f.Immutable {
		d, _ := c["description"].(string)
		c["description"] = strings.TrimSpace(d + " " + ImmutableText)
	}
	if f.Generated {
		d, _ := c["description"].(string)
		c["description"] = strings.TrimSpace(d + " " + GeneratedText)
		c["readOnly"] = true
	}
	if f.HookSet {
		d, _ := c["description"].(string)
		c["description"] = strings.TrimSpace(d + " " + HookSetText)
		c["readOnly"] = true
	}
	if f.Hint != "" {
		d, _ := c["description"].(string)
		c["description"] = strings.TrimSpace(d + " " + HintText)
		c["readOnly"] = true
	}
	if f.UntilOf != "" { // the previous digest is in no schema (RecordSchema, PatchSchema)
		d, _ := c["description"].(string)
		c["description"] = strings.TrimSpace(d + " " + RotationText)
		c["readOnly"] = true
	}
	if !patch && f.Default != nil {
		c["default"] = DefaultValue(f)
	}
	if f.Secret {
		c["writeOnly"] = true
	}
	return c
}

// The codes of one field's fault, in the errors of a problem.
const (
	CodeRequired           = "required"            // a field that must be there is not
	CodeWrongType          = "wrong_type"          // a value that is not of the type of its field
	CodeUnknownField       = "unknown_field"       // a member the resource does not declare
	CodeTooShort           = "too_short"           // fewer characters than MinLength
	CodeTooLong            = "too_long"            // more characters than MaxLength
	CodeNotInEnum          = "not_in_enum"         // a value that is not one of Enum
	CodeTooSmall           = "too_small"           // a number below Min
	CodeTooLarge           = "too_large"           // a number above Max
	CodeForbiddenCharacter = "forbidden_character" // a control character or a bidirectional override in text
	CodeTooDeep            = "too_deep"            // a JSON value nested deeper than MaxJSONDepth
	CodeInvalidID          = "invalid_id"          // an id a client chose that is not a UUID version 4
	CodeImmutable          = "immutable"           // an Immutable field a replace or a patch would change (in OpenAPI only for a service that has one)
	CodeGenerated          = "generated"           // a Generated field a write names with a value other than the stored one (in OpenAPI only for a service that has one)
	CodeFileUnavailable    = "file_unavailable"    // a File field that names a file the actor cannot claim, whatever the reason (in OpenAPI only for a service that has a File)

	CodeUnknownOperation = "unknown_operation" // an approval request for an operationId that is no write of the app
	CodeNoTarget         = "no_target"         // an approval request for an operation with a target, with no record_id
	CodeNoInput          = "no_input"          // an approval request for an operation that takes no body, with an input
	CodeNotRead          = "not_read"          // a trial of a table is told what nothing in it reads
	CodeUnknownFact      = "unknown_fact"      // a trial of a table is told a fact that no table knows
	CodeInPast           = "in_past"           // an approval request that expires before it is made
	CodeRequestClosed    = "request_closed"    // a vote on an approval request that is not open, or has expired
	CodeOneVote          = "one_vote"          // a vote of an account that already has a live vote on the request
)

// CodeUnknownReference is the code of an edge that names a record that is not there, or is deleted: the answer's own
// code and that of the fault of the field, so it is listed with the codes of the problem (problemCodes), not FieldCodes.
const CodeUnknownReference = "unknown_reference"

// CodeContention is the code of the answer of writes that kept clashing: nothing was written, and the flow driver sends it again.
const CodeContention = "contention"

// FieldCodes lists the codes of a field's fault that are never the answer's own, for the OpenAPI document.
var FieldCodes = []string{CodeRequired, CodeWrongType, CodeUnknownField, CodeTooShort, CodeTooLong, CodeNotInEnum, CodeTooSmall, CodeTooLarge, CodeForbiddenCharacter, CodeInvalidID, CodeImmutable, CodeGenerated, CodeFileUnavailable, CodeTooDeep, CodeUnknownOperation, CodeNoTarget, CodeNoInput, CodeInPast, CodeRequestClosed, CodeOneVote, CodeNotRead, CodeUnknownFact}
