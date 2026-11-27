package z0

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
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
	Money
	typeCount // the number of types, not a type
)

// typeInfo is all z0 knows about a Type, so a type cannot have a schema
// without a check or the other way round.
type typeInfo struct {
	schema  map[string]any
	check   func(v any) bool // v is a decoded JSON value; numbers are json.Number
	columns []column         // the PostgreSQL columns that hold a value of this type
	codec   codec            // converts a value to and from those columns
	// normalize, when set, gives the one canonical form of a string value. The
	// handler applies it to every body and filter value, so two spellings of
	// one value cannot be two records, or get past a Unique field.
	normalize func(string) string
}

// column is one PostgreSQL column of a field; the name is the field name plus suffix.
type column struct{ suffix, sqlType string }

func col(sqlType string) []column { return []column{{"", sqlType}} }

// codec converts a Record value to column values and back. enc gets a non-nil
// value and returns one value per column; dec gets the column values and
// returns nil when the value is NULL.
type codec struct {
	enc func(v any) []any
	dec func(vals []any) any
}

var (
	plain = codec{ // one column that holds the value as it is
		enc: func(v any) []any { return []any{v} },
		dec: func(vals []any) any { return vals[0] },
	}
	intCodec = codec{
		enc: func(v any) []any { n, _ := v.(json.Number).Int64(); return []any{n} },
		dec: func(vals []any) any {
			if n, ok := vals[0].(int64); ok {
				return json.Number(strconv.FormatInt(n, 10))
			}
			return nil
		},
	}
	timeCodec = codec{ // the Record holds RFC 3339 text, the column a time
		enc: func(v any) []any { t, _ := time.Parse(time.RFC3339, v.(string)); return []any{t} },
		dec: func(vals []any) any {
			if t, ok := vals[0].(time.Time); ok {
				return t.UTC().Format(time.RFC3339Nano)
			}
			return nil
		},
	}
	moneyCodec = codec{
		enc: func(v any) []any {
			m := v.(map[string]any)
			n, _ := m["amount"].(json.Number).Int64()
			return []any{n, m["currency"]}
		},
		dec: func(vals []any) any {
			n, ok1 := vals[0].(int64)
			c, ok2 := vals[1].(string)
			if !ok1 || !ok2 {
				return nil
			}
			return map[string]any{"amount": json.Number(strconv.FormatInt(n, 10)), "currency": c}
		},
	}
	uuidCodec = codec{ // the Record holds the text form, the column 16 bytes
		enc: func(v any) []any {
			b, ok := parseUUID(v.(string))
			if !ok {
				return []any{nil}
			}
			return []any{b}
		},
		dec: func(vals []any) any {
			if b, ok := vals[0].([16]byte); ok {
				return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
			}
			return nil
		},
	}
)

// parseUUID reads the 8-4-4-4-12 hex form.
func parseUUID(s string) (b [16]byte, ok bool) {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return b, false
	}
	h := strings.ReplaceAll(s, "-", "")
	n, err := hex.Decode(b[:], []byte(h))
	return b, err == nil && n == 16
}

// types is the one list of valid types. Validate, the handler, OpenAPI, SQL and
// the Stores all read it, so a new Type is added here and in the const block above.
var types = map[Type]typeInfo{
	String: {
		schema:  map[string]any{"type": "string"},
		check:   str(func(string) bool { return true }),
		columns: col("text"), codec: plain,
	},
	Int: {
		schema:  map[string]any{"type": "integer", "format": "int64"},
		check:   validInt,
		columns: col("bigint"), codec: intCodec,
	},
	Bool: {
		schema:  map[string]any{"type": "boolean"},
		check:   func(v any) bool { _, ok := v.(bool); return ok },
		columns: col("boolean"), codec: plain,
	},
	Time: {
		schema:  map[string]any{"type": "string", "format": "date-time"},
		check:   str(validTime),
		columns: col("timestamptz"), codec: timeCodec, normalize: normalizeTime,
	},
	Email: {
		schema:  map[string]any{"type": "string", "format": "email", "description": "kept in lower case"},
		check:   str(validEmail),
		columns: col("text"), codec: plain, normalize: strings.ToLower,
	},
	Phone: {
		schema:  map[string]any{"type": "string", "pattern": e164.String()}, // no standard format name for phone
		check:   str(e164.MatchString),
		columns: col("text"), codec: plain,
	},
	URL: {
		schema:  map[string]any{"type": "string", "format": "uri"},
		check:   str(validURL),
		columns: col("text"), codec: plain,
	},
	Domain: {
		schema:  map[string]any{"type": "string", "format": "hostname"},
		check:   str(validDomain),
		columns: col("text"), codec: plain,
	},
	Money: {
		schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"amount":   map[string]any{"type": "integer", "format": "int64", "description": "minor units, e.g. cents"},
				"currency": map[string]any{"type": "string", "pattern": currencyCode.String()},
			},
			"required":             []string{"amount", "currency"},
			"additionalProperties": false,
		},
		check:   validMoney,
		columns: []column{{"_amount", "bigint"}, {"_currency", "char(3)"}}, codec: moneyCodec,
	},
}

// str makes the check of a type whose value is a JSON string.
func str(f func(string) bool) func(any) bool {
	return func(v any) bool {
		s, ok := v.(string)
		// PostgreSQL refuses a NUL and bytes that are not UTF-8, so every string type does
		return ok && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && f(s)
	}
}

func validInt(v any) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	_, err := n.Int64()
	return err == nil
}

// validEmail accepts a bare address (RFC 5322, 254 bytes at most), not "Name <a@b.c>".
// ponytail: a@b (no dot in the domain) passes and deliverability is not checked;
// tighten when sign-ups need it.
func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && len(s) <= 254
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
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && len(s) <= 2048
}

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// validDomain accepts a lowercase ASCII (punycode for IDN) domain name of at
// least two labels, 253 bytes at most, whose last label is not all digits.
// ponytail: the TLD is not checked against the public list, and Unicode names
// must arrive as punycode; add x/net/idna when users type Unicode.
func validDomain(s string) bool {
	if len(s) > 253 {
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

// currencyCode is the shape of an ISO 4217 code; ponytail: the code is not
// checked against the real list, and the decimal places of each currency (USD 2,
// VND 0, KWD 3) are unknown; one ISO 4217 table adds both when a wrong code costs money.
var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// validMoney accepts {"amount": <int64 minor units>, "currency": "USD"} and nothing else.
// Amounts may be negative (refunds, credits).
func validMoney(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 2 {
		return false
	}
	n, ok := m["amount"].(json.Number)
	if !ok {
		return false
	}
	if _, err := n.Int64(); err != nil {
		return false
	}
	c, ok := m["currency"].(string)
	return ok && currencyCode.MatchString(c)
}

// validTime accepts RFC 3339 times whose UTC year is 1 to 9999, which is what
// can be written back as RFC 3339 after PostgreSQL has converted it to UTC.
func validTime(s string) bool {
	t, err := time.Parse(time.RFC3339, s)
	y := t.UTC().Year()
	return err == nil && y >= 1 && y <= 9999
}

// normalizeTime is the canonical form of a time: UTC, microseconds (what
// timestamptz keeps), no trailing zeros. A value that is not a time is left
// alone for the check to refuse.
func normalizeTime(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
}

// String is the name the API uses for a type, so an error says "email", not 6.
func (t Type) String() string {
	names := []string{"string", "int", "bool", "time", "email", "phone", "url", "domain", "money"}
	if t >= 0 && int(t) < len(names) {
		return names[t]
	}
	return fmt.Sprintf("Type(%d)", int(t))
}
