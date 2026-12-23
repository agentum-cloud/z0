// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

func nestArrays(n int) any {
	var v any = "x"
	for range n {
		v = []any{v}
	}
	return v
}

func TestJSONFaultsDepth(t *testing.T) {
	t.Parallel()
	if f := JSONFaults(nestArrays(MaxJSONDepth)); f != nil {
		t.Fatalf("depth %d must pass: %v", MaxJSONDepth, f)
	}
	f := JSONFaults(map[string]any{"a": nestArrays(MaxJSONDepth)}) // the object is level 1, so the array that makes level 65 is refused
	if len(f) != 1 || f[0].Code != CodeTooDeep || f[0].Field != "/a"+strings.Repeat("/0", MaxJSONDepth-1) {
		t.Fatalf("got %v", f)
	}
}

func TestJSONFaultsEveryPosition(t *testing.T) {
	t.Parallel()
	v := map[string]any{"items": []any{map[string]any{"qty": json.Number("1e99999999")}, "ok", map[string]any{"q/~": "a\x00"}}}
	f := JSONFaults(v)
	if len(f) != 2 || f[0].Field != "/items/0/qty" || f[1].Field != "/items/2/q~1~0" {
		t.Fatalf("got %v", f)
	}
}

func TestJSONFaultsSize(t *testing.T) {
	t.Parallel()
	if f := JSONFaults(strings.Repeat("a", MaxJSONBytes-2)); f != nil { // 1 MiB encoded, quotes included
		t.Fatalf("exactly the cap must pass: %v", f)
	}
	if f := JSONFaults(strings.Repeat("a", MaxJSONBytes-1)); len(f) != 1 || f[0].Code != CodeTooLarge || f[0].Field != "" {
		t.Fatalf("one byte over must be refused at the value: %v", f)
	}
	if f := JSONFaults(strings.Repeat("<", MaxJSONBytes/6+1)); len(f) != 1 || f[0].Code != CodeTooLarge { // written as <
		t.Fatalf("escapes count: %v", f)
	}
}

// A hostile value costs bounded work: deep or wide, it is refused fast and with few allocations.
//
//testhygiene:serial testing.AllocsPerRun panics while a parallel test runs
func TestJSONFaultsHostileValues(t *testing.T) {
	deep := nestArrays(100000)
	wide := make(map[string]any, 1_000_000)
	for i := range 1_000_000 {
		wide[strconv.Itoa(i)] = json.Number("1")
	}
	for name, v := range map[string]any{"deep": deep, "wide": wide} {
		start := time.Now()
		var f []FieldError
		allocs := testing.AllocsPerRun(1, func() { f = JSONFaults(v) })
		if len(f) == 0 || len(f) > maxJSONFaults {
			t.Errorf("%s: %d faults", name, len(f))
		}
		if allocs > 5000 || time.Since(start) > 5*time.Second*raceScale { // the allocations are the bound that load does not move
			t.Errorf("%s: %v allocations, %v", name, allocs, time.Since(start))
		}
	}
	many := make([]any, 5000)
	for i := range many {
		many[i] = json.Number("1e99999999")
	}
	if f := JSONFaults(many); len(f) != maxJSONFaults {
		t.Errorf("faults stop at %d, got %d", maxJSONFaults, len(f))
	}
}

func TestJSONFaultPointerIsCut(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", 400)
	f := JSONFaults(map[string]any{long: map[string]any{long: map[string]any{long: map[string]any{long: map[string]any{long: "\x00"}}}}})
	if len(f) != 1 || len(f[0].Field) > maxPointerBytes || !strings.HasPrefix(f[0].Field, "/"+strings.Repeat("é", maxTokenBytes/2)+"/") {
		t.Fatalf("got %d bytes: %.40s", len(f[0].Field), f[0].Field)
	}
}

func TestPgNumeric(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"12.50": "12.50", "1e2": "100", "-0": "0", "-0.00": "0.00", "1.50e1": "15.0", "12.500e-1": "1.2500", "0e5": "0",
		"1E+2": "100", "1e-7": "0.0000001", "0.5": "0.5", "-12.5e1": "-125", "100": "100",
		"1234567890123456789012345678901234567890": "1234567890123456789012345678901234567890",
	} {
		if got, ok := pgNumeric(in); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"1e99999999", "1e1001", "1e-1001", "01", "+1", "1.", ".5", "NaN", ""} {
		if got, ok := pgNumeric(in); ok {
			t.Errorf("%q must be refused, got %q", in, got)
		}
	}
}
