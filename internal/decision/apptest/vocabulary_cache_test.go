// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"reflect"
	"slices"
	"testing"
)

// TestEveryResourcesCachedVocabularyIsTheRebuiltOne: for each resource of an assembled app, core's own (decisions, flows) among them, the
// vocabulary the judge reads is what a build from the fields gives (a copy whose Fields are another slice has no cache and builds it).
func TestEveryResourcesCachedVocabularyIsTheRebuiltOne(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	if _, ok := cat.Resources["decision"]; !ok || len(cat.Resources) < 6 {
		t.Fatalf("the catalogue lacks core's own resources: %d resources", len(cat.Resources))
	}
	for name, r := range cat.Resources {
		fresh := r
		fresh.Fields = slices.Clone(r.Fields)
		if got, want := r.Vocabulary(), fresh.Vocabulary(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the cached vocabulary differs from the rebuilt one:\n%v\n%v", name, got, want)
		}
	}
}
