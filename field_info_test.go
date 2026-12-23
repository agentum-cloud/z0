// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"testing"
)

// A module that copies the columns of a record asks each Field its name, its kind and whether it is Secret.
func TestAFieldSaysItsNameItsKindAndWhetherItIsSecret(t *testing.T) {
	t.Parallel()
	var want = map[string]FieldInfo{}
	var fields []Field
	for _, f := range []struct {
		b    *FieldBuilder
		kind string
	}{
		{String("a"), "string"}, {Int("b"), "int"}, {Bool("c"), "bool"}, {Time("d"), "time"}, {Text("e"), "text"}, {Date("f"), "date"},
		{Decimal("g", 10, 2), "decimal"}, {IP("h"), "ip"}, {CIDR("i"), "cidr"}, {Email("j"), "email"}, {Phone("k"), "phone"},
		{URL("l"), "url"}, {Domain("m"), "domain"}, {Enum("n").Values("x"), "string"}, {String("pin").Secret(), "string"},
	} {
		fields = append(fields, f.b)
		name := f.b.Info().Name
		want[name] = FieldInfo{Name: name, Kind: f.kind, Secret: name == "pin", Enum: name == "n", Scale: map[bool]int{true: 2}[name == "g"]}
	}
	for _, f := range fields {
		if got := f.Info(); got != want[got.Name] {
			t.Errorf("Info of %q: %+v, want %+v", got.Name, got, want[got.Name])
		}
	}
	if len(want) != 15 || (*FieldBuilder)(nil).Info() != (FieldInfo{}) {
		t.Errorf("%d fields, nil builder %+v", len(want), (*FieldBuilder)(nil).Info())
	}
}
