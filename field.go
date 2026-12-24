// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
)

// Field is one field of a Schema. It is made by the builders [JSON], [String], [Int], [Bool], [Time], [Text], [Date], [Decimal], [IP], [CIDR], [Email], [Phone], [URL], [Domain], [File]
// and [Enum] only.
type Field interface {
	build() (model.Field, pos, error)
	// Info says what a module may ask of a field: its name, its kind and whether it is Secret, so that code that copies the columns
	// of a record (an audit trigger) leaves a Secret one out.
	Info() FieldInfo
}

// FieldInfo is what [Field.Info] says of a field. Kind is the name of its type as the hypermedia API gives it: "string", "int",
// "bool", "time", "text", "date", "decimal", "ip", "cidr", "email", "phone", "url", "domain", "json" (an [Enum] is a "string").
//
// A set of a slot of a condition ($request.writers) has the kind "[]" and the kind of its members.
//
// Enum says the field has a list of values, Scale is the digits after the point of a "decimal" (0 for another kind), and Target is
// the resource an edge points to ("" for a field that is not an edge); the check of a condition reads them.
type FieldInfo struct {
	Name   string
	Kind   string
	Secret bool
	Enum   bool
	Scale  int
	Target string
}

// Info is the [FieldInfo] of the field; a nil builder has the zero one.
func (b *FieldBuilder) Info() FieldInfo {
	if b == nil {
		return FieldInfo{}
	}
	return FieldInfo{Name: b.f.Name, Kind: b.f.Type.String(), Secret: b.f.Secret, Enum: b.f.Enum != nil, Scale: b.f.Scale, Target: b.f.Target}
}

// pos is a place in the user's source: where a builder was called, or where a Fields method begins.
type pos struct {
	file string
	line int
}

// String is file:line, the path as the working directory sees it when the file is below it, else its base name; "" for no place.
func (p pos) String() string {
	if p.file == "" {
		return ""
	}
	name := filepath.Base(p.file)
	if wd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(wd, p.file); err == nil && !strings.HasPrefix(rel, "..") {
			name = filepath.ToSlash(rel)
		}
	}
	return name + ":" + strconv.Itoa(p.line)
}

// FieldBuilder is a field and what it allows; every method returns it. A field is required unless [FieldBuilder.Optional] says so.
type FieldBuilder struct {
	f    model.Field
	enum bool
	err  error
	pos  pos // where the user called the builder
}

func (b *FieldBuilder) build() (model.Field, pos, error) {
	switch {
	case b == nil:
		return model.Field{}, pos{}, errors.New("a nil field")
	case b.err != nil:
		return b.f, b.pos, b.err
	case b.enum && len(b.f.Enum) == 0:
		return b.f, b.pos, errors.New("an Enum needs its Values")
	case b.f.NotEdge && b.f.Comment == "":
		return b.f, b.pos, errors.New("NotEdge needs a Comment that says what the value is, since its name ends like an edge's")
	}
	f := b.f
	if f.Digest && f.HookSet { // a Digest the Hook sets: the module makes the value and stores its digest, which z0 neither makes nor shows
		f.Digest, f.HookDigest, f.Unique, f.Pattern = false, true, false, model.DigestPattern
	}
	return f, b.pos, nil
}

// newField is called by a builder that the user called, so the user is two frames up.
func newField(name string, t model.Type) *FieldBuilder {
	b := &FieldBuilder{f: model.Field{Name: name, Type: t}}
	if _, file, line, ok := runtime.Caller(2); ok {
		b.pos = pos{file, line}
	}
	return b
}

// Secret makes the field write-only: a create, a replace or a patch may set it, a Hook and a Rule see it, and no answer holds it
// (a get, a list, an expand, a batch, a kept Idempotency-Key answer, MCP); OpenAPI marks it writeOnly. A replace that leaves it
// out keeps the stored value, and a null removes it. It cannot be Filter, Sort, Unique, in any index, Immutable, a Ref, or have a
// Default or Values, and a Rule cannot scope on it. It is sealed at rest: AES-256-GCM under the key of [WithKeyEncryptionKey], bound
// to the resource, the field and the record id, so the app needs that key. Use it for a value the app reads back (a TOTP key, a token
// for a provider); a value only compared is a [FieldBuilder.Digest], or a password hash a module keeps.
// Law: Sealed.dump_opens_nothing
func (b *FieldBuilder) Secret() *FieldBuilder { b.f.Secret = true; return b }

