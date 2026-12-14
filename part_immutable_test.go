// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"
)

// Locked is an Immutable resource of an app.
type Locked struct{ Schema }

func (Locked) Fields() []Field { return []Field{String("n").MaxLen(10)} }
func (Locked) Immutable() bool { return true }

// LockedLine is a part of a Locked record: every write of it would bump the whole, which is a write of an Immutable record.
type LockedLine struct{ Schema }

func (LockedLine) Fields() []Field { return []Field{Int("price")} }
func (LockedLine) Edges() []Edge   { return []Edge{To("locked", Locked{}).Part()} }

// VersionLine is a part of a version of a decision.
type VersionLine struct{ Schema }

func (VersionLine) Fields() []Field { return []Field{Int("price")} }
func (VersionLine) Edges() []Edge   { return []Edge{To("decision_version", decisionVersion{}).Part()} }

// RT98 sec M1: a Part edge onto an Immutable resource (a version of core, an app's own) is refused at start: the bump of a part's write
// would change a record that is created and deleted, never written.
func TestAPartOfAnImmutableResourceIsRefusedAtStart(t *testing.T) {
	t.Parallel()
	for what, schemas := range map[string][]Interface{
		"a version of core":       {VersionLine{}},
		"an Immutable of the app": {Locked{}, LockedLine{}},
	} {
		_, err := pgNew(t, schemas, allowAllSeed(schemas)...)
		if err == nil || !strings.Contains(err.Error(), "is a Part of") || !strings.Contains(err.Error(), "which is Immutable") {
			t.Errorf("%s: %v, want the Part edge refused as one of an Immutable resource", what, err)
		}
	}
}
