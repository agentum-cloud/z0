// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// A Pail has a hook that asks for scopes and no policy, and no other resource has one: the API answers the 403 insufficient_scope, so
// /openapi.json declares the 403 of its writes and the two codes of a refusal.
type Pail struct{ Schema }

func (Pail) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (Pail) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["text"] == "no" {
			return InsufficientScope("opens:x")
		}
		return nil
	}
}

func TestTheOpenAPIOfAHookAppWithNoPolicyDeclaresTheScopeRefusal(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Pail{}}, withOpenRules()) // the subject is an app with no rule anywhere
	if c, _, b := saleCall(t, "POST", ts.URL+"/pails", "", `{"text":"no"}`); c != 403 || !strings.Contains(b, `"insufficient_scope"`) {
		t.Fatalf("create: %d %s, want the 403 insufficient_scope", c, b)
	}
	res, err := http.Get(ts.URL + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var doc struct {
		Paths      map[string]map[string]any
		Components struct {
			Schemas struct {
				Problem struct {
					Properties struct{ Code struct{ Enum []string } }
				}
			}
		}
	}
	if err := json.NewDecoder(res.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	for path, m := range map[string]string{"/pails": "post", "/pails/{id}": "put"} {
		op, _ := doc.Paths[path][m].(map[string]any)
		if rs, _ := op["responses"].(map[string]any); rs["403"] == nil {
			t.Errorf("%s %s declares no 403", m, path)
		}
	}
	enum := fmt.Sprint(doc.Components.Schemas.Problem.Properties.Code.Enum)
	for _, c := range []string{"insufficient_scope", "forbidden"} {
		if !strings.Contains(enum, c) {
			t.Errorf("the code enum %s lacks %s", enum, c)
		}
	}
}
