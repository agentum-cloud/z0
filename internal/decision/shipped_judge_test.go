// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// 18.2e (the Go list of Z0laws Kinds D10): under the shipped key the rules judge a seeded resource by its seed table and close one the app
// seeds no table for, with no look at a table in force (the reader is nil: a read of one would panic); with no key, nothing changes.
func TestShippedModeJudgesBySeedAndClosesTheRest(t *testing.T) {
	t.Parallel()
	item := func(name string) model.Resource {
		return model.Resource{Name: name, Plural: name + "s", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	}
	j := New([]model.Resource{item("item"), item("other"), item("denied")}, nil, Options{})
	table := func(effect string) []byte {
		return []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"r","then":{"effect":"` + effect + `"}}]}`)
	}
	ctx := context.WithValue(context.Background(), activatingKey{}, shipped{
		"item":   {Name: "seed-item", Resource: "item", Table: table("allow")},
		"denied": {Name: "seed-denied", Resource: "denied", Table: table("deny")},
	})
	ask := func(res string) (allowed bool) {
		t.Helper()
		req := model.Request{Resource: res, Op: model.OpList, Actor: "ana", Kind: "person", At: time.Now()}
		d, err := j.Rules(res)(ctx, nil, req)
		if err != nil {
			t.Fatalf("%s: %v", res, err)
		}
		return d.Allowed && !d.Undecided
	}
	if !ask("item") {
		t.Error("a seeded resource whose seed table allows: refused")
	}
	if ask("denied") {
		t.Error("a seeded resource whose seed table denies: allowed")
	}
	if ask("other") {
		t.Error("a resource the app seeds no table for: allowed (it must be closed, with no fallback to the live table)")
	}
}

// A seed table the check refuses closes its resource under the shipped key, and the start says why on the log, as a table in force
// that does not compile does.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAShippedTableThatDoesNotCompileIsSaid(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	j := New([]model.Resource{item}, nil, Options{})
	ctx := context.WithValue(context.Background(), activatingKey{}, shipped{"item": {Name: "seed-item", Resource: "item", Table: []byte(`{"rows":5}`)}})
	d, err := j.Rules("item")(ctx, nil, model.Request{Resource: "item", Op: model.OpList, Actor: "ana", Kind: "person", At: time.Now()})
	if err != nil || d.Allowed && !d.Undecided {
		t.Fatalf("a seed table that does not compile: %+v %v, want closed", d, err)
	}
	if !strings.Contains(logs.String(), "closed, no table: item") {
		t.Errorf("the log says nothing of the closed resource: %q", logs.String())
	}
}
