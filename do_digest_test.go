// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A DoKey holds a Digest field: z0 draws its value and a Do's write of it answers the value once, to a person with no Via.
type DoKey struct{ Schema }

func (DoKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active").Default("pending").Strict(), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (DoKey) Actions() []Action {
	return []Action{Act("activate").Sets("status", "active").From("pending"), Act("rename").Input("name")}
}

// doKeyRow is the stored digest and hint of the key named name (nil for none).
func doKeyRow(t *testing.T, pool *pgxpool.Pool, name string) (token, hint *string) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT token, hint FROM do_keys WHERE name = $1`, name).Scan(&token, &hint); err != nil {
		t.Fatal(err)
	}
	return token, hint
}

// SecretDigest.persons: a Do's create of a Digest resource answers the value, under the digest field's name, to a person with no Via
// only, as REST's create does; the value hashes to the stored digest. Every other principal gets a pending record (no value, no digest, no
// hint), and no principal is refused (400 generated) and makes no row.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestADoIsShownTheValueOnlyAsAPersonWithNoVia(t *testing.T) {
	m, opt := plugHandler(Handler{Name: "do_mod"})
	a, pool := doApp(t, opt)
	ctx := a.carry(t.Context())
	var made map[string]any
	if err := Do(ctx, As(ann), func(tx Tx) (err error) {
		made, err = tx.Create("do_key", map[string]any{"name": "ann"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	val, _ := made["token"].(string)
	token, hint := doKeyRow(t, pool, "ann")
	switch {
	case !keyShape.MatchString(val):
		t.Fatalf("the answer holds token %q, want p_ and 43 characters", val)
	case token == nil || *token != model.DigestHex(val):
		t.Errorf("stored digest %v, want the hex SHA-256 of the value", token)
	case hint == nil || *hint != val[:6] || made["hint"] != val[:6]:
		t.Errorf("hint stored %v, answered %v, want %q", hint, made["hint"], val[:6])
	case made["status"] != "active":
		t.Errorf("status %v, want the create judged as the activate too: active", made["status"])
	}
	pending := map[string]Authority{
		"agent":                As(Principal{Actor: "bot", Kind: KindAgent}),
		"service":              As(Principal{Actor: "job", Kind: KindService}),
		"unknown kind":         As(Principal{Actor: "x"}),
		"person via an agent":  As(Principal{Actor: "ann", Kind: KindPerson, Via: "bot"}),
		"person via a person":  As(Principal{Actor: "ann", Kind: KindPerson, Via: "bob"}),
		"handler for agent":    AsHandlerFor(m, Principal{Actor: "bot", Kind: KindAgent}),
		"handler for a person": AsHandlerFor(m, ann), // module code acting for a person is not the person: a service via a person (SecretDigest)
	}
	for name, auth := range pending {
		var rec map[string]any
		if err := Do(ctx, auth, func(tx Tx) (err error) {
			rec, err = tx.Create("do_key", map[string]any{"name": name})
			return err
		}); err != nil {
			t.Errorf("%s: %v, want a pending record", name, err)
			continue
		}
		if _, has := rec["token"]; has || rec["hint"] != nil {
			t.Errorf("%s: the answer holds a value or a hint: %v", name, rec)
		}
		if token, hint := doKeyRow(t, pool, name); token != nil || hint != nil {
			t.Errorf("%s: a pending row holds a digest or a hint", name)
		}
	}
	rows := rowsIn(t, pool, "do_keys")
	for name, auth := range map[string]Authority{"no principal": As(Principal{}), "a handler with no principal": AsHandler(m)} {
		err := Do(ctx, auth, func(tx Tx) error { _, err := tx.Create("do_key", map[string]any{"name": name}); return err })
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "signed-in caller") || rowsIn(t, pool, "do_keys") != rows {
			t.Errorf("%s: %v (%d rows, was %d), want the generated refusal and no row", name, err, rowsIn(t, pool, "do_keys"), rows)
		}
	}
}

// The value is in no log, outbox row or error text; a Do that fails leaves no value in its error.
//
//testhygiene:serial slog.SetDefault: it reads the process log; writes doSeen, package state other tests share
func TestADoNeverLeaksTheValue(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	var logs syncBuffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(was) })
	var made map[string]any
	err := Do(ctx, As(ann), func(tx Tx) (err error) {
		if made, err = tx.Create("do_key", map[string]any{"name": "ann"}); err != nil {
			return err
		}
		_, err = tx.Action("do_key", made["id"].(string), "activate", nil) // the key is active: refused, and says nothing of the value
		return err
	})
	val, _ := made["token"].(string)
	if val == "" || err == nil || strings.Contains(err.Error(), val) {
		t.Fatalf("value %q, error %v, want a value and an error that does not name it", val, err)
	}
	if err := Do(ctx, As(ann), func(tx Tx) (e error) { made, e = tx.Create("do_key", map[string]any{"name": "again"}); return e }); err != nil {
		t.Fatal(err)
	}
	val, _ = made["token"].(string)
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox WHERE to_jsonb(z0_outbox)::text LIKE '%' || $1 || '%'`, val).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d outbox rows hold the value (%v)", n, err)
	}
	if strings.Contains(logs.String(), val) {
		t.Errorf("a log line holds the value")
	}
}

