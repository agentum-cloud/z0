// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// the upload shows its request body in OpenAPI: the raw bytes, under each type the field accepts
func TestOpenAPIShowsTheBodyOfAnUpload(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "photo", Plural: "photos", Fields: []model.Field{
		{Name: "image", Type: model.File, MaxSize: 1 << 10, Accept: []string{"image/jpeg", "image/png"}, Generated: true, Optional: true},
	}}
	got, err := OpenAPI(model.Link([]model.Resource{r}))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := jsonv2.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	at := func(v any, keys ...string) any {
		for _, k := range keys {
			m, _ := v.(map[string]any)
			v = m[k]
		}
		return v
	}
	body := at(doc, "paths", "/photos/image/upload", "post", "requestBody")
	content, _ := at(body, "content").(map[string]any)
	if at(body, "required") != true || len(content) != 2 {
		t.Fatalf("the request body of the upload: %v", body)
	}
	for _, ct := range []string{"image/jpeg", "image/png"} {
		if at(content, ct, "schema", "type") != "string" || at(content, ct, "schema", "format") != "binary" {
			t.Errorf("%s: %v", ct, content[ct])
		}
	}
}
