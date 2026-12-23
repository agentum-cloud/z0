// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestAFilterValueNoRecordCanHaveIsAnError: a value the field cannot hold is a mistake that says so, not an
// empty list a reader takes for "none"; and every wrong form says what the form is.
func TestAFilterValueNoRecordCanHaveIsAnError(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	createTicket(t, h, `{"title":"abc"}`)
	if w := call(h, "GET", "/tickets?status=open", "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"title":"abc"`) {
		t.Fatalf("a value of the Enum: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/tickets?status=closed", "", nil); w.Code != 200 || strings.Contains(w.Body.String(), `"title"`) {
		t.Errorf("a value of the Enum that no record has is an empty list: %d %s", w.Code, w.Body)
	}
	for query, say := range map[string]string{
		"status=bogus":             `"bogus" is not one of: open, closed`,
		"status=Open":              "is not one of",
		"status=":                  "is not one of",
		"created_at_gte=yesterday": "an RFC 3339 time with a zone, such as 2026-11-27T08:00:00Z",
		"created_at_lt=2026-11-27": "an RFC 3339 time",
		"created_at_gte=2026-11-27T08:00:00%2007:00": "%2B",
	} {
		w := call(h, "GET", "/tickets?"+query, "", nil)
		if w.Code != 400 || codeOf(t, w) != model.CodeInvalidQuery || !strings.Contains(parse(t, w.Body.String()).Detail, say) {
			t.Errorf("?%s: %d %s, want invalid_query saying %q", query, w.Code, w.Body, say)
		}
	}
	// the other types say their form too
	o := newServer(t)
	for query, say := range map[string]string{
		"total=abc":      "a whole number between -9007199254740991 and 9007199254740991",
		"total_gte=1.5":  "a whole number",
		"paid=False":     `"False" must be true or false`,
		"paid=1":         "true or false",
		"contact=nobody": "an email address, such as a@example.com",
	} {
		w := call(o, "GET", "/orders?"+query, "", nil)
		if w.Code != 400 || codeOf(t, w) != model.CodeInvalidQuery || !strings.Contains(parse(t, w.Body.String()).Detail, say) {
			t.Errorf("?%s: %d %s, want invalid_query saying %q", query, w.Code, w.Body, say)
		}
	}
	// the limits of an Int field are not limits of a filter: a bound below Min asks for what no record has, and is fine
	if w := call(newServer(t), "GET", "/orders?total_gte=-5", "", nil); w.Code != 200 {
		t.Errorf("a range outside Min: %d %s", w.Code, w.Body)
	}
}

// TestAWrongTypeSaysWhatIsExpected.
func TestAWrongTypeSaysWhatIsExpected(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	for body, say := range map[string]string{
		`{"number":"a","contact":"nobody"}`:      `field "contact" must be an email address, such as a@example.com`,
		`{"number":"a","placed_at":"yesterday"}`: `field "placed_at" must be an RFC 3339 time with a zone, such as 2026-11-27T08:00:00Z`,
		`{"number":"a","total":"1"}`:             `field "total" must be a whole number`,
		`{"number":"a","total":1.5}`:             "a whole number",
		`{"number":"a","paid":"yes"}`:            `field "paid" must be true or false`,
		`{"number":"a","phone":"0901"}`:          "a phone number in E.164 form, such as +84901234567",
		`{"number":"a","website":"example.com"}`: "an absolute http or https URL",
		`{"number":"a","domain":"localhost"}`:    "a host name of at least two labels",
		`{"number":1}`:                           `field "number" must be text`,
	} {
		w := call(h, "POST", "/orders", body, nil)
		p := parse(t, w.Body.String())
		if w.Code != 400 || len(p.Errors) != 1 || p.Errors[0].Code != model.CodeWrongType || !strings.Contains(p.Errors[0].Detail, say) {
			t.Errorf("%s: %d %s, want wrong_type saying %q", body, w.Code, w.Body, say)
		}
	}
	for ty := range model.TypeCount {
		if model.Types[ty].Form == "" {
			t.Errorf("the type %v has no form to name in an error", ty)
		}
	}
}

// TestACursorIsOnlyWhatWasIssued: a cursor is a position and not a secret, so what is checked is its
// shape. Anything that is not the encoding of what was issued is refused; one whose id is another id is a position.
func TestACursorIsOnlyWhatWasIssued(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	for _, title := range []string{"one", "two", "three"} {
		createTicket(t, h, `{"title":"`+title+`"}`)
	}
	var plain struct{ Next string }
	unmarshal(t, call(h, "GET", "/tickets?limit=1", "", nil).Body.Bytes(), &plain)
	if w := call(h, "GET", "/tickets?limit=1&cursor="+plain.Next, "", nil); plain.Next == "" || w.Code != 200 {
		t.Fatalf("the cursor that was issued: %d %s", w.Code, w.Body)
	}
	enc := base64.RawURLEncoding.EncodeToString
	issued, _ := base64.RawURLEncoding.DecodeString(plain.Next)
	good := model.EncodeToken(model.CursorToken{K: "created_at", D: false, V: "2026-11-27T08:00:00Z", I: "00000000-0000-4000-8000-00000000000a"})
	if w := call(h, "GET", "/tickets?limit=1&cursor="+good, "", nil); w.Code != 200 {
		t.Fatalf("a cursor made by hand in the form that is issued: %d %s", w.Code, w.Body)
	}
	for name, c := range map[string]string{
		"truncated":                 plain.Next[:len(plain.Next)-4],
		"not base64":                "%%%",
		"data after the object":     enc(append(append([]byte{}, issued...), 'x')),
		"a second object":           enc(append(append([]byte{}, issued...), issued...)),
		"an unknown member":         enc([]byte(`{"extra":1,"k":"created_at","v":"2026-11-27T08:00:00Z","i":"00000000-0000-4000-8000-00000000000a"}`)),
		"padded base64":             good + "=",
		"bits that base64 drops":    good[:len(good)-1] + string(rune(good[len(good)-1]^1)),
		"an id in capitals":         model.EncodeToken(model.CursorToken{K: "created_at", D: false, V: "2026-11-27T08:00:00Z", I: "00000000-0000-4000-8000-00000000000A"}),
		"an id that is no id":       model.EncodeToken(model.CursorToken{K: "created_at", D: false, V: "2026-11-27T08:00:00Z", I: "not-an-id"}),
		"a time not in UTC":         model.EncodeToken(model.CursorToken{K: "created_at", D: false, V: "2026-11-27T15:00:00+07:00", I: "00000000-0000-4000-8000-00000000000a"}),
		"a time with nanoseconds":   model.EncodeToken(model.CursorToken{K: "created_at", D: false, V: "2026-11-27T08:00:00.123456789Z", I: "00000000-0000-4000-8000-00000000000a"}),
		"a value of the wrong type": model.EncodeToken(model.CursorToken{K: "created_at", V: 5, I: "00000000-0000-4000-8000-00000000000a"}),
		"a null value":              model.EncodeToken(model.CursorToken{K: "created_at", V: nil, I: "00000000-0000-4000-8000-00000000000a"}),
		"the key of another sort":   model.EncodeToken(model.CursorToken{K: "updated_at", D: false, V: "2026-11-27T08:00:00Z", I: "00000000-0000-4000-8000-00000000000a"}),
		"another direction":         model.EncodeToken(model.CursorToken{K: "created_at", D: true, V: "2026-11-27T08:00:00Z", I: "00000000-0000-4000-8000-00000000000a"}),
	} {
		w := call(h, "GET", "/tickets?limit=1&cursor="+c, "", nil)
		if w.Code != 400 || codeOf(t, w) != model.CodeInvalidQuery {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}