// String is a text field.
func String(name string) *FieldBuilder { return newField(name, model.String) }

// Int is a whole number.
func Int(name string) *FieldBuilder { return newField(name, model.Int) }

// Bool is true or false.
func Bool(name string) *FieldBuilder { return newField(name, model.Bool) }

// Time is a point in time.
func Time(name string) *FieldBuilder { return newField(name, model.Time) }

// Text is a long text, up to 1,048,576 characters (counted as characters, not bytes: up to 4 MiB in UTF-8) unless MaxLen says less; String stays for short values.
// It has no index: it cannot be Unique or Sort, and Filter lets a list match it exactly without one.
func Text(name string) *FieldBuilder { return newField(name, model.Text) }

// Date is a calendar day, written 2026-11-28; Time keeps an instant and Date a day with no hour or zone.
func Date(name string) *FieldBuilder { return newField(name, model.Date) }

// Decimal is an exact number of at most precision digits, scale of them after the point, held as numeric(precision, scale)
// and written as a JSON string such as "12.50": never a float.
func Decimal(name string, precision, scale int) *FieldBuilder {
	b := newField(name, model.Decimal)
	b.f.Precision, b.f.Scale = precision, scale
	return b
}

// IP is an IPv4 or IPv6 address.
func IP(name string) *FieldBuilder { return newField(name, model.IP) }

// CIDR is an IP network such as 10.0.0.0/8, with no host bits set.
func CIDR(name string) *FieldBuilder { return newField(name, model.CIDR) }

// Email is an email address, kept in lower case.
func Email(name string) *FieldBuilder { return newField(name, model.Email) }

// Phone is a phone number.
func Phone(name string) *FieldBuilder { return newField(name, model.Phone) }

// URL is a web address.
func URL(name string) *FieldBuilder { return newField(name, model.URL) }

// Domain is a domain name.
func Domain(name string) *FieldBuilder { return newField(name, model.Domain) }

// FieldError is the error a [Hook] returns to say which member of the record it refuses: Field is a JSON Pointer (RFC 6901) into the record the
// Hook got ("/email", "/data/items/2/qty"), Code a word a client can branch on, Detail a sentence for a person. A Hook may return one, or several
// joined with errors.Join, possibly wrapped; the answer stays the 422 hook_refused and gains an errors member with one item for each
// (field, code, detail; at most 20, a Code cut to 64 bytes and a Detail to 512). A FieldError whose Field is empty or names nothing in the record (a declared field the body left out may be named) is the Hook's bug: it is logged and answered as a 500.
// Experimental.
type FieldError = model.FieldError

// JSON is a field that holds any JSON value (an object, an array, a string, a number or a boolean; null means absent), as jsonb: at
// most 1 MiB encoded and 64 levels deep, numbers kept exactly, the members of an object answered sorted by name (the order a client
// sent them is not kept). A PATCH merges inside it (RFC 7396). A Hook gets and writes it as map[string]any, []any, string, bool, nil and json.Number
// (never int or float64: that is a 400 wrong_type). It cannot be Filter, Sort, Unique, an Enum or have a Default; a Hook checks its shape.
// Promised for what docs/stability.md says of it; the order of the members and the Go values are not.
func JSON(name string) *FieldBuilder { return newField(name, model.JSON) }

// Strings is a list of texts, for the Answer of a [Route] only (the recovery codes a confirmed factor gives): the start refuses it in a
// route's Body (a request list has no size bound) and in a stored resource. Experimental.
func Strings(name string) *FieldBuilder { return newField(name, model.Strings) }

// File is a file a client uploads first (POST /{plural}/{name}/upload) and the record names later: a write sets the field to the id of
// a file the same actor uploaded, and the record's own write claims it (one answer, 400 file_unavailable, for a file that is another's, already held, not
// stored or absent). It needs MaxSize and Accept. It cannot be Filter, Sort, Unique or Secret, or have a Default. Its column holds the id of the
// file; the bytes are held by the [Storage].
func File(name string) *FieldBuilder {
	b := newField(name, model.File)
	b.f.Optional = true
	return b
}

