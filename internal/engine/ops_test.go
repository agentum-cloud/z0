// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// L3 of the 18.8-S review: the announcement of a write names the Secret fields whose value it changed, compared opened (a Digest too): a create
// each it sets, an update each that differs, never a plain field or a Secret left as it was.
func TestTheAnnouncementNamesTheSecretsAWriteChanged(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "kist", Fields: []model.Field{{Name: "a", Type: model.String}, {Name: "pin", Type: model.String, Secret: true},
		{Name: "doc", Type: model.String, Secret: true}, {Name: "key", Type: model.String, Secret: true, Digest: true}}}
	old := model.Record{"a": "x", "pin": "p", "doc": "d", "key": "k1"}
	for name, c := range map[string]struct {
		old, rec model.Record
		want     []string
	}{
		"a create":                  {nil, model.Record{"a": "x", "pin": "p"}, []string{"pin"}},
		"a plain field":             {old, model.Record{"a": "y", "pin": "p", "doc": "d", "key": "k1"}, nil},
		"a Secret and a Digest":     {old, model.Record{"a": "x", "pin": "q", "doc": "d", "key": "k2"}, []string{"pin", "key"}},
		"a Secret removed":          {old, model.Record{"a": "x", "pin": "p", "key": "k1"}, []string{"doc"}},
		"a delete keeps the values": {old, model.StampDelete(old, model.Stamp{}), nil},
	} {
		if got := changedSecrets(r, c.old, c.rec); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// TestMergePatchMergesObjects is the example of RFC 7396 §3: an object member is
// merged, any other value replaces, and null removes below the top.
func TestMergePatchMergesObjects(t *testing.T) {
	t.Parallel()
	target := map[string]any{"a": "b", "c": map[string]any{"d": "e", "f": "g"}}
	patch := map[string]any{"a": "z", "c": map[string]any{"f": nil}}
	got := MergePatch(target, patch, true)
	want := map[string]any{"a": "z", "c": map[string]any{"d": "e"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("merged to %v, want %v", got, want)
	}
	if target["c"].(map[string]any)["f"] != "g" {
		t.Error("the target was changed")
	}
}

// goneTx reads a live record and then loses it on update.
type goneTx struct{ model.Tx }

func (goneTx) Get(string, string) (model.Record, bool, error) {
	return model.Record{"id": "x", "version": int64(1)}, true, nil
}
func (goneTx) Update(string, model.Record) error                             { return model.ErrNotFound }
func (goneTx) Announce(string, string, model.Op, string, []string, []string) {}

// listFailsTx fails every list with err, as a database does.
type listFailsTx struct {
	model.Tx
	err error
}

func (f listFailsTx) List(string, model.Query) ([]model.Record, error) { return nil, f.err }

// A Match that panics with the error of its failed read (the flow engine's does, on purpose) gets the database's error back, which the Store
// retries, and no "panicked" line: that line is for a Match that fails by itself, which is a *MatchFailed (the control).
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAMatchThatPanicsOnAFailedReadLogsNoPanicLine(t *testing.T) { //nolint:paralleltest // slog.SetDefault
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	r := model.Resource{Name: "order", Plural: "orders"}
	r.Peers = map[string]model.Resource{"order": r}
	db := errors.New("40001")
	tx := listFailsTx{err: db}
	readsAndPanics := model.OutboxHandler{Name: "h", Match: func(ctx context.Context, _ model.Request) []string {
		_, err := model.ReaderFrom(ctx).List("order", 1)
		panic(err)
	}}
	if _, err := match(t.Context(), tx, r, readsAndPanics, model.Request{Resource: "order", Op: model.OpCreate}); err != db {
		t.Errorf("a Match that panicked with a failed read: %v, want the database's error as it is", err)
	}
	if strings.Contains(logged.String(), "panicked") {
		t.Errorf("a failed read that the Match panicked on logged a panic line: %s", logged.String())
	}
	panics := model.OutboxHandler{Name: "h", Match: func(context.Context, model.Request) []string { panic("boom") }}
	_, err := match(t.Context(), tx, r, panics, model.Request{Resource: "order", Op: model.OpCreate})
	if _, ok := errors.AsType[*MatchFailed](err); !ok || !strings.Contains(logged.String(), "panicked") {
		t.Errorf("a Match that panics by itself: %v, log %q, want a *MatchFailed and the line", err, logged.String())
	}
}

// A record that was read in the transaction and is gone on update is a broken invariant, not a 404.
func TestUpdateOfAReadRecordThatIsGoneIsNotNotFound(t *testing.T) {
	t.Parallel()
	_, _, err := OpDelete(t.Context(), goneTx{}, model.Resource{Name: "order", Plural: "orders"}, "x", model.Stamp{}, 0)
	if err == nil || errors.Is(err, model.ErrNotFound) {
		t.Errorf("OpDelete: %v, want an error that is not ErrNotFound", err)
	}
}
