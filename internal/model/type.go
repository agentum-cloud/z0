// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"golang.org/x/net/idna"
	"golang.org/x/text/unicode/norm"
)

type Type int

const (
	String Type = iota
	Int
	Bool
	Time
	Email
	Phone
	URL
	Domain
	Text      // a long string: no index, equality filter only
	Date      // a calendar day, YYYY-MM-DD
	Decimal   // an exact number, a JSON string, numeric(precision, scale)
	IP        // an IPv4 or IPv6 address
	CIDR      // an IP network, with no host bits set
	Ref       // the id of a record of another resource, held by an edge
	File      // the id of a row of z0_files: a file uploaded first and claimed by the record
	JSON      // any JSON value, as jsonb: members sorted on every answer, numbers exact; no filter, sort or index
	Strings   // a list of texts, for the Answer of a route only: no stored resource has one, and no request body (it has no size bound)
	TypeCount // the number of types, not a type
)

// The longest value of Email, URL and Domain, in bytes; the schema says the same as
// the check (for text that is not ASCII it says more, since it counts characters).
const (
	MaxText   = 1 << 20 // the most characters of a Text without a MaxLen
	MaxEmail  = 254
	MaxURL    = 2048
	MaxDomain = 253
)

// MaxSafeInt is the largest whole number that every JSON reader keeps exactly
// (RFC 7493 §2.2; a JavaScript number is a double). An Int stays within it, so a
// client reads back what was written, though the column is a bigint.
const MaxSafeInt = 1<<53 - 1

// typeInfo is all z0 knows about a Type, so a type cannot have a schema
// without a check or the other way round.
//
// Three rules are not in the code and every new type must keep them; the suite's EveryType (internal/postgres) proves them through each
// Store, for every row of Types and a pair of samples of its own:
//   - Normal form round trip: a value in its normal form (Normalize, then Fit) goes through the column and comes back
//     the same, so dec(enc(x)) == x for every x a handler lets through.
//   - Compare is the SQL order: where Ordered is set, the order Compare gives two Record values is the order of the column,
//     ascending and descending, so PostgreSQL, a cursor and a filter in Go agree.
//   - The decoder receives the Go values pgx gives, not the SQL text: int64, time.Time, [16]byte for a uuid,
//     netip.Prefix for inet and for cidr, a driver.Valuer for numeric, string for text. dec returns nil for
//     anything else, so a changed driver shows as a missing value, never a wrong one.
//
// What a flag enables: Ordered lets a field of the type be filtered by a range (gt, gte, lt, lte) and sorted, and says
// Compare is the order; Strict says the syntax alone decides a value, so it is not scanned for control characters and the
// type is no text (no Enum, no length); Unindexed refuses Unique and Sort and gives Filter no index (Text, too long for
// an index entry). The hooks are for a type whose column depends on the field: Sql is the column type (numeric(p, s)),
// Fit the value in the form the column gives back (the scale added), Rule what the field declares beyond the type
// (Precision and Scale as a limit), Shape what is added to the schema (the same limits).
type typeInfo struct {
	Name    string // what the API calls the type: an error says "email", not 6
	Schema  map[string]any
	Check   func(v any) bool // v is a decoded JSON value; numbers are json.Number
	SqlType string           // the PostgreSQL type of the column that holds a value of this type
	Form    string           // what a value is, in words, for an error: "an email address, such as a@example.com"
	codec   codec            // converts a value to and from that column
	// normalize, when set, gives the one canonical form of a string value. The
	// handler applies it to every body and filter value, so two spellings of
	// one value cannot be two records, or get past a Unique field.
	Normalize func(string) string
	// Ordered says the type has an order that ranges (gt, gte, lt, lte) and Sort use. Compare is that
	// order, and what eq means, on two Record values; nil compares the strings.
	Ordered bool
	Compare func(a, b any) int
	// Cap is the most characters a field of the type may hold when it sets no MaxLen (0: no cap).
	Cap int
	// Strict says the syntax of the type alone decides a value, so it is not scanned for control characters.
	// Lines says TAB, LF and CR may be in a value. Unindexed says no index holds the type: Unique and Sort
	// are refused and Filter makes no index.
	Strict, Lines, Unindexed bool
	// The hooks of a type whose column and rules depend on the field (Decimal: precision and scale); nil for the others.
	Sql   func(f Field) string                       // the column type, instead of SqlType
	Fit   func(f Field, s string) string             // the value in the one form the column gives back
	Rule  func(f Field, s string) (code, why string) // what the field declares beyond the type, for a valid value
	Shape func(f Field) map[string]any               // added to Schema
}

// codec converts a Record value to its column value and back. enc gets a non-nil
// value; dec gets the column value and returns nil when it is NULL.
type codec struct {
	enc func(v any) any
	dec func(v any) any
}

