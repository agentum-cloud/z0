// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestBearerOpenAPI: the document of a service behind a bearer token is the golden; one without is the one it was (the other goldens
// and the check below that it holds none of these words).
func TestBearerOpenAPI(t *testing.T) {
	got, err := OpenAPI([]model.Resource{order}, WithBearer())
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/bearer.openapi.json"
	if *update {
		if err := os.WriteFile(golden, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(got, '\n'), want) {
		t.Fatalf("OpenAPI output differs from %s; rerun with -update and review the diff", golden)
	}

	var doc struct {
		Security   []map[string][]string
		Components struct {
			SecuritySchemes map[string]map[string]any
			Responses       map[string]map[string]any
			Schemas         struct {
				Problem struct {
					Properties struct{ Code struct{ Enum []string } }
				}
			}
		}
		Paths map[string]map[string]any
	}
	unmarshal(t, got, &doc)
	if s := doc.Components.SecuritySchemes["bearer"]; s["type"] != "http" || s["scheme"] != "bearer" || len(doc.Security) != 1 {
		t.Errorf("scheme %v, security %v", doc.Components.SecuritySchemes, doc.Security)
	}
	if _, ok := doc.Components.Responses["Unauthorized"]["headers"].(map[string]any)["WWW-Authenticate"]; !ok {
		t.Errorf("the Unauthorized response has no WWW-Authenticate: %v", doc.Components.Responses)
	}
	if !slices.Contains(doc.Components.Schemas.Problem.Properties.Code.Enum, codeUnauthorized) {
		t.Error("unauthorized is not in the code enum")
	}
	ops := 0
	for path, item := range doc.Paths {
		for method, v := range item {
			op, ok := v.(map[string]any)
			if !ok { // "parameters"
				continue
			}
			ops++
			r, _ := op["responses"].(map[string]any)["401"].(map[string]any)
			if r["$ref"] != "#/components/responses/Unauthorized" {
				t.Errorf("%s %s has no 401 by reference: %v", method, path, r)
			}
		}
	}
	if n := strings.Count(string(got), `"operationId"`); ops != n {
		t.Errorf("%d operations were checked, the document has %d", ops, n)
	}

	plain, _ := OpenAPI([]model.Resource{order})
	for _, bad := range []string{"bearer", "securitySchemes", `"security"`, "unauthorized", `"401"`, "WWW-Authenticate"} {
		if strings.Contains(string(plain), bad) {
			t.Errorf("a service with no WithAuth mentions %s", bad)
		}
	}
}
