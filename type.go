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
	typeCount // the number of types, not a type
)

// The longest value of Email, URL and Domain, in bytes; the schema says the same as
// the check (for text that is not ASCII it says more, since it counts characters).
const (
	maxEmail  = 254
	maxURL    = 2048
	maxDomain = 253
)

// maxSafeInt is the largest whole number that every JSON reader keeps exactly
// (RFC 7493 §2.2; a JavaScript number is a double). An Int stays within it, so a
// client reads back what was written, though the column is a bigint.
const maxSafeInt = 1<<53 - 1

// typeInfo is all z0 knows about a Type, so a type cannot have a schema
// without a check or the other way round.
type typeInfo struct {
	schema  map[string]any
	check   func(v any) bool // v is a decoded JSON value; numbers are json.Number
	sqlType string           // the PostgreSQL type of the column that holds a value of this type
	form    string           // what a value is, in words, for an error: "an email address, such as a@example.com"
	codec   codec            // converts a value to and from that column
	// normalize, when set, gives the one canonical form of a string value. The
	// handler applies it to every body and filter value, so two spellings of
	// one value cannot be two records, or get past a Unique field.
	normalize func(string) string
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
				return t.UTC().Format(time.RFC3339Nano)
			}
			return nil
		},
	}
	uuidCodec = codec{ // the Record holds the text form, the column 16 bytes
		enc: func(v any) any {
			b, ok := parseUUID(v.(string))
			if !ok {
				return nil
			}
			return b
		},
		dec: func(v any) any {
			if b, ok := v.([16]byte); ok {
				return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
			}
			return nil
		},
	}
)

// canonicalID is s in lower case when it is a UUID, "" when it is not.
func canonicalID(s string) string {
	id := strings.ToLower(s)
	if _, ok := parseUUID(id); !ok {
		return ""
	}
	return id
}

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
		form:    "text",
		schema:  map[string]any{"type": "string"},
		check:   str(func(string) bool { return true }),
		sqlType: "text", codec: plain,
	},
	Int: {
		form:    "a whole number between -9007199254740991 and 9007199254740991",
		schema:  map[string]any{"type": "integer", "format": "int64", "minimum": -maxSafeInt, "maximum": maxSafeInt},
		check:   validInt,
		sqlType: "bigint", codec: intCodec,
	},
	Bool: {
		form:    "true or false",
		schema:  map[string]any{"type": "boolean"},
		check:   func(v any) bool { _, ok := v.(bool); return ok },
		sqlType: "boolean", codec: plain,
	},
	Time: {
		form:    "an RFC 3339 time with a zone, such as 2026-11-27T08:00:00Z",
		schema:  map[string]any{"type": "string", "format": "date-time"},
		check:   str(validTime),
		sqlType: "timestamptz", codec: timeCodec, normalize: normalizeTime,
	},
	Email: {
		form:    "an email address, such as a@example.com",
		schema:  map[string]any{"type": "string", "format": "email", "maxLength": maxEmail, "description": "kept in lower case"},
		check:   str(validEmail),
		sqlType: "text", codec: plain, normalize: strings.ToLower,
	},
	Phone: {
		form:    "a phone number in E.164 form, such as +84901234567",
		schema:  map[string]any{"type": "string", "pattern": e164.String()}, // no standard format name for phone
		check:   str(e164.MatchString),
		sqlType: "text", codec: plain,
	},
	URL: {
		form:    "an absolute http or https URL, such as https://example.com",
		schema:  map[string]any{"type": "string", "format": "uri", "maxLength": maxURL},
		check:   str(validURL),
		sqlType: "text", codec: plain,
	},
	Domain: {
		form:    "a host name of at least two labels, such as example.com",
		schema:  map[string]any{"type": "string", "format": "hostname", "maxLength": maxDomain},
		check:   str(validDomain),
		sqlType: "text", codec: plain,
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
	i, err := n.Int64()
	return err == nil && i >= -maxSafeInt && i <= maxSafeInt
}

// validEmail accepts a bare address (RFC 5322, 254 bytes at most), not "Name <a@b.c>".
// ponytail: a@b (no dot in the domain) passes and deliverability is not checked;
// tighten when sign-ups need it.
func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && len(s) <= maxEmail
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
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && len(s) <= maxURL
}

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// validDomain accepts a lowercase ASCII (punycode for IDN) domain name of at
// least two labels, 253 bytes at most, whose last label is not all digits.
// ponytail: the TLD is not checked against the public list, and Unicode names
// must arrive as punycode; add x/net/idna when users type Unicode.
func validDomain(s string) bool {
	if len(s) > maxDomain {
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
	names := []string{"string", "int", "bool", "time", "email", "phone", "url", "domain"}
	if t >= 0 && int(t) < len(names) {
		return names[t]
	}
	return fmt.Sprintf("Type(%d)", int(t))
}