// MaxSize is the most bytes a File takes, 1 to 1 GiB (1<<30); an upload over it answers 413. It is an error of the schema on any other field.
func (b *FieldBuilder) MaxSize(n int64) *FieldBuilder { b.f.MaxSize = n; return b }

// Accept lists the exact media types a File takes, such as "image/png": no wildcard and no parameter, since image/* would let a browser
// show an SVG inline. An upload with another Content-Type answers 415. It is an error of the schema on any other field.
func (b *FieldBuilder) Accept(types ...string) *FieldBuilder {
	b.f.Accept = slices.Clone(types)
	return b
}

// Enum is a text field with a list of the only values it may have; [FieldBuilder.Values] gives the list.
func Enum(name string) *FieldBuilder {
	b := newField(name, model.String)
	b.enum = true
	return b
}

// Optional lets a write leave the field out or null.
func (b *FieldBuilder) Optional() *FieldBuilder { b.f.Optional = true; return b }

// Unique allows no two live records the same value; a write that would make one answers 409.
func (b *FieldBuilder) Unique() *FieldBuilder { b.f.Unique = true; return b }

// Filter lets a list be filtered by the field, and gives it an index.
func (b *FieldBuilder) Filter() *FieldBuilder { b.f.Filter = true; return b }

// Search, on a [String] that is Filter, lets a list be searched by any part of the field: ?name_contains=duong finds the records whose name
// holds that text at any place, in the case and the accents the app's fold ignores ([WithSearchFold]; by default Unicode's: "nguyen" finds
// "Trần Nguyễn"). It is one run of letters: words in another order find nothing. The table keeps the folded text in a column of its own,
// name_fold, with an index of the PostgreSQL extension pg_trgm (`z0 migrate diff` and `ddl` write its CREATE EXTENSION), written in the
// transaction of every write of the field; the folded text is in no answer, event, export or document. White space at the two ends of the
// typed text is left out, a text that folds to nothing is no filter, and a record that hides the field (a mask) never matches. It is an
// error of the schema on a Secret, an [Enum] or any other type. Experimental.
func (b *FieldBuilder) Search() *FieldBuilder { b.f.Search = true; return b }

// Sort lets a list be sorted by the field, and gives it an index. Only a required Int, Time, Date or Decimal can be sorted.
func (b *FieldBuilder) Sort() *FieldBuilder { b.f.Sort = true; return b }

// grammar gives a JSON field the schema of its document: only core's own resources set one (no exported method: a public JSON Schema for the fields of an app is the owner's call).
func (b *FieldBuilder) grammar(g *model.Grammar) *FieldBuilder { b.f.Grammar = g; return b }

// Comment describes the field in words for people and agents: it is the description of the field in the OpenAPI document and in the
// forms of the hypermedia API (so the explorer and the MCP tools show it). It is 1 to 500 characters.
func (b *FieldBuilder) Comment(text string) *FieldBuilder {
	if strings.TrimSpace(text) == "" {
		b.err = errors.New("the Comment is empty")
	} else if utf8.RuneCountInString(text) > model.MaxComment {
		b.err = fmt.Errorf("the Comment has %d characters, at most %d", utf8.RuneCountInString(text), model.MaxComment)
	}
	b.f.Comment = text
	return b
}

// Label names the field in words for people: a form, a column head. It is the label of the field in the hypermedia API (_fields) and the
// catalogue, and the title of its schema in OpenAPI; the name of the field stays the key. It is 1 to 500 characters on one line, with no
// control character and no bidirectional override (the rule of a text value); anything else is an error of the schema. Experimental.
func (b *FieldBuilder) Label(text string) *FieldBuilder {
	if strings.TrimSpace(text) == "" {
		b.err = errors.New("the Label is empty")
	} else if n := utf8.RuneCountInString(text); n > model.MaxComment {
		b.err = fmt.Errorf("the Label has %d characters, at most %d", n, model.MaxComment)
	} else if bad := model.ForbiddenLine(text); bad != "" {
		b.err = fmt.Errorf("the Label has %s", bad)
	}
	b.f.Label = text
	return b
}

