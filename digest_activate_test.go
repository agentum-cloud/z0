// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// ActivateWriter is a Digest resource whose Hook, in the activate of one of its records, creates a Key through the Writer.
type ActivateWriter struct{ Schema }

func (ActivateWriter) Fields() []Field {
	return []Field{String("name"), String("secret").Digest("w_"), String("hint").HintOf("secret", 6)}
}
func (ActivateWriter) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Action != "activate" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("key", map[string]any{"name": "inner"})
		return err
	}
}

// anyValue matches the value of any Digest field of these tests (prefix p_ or w_, 43 characters).
var anyValue = regexp.MustCompile(`[pw]_[A-Za-z0-9_-]{43}`)

// Go-must: the Writer create of a Hook inside an activate has no holder (OpActivate strips it from the context it passes on): a person is
// refused, the answer holds the value of no key, and the inner key is not made. Without the strip the inner create would succeed and put its
// value into the answer of the activate.
func TestAWriterCreateInsideAnActivateNeverFillsItsAnswer(t *testing.T) {
	t.Parallel()
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()
			u, store := appOver(t, backend, digestActor, Key{}, ActivateWriter{})
			_, body := send(t, "POST", u+"/activate_writers", `{"name":"mine"}`, "", asHeader("agent", "bot", "")...)
			id, _ := decode(t, body)["id"].(string)
			if id == "" {
				t.Fatalf("setup: %s", body)
			}
			c, got := send(t, "POST", u+"/activate_writers/"+id+"/activate", "", "", append(person, "If-Match", `"1"`)...)
			if c != 422 || anyValue.MatchString(got) || strings.Contains(got, `"token"`) {
				t.Errorf("activate with a Writer create in its Hook: %d %s, want 422 and no value", c, got)
			}
			if n := len(storedRows(t, store, "key")); n != 0 {
				t.Errorf("%d keys made by the Writer inside the activate, want none", n)
			}
			if r := storedRows(t, store, "activate_writer")[0]; r["secret"] != nil || r["hint"] != nil || fmt.Sprint(r["version"]) != "1" {
				t.Errorf("the refused activate changed the record: %v", r)
			}
		})
	}
}

// LooseStatusKey has the activate move of a Digest resource on a status that is not Strict.
type LooseStatusKey struct{ Schema }

func (LooseStatusKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active").Default("pending"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (LooseStatusKey) Actions() []Action {
	return []Action{Act("activate").Sets("status", "active").From("pending")}
}

// Go-must: a service whose Digest resource declares the activate move on a status that is not Strict does not start: the exit is 1 and the
// message names the field and says Strict (a PATCH of such a status would make a key active with no value).
func TestAStatusThatIsNotStrictDoesNotAssemble(t *testing.T) {
	t.Parallel()
	if _, err := resources([]Interface{LooseStatusKey{}}); err == nil || !strings.Contains(err.Error(), "Strict") || !strings.Contains(err.Error(), `"status"`) {
		t.Errorf("assembling a non-Strict status: %v, want a refusal that names the field and says Strict", err)
	}
	code, _, errs := do(t, envOf("Z0_STORE", "memory"), []Interface{LooseStatusKey{}})
	if code != 1 || !strings.Contains(errs, "Strict") {
		t.Errorf("starting it: exit %d %q, want exit 1 and the reason", code, errs)
	}
}

// The table of this schema lets every request through (see digest_test.go).
func init() {
	rowsOf[reflect.TypeOf(ActivateWriter{})] = `[` + allowRow + `]`
}
