// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/jackc/pgx/v5/pgconn"
)

// failOnce makes the first list of one resource fail with err, as a database does.
type failOnce struct {
	model.Tx
	resource string
	err      error
	failed   *bool
}

func (f failOnce) List(resource string, q model.Query) ([]model.Record, error) {
	if resource == f.resource && !*f.failed {
		*f.failed = true
		return nil, f.err
	}
	return f.Tx.List(resource, q)
}

// An error of the Reader is the database's, not a refusal: an error with the code of a serialization failure (40001), which
// failOnce injects as a *pgconn.PgError in the read of a rule (it is not a real conflict between two transactions), runs the
// transaction again, rule included, and the second run commits; an error that the rule returns itself is a refusal and is not run again.
func TestAReaderSerializationFailureIsRetriedNotRefused(t *testing.T) {
	t.Parallel()
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{{Name: "team", Type: model.String, Enum: []string{"a", "b"}, Filter: true}}}
	member := model.Resource{Name: "member", Plural: "members", Fields: []model.Field{{Name: "user", Type: model.String, MaxLength: 50, Filter: true}, {Name: "team", Type: model.String, Enum: []string{"a", "b"}}}}
	var evaluated int
	var ruleErr error
	doc.Policy = func(_ context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		evaluated++
		if ruleErr != nil {
			return model.Decision{}, ruleErr
		}
		rows, err := rd.List("member", model.MaxLimit, model.CondEq("user", req.Actor))
		if err != nil || len(rows) == 0 {
			return model.Deny(), err
		}
		return model.Allow(model.CondEq("team", rows[0]["team"])), nil
	}
	rs := model.Link([]model.Resource{doc, member})
	doc = rs[0]
	store, err := postgres.New(context.Background(), newDB(t, rs), rs)
	if err != nil {
		t.Fatal(err)
	}
	ctx := model.WithActor(t.Context(), model.Actor{ID: "alice"})
	d := model.NewRecord(model.Record{"team": "a"}, model.Stamp{})
	if err := store.Do(ctx, func(tx model.Tx) error {
		if err := tx.Insert("member", model.NewRecord(model.Record{"user": "alice", "team": "a"}, model.Stamp{})); err != nil {
			return err
		}
		return tx.Insert("doc", d)
	}); err != nil {
		t.Fatal(err)
	}
	id := d["id"].(string)

	failed, runs := false, 0
	err = store.Do(ctx, func(tx model.Tx) error {
		runs++
		_, _, err := engine.OpDelete(ctx, failOnce{tx, "member", &pgconn.PgError{Code: "40001"}, &failed}, doc, id, model.Stamp{}, 0)
		if _, ok := errors.AsType[*model.Refusal](err); ok {
			t.Errorf("the error of the database came out as a refusal: %v", err)
		}
		return err
	})
	if err != nil || runs != 2 || evaluated != 2 {
		t.Errorf("err %v after %d runs and %d evaluations of the rule, want nil after 2 and 2", err, runs, evaluated)
	}
	if _, ok, _ := engine.Get(ctx, store, doc, id, false); ok {
		t.Error("the doc is still there: the second run did not commit")
	}

	ruleErr, runs = errors.New("no"), 0
	err = store.Do(ctx, func(tx model.Tx) error {
		runs++
		_, err := engine.OpCreate(ctx, tx, doc, model.Record{"team": "a"}, model.Stamp{})
		return err
	})
	if _, ok := errors.AsType[*model.Refusal](err); !ok || runs != 1 {
		t.Errorf("an error of the rule: %v after %d runs, want a refusal after 1", err, runs)
	}
}

// retryStore runs fn through the transaction of its Store, with failOnce in the place of the Tx, and counts the runs.
type retryStore struct {
	model.Store
	resource string
	failed   *bool
	runs     *int
}

func (s retryStore) Do(ctx context.Context, fn func(tx model.Tx) error) error {
	return s.Store.Do(ctx, func(tx model.Tx) error {
		*s.runs++
		return fn(failOnce{tx, s.resource, &pgconn.PgError{Code: "40001"}, s.failed})
	})
}

