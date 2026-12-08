// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The list of partitions a request carries cannot be made by a caller of z0: the type of the field has no exported member, and the one
// that makes a non-zero value is in an internal package. A request a caller builds carries no list, which the generated partition row
// refuses.
func TestACallerCannotForgeAListOfPartitions(t *testing.T) {
	f, ok := reflect.TypeFor[model.Request]().FieldByName("Partitions")
	if !ok || f.Type.Kind() != reflect.Struct || f.Type.NumField() == 0 {
		t.Fatalf("Request.Partitions is %v: want a struct with members of its own", f.Type)
	}
	for i := range f.Type.NumField() {
		if m := f.Type.Field(i); m.IsExported() {
			t.Errorf("the list has the exported member %s: a caller could set it", m.Name)
		}
	}
	if l := (model.Request{}).Partitions; l.Set() || len(l.IDs()) != 0 {
		t.Errorf("a request made by a caller carries the list %v (set %v), want none", l.IDs(), l.Set())
	}
	if l := model.NewPartitionList(nil, true); !l.Set() || len(l.IDs()) != 0 {
		t.Errorf("the empty list the engine makes: %v (set %v), want set and empty", l.IDs(), l.Set())
	}
}
