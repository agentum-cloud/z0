// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// /healthz is liveness: it answers with a store that panics on any call, so it never reaches the database, and it is in neither
// the OpenAPI document nor the entry.
func TestHealthzAnswersWithoutTouchingTheStore(t *testing.T) {
	t.Parallel()
	rs := []model.Resource{{Name: "thing", Plural: "things", Fields: []model.Field{{Name: "n", Type: model.String}}}}
	var nilStore model.Store // every call on it panics
	h, err := Handler(rs, nilStore)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || rec.Body.String() != `{"status":"ok"}` || rec.Header().Get("Content-Type") != "application/json" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("GET: %d %q %v", rec.Code, rec.Body, rec.Header())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("HEAD", "/healthz", nil))
	if rec.Code != 200 {
		t.Errorf("HEAD: %d", rec.Code)
	}
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(m, "/healthz", nil))
		if rec.Code != 405 {
			t.Errorf("%s: %d, want 405", m, rec.Code)
		}
	}
	doc, err := OpenAPI(rs)
	if err != nil || strings.Contains(string(doc), "healthz") {
		t.Errorf("/healthz is in the OpenAPI document (%v)", err)
	}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Accept", "application/vnd.z0+json")
	h.ServeHTTP(rec, req) // the entry lists the resources and reads no store
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "healthz") {
		t.Error("/healthz is in the entry")
	}
}