var (
	plain = codec{ // the column holds the value as it is
		enc: func(v any) any { return v },
		dec: func(v any) any { return v },
	}
	intCodec = codec{
		enc: func(v any) any { n, _ := v.(json.Number).Int64(); return n },
		dec: func(v any) any {
			if n, ok := v.(int64); ok {
				return json.Number(strconv.FormatInt(n, 10))
			}
			return nil
		},
	}
	timeCodec = codec{ // the Record holds RFC 3339 text, the column a time
		enc: func(v any) any { t, _ := time.Parse(time.RFC3339, v.(string)); return t },
		dec: func(v any) any {
			if t, ok := v.(time.Time); ok {
				return TimeText(t)
			}
			return nil
		},
	}
	uuidCodec = codec{ // the Record holds the text form, the column 16 bytes
		enc: func(v any) any {
			b, ok := UUIDBytes(v.(string))
			if !ok {
				return nil
			}
			return b
		},
		dec: func(v any) any {
			if b, ok := v.([16]byte); ok {
				return UUIDText(b)
			}
			return nil
		},
	}
)

// CanonicalID is s in lower case when it is a UUID, "" when it is not.
func CanonicalID(s string) string {
	id := strings.ToLower(s)
	if _, ok := UUIDBytes(id); !ok {
		return ""
	}
	return id
}

// ClientIDPattern is ClientID as a regular expression, for OpenAPI.
const ClientIDPattern = "^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"

// ClientID is the id a client may choose for a create: a UUID version 4 (the
// version nibble 4, the variant 10), in canonical lower case. ok is false for
// anything else: upper case, a version 7 or 1, the nil UUID, text that is no UUID.
func ClientID(v any) (id string, ok bool) {
	s, _ := v.(string)
	id = CanonicalID(s)
	return id, id == s && id != "" && id[14] == '4' && strings.Contains("89ab", id[19:20])
}

// UUIDText is the text form of a UUID: 8-4-4-4-12 hex digits in lower case. A Record
// holds an id in it and the Stores write it the same way.
func UUIDText(b [16]byte) string { return uuid.UUID(b).String() }

// UUIDBytes reads the 8-4-4-4-12 hex form, in either case.
func UUIDBytes(s string) (b [16]byte, ok bool) {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return b, false
	}
	h := strings.ReplaceAll(s, "-", "")
	n, err := hex.Decode(b[:], []byte(h))
	return b, err == nil && n == 16
}

