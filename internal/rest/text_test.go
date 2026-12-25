// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

var nfdKind = "cafe" + string(rune(0x301)) // "café" as e and an accent

var word = model.Resource{
	Name:   "word",
	Plural: "words",
	Fields: []model.Field{
		{Name: "text", Type: model.String, MinLength: 2, MaxLength: 5, Filter: true},
	},
}

func wordServer(t *testing.T) http.Handler {
	t.Helper()
	h, err := Handler([]model.Resource{word}, testdb.NewStore(t, word))
	if err != nil {
		t.Fatal(err)
	}
	return versioned(h)
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Length is counted in code points, not bytes or UTF-16 units.
func TestLengthIsCountedInCodePoints(t *testing.T) {
	t.Parallel()
	h := wordServer(t)
	for text, code := range map[string]int{
		"例子广告好":                         201, // 5 CJK characters, 15 bytes
		"例子广告好吗":                        400, // 6 over the maximum of 5
		"好":                             400, // 1 under the minimum of 2
		"😀😃😄😁😆":                         201, // 5 emoji, each two UTF-16 units
		"😀😃😄😁😆😅":                        400,
		"e" + string(rune(0x301)) + "a": 201, // NFC makes it 2 code points ("éa"), NFD would count 3
	} {
		if w := do(h, "POST", "/words", `{"text":`+quote(text)+`}`); w.Code != code {
			t.Errorf("%q: %d %s, want %d", text, w.Code, w.Body, code)
		}
	}
}

// PUT and PATCH hold the same text rules as a create.
func TestEveryWriteNormalizesAndRefuses(t *testing.T) {
	t.Parallel()
	h := wordServer(t)
	nfc := "caf" + string(rune(0xe9))
	w := do(h, "POST", "/words", `{"text":"ab"}`)
	var rec struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || rec.ID == "" {
		t.Fatalf("%v %s", err, w.Body)
	}
	path := "/words/" + rec.ID
	if w := do(h, "PATCH", path, `{"text":`+quote(nfdKind)+`}`); w.Code != 200 || !strings.Contains(w.Body.String(), quote(nfc)) {
		t.Errorf("PATCH in NFD: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", path, `{"text":`+quote("a\u202eb")+`}`); w.Code != 400 || codeOf(t, w) != "invalid_record" || !strings.Contains(w.Body.String(), `"forbidden_character"`) {
		t.Errorf("PATCH with an override: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PUT", path, `{"text":`+quote(nfdKind)+`}`); w.Code != 200 || !strings.Contains(w.Body.String(), quote(nfc)) {
		t.Errorf("PUT in NFD: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PUT", path, `{"text":`+quote("a\x00")+`}`); w.Code != 400 || !strings.Contains(w.Body.String(), "U+0000") {
		t.Errorf("PUT with a NUL: %d %s", w.Code, w.Body)
	}
}

// A filter value is normalized, and one that no record can have is an empty list.
func TestFilterByNFDAndByControlCharacter(t *testing.T) {
	t.Parallel()
	h := wordServer(t)
	do(h, "POST", "/words", `{"text":`+quote("caf"+string(rune(0xe9)))+`}`)
	if w := do(h, "GET", "/words?text="+url.QueryEscape(nfdKind), ""); !strings.Contains(w.Body.String(), `"text"`) {
		t.Errorf("a filter in NFD: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/words?text=%00", ""); w.Code >= 500 {
		t.Errorf("a filter with a NUL: %d %s", w.Code, w.Body)
	}
}