// Title makes the field the one that names a record of the resource to a person: a list row, a link, a choice. It is marked title in the
// _fields of the hypermedia API and in the catalogue. A resource has at most one Title field, and a Secret, [JSON] or [File] field cannot be
// it: each is an error of the schema. Experimental.
func (b *FieldBuilder) Title() *FieldBuilder { b.f.Title = true; return b }

// NotEdge says a String named like an edge (x_id) is no reference: the key of another system, the id of a record z0 does not hold, a
// name a person typed. It needs a Comment that says which of these it is. A field named x_id with neither an edge nor NotEdge fails the
// repository's gate, so a reference is never left unchecked by accident. Experimental.
func (b *FieldBuilder) NotEdge() *FieldBuilder { b.f.NotEdge = true; return b }

// Immutable lets a create set the field and no later write change it: a replace or a patch that ends with another value of it
// (a hook's change counts) answers 400 invalid_record, and one that repeats the value or, in a patch, leaves it out is fine.
func (b *FieldBuilder) Immutable() *FieldBuilder { b.f.Immutable = true; return b }

// Generated says the database provides the value of the field: a column default, a trigger or a PostgreSQL generated column
// (a number given by a BEFORE INSERT trigger, a total computed from the same row). A client cannot write it (a body that names
// it with a value other than the stored one answers 400 invalid_record, code generated), z0 leaves it out of its INSERT and UPDATE so
// the database provides it, and every answer (a create, a replace, a patch, a get, a list) holds the value the database stored: a
// write reads its row back. A replace or a patch never clears it, a create does not require it (it is Optional). It
// cannot be Secret or have a Default. There is no ReadOnly: a field the
// client cannot write and the database does not provide is a field a Hook or a Rule keeps, and Generated is the one case z0 needs.
// A row of a permission table that may judge a write and reads the field (bare, $record, $new, through an input) is refused at save: the
// rule judges the record before the database gives the value. $old reads the stored value, and a get or list row reads it as any field.
// Law: Seams.judge_sees_stored
func (b *FieldBuilder) Generated() *FieldBuilder { b.f.Generated, b.f.Optional = true, true; return b }

// GeneratedAs is a Generated field whose value is expr, a value of the condition grammar over the fields of its own record
// ({"*":[{"ref":"$record.qty"},10]}): a PostgreSQL generated column (GENERATED ALWAYS AS ... STORED), computed by the functions and the
// arithmetic of a condition, which z0 compiles at start. The field is a String, a Text, an Int or a Decimal of the kind expr computes, with
// no Enum, Pattern, MinLen, MaxLen, Min or Max, of a resource that has a table (not Unstored); expr
// reads $record.f alone (no request, no now, no read of records, no date), and no Secret, Digest, hint, Generated or system field. A number
// keeps at most the scale of its column (an Int 0, a Decimal its Scale): a product of two decimals is refused, "wrap it in round(…, S)",
// since PostgreSQL would round it to store it. A value that cannot be computed (a division by zero) is stored NULL. One form is no SQL:
// {"fold":[{"ref":"$record.title"}]}, the app's fold of a String field ([WithSearchFold]), which z0 writes with every write of the record,
// and which each start writes again on every row where it differs (its field changed, or an existing column became it).
// `z0 migrate diff` writes the column and SET EXPRESSION when expr changes; an existing column cannot become one of SQL (declare a new field).
// Experimental.
func (b *FieldBuilder) GeneratedAs(expr string) *FieldBuilder {
	b.f.GeneratedAs = expr
	return b.Generated()
}

// Check is a CHECK constraint of the table, cond a condition of the grammar over the fields of the record ({"field":"qty","gt":0},
// {"field":"end","gte":{"ref":"$record.start"}}): PostgreSQL refuses a write that makes it FALSE, answered as the 422 of a rule of the
// database named by the constraint, <plural>_<field>_check. Unknown passes, as in SQL: a NULL field never breaks it. It reads the record
// alone, as GeneratedAs does, and no Secret field; on a Private resource a field with a Pattern or an Enum has a check already, and an
// Unstored resource has no table to hold it. `z0 migrate diff` adds it with ALTER TABLE, which reads the whole table and fails when a row
// breaks it. Its refusal tells the writer whether its condition holds, so a Check should not read a field the app masks. Experimental.
func (b *FieldBuilder) Check(cond string) *FieldBuilder { b.f.CheckExpr = cond; return b }

