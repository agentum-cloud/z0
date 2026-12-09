// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

type StaleSeal struct{ Schema }

func (StaleSeal) Fields() []Field { return []Field{Int("record_version")} }
func (StaleSeal) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return fmt.Errorf("read it again: %w", ErrStale) }
}

func TestAHookAnswersStaleRecord(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{StaleSeal{}}, append(allowAllSeed([]Interface{StaleSeal{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	r := httptest.NewRequest("POST", "http://localhost/stale_seals", strings.NewReader(`{"record_version":1}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"code":"stale_record"`) || !strings.Contains(w.Body.String(), "read it again") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

type StaleParcel struct{ Schema }

func (StaleParcel) Fields() []Field { return []Field{String("owner"), String("note").Optional()} }
func (StaleParcel) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			return nil
		}
		if rec["note"] == "plain" {
			return errors.New(strings.Repeat("s", 5000))
		}
		return fmt.Errorf("%s: %w", strings.Repeat("s", 5000), ErrStale)
	}
}

// A stale refusal is a refusal of the hook: on a record the actor cannot get it answers 404, and its text is cut.
func TestAStaleRecordIsHiddenAndCapped(t *testing.T) {
	t.Parallel()
	actor := "ann"
	a, err := New([]Interface{StaleParcel{}}, append(allowAllSeed([]Interface{StaleParcel{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	serve := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("If-Match", `"1"`)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w
	}
	w := serve("POST", "/stale_parcels", `{"owner":"ann"}`)
	var rec struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	path := "/stale_parcels/" + rec.ID
	if w := serve("PATCH", path, `{"note":"plain"}`); w.Code != 422 || w.Body.Len() > 2000 {
		t.Errorf("a plain refusal: %d, %d bytes", w.Code, w.Body.Len())
	}
	for _, method := range []string{"PATCH", "DELETE"} {
		actor = "ann"
		if w := serve(method, path, `{"note":"x"}`); w.Code != 409 || w.Body.Len() > 2000 {
			t.Errorf("%s by the owner: %d, %d bytes", method, w.Code, w.Body.Len())
		}
		actor = "bob"
		if w := serve(method, path, `{"note":"x"}`); w.Code != 404 || strings.Contains(w.Body.String(), "sss") {
			t.Errorf("%s by another: %d %.200s", method, w.Code, w.Body)
		}
	}
}
