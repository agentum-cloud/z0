// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Instances must 1 and 3: the registry of the instances is (id uuid, handlers text[], beat_at timestamptz), every column NOT NULL, the key id; and
// the constants keep B >= 3 P (a late beat or two is no death) and K >= B (the prune deletes no live entry).
func TestTheRegistryOfTheInstances(t *testing.T) {
	t.Parallel()
	want := []model.Column{{Name: "id", Type: "uuid"}, {Name: "handlers", Type: "text[]"}, {Name: "beat_at", Type: "timestamptz"}}
	if tb := model.OutboxInstancesTable; tb.Name != "z0_outbox_instances" || !slices.Equal(tb.Columns, want) || !slices.Equal(tb.PrimaryKey, []string{"id"}) {
		t.Errorf("the registry is %+v, want %v keyed by id", tb, want)
	}
	if model.InstanceLive < 3*model.InstanceBeat || model.InstanceKeep < model.InstanceLive {
		t.Errorf("P %v, B %v, K %v: want B >= 3P and K >= B", model.InstanceBeat, model.InstanceLive, model.InstanceKeep)
	}
}

// A tag is plain text: a NUL byte or bytes that are not UTF-8 are refused before the write, by z0, not by the database.
func TestCheckTagsRefusesWhatTextCannotHold(t *testing.T) {
	t.Parallel()
	for _, tag := range []string{"a\x00b", "\x00", "a\xffb"} {
		if model.CheckTags([]string{"ok", tag}) == nil {
			t.Errorf("CheckTags accepted %q", tag)
		}
	}
	if err := model.CheckTags([]string{"ok", "đã gửi", ""}); err != nil {
		t.Errorf("CheckTags refused text: %v", err)
	}
}
