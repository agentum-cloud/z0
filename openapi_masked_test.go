// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"slices"
	"testing"
)

// A read rule may leave a declared field out of an answer, and the document is made before anyone asks: the schema of an answer must
// not promise the field (a typed client would), while the body of a create and of a replace still requires it. Here the only read row
// lists note, so a notice shows no title, a field a notice must have when it is written.
func TestTheOpenAPINeverRequiresAFieldTheReadMasks(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, `{"key":"readers","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["note"]}}`)
	id := f.newNotice(t, "closed")
	got := f.do("GET", "/notices/"+id, bearerOf("person")...)
	if shown := fieldsOf(t, got.Body.Bytes(), "title", "note"); got.Code != 200 || shown["title"] || !shown["note"] {
		t.Fatalf("the get shows %v: %d %s", shown, got.Code, got.Body)
	}
	w := f.do("GET", "/openapi.json", bearerOf("person")...)
	var doc struct {
		Components struct {
			Schemas map[string]struct{ Required []string }
		}
		Paths map[string]struct {
			Put struct {
				RequestBody struct {
					Content map[string]struct {
						Schema struct {
							Ref string `json:"$ref"`
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); w.Code != 200 || err != nil {
		t.Fatalf("%d %v %s", w.Code, err, w.Body)
	}
	s := doc.Components.Schemas
	if slices.Contains(s["notice"].Required, "title") || !slices.Contains(s["notice"].Required, "id") {
		t.Errorf("the answer requires %v: not the title a read may hide, and the id", s["notice"].Required)
	}
	for _, name := range []string{"notice_replace", "notice_create"} {
		if !slices.Contains(s[name].Required, "title") {
			t.Errorf("%s requires %v, want the title", name, s[name].Required)
		}
	}
	if ref := doc.Paths["/notices/{id}"].Put.RequestBody.Content["application/json"].Schema.Ref; ref != "#/components/schemas/notice_replace" {
		t.Errorf("a replace takes %q", ref)
	}
}
