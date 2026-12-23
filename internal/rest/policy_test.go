// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// note has a rule that allows everything but a delete; tag has none, so a policy anywhere closes it.
func policyApp(rule model.JudgeFunc) []model.Resource {
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50, Optional: true}}, Judge: rule}
	tag := model.Resource{Name: "tag", Plural: "tags", Fields: []model.Field{{Name: "label", Type: model.String, MaxLength: 50, Optional: true}}, Judge: model.Closed} // as the assembly closes a resource nothing rules
	return []model.Resource{note, tag}
}

func noDelete(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
	if req.Op == model.OpDelete {
		return model.Deny(), nil
	}
	return model.Allow(), nil
}

func policyServer(t *testing.T, rule model.JudgeFunc) http.Handler {
	t.Helper()
	rs := policyApp(rule)
	h, err := Handler(rs, testdb.NewStore(t, rs...))
	if err != nil {
		t.Fatal(err)
	}
	return versioned(h)
}

func code(t *testing.T, body []byte) string {
	t.Helper()
	var p struct{ Code string }
	unmarshal(t, body, &p)
	return p.Code
}

// TestDenyByDefault: a resource with no rule answers 403 forbidden once any resource has one; the rule's own resource answers by its rule.
func TestPolicyForbiddenMapping(t *testing.T) {
	t.Parallel()
	h := policyServer(t, noDelete)
	for _, c := range [][3]string{{"GET", "/tags", ""}, {"POST", "/tags", `{"label":"x"}`}, {"GET", "/tags/" + someID, ""}} {
		if w := do(h, c[0], c[1], c[2]); w.Code != 403 || code(t, w.Body.Bytes()) != model.CodeForbidden {
			t.Errorf("%v: %d %s", c, w.Code, w.Body)
		}
	}
	id := create2(t, h)
	if w := do(h, "DELETE", "/notes/"+id, ""); w.Code != 403 || code(t, w.Body.Bytes()) != model.CodeForbidden {
		t.Errorf("delete: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/notes/"+id, ""); w.Code != 200 {
		t.Errorf("get after a refused delete: %d", w.Code)
	}
}

func create2(t *testing.T, h http.Handler) string {
	t.Helper()
	w := do(h, "POST", "/notes", `{"title":"t"}`)
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var r model.Record
	unmarshal(t, w.Body.Bytes(), &r)
	return r["id"].(string)
}

// TestBatchIsNotABypass: the delete a rule refuses is refused inside POST /batch too, and the record stays.
func TestPolicyBatchIsNotABypass(t *testing.T) {
	t.Parallel()
	h := policyServer(t, noDelete)
	id := create2(t, h)
	code, _, body := batch(h, "notes", `{"op":"delete","id":"`+id+`"}`)
	if code != 403 || !strings.Contains(body, `"forbidden"`) {
		t.Errorf("batch delete: %d %s", code, body)
	}
	if w := do(h, "GET", "/notes/"+id, ""); w.Code != 200 {
		t.Errorf("the record is gone: %d", w.Code)
	}
}

// TestARuleErrorIsLoggedNotShown: the rule's own error is a 403 with a log line; the body says nothing of it.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestPolicyRuleErrorIsLoggedNotShown(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	h := policyServer(t, func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
		return model.Verdict{}, errors.New("secret reason")
	})
	for _, p := range []string{"/notes", "/notes/" + someID} {
		w := do(h, "GET", p, "")
		if w.Code != 403 || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	if w := do(h, "POST", "/notes", `{"title":"t"}`); w.Code != 403 || strings.Contains(w.Body.String(), "secret") {
		t.Errorf("create: %d %s", w.Code, w.Body)
	}
	if n := strings.Count(buf.String(), "level=ERROR"); n < 3 || !strings.Contains(buf.String(), "secret reason") {
		t.Errorf("want error log lines naming the cause, got %q", buf.String())
	}
}

// A rule's error in a batch is logged with the resource the rule belongs to, not the name of the batch.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestPolicyRuleErrorInABatchNamesItsResource(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	h := policyServer(t, func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
		return model.Verdict{}, errors.New("secret reason")
	})
	if code, _, body := batch(h, "notes", `{"op":"create","body":{"title":"t"}}`); code != 403 {
		t.Fatalf("batch create: %d %s", code, body)
	}
	if log := buf.String(); !strings.Contains(log, "secret reason") || !strings.Contains(log, "resource=note ") {
		t.Errorf("want the log line to name resource=note, got %q", log)
	}
}

// TestPolicyAddsTheForbiddenAnswerOnlyWhenThereIsAPolicy: the document of an app with a policy is the golden; one without is unchanged.
func TestPolicyOpenAPI(t *testing.T) {
	t.Parallel()
	got, err := OpenAPI(policyApp(noDelete))
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/policy.openapi.json"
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
	if n := strings.Count(string(got), `"403"`); n != 8*2+1 {
		t.Errorf("a 403 on each of the 16 record operations and on /batch: %d", n)
	}
}
