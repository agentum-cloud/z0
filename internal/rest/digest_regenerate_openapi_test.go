// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// Go-must (18.6 test 8): a Digest field with a previous digest has the core move regenerate (scope keys:update as the activate's, no member, the answer that
// may hold the value, If-Match); one without has none. The window end is in the record, read-only; the previous digest is in no schema, as the
// digest is in none.
func TestTheCatalogueAndOpenAPIOfAPreviousDigest(t *testing.T) {
	t.Parallel()
	token := model.Field{Name: "token", Type: model.String, Digest: true, DigestPrefix: "p_", Secret: true, Unique: true, Optional: true, MaxLength: model.DigestLen}
	old := model.Field{Name: "old", Type: model.String, PreviousOf: "token", Window: func(context.Context) time.Duration { return time.Hour }, Secret: true, Optional: true, MaxLength: model.DigestLen}
	until := model.Field{Name: "old_until", Type: model.Time, UntilOf: "token", Optional: true}
	name := model.Field{Name: "name", Type: model.String}
	rotating := model.Resource{Name: "key", Plural: "keys", Fields: []model.Field{name, token, old, until}}
	plain := model.Resource{Name: "key", Plural: "keys", Fields: []model.Field{name, token}}
	find := func(r model.Resource) *model.Operation {
		for _, o := range model.Catalogue(r) {
			if o.Name == model.RegenerateAction {
				return &o
			}
		}
		return nil
	}
	if find(plain) != nil {
		t.Errorf("a Digest field with no previous digest has a regenerate row")
	}
	row := find(rotating)
	if row == nil {
		t.Fatalf("a Digest field with a previous digest has no regenerate row")
	}
	if row.Scope != "keys:regenerate" || row.Body != model.BodyAction || !row.Version || row.Path != "/{id}/regenerate" || row.Method != "POST" {
		t.Errorf("the regenerate row is %+v, want scope keys:regenerate, a body that takes no member, If-Match, POST /{id}/regenerate", *row)
	}
	doc, err := OpenAPI(model.Link([]model.Resource{rotating}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`/keys/{id}/regenerate`, `"old_until"`, `key_issued`} {
		if !bytes.Contains(doc, []byte(want)) {
			t.Errorf("the document lacks %s", want)
		}
	}
	if bytes.Contains(doc, []byte(`"old":`)) {
		t.Errorf("the document names the previous digest")
	}
}