// The activate of a Do is core's activate as REST dispatches it (no declared move is needed to name it): by a person with no Via it
// answers the value, which hashes to the stored digest; by an agent or a person via a person it is a refusal that stores nothing; a second
// activate makes no value.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestADoActivateShowsTheValueToAPersonOnly(t *testing.T) {
	a, pool := doApp(t)
	ctx := a.carry(t.Context())
	var id string
	if err := Do(ctx, As(Principal{Actor: "bot", Kind: KindAgent}), func(tx Tx) error {
		rec, err := tx.Create("do_key", map[string]any{"name": "p"})
		id, _ = rec["id"].(string)
		return err
	}); err != nil || id == "" {
		t.Fatalf("pending create: %v", err)
	}
	for name, who := range map[string]Principal{
		"agent":               {Actor: "bot", Kind: KindAgent},
		"person via a person": {Actor: "ann", Kind: KindPerson, Via: "bob"},
	} {
		err := Do(ctx, As(who), func(tx Tx) error { _, err := tx.Action("do_key", id, "activate", nil); return err })
		if token, _ := doKeyRow(t, pool, "p"); !errors.Is(err, ErrForbidden) || token != nil {
			t.Errorf("%s: %v (digest %v), want a refusal and nothing stored", name, err, token)
		}
	}
	var rec map[string]any
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { rec, err = tx.Action("do_key", id, "activate", nil); return err }); err != nil {
		t.Fatal(err)
	}
	val, _ := rec["token"].(string)
	token, hint := doKeyRow(t, pool, "p")
	if !keyShape.MatchString(val) || token == nil || *token != model.DigestHex(val) || hint == nil || *hint != val[:6] {
		t.Errorf("activate answered %v, stored %v / %v, want the value, its digest and its hint", rec, token, hint)
	}
	err := Do(ctx, As(ann), func(tx Tx) (e error) { rec, e = tx.Action("do_key", id, "activate", nil); return e })
	if err == nil || rec != nil {
		t.Errorf("second activate: %v, %v, want a refusal that shows no value", err, rec)
	}
}

// A cited Do (an override's first write, Tx.cited) whose action body names created_at of a Digest resource, which z0 makes (the window of a
// pending key), is answered the engine's invalid, never approval_refused: the engine refuses the body before any request is checked.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestACitedDoThatNamesCreatedAtIsInvalid(t *testing.T) {
	a, _ := doApp(t)
	ctx := a.carry(t.Context())
	var id string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		rec, err := tx.Create("do_key", map[string]any{"name": "k"})
		id, _ = rec["id"].(string)
		return err
	}); err != nil || id == "" {
		t.Fatalf("create: %v", err)
	}
	r := a.peers["do_key"]
	ops := model.Catalogue(r)
	i := slices.IndexFunc(ops, func(o model.Operation) bool { return o.ID == "rename_do_key" })
	if i < 0 {
		t.Fatal("no rename_do_key in the catalogue")
	}
	p := &model.Pending{ID: model.NewID(), Op: ops[i], Resource: r.Name, Record: id}
	cited := model.WithCovered(model.WithPending(ctx, p), ann.Actor, ann.Via)
	err := Do(cited, As(ann), func(tx Tx) error {
		_, err := tx.Action("do_key", id, "rename", map[string]any{"name": "k2", "created_at": "2026-01-01T00:00:00Z"})
		return err
	})
	if !errors.Is(err, ErrInvalid) || errors.Is(err, model.ErrApprovalRefused) || !strings.Contains(err.Error(), "created_at") {
		t.Errorf("a cited Do whose body names created_at: %v, want the engine's invalid at created_at", err)
	}
}

// CreateIfAbsent of a Digest resource stays refused (its value would be lost on a taken key), with a text that names Digest.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestADoCreateIfAbsentOfADigestResourceIsRefused(t *testing.T) {
	a, pool := doApp(t)
	err := Do(a.carry(t.Context()), As(ann), func(tx Tx) error {
		_, _, err := tx.CreateIfAbsent("do_key", map[string]any{"name": "k"})
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "Digest") || rowsIn(t, pool, "do_keys") != 0 {
		t.Errorf("CreateIfAbsent answered %v, want a refusal naming Digest and no row", err)
	}
}

// SecretDigest.persons, "flow run": a flow's step that creates a Digest resource acts as the flow's service via the starter, so it
// makes a pending record: no value in the step's row or the run, no digest and no hint stored.
func TestAFlowStepThatCreatesADigestResourceMakesAPendingRecord(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{DoKey{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
		fid, vid := w.flow("keys", defOf(`{"stepId":"mk","operationId":"create_do_key","requestBody":{"name":"fk"}}`))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.run(run), w.steps(run))
		}
		var token, hint *string
		if err := w.pool.QueryRow(t.Context(), `SELECT token, hint FROM do_keys WHERE name = 'fk'`).Scan(&token, &hint); err != nil {
			t.Fatal(err)
		}
		if token != nil || hint != nil {
			t.Errorf("the flow's record holds a digest %v or a hint %v, want a pending record", token, hint)
		}
		if v := valueShape.FindString(fmt.Sprint(w.run(run), w.steps(run))); v != "" {
			t.Errorf("the run or its steps hold a value: %q", v)
		}
	})
}

// valueShape is a shown value anywhere in a text (keyShape is the whole text).
var valueShape = regexp.MustCompile(`p_[A-Za-z0-9_-]{43}`)

func init() { rowsOf[reflect.TypeOf(DoKey{})] = "[" + allowRow + "]" }
