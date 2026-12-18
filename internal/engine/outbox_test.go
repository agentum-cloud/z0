// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// no_message_without_write and write_has_message at the engine: a write the policy refuses leaves no message, one it allows
// leaves one with the actor and the version, and with a resource that has no outbox nothing is written at all. Nothing here goes
// through REST: the switch is data on the resource.
func TestOutboxOfAPolicy(t *testing.T) {
	t.Parallel()
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "text", Type: model.String, MaxLength: 20}},
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			if req.Actor == "mallory" {
				return model.Deny(), nil
			}
			return model.Allow(), nil
		}}
	rs := model.Link([]model.Resource{note})
	s := testdb.NewStore(t, rs...)
	testdb.Runs(t, s, "h", "g") // the claims below are fenced by a live instance that runs both
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	write := func(rs []model.Resource, actor string) (model.Record, error) {
		ctx := model.WithActor(t.Context(), model.Actor{ID: actor})
		var rec model.Record
		err := s.Do(ctx, func(tx model.Tx) (err error) {
			rec, err = engine.OpCreate(ctx, tx, rs[0], model.Record{"text": "x"}, model.Stamp{At: at, By: actor})
			return err
		})
		return rec, err
	}
	pending := func() (n int, last model.Message) {
		for {
			var m model.Message
			var ok bool
			if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
				m, ok, err = testdb.Claim(tx, "r", "h", at.AddDate(10, 0, 0), time.Minute)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if !ok {
				return n, last
			}
			n, last = n+1, m
		}
	}
	on, err := model.EnableOutbox(rs, []model.OutboxHandler{{Name: "h"}, {Name: "g"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := write(on, "mallory"); err == nil {
		t.Fatal("the policy let mallory write")
	}
	if n, _ := pending(); n != 0 {
		t.Errorf("a refused write left %d messages", n)
	}
	if _, err := write(rs, "alice"); err != nil { // no outbox
		t.Fatal(err)
	}
	if n, _ := pending(); n != 0 {
		t.Errorf("a write without an outbox left %d messages", n)
	}
	rec, err := write(on, "alice")
	if err != nil {
		t.Fatal(err)
	}
	n, m := pending()
	if want := (model.Message{ID: m.ID, Resource: "note", RecordID: rec["id"].(string), Op: "create", Version: 1, Actor: "alice", At: at}); n != 1 ||
		m.Resource != want.Resource || m.RecordID != want.RecordID || m.Op != want.Op || m.Version != want.Version || m.Actor != want.Actor || !m.At.Equal(at) {
		t.Errorf("%d messages, the last %+v, want %+v", n, m, want)
	}
	// the second handler has its own row of the same event
	var g model.Message
	var ok bool
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
		g, ok, err = testdb.Claim(tx, "r", "g", at.AddDate(10, 0, 0), time.Minute)
		return err
	}); err != nil || !ok || g.ID != m.ID || g.Handler != "g" {
		t.Errorf("the row of handler g: %+v %v %v, want the id %s", g, ok, err, m.ID)
	}
}

// no_message_without_write at the engine alone: the refusal is the reason there is no message, not the rollback of the caller. Here the
// caller swallows the refusal (a record outside the scope the rule allows) and commits, and the message of the refused create must not exist.
func TestARefusedWriteLeavesNoMessageEvenWhenTheCallerCommits(t *testing.T) {
	t.Parallel()
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "text", Type: model.String, MaxLength: 20}},
		Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) {
			return model.Allow(model.CondEq("text", "ok")), nil
		}}
	rs := model.Link([]model.Resource{note})
	s := testdb.NewStore(t, rs...)
	testdb.Runs(t, s, "h", "g") // the claims below are fenced by a live instance that runs both
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	rs, err := model.EnableOutbox(rs, []model.OutboxHandler{{Name: "h"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := model.WithActor(t.Context(), model.Actor{ID: "mallory"})
	var refused error
	if err := s.Do(ctx, func(tx model.Tx) error {
		_, refused = engine.OpCreate(ctx, tx, rs[0], model.Record{"text": "x"}, model.Stamp{At: at, By: "mallory"})
		return nil // commit anyway
	}); err != nil || refused == nil {
		t.Fatalf("do: %v, refusal: %v", err, refused)
	}
	var ok bool
	if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
		_, ok, err = testdb.Claim(tx, "r", "h", at.AddDate(10, 0, 0), time.Minute)
		return err
	}); err != nil || ok {
		t.Fatalf("a refused write left a message (claimed %v, err %v)", ok, err)
	}
}
