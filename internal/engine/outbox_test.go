// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// no_message_without_write and write_has_message at the engine: a write the policy refuses leaves no message, one it allows
// leaves one with the actor and the version, and without WithOutbox nothing is written at all.
func TestOutboxOfAPolicy(t *testing.T) {
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "text", Type: model.String, MaxLength: 20}},
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			if req.Actor == "mallory" {
				return model.Deny(), nil
			}
			return model.Allow(), nil
		}}
	rs := model.Link([]model.Resource{note})
	s := memstore.New(rs...)
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	write := func(ctx context.Context, actor string) (model.Record, error) {
		ctx = model.WithActor(ctx, model.Actor{ID: actor})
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
				m, ok, err = tx.Claim("r", at.AddDate(10, 0, 0), time.Minute, 1)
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
	on := model.WithOutbox(t.Context())
	if _, err := write(on, "mallory"); err == nil {
		t.Fatal("the policy let mallory write")
	}
	if n, _ := pending(); n != 0 {
		t.Errorf("a refused write left %d messages", n)
	}
	if _, err := write(t.Context(), "alice"); err != nil { // no outbox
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
}
