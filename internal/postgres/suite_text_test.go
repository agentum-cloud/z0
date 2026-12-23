// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// jq is s as a JSON string; a NUL becomes the escape the body needs.
func jq(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// apiText: text of every script is stored and read back as it was given, up to
// NFC, and a Store finds, and keeps unique, one value for the two forms of a letter.
func apiText(t *testing.T, h http.Handler) {
	const when = `,"price":1,"listed_at":"2026-11-01T08:00:00Z"`
	mark := string(rune(0x301)) // combining acute accent
	nfc, nfd := "caf"+string(rune(0xe9)), "cafe"+mark
	zwj := string([]rune{0x1F468, 0x200D, 0x1F469, 0x200D, 0x1F467})
	escaped := "\\" + "ud83d" + "\\" + "ude42" // the surrogate pair of a smiling face, as JSON writes it
	product := func(name string) reply { return call(h, "POST", "/products", `{"name":`+name+when+`}`) }

	// CJK, emoji (raw and escaped), a ZWJ sequence, kana, Arabic and symbols are kept, and found by an equality filter
	for _, s := range []string{"例子广告", "😀😃😄", "🙂", zwj, "ひらがなカタカナ", "مرحبا بالعالم", "€ ∑ ™ ½", "a\tb"} {
		r := product(jq(s))
		if r.code != 201 || r.rec["name"] != s {
			t.Errorf("%q: %d %s", s, r.code, r.body)
			continue
		}
		if g := call(h, "GET", "/products?name="+url.QueryEscape(s), ""); !strings.Contains(g.body, r.rec["id"].(string)) {
			t.Errorf("a filter by %q does not find it: %s", s, g.body)
		}
	}
	if r := product(`"` + escaped + `"`); r.code != 409 && (r.code != 201 || r.rec["name"] != "🙂") {
		t.Errorf("an escaped emoji: %d %s", r.code, r.body)
	}

	// NFC and NFD are one value: the second create of a Unique field is 409, either form finds the record
	sku := func(s string) reply { return call(h, "POST", "/products", `{"name":"n"`+when+`,"sku":`+jq(s)+`}`) }
	if r := sku(nfc); r.code != 201 || r.rec["sku"] != nfc {
		t.Fatalf("NFC: %d %s", r.code, r.body)
	}
	if r := sku(nfd); r.code != 409 {
		t.Errorf("NFD of a taken value: %d %s", r.code, r.body)
	}
	named := product(jq(nfd))
	if named.code != 201 || named.rec["name"] != nfc {
		t.Fatalf("a name in NFD is shown in NFC: %d %s", named.code, named.body)
	}
	for _, q := range []string{nfc, nfd} {
		if g := call(h, "GET", "/products?name="+url.QueryEscape(q), ""); !strings.Contains(g.body, named.rec["id"].(string)) {
			t.Errorf("a filter by %q does not find it: %s", q, g.body)
		}
	}

	// a control character or a bidirectional override is refused with its code point
	for body, point := range map[string]string{
		`{"name":` + jq("a\x00b") + when + `}`:           "U+0000",
		`{"name":` + jq("ab\u202ecd") + when + `}`:       "U+202E",
		`{"name":` + jq("ab\u2067cd") + when + `}`:       "U+2067",
		`{"name":"x"` + when + `,"contact":"a\tb@c.de"}`: "U+0009",
	} {
		r := call(h, "POST", "/products", body)
		if r.code != 400 || !strings.Contains(r.body, `"forbidden_character"`) || !strings.Contains(r.body, point) || strings.Contains(r.body, "must be text") {
			t.Errorf("%s: %d %s", body, r.code, r.body)
		}
	}

	// an Email keeps what was typed but for NFC and lower case; a Domain is stored as A-labels
	if r := call(h, "POST", "/products", `{"name":"e"`+when+`,"contact":`+jq("Jörg@Bücher.DE")+`}`); r.code != 201 || r.rec["contact"] != "jörg@bücher.de" {
		t.Errorf("a Unicode email: %d %s", r.code, r.body)
	}
	domain := func(s string) reply { return call(h, "POST", "/orders", `{"number":"d","domain":`+jq(s)+`}`) }
	for _, s := range []string{"例子.广告", "xn--fsqu00a.xn--4rr70v", "XN--FSQU00A.xn--4RR70V"} {
		if r := domain(s); r.code != 201 || r.rec["domain"] != "xn--fsqu00a.xn--4rr70v" {
			t.Errorf("domain %q: %d %s", s, r.code, r.body)
		}
	}
	for _, s := range []string{"bücher.de", "bu" + string(rune(0x308)) + "cher.de"} { // the second is u and a combining diaeresis
		if r := domain(s); r.code != 201 || r.rec["domain"] != "xn--bcher-kva.de" {
			t.Errorf("domain %q: %d %s", s, r.code, r.body)
		}
	}
	if r := domain(mark + "abc.com"); r.code != 400 {
		t.Errorf("a label that starts with a combining mark: %d %s", r.code, r.body)
	}

	// a value past the declared length is refused, so none reaches a btree index (its entries stop near 2,700 bytes)
	long := strings.Repeat("a", 2800)
	if r := product(jq(long)); r.code != 400 || !strings.Contains(r.body, "100") {
		t.Errorf("2,800 letters in a Filter field: %d %s", r.code, r.body)
	}
	if r := sku(long); r.code != 400 {
		t.Errorf("2,800 letters in a Unique field: %d %s", r.code, r.body)
	}
}