// Types is the one list of valid types. Validate, the handler, OpenAPI, SQL and
// the Stores all read it, so a new Type is added here and in the const block above.
var Types = map[Type]typeInfo{
	String: {
		Name:      "string",
		Form:      "text",
		Schema:    map[string]any{"type": "string"},
		Check:     str(true, func(string) bool { return true }),
		Normalize: nfc,
		SqlType:   "text", codec: plain,
		Cap: MaxString, Lines: true,
	},
	Int: {
		Name:    "int",
		Form:    "a whole number between -9007199254740991 and 9007199254740991",
		Schema:  map[string]any{"type": "integer", "format": "int64", "minimum": -MaxSafeInt, "maximum": MaxSafeInt},
		Check:   validInt,
		SqlType: "bigint", codec: intCodec, Ordered: true, Compare: compareInt,
	},
	Bool: {
		Name:    "bool",
		Form:    "true or false",
		Schema:  map[string]any{"type": "boolean"},
		Check:   func(v any) bool { _, ok := v.(bool); return ok },
		SqlType: "boolean", codec: plain, Compare: compareBool,
	},
	Time: {
		Name:    "time",
		Form:    "an RFC 3339 time with a zone, such as 2026-11-27T08:00:00Z",
		Schema:  map[string]any{"type": "string", "format": "date-time"},
		Check:   strict(validTime),
		SqlType: "timestamptz", codec: timeCodec, Normalize: normalizeTime,
		Ordered: true, Strict: true, Compare: compareTime,
	},
	Email: {
		Name:    "email",
		Form:    "an email address, such as a@example.com",
		Schema:  map[string]any{"type": "string", "format": "email", "maxLength": MaxEmail, "description": "kept in lower case"},
		Check:   str(false, validEmail),
		SqlType: "text", codec: plain, Normalize: func(s string) string { return nfc(strings.ToLower(s)) },
	},
	Phone: {
		Name:    "phone",
		Form:    "a phone number in E.164 form, such as +84901234567",
		Schema:  map[string]any{"type": "string", "pattern": e164.String()}, // no standard format name for phone
		Check:   str(false, e164.MatchString),
		SqlType: "text", codec: plain, Normalize: nfc,
	},
	URL: {
		Name:    "url",
		Form:    "an absolute http or https URL, such as https://example.com",
		Schema:  map[string]any{"type": "string", "format": "uri", "maxLength": MaxURL},
		Check:   str(false, validURL),
		SqlType: "text", codec: plain, Normalize: nfc,
	},
	Domain: {
		Name:    "domain",
		Form:    "a host name of at least two labels, such as example.com",
		Schema:  map[string]any{"type": "string", "format": "hostname", "maxLength": MaxDomain},
		Check:   str(false, validDomain),
		SqlType: "text", codec: plain, Normalize: normalizeDomain,
	},
	Text: {
		Name:    "text",
		Form:    "text",
		Schema:  map[string]any{"type": "string"},
		Check:   str(true, func(string) bool { return true }),
		SqlType: "text", codec: plain, Normalize: nfc,
		Cap: MaxText, Lines: true, Unindexed: true,
	},
	Date: {
		Name:    "date",
		Form:    "a calendar day, such as 2026-11-28",
		Schema:  map[string]any{"type": "string", "format": "date"},
		Check:   strict(validDate),
		SqlType: "date", codec: dateCodec, Ordered: true, Strict: true,
	},
	Decimal: {
		Name:    "decimal",
		Form:    "a decimal number in a string, such as \"12.50\"",
		Schema:  map[string]any{"type": "string", "pattern": decimalSyntax.String(), "maxLength": MaxDecimalText},
		Check:   strict(validDecimal),
		SqlType: "numeric", codec: decimalCodec, Ordered: true, Strict: true, Compare: compareDecimal,
		Sql: decimalColumn, Fit: decimalFit, Rule: decimalRule, Shape: decimalShape,
	},
	IP: {
		Name:    "ip",
		Form:    "an IPv4 or IPv6 address, such as 10.0.0.1",
		Schema:  map[string]any{"type": "string", "maxLength": 45, "description": "an IPv4 or IPv6 address"},
		Check:   strict(validIP),
		SqlType: "inet", codec: ipCodec, Strict: true, Normalize: normalizeIP,
	},
	CIDR: {
		Name:    "cidr",
		Form:    "an IP network with no host bits set, such as 10.0.0.0/8",
		Schema:  map[string]any{"type": "string", "maxLength": 49, "description": "an IPv4 or IPv6 network, with no host bits set"},
		Check:   strict(validCIDR),
		SqlType: "cidr", codec: cidrCodec, Strict: true, Normalize: normalizeCIDR,
	},
	Ref: {
		Name:    "ref",
		Form:    "the id of a record, a UUID such as 3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c",
		Schema:  map[string]any{"type": "string", "format": "uuid"},
		Check:   str(false, func(s string) bool { _, ok := UUIDBytes(s); return ok }),
		SqlType: "uuid", codec: uuidCodec, Normalize: strings.ToLower,
	},
	File: {
		Name:    "file",
		Form:    "the id of an uploaded file, a UUID such as 3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c",
		Schema:  map[string]any{"type": "string", "format": "uuid"},
		Check:   str(false, func(s string) bool { _, ok := UUIDBytes(s); return ok }),
		SqlType: "uuid", codec: uuidCodec, Normalize: strings.ToLower,
	},
	JSON: {
		Name:    "json",
		Form:    "a JSON value: an object, array, string, number or boolean",
		Schema:  map[string]any{"description": "any JSON value; the members of an object are answered sorted by name, numbers exactly as written to the database", "x-z0-kind": "json"},
		Check:   func(v any) bool { return JSONFaults(v) == nil },
		SqlType: "jsonb", codec: jsonCodec, Strict: true, Unindexed: true,
	},
	Strings: {
		Name:    "strings",
		Form:    "a list of texts",
		Schema:  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		Check:   validStrings,
		SqlType: "jsonb", codec: plain, Unindexed: true, // never stored: a resource that has one is refused (Resource.check)
	},
}

// validStrings is the check of Strings: a decoded JSON array whose every member is a text a String takes.
func validStrings(v any) bool {
	xs, ok := v.([]any)
	if !ok {
		return false
	}
	one := str(true, func(string) bool { return true })
	return !slices.ContainsFunc(xs, func(x any) bool { return !one(x) })
}

// str makes the check of a type of text, whose value is a JSON string; lines says TAB, LF and CR may be in it.
func str(lines bool, f func(string) bool) func(any) bool {
	return func(v any) bool {
		s, ok := v.(string)
		// PostgreSQL refuses a NUL and bytes that are not UTF-8, so every string type does
		return ok && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && forbidden(lines, s) == "" && f(s)
	}
}

// strict makes the check of a type that is no text, whose syntax alone decides a value.
func strict(f func(string) bool) func(any) bool {
	return func(v any) bool {
		s, ok := v.(string)
		return ok && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && f(s)
	}
}

