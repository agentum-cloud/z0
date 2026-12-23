// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Bodies RFC 7493 (I-JSON) refuses: a repeated member name, text that is not UTF-8 and a lone surrogate. Each is a 400
// invalid_body that says which rule and where, for a record, a PATCH and an element of a batch; none is stored.
var strictBodies = []struct{ name, body, rule, at string }{
	{"duplicate name", `{"number":"first","number":"second"}`, `duplicate object member name "number"`, "/number"},
	{"invalid UTF-8", "{\"number\":\"a\xffb\"}", `invalid UTF-8`, "/number"},
	{"lone surrogate", `{"number":"a\ud800b"}`, `invalid surrogate pair`, "/number"},
	{"nested duplicate", `{"number":"a","extra":{"x":1,"x":2}}`, `duplicate object member name "x"`, "/extra/x"},
}

func TestAStrictBodyIsRefusedWhereverItIsRead(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"A"}`)
	for _, c := range strictBodies {
		for _, req := range []struct{ how, method, path, body string }{
			{"record", "POST", "/orders", c.body},
			{"PUT", "PUT", "/orders/" + id, c.body},
			{"PATCH", "PATCH", "/orders/" + id, c.body},
			{"batch", "POST", "/batch", `{"operations":[{"resource":"orders","op":"create","body":` + c.body + `}]}`},
		} {
			w := do(h, req.method, req.path, req.body)
			if d := parse(t, w.Body.String()).Detail; w.Code != 400 || codeOf(t, w) != model.CodeInvalidBody || !strings.Contains(d, c.rule) || !strings.HasSuffix(d, c.at) {
				t.Errorf("%s in a %s body: %d %s, want invalid_body saying %q at %s", c.name, req.how, w.Code, w.Body, c.rule, c.at)
			}
		}
	}
	if w := do(h, "GET", "/orders", ""); strings.Contains(w.Body.String(), "second") || strings.Count(w.Body.String(), `"number"`) != 1 {
		t.Errorf("a refused body was stored: %s", w.Body)
	}
}

// TestAValidBodyStillPasses: nested objects, a large Int kept to the digit and the one object with nothing after it.
func TestAValidBodyStillPasses(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	w := do(h, "POST", "/orders", `{"number":"éé😀","total":9007199254740991}`)
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"total":9007199254740991`) {
		t.Fatalf("a valid body: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{"number":"a"} x`, `{"number":"a"}{}`, `null`, `[]`, `{"number":`} {
		if w := do(h, "POST", "/orders", body); w.Code != 400 || codeOf(t, w) != model.CodeInvalidBody {
			t.Errorf("%q: %d %s, want 400 invalid_body", body, w.Code, w.Body)
		}
	}
}

// TestTheDetailDoesNotEchoTheBody: jsontext quotes the text after a lone surrogate; the neighbours of the fault stay out of the answer.
func TestTheDetailDoesNotEchoTheBody(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	w := do(h, "POST", "/orders", `{"number":"a\ud800b","contact":"S3CRET-NEIGHBOUR"}`)
	if d := parse(t, w.Body.String()).Detail; w.Code != 400 || strings.Contains(w.Body.String(), "S3CRET") || strings.Contains(d, "`") || !strings.HasSuffix(d, "/number") {
		t.Errorf("%d %s: the detail echoes the body or lost its pointer", w.Code, w.Body)
	}
}
