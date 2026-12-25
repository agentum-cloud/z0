// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// StepUpNote's hook asks for a recent login by the note of the record: "fresh" wants one at most 300 seconds old, "any" a new one
// (a negative age), any other note passes.
type StepUpNote struct{ Schema }

func (StepUpNote) Fields() []Field { return []Field{String("note").MaxLen(50).Optional()} }
func (StepUpNote) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		switch rec["note"] {
		case "fresh":
			return StepUp(300)
		case "any":
			return StepUp(-1)
		}
		return nil
	}
}

func init() { rowsOf[reflect.TypeOf(StepUpNote{})] = "[" + allowRow + "]" } // the rows of an actor allowed: the hook is what asks

// TestAHookStepUpIsThe401OfRFC9470: a Hook that returns StepUp refuses its write with 401 insufficient_user_authentication (RFC 9470
// section 3) and a WWW-Authenticate challenge that names max_age (none for a negative age), with the same member in the problem;
// nothing is stored, and a note the hook lets through is created.
func TestAHookStepUpIsThe401OfRFC9470(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{StepUpNote{}})
		const tok = "n-u|"
		for _, c := range []struct {
			note, challenge string
			maxAge          *int // the member max_age of the problem
		}{
			{"fresh", `Bearer error="insufficient_user_authentication", max_age="300", resource_metadata=`, new(300)},
			{"any", `Bearer error="insufficient_user_authentication", resource_metadata=`, nil},
		} {
			code, h, b := f.call(tok, "POST", "/step_up_notes", `{"note":"`+c.note+`"}`)
			var p struct {
				Code   string
				MaxAge *int `json:"max_age"`
			}
			_ = json.Unmarshal([]byte(b), &p)
			if code != 401 || p.Code != "insufficient_user_authentication" || !strings.HasPrefix(h.Get("WWW-Authenticate"), c.challenge) || (p.MaxAge == nil) != (c.maxAge == nil) || p.MaxAge != nil && *p.MaxAge != *c.maxAge {
				t.Errorf("%s: want 401 insufficient_user_authentication, got %d %s %q", c.note, code, b, h.Get("WWW-Authenticate"))
			}
		}
		if code, _, b := f.call(tok, "GET", "/step_up_notes", ""); code != 200 || strings.Contains(b, `"note"`) {
			t.Errorf("a challenged create stored a record: %d %s", code, b)
		}
		if code, _, b := f.call(tok, "POST", "/step_up_notes", `{"note":"ok"}`); code != 201 {
			t.Errorf("a note the hook lets through: %d %s", code, b)
		}
	})
}
