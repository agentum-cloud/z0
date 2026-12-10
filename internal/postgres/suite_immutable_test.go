// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// runImmutableAPI: an Immutable field is set by a create and kept by a replace, a patch, a batch item and a hook; a write that would
// change it is a 400 invalid_record naming the field, the record stays as it was, and a restore is not affected.
func runImmutableAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 50, Immutable: true},
		{Name: "label", Type: model.String, MaxLength: 50, Optional: true, Immutable: true},
		{Name: "tag", Type: model.String, MaxLength: 50, Optional: true},
	}, Hook: func(_ context.Context, req model.Request, rec map[string]any) error {
		if req.Op != model.OpCreate && rec["tag"] == "hook" {
			rec["title"] = "changed by the hook"
		}
		return nil
	}}
	tally := model.Resource{Name: "tally", Plural: "tallies", Fields: []model.Field{{Name: "n", Type: model.Int, Immutable: true}}}
	rs := model.Link([]model.Resource{doc, tally})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	r := mustCreate(t, h, "docs", `{"title":"t","label":"l"}`)
	id := r.rec["id"].(string)
	etag := func() string { return call(h, "GET", "/docs/"+id, "").hdr.Get("ETag") }
	refused := func(what string, r reply, field string) {
		t.Helper()
		errs, _ := r.rec["errors"].([]any)
		if r.code != 400 || r.rec["code"] != "invalid_record" || len(errs) != 1 || !strings.Contains(r.body, `"/`+field+`"`) || !strings.Contains(r.body, `"immutable"`) {
			t.Errorf("%s: %d %s, want 400 invalid_record naming %s", what, r.code, r.body, field)
		}
	}
	unchanged := func(what string) {
		t.Helper()
		if g := call(h, "GET", "/docs/"+id, ""); g.rec["title"] != "t" || g.rec["label"] != "l" || g.rec["tag"] != nil {
			t.Errorf("%s: the record is %s, want it unchanged", what, g.body)
		}
	}
	write := func(method, body string) reply { return call(h, method, "/docs/"+id, body, "If-Match", etag()) }

	refused("PUT with another title", write("PUT", `{"title":"u","label":"l"}`), "title")
	unchanged("PUT with another title")
	refused("PUT with no label", write("PUT", `{"title":"t"}`), "label")
	refused("PATCH with another title", write("PATCH", `{"title":"u"}`), "title")
	refused("PATCH null on a set label", write("PATCH", `{"label":null}`), "label")
	unchanged("the refused writes")
	if r := write("PUT", `{"title":"u","label":"m"}`); r.code != 400 || !strings.Contains(r.body, `"/title"`) || !strings.Contains(r.body, `"/label"`) {
		t.Errorf("PUT that changes both: %d %s, want both named", r.code, r.body)
	}
	if r := write("PUT", `{"title":"t","label":"l","tag":"a"}`); r.code != 200 || r.rec["tag"] != "a" {
		t.Errorf("PUT with the same values: %d %s, want 200", r.code, r.body)
	}
	if r := write("PATCH", `{"tag":"b"}`); r.code != 200 || r.rec["title"] != "t" || r.rec["label"] != "l" {
		t.Errorf("PATCH of another field: %d %s, want 200 with the immutable fields kept", r.code, r.body)
	}
	if r := write("PATCH", `{"title":"t"}`); r.code != 200 {
		t.Errorf("PATCH with the same title: %d %s, want 200", r.code, r.body)
	}
	refused("a hook that changes the title", write("PATCH", `{"tag":"hook"}`), "title")

	if r := call(h, "POST", "/batch", `{"operations":[{"resource":"docs","op":"patch","id":"`+id+`","if_match":`+strings.Trim(etag(), `"`)+`,"body":{"title":"u"}}]}`); r.code != 400 || !strings.Contains(r.body, `"immutable"`) {
		t.Errorf("batch item that changes the title: %d %s, want 400 immutable", r.code, r.body)
	}
	if r := call(h, "POST", "/batch", `{"operations":[{"resource":"docs","op":"patch","id":"`+id+`","if_match":`+strings.Trim(etag(), `"`)+`,"body":{"tag":"c"}}]}`); r.code != 200 {
		t.Errorf("batch item of another field: %d %s, want 200", r.code, r.body)
	}

	// an optional immutable field that is null may stay null; a first value after a create without it is a change
	n := mustCreate(t, h, "docs", `{"title":"n"}`)
	nid := n.rec["id"].(string)
	put := func(body string) reply {
		return call(h, "PUT", "/docs/"+nid, body, "If-Match", call(h, "GET", "/docs/"+nid, "").hdr.Get("ETag"))
	}
	if r := put(`{"title":"n","tag":"x"}`); r.code != 200 {
		t.Errorf("PUT that leaves an absent label absent: %d %s, want 200", r.code, r.body)
	}
	if r := put(`{"title":"n","label":"set"}`); r.code != 400 || !strings.Contains(r.body, `"/label"`) {
		t.Errorf("PUT that sets a label the create left out: %d %s, want 400", r.code, r.body)
	}

	// a delete and a restore leave it as it is
	v, _ := strconv.Atoi(strings.Trim(etag(), `"`))
	if d := call(h, "DELETE", "/docs/"+id, "", "If-Match", `"`+strconv.Itoa(v)+`"`); d.code != 204 {
		t.Fatalf("delete: %d %s", d.code, d.body)
	}
	if r := call(h, "POST", "/docs/"+id+"/restore", "", "If-Match", `"`+strconv.Itoa(v+1)+`"`); r.code != 200 || r.rec["title"] != "t" || r.rec["label"] != "l" {
		t.Errorf("restore: %d %s, want 200 with the fields kept", r.code, r.body)
	}

	// the same number in another spelling (-0 is 0 in JSON) is not a change; another number is
	tid := mustCreate(t, h, "tallies", `{"n":0}`).rec["id"].(string)
	tput := func(body string) reply {
		return call(h, "PUT", "/tallies/"+tid, body, "If-Match", call(h, "GET", "/tallies/"+tid, "").hdr.Get("ETag"))
	}
	if r := tput(`{"n":-0}`); r.code != 200 {
		t.Errorf("PUT of -0 on a stored 0: %d %s, want 200", r.code, r.body)
	}
	if r := tput(`{"n":1}`); r.code != 400 || !strings.Contains(r.body, `"/n"`) {
		t.Errorf("PUT of 1 on a stored 0: %d %s, want 400", r.code, r.body)
	}

	// -0 and every other spelling of a whole number is stored as one text, on every store: "0", not "-0"
	z := mustCreate(t, h, "tallies", `{"n":-0}`)
	if g := call(h, "GET", "/tallies/"+z.rec["id"].(string), ""); fmt.Sprint(z.rec["n"]) != "0" || fmt.Sprint(g.rec["n"]) != "0" {
		t.Errorf("create of -0: answered %v, read back %v, want 0 and 0", z.rec["n"], g.rec["n"])
	}
}
