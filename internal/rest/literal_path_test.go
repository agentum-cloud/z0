// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// The upload path of a file is no record: a method of a record on it is 405 with its Allow, and an upload by no actor is refused 403.
func TestTheUploadPathTakesNoOtherMethodAndNoCallerWithoutAnActor(t *testing.T) {
	t.Parallel()
	badge := model.Resource{Name: "badge", Plural: "badges", Fields: []model.Field{{Name: "photo", Type: model.File, MaxSize: 10, Accept: []string{"image/png"}, Optional: true}}}
	rs := model.Link([]model.Resource{badge})
	st := testdb.NewStore(t, rs...)
	h, err := Handler(rs, st, WithFiles(st.(model.FileStore).DefaultStorage(), st.(model.FileStore)))
	if err != nil {
		t.Fatal(err)
	}
	if w := do(h, "PATCH", "/badges/photo/upload", `{}`); w.Code != 405 || codeOf(t, w) != model.CodeMethodNotAllowed || w.Header().Get("Allow") != "POST" {
		t.Errorf("PATCH of the upload path: %d %s, Allow %q", w.Code, w.Body, w.Header().Get("Allow"))
	}
	if w := withType(h, "POST", "/badges/photo/upload", "x", "image/png"); w.Code != 403 || codeOf(t, w) != model.CodeForbidden {
		t.Errorf("an upload by no actor: %d %s", w.Code, w.Body)
	}
}