// HookSet says the Hook of the resource gives the field its value when a record is created (a key it makes, a number it draws): the
// body of a create is not held to the field before the hook, and a body that names it is 400 invalid_record, code generated (it is
// read-only in the OpenAPI document); after the hook it is required as any field, so a hook that leaves it out is the usual 400. It may
// be Optional or have a Default, as any field, and a resource whose HookSet field is required has a Hook. A replace or a patch that leaves
// it out keeps the stored value, never the Default (a replace is not refused as required); one that names another value is 400 generated. Since no body writes it, its change is never an edit of the request: an
// action whose Hook changes it is asked of the rows as the action alone, not as a patch beside it. So the Hook owns what it puts there:
// a Hook that copies a request value (an Input, say) into a HookSet field makes that value writable under the action's rows alone.
// Experimental.
func (b *FieldBuilder) HookSet() *FieldBuilder { b.f.HookSet = true; return b }

// Digest makes the field a key that z0 generates and shows once: the value is prefix and 32 bytes of crypto/rand in base64url (43
// characters), the column holds only its digest (lowercase hex SHA-256 of the whole value, 64 characters; no answer, Hook or event
// ever holds it), and the value is answered once, in the answer of the create of a person (a known principal of kind person that acts for
// no one: a request made through another principal, an agent, a service or an unknown kind gets a pending record, and no principal is
// refused) or of the activate of a pending record by such a person, and nowhere else. It
// is Secret, Unique, Optional (a pending record has no digest) and MaxLen 64; it cannot be Filter, Sort, Immutable, Generated or
// HookSet or have a Default, an Enum or a MinLen; the prefix is up to 16 letters, digits and _; a resource has one Digest field. A
// body that names it is 400 generated. Experimental.
//
// Digest("").HookSet() is a digest the module makes itself: its Hook (or its own SQL) sets the field to the lowercase hex SHA-256 of a
// value it drew (64 characters, the Pattern [0-9a-f]{64}), and looks it up by SQL (WHERE col = $1). It is hidden as a Secret is, stored as
// written (never sealed, so [Fields] may index it), Optional and not Unique; z0 neither makes nor shows its value, so it has no activate,
// no hint and no previous digest, and a resource may have several. Use it for a value only compared, such as the digest of a token the
// module mailed. Experimental.
// Law: Sealed.dump_opens_nothing
func (b *FieldBuilder) Digest(prefix string) *FieldBuilder {
	if b.f.Type != model.String || b.enum {
		b.err = errors.New("a Digest field is a String")
	}
	b.f.Digest, b.f.DigestPrefix = true, prefix
	b.f.Secret, b.f.Unique, b.f.Optional, b.f.MaxLength = true, true, true, model.DigestLen
	return b
}

// HintOf makes the field the public hint of the Digest field named digest: when z0 makes the value it puts the first n characters of it
// here (prefix included, n is 1 to 16), a pending record holds NULL, and a body that names the field is 400 generated. Optional. Hook
// never reads the value; this is how a key is told apart in a list. Experimental.
func (b *FieldBuilder) HintOf(digest string, n int) *FieldBuilder {
	b.f.Hint, b.f.MaxLength, b.f.Optional = digest, n, true
	return b
}

// PreviousOf makes the field the previous digest of the Digest field named digest: the regenerate of a key (POST /{id}/regenerate, a person
// with no Via, as the activate) draws a new value and moves the digest it replaces here, so the old value still opens for the time the
// window setting says (a Duration, Min 0; 0 means the old value stops at once), counted from the instant of the request. It is Optional
// and Secret (no answer, event or export holds it), a body that names it is 400 generated, and a second regenerate replaces it at
// once. A Digest field with a PreviousOf field needs an [UntilOf] field. Experimental.
func (b *FieldBuilder) PreviousOf(digest string, window *Setting[time.Duration]) *FieldBuilder {
	if window == nil {
		b.err = errors.New("PreviousOf needs the Setting of the window")
		return b
	}
	b.f.PreviousOf, b.f.Window = digest, window.Get
	b.f.Secret, b.f.Optional, b.f.MaxLength = true, true, model.DigestLen
	return b
}