// A serialization failure (40001) in the read of the rule that a replay asks runs the request again, and the second run
// answers the kept 201: it is the database's error, not a refusal (the 403 of a rule that fails is the rule's own error).
func TestAReplayRunsAgainOnASerializationFailureOfTheRule(t *testing.T) {
	t.Parallel()
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{{Name: "team", Type: model.String, Enum: []string{"a", "b"}, Filter: true}}}
	member := model.Resource{Name: "member", Plural: "members", Fields: []model.Field{{Name: "user", Type: model.String, MaxLength: 50, Filter: true}, {Name: "team", Type: model.String, Enum: []string{"a", "b"}}}}
	doc.Policy = func(_ context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		rows, err := rd.List("member", model.MaxLimit, model.CondEq("user", req.Actor))
		if err != nil || len(rows) == 0 {
			return model.Deny(), err
		}
		return model.Allow(model.CondEq("team", rows[0]["team"])), nil
	}
	rs := model.Link([]model.Resource{doc, member})
	store, err := postgres.New(context.Background(), newDB(t, rs), rs)
	if err != nil {
		t.Fatal(err)
	}
	ctx := model.WithActor(t.Context(), model.Actor{ID: "alice"})
	if err := store.Do(ctx, func(tx model.Tx) error {
		return tx.Insert("member", model.NewRecord(model.Record{"user": "alice", "team": "a"}, model.Stamp{}))
	}); err != nil {
		t.Fatal(err)
	}
	failed, runs := true, 0 // armed after the first request
	h, err := rest.Handler(rs, retryStore{store, "member", &failed, &runs})
	if err != nil {
		t.Fatal(err)
	}
	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/docs", strings.NewReader(`{"team":"a"}`)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "k1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	first := post()
	if first.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", first.Code, first.Body)
	}
	failed, runs = false, 0
	again := post()
	if again.Code != http.StatusCreated || again.Body.String() != first.Body.String() || again.Header().Get("Idempotent-Replayed") != "true" || runs != 2 {
		t.Errorf("the replay: %d after %d runs (%s), want the kept 201 after 2", again.Code, runs, again.Body)
	}
}

// viewStore is a Store whose reads go through failOnce, and counts them.
type viewStore struct {
	model.Store
	resource string
	err      error
	failed   *bool
	runs     *int
}

func (s viewStore) View(ctx context.Context, fn func(tx model.Tx) error) error {
	return s.Store.View(ctx, func(tx model.Tx) error {
		*s.runs++
		return fn(failOnce{tx, s.resource, s.err, s.failed})
	})
}

// An expand reads the rule of the target and the targets in the transaction of the read, which is read-only REPEATABLE READ and so
// is never run again (PostgreSQL does not fail one with 40001): an error of the database in the read of the rule (even one with the
// code of a serialization failure) or in the read of the targets is the error of the request, a 500 that shows nothing of it. It is
// never "the target is left out": a page without its targets for a reason that is not the policy would be a wrong answer.
func TestExpandADatabaseErrorIsTheRequestsError(t *testing.T) {
	t.Parallel()
	member := model.Resource{Name: "member", Plural: "members", Fields: []model.Field{{Name: "user", Type: model.String, MaxLength: 50, Filter: true}}}
	customer := model.Resource{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}}}
	order := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer"}}}
	customer.Policy = func(_ context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		rows, err := rd.List("member", model.MaxLimit, model.CondEq("user", req.Actor))
		if err != nil || len(rows) == 0 {
			return model.Deny(), err
		}
		return model.Allow(), nil
	}
	order.Policy = func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }
	member.Policy = order.Policy
	rs := model.Link([]model.Resource{member, customer, order})
	store, err := postgres.New(context.Background(), newDB(t, rs), rs)
	if err != nil {
		t.Fatal(err)
	}
	ctx := model.WithActor(t.Context(), model.Actor{ID: "alice"})
	send := func(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/vnd.z0+json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	h, err := rest.Handler(rs, store)
	if err != nil {
		t.Fatal(err)
	}
	if w := send(h, "POST", "/members", `{"user":"alice"}`); w.Code != 201 {
		t.Fatal(w.Body)
	}
	var c struct{ ID string }
	w := send(h, "POST", "/customers", `{"name":"Ada"}`)
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil || w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	if w := send(h, "POST", "/orders", `{"customer_id":"`+c.ID+`"}`); w.Code != 201 {
		t.Fatal(w.Body)
	}
	if w := send(h, "GET", "/orders?expand=customer", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"_embedded"`) {
		t.Fatalf("without a failure: %d %s", w.Code, w.Body)
	}
	for name, c := range map[string]struct {
		resource string
		err      error
	}{
		"the rule's read, 40001":  {"member", &pgconn.PgError{Code: "40001"}},
		"the rule's read":         {"member", errors.New("the disk is gone")},
		"the read of the targets": {"customer", errors.New("the disk is gone")},
	} {
		failed, runs := false, 0
		w := send(func() http.Handler {
			h, err := rest.Handler(rs, viewStore{store, c.resource, c.err, &failed, &runs})
			if err != nil {
				t.Fatal(err)
			}
			return h
		}(), "GET", "/orders?expand=customer", "")
		if w.Code != 500 || strings.Contains(w.Body.String(), "disk") || strings.Contains(w.Body.String(), `"_embedded"`) || runs != 1 {
			t.Errorf("%s: %d after %d runs (%s), want 500 after 1 and nothing shown", name, w.Code, runs, w.Body)
		}
	}
}
