// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

var testBody = Body{String("name").MaxLen(5).MinLen(2), Int("n").Min(1).Max(9).Optional(), Enum("kind").Values("a", "b").Default("a"), String("code").Pattern(`[a-z]+`).Optional()}

// readBody makes the request a Body.Read of the route sees.
func readBody(body, contentType string) (*httptest.ResponseRecorder, map[string]any, bool) {
	req := httptest.NewRequest("POST", "/x", strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	rec, ok := testBody.Read(w, req)
	return w, rec, ok
}

func TestBodyRead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		body, ct string
		code     int
	}{
		"ok":                 {`{"name":"abc","n":3,"kind":"b","code":"xy"}`, "application/json", 200},
		"415":                {`{"name":"abc"}`, "text/plain", 415},
		"no type":            {`{"name":"abc"}`, "", 415},
		"member twice":       {`{"name":"abc","name":"abd"}`, "application/json", 400},
		"case variant":       {`{"Name":"abc"}`, "application/json", 400},
		"trailing data":      {`{"name":"abc"} {}`, "application/json", 400},
		"unknown":            {`{"name":"abc","other":1}`, "application/json", 400},
		"missing":            {`{"n":2}`, "application/json", 400},
		"too long":           {`{"name":"abcdef"}`, "application/json", 400},
		"pattern":            {`{"name":"abc","code":"X1"}`, "application/json", 400},
		"not an object":      {`[1]`, "application/json", 400},
		"413":                {`{"name":"abc","pad":"` + strings.Repeat("x", 1<<16) + `"}`, "application/json", 413},
		"413 by white space": {`{"name":"abc"}` + strings.Repeat(" ", 1<<16), "application/json", 413}, // past the cap is past the cap
		"truncated":          {`{"name":"abc"`, "application/json", 400},                               // under the cap and malformed: 400, not 413
	} {
		w, rec, ok := readBody(c.body, c.ct)
		if c.code == 200 {
			if !ok || rec["name"] != "abc" || rec["code"] != "xy" || w.Code != 200 {
				t.Errorf("%s: ok %v rec %v code %d", name, ok, rec, w.Code)
			}
			continue
		}
		if ok || w.Code != c.code {
			t.Errorf("%s: ok %v, status %d, want %d: %s", name, ok, w.Code, c.code, w.Body.String())
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" { // the refusal describes what was sent: never kept by a cache
			t.Errorf("%s: Cache-Control %q, want no-store", name, cc)
		}
		if strings.Contains(w.Body.String(), "X1") || strings.Contains(w.Body.String(), "xxxxxxxx") {
			t.Errorf("%s: the answer echoes a value: %s", name, w.Body.String())
		}
	}
}

// The cap is twelve bytes for each character of a text field (rg3c-7): a name of MaxLen astral characters, each sent as a JSON escape pair
// (`😀`, twelve bytes), is read, and a body one byte over the cap is 413 wherever the excess lies; the slack beside the fields (4 KiB)
// is too small to hide a cap of one byte a character at this MaxLen.
func TestABodyCapIsTwelveBytesACharacter(t *testing.T) {
	t.Parallel()
	const maxLen = 10000
	b := Body{String("name").MaxLen(maxLen)}
	limit := 4<<10 + len("name") + 16 + 12*maxLen // 4 KiB, then the field's name and punctuation and twelve bytes a character
	astral := `{"name":"` + strings.Repeat(`😀`, maxLen) + `"}`
	for name, c := range map[string]struct {
		body string
		code int
	}{
		"MaxLen astral characters":      {astral, 200},
		"at the cap":                    {astral + strings.Repeat(" ", limit-len(astral)), 200},
		"one byte over, by white space": {astral + strings.Repeat(" ", limit-len(astral)+1), 413},
	} {
		req := httptest.NewRequest("POST", "/x", strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		rec, ok := b.Read(w, req)
		if w.Code != c.code || ok != (c.code == 200) || c.code == 200 && len([]rune(rec["name"].(string))) != maxLen {
			t.Errorf("%s (%d bytes, cap %d): ok %v, status %d, want %d", name, len(c.body), limit, ok, w.Code, c.code)
		}
	}
}

// TestSchemaAgreesWithCheck: for each modifier at bound-1, bound and bound+1, and for the enum, the pattern, a missing and an extra member,
// the schema (validated by jsonschema-go) and Check accept the same objects.
func TestSchemaAgreesWithCheck(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(testBody.Schema())
	if err != nil {
		t.Fatal(err)
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		t.Fatalf("the schema does not resolve: %v\n%s", err, raw)
	}
	for _, body := range []string{
		`{"name":"a"}`, `{"name":"ab"}`, `{"name":"abc"}`, `{"name":"abcde"}`, `{"name":"abcdef"}`,
		`{"name":"abc","n":0}`, `{"name":"abc","n":1}`, `{"name":"abc","n":2}`, `{"name":"abc","n":8}`, `{"name":"abc","n":9}`, `{"name":"abc","n":10}`,
		`{"name":"abc","kind":"a"}`, `{"name":"abc","kind":"b"}`, `{"name":"abc","kind":"c"}`, `{"name":"abc","kind":null}`,
		`{"name":"abc","code":"abc"}`, `{"name":"abc","code":"ab1"}`, `{"name":"abc","code":"1ab"}`, `{"name":"abc","code":""}`,
		`{"name":"abc","n":null}`, `{"name":"abc","code":null}`, `{"name":null}`,
		`{"n":3}`, `{}`, `{"name":"abc","extra":1}`, `{"name":1}`, `{"name":"abc","n":"3"}`, `{"name":"abc","n":1.5}`,
	} {
		var plain map[string]any
		if err := json.Unmarshal([]byte(body), &plain); err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader([]byte(body)))
		dec.UseNumber()
		var numbered map[string]any
		if err := dec.Decode(&numbered); err != nil {
			t.Fatal(err)
		}
		bySchema, byCheck := resolved.Validate(plain) == nil, testBody.Check(numbered) == nil
		if bySchema != byCheck {
			t.Errorf("%s: the schema says %v, Check says %v", body, bySchema, byCheck)
		}
	}
}

// A body holds no field z0 or the database makes (rg3a-7), and a Pattern that only compiles once anchored is refused (rg3a-6).
func TestABodyRefusesWhatItCannotCheck(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		b    Body
		want string
	}{
		"digest":    {Body{String("k").Digest("zk_")}, "made by z0 or the database"},
		"hint":      {Body{String("k").Digest("zk_"), String("h").HintOf("k", 4)}, "made by z0 or the database"},
		"generated": {Body{String("g").MaxLen(5).Generated()}, "made by z0 or the database"},
		"breakout":  {Body{String("p").MaxLen(20).Pattern(`[a-z]+)|(.*`)}, "not an RE2 expression"},
	} {
		if got := strings.Join(c.b.faults(), "; "); !strings.Contains(got, c.want) {
			t.Errorf("%s: faults %q, want %q", name, got, c.want)
		}
	}
}