// nfc is the canonical form of text: Unicode normalization form C, so that "é" typed
// as one character or as e and an accent is one value.
func nfc(s string) string {
	if norm.NFC.IsNormalString(s) {
		return s
	}
	return norm.NFC.String(s)
}

// forbidden names the first character of s that a value of type t may not have, as
// "U+202E (bidirectional control)", or is "" when there is none. Text may not hold a
// control character (a String or Text may hold TAB, LF and CR) nor a bidirectional override or
// isolate, which make a value display other than it is. ZWJ, ZWNJ, variation selectors
// and the LRM and RLM marks stay: emoji, Persian and Arabic need them.
func forbidden(lines bool, s string) string {
	for _, r := range s {
		class := ""
		switch {
		case lines && (r == '\t' || r == '\n' || r == '\r'):
		case r < 0x20 || r >= 0x7f && r <= 0x9f:
			class = "control character"
		case r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069:
			class = "bidirectional control"
		}
		if class != "" {
			return fmt.Sprintf("U+%04X (%s)", r, class)
		}
	}
	return ""
}

// ForbiddenLine is the first character of the one-line text s that Forbidden would refuse, TAB, LF and CR included: a label is a column head.
func ForbiddenLine(s string) string { return forbidden(false, s) }

// Forbidden is forbidden for a decoded JSON value v of a field of type t.
func Forbidden(t Type, v any) string {
	s, _ := v.(string)
	if i := Types[t]; i.Schema["type"] != "string" || i.Strict { // a number or a bool has no characters, and the syntax of a Strict type decides
		return ""
	}
	return forbidden(Types[t].Lines, s)
}

func validInt(v any) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	i, err := n.Int64()
	return err == nil && i >= -MaxSafeInt && i <= MaxSafeInt
}

// validEmail accepts a bare address (RFC 5322, 254 bytes at most), not "Name <a@b.c>".
// ponytail: a@b (no dot in the domain) passes and deliverability is not checked;
// tighten when sign-ups need it.
func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || len(s) > MaxEmail {
		return false
	}
	_, err = idna.Lookup.ToASCII(s[strings.LastIndexByte(s, '@')+1:]) // the domain is held to the same rules as a Domain, but kept as typed
	return err == nil
}

// e164 is the international phone format: "+" and up to 15 digits, no spaces.
// ponytail: no per-country length check and no normalisation of national
// numbers; add number-plan data when a wrong number costs money.
var e164 = regexp.MustCompile(`^\+[1-9][0-9]{1,14}$`)

// validURL accepts absolute http and https URLs with a host, 2048 bytes at most.
// ponytail: the host is not held to validDomain and user:pass@ is allowed;
// tighten before z0 ever fetches a stored URL itself.
func validURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && len(s) <= MaxURL
}

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// validDomain accepts a domain name in its ASCII form (A-labels, lower case; what
// normalizeDomain makes) of at least two labels, 253 bytes at most, whose last label is
// not all digits.
// ponytail: the TLD is not checked against the public list; check it when a service must refuse a domain that cannot exist.
func validDomain(s string) bool {
	if len(s) > MaxDomain {
		return false
	}
	if a, err := idna.Lookup.ToASCII(s); err != nil || a != s {
		return false
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if !domainLabel.MatchString(l) {
			return false
		}
	}
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

// normalizeDomain is the ASCII form of a domain name: the Lookup profile of IDNA maps
// it (case, normalization) and writes each Unicode label as an A-label. A name the
// profile refuses is left for the check to refuse.
func normalizeDomain(s string) string {
	if a, err := idna.Lookup.ToASCII(s); err == nil {
		return a
	}
	return nfc(s)
}

// validTime accepts RFC 3339 times whose UTC year is 1 to 9999, which is what
// can be written back as RFC 3339 after PostgreSQL has converted it to UTC.
func validTime(s string) bool {
	t, err := time.Parse(time.RFC3339, s)
	y := t.UTC().Year()
	return err == nil && y >= 1 && y <= 9999
}

// TimeText is the one text form of a time: UTC, microseconds (what timestamptz
// keeps), no trailing zeros. A cursor holds it and is compared with it, so a
// time written any other way would break the second page of a list.
func TimeText(t time.Time) string {
	return t.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
}

// normalizeTime is the canonical form of a time text. A value that is not a time is left
// alone for the check to refuse.
func normalizeTime(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return TimeText(t)
}

// String is the name the API uses for a type, so an error says "email", not 6.
func (t Type) String() string {
	if i, ok := Types[t]; ok {
		return i.Name
	}
	return fmt.Sprintf("Type(%d)", int(t))
}