// UntilOf makes the field the end of the window of the previous digest of the Digest field named digest: a Time that z0 sets at a regenerate
// (the instant of the request plus the window), and a body that names it is 400 generated. Optional. Experimental.
func (b *FieldBuilder) UntilOf(digest string) *FieldBuilder {
	b.f.UntilOf, b.f.Optional = digest, true
	return b
}

// DigestOf is the stored form of a value of a Digest field: the lowercase hex SHA-256 of the whole text, prefix included, 64 characters.
// A module that checks a presented key or secret compares this with the column (a constant-time compare for a secret). Experimental.
func DigestOf(value string) string { return model.DigestHex(value) }

// Default is the value a create or an update gives the field when the body has none.
func (b *FieldBuilder) Default(v any) *FieldBuilder { b.f.Default = v; return b }

// MinLen sets the fewest characters (code points) a text field may hold; a shorter value answers 400.
func (b *FieldBuilder) MinLen(n int) *FieldBuilder { b.f.MinLength = n; return b }

// MaxLen sets the most characters (code points) a text field may hold; a longer value answers 400.
func (b *FieldBuilder) MaxLen(n int) *FieldBuilder { b.f.MaxLength = n; return b }

// Pattern sets an RE2 expression the whole value of a text field must match (it is anchored: a value that only contains a match is
// refused); a value that does not answers 400 wrong_type with the pattern in the detail, and the OpenAPI schema states it as the anchored
// pattern. It is an error of the schema on a field that is not text, or when the expression does not compile. Experimental.
func (b *FieldBuilder) Pattern(re string) *FieldBuilder { b.f.Pattern = re; return b }

// Min sets the smallest value an Int or a Decimal field may hold; a smaller one answers 400 too_small. On a Decimal it is compared exactly
// (no float) and is also a CHECK of the table (<plural>_<field>_check, with the field's [FieldBuilder.Check]), so the module's own SQL cannot
// write past it either.
func (b *FieldBuilder) Min(n int64) *FieldBuilder { b.f.Min = &n; return b }

// Max sets the largest value an Int or a Decimal field may hold; a larger one answers 400 too_large. On a Decimal it is a CHECK as Min is.
func (b *FieldBuilder) Max(n int64) *FieldBuilder { b.f.Max = &n; return b }

// Strict says the field changes only by its actions, on any field. A record starts at the Default, or empty for an Optional field with
// none (a create with another value, the Hook's included, answers 400 invalid_record, code action_refused). On an Enum that an action
// [Action.Sets], a replace or a patch that ends with a value no action leads to is refused the same way, and a value that is no longer
// among Values may go back to the Default and nowhere else. Any other Strict field changes only by the route (or [Tx.Action]) of an
// action whose [Action.Input] holds it: a replace, a patch (one that makes another action's edge included), a Hook or a /batch item that
// changes it is refused, and one that repeats it is fine. A replace that leaves the field out sets the Default, and is a step like any
// other. A delete and a restore keep the value. It is an error of the schema on a field that is Immutable, Generated, HookSet, Secret,
// a Digest or a hint, has neither a Default nor Optional, or that no action sets or holds in its Input; and on an Enum an action sets
// that has no Default or is Optional.
func (b *FieldBuilder) Strict() *FieldBuilder { b.f.Strict = true; return b }

// Values lists the values of an [Enum]; on any other field it is an error of the schema.
func (b *FieldBuilder) Values(v ...string) *FieldBuilder {
	if !b.enum {
		b.err = errors.New("Values is only for an Enum")
	}
	b.f.Enum = slices.Clone(v)
	for i := range b.f.Enum {
		b.f.Enum[i] = model.Types[model.String].Normalize(b.f.Enum[i]) // the form a value is stored in
	}
	return b
}
