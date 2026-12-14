// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"encoding/json"
	"math"
	"strconv"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Call alone, the database not asked (internal/postgres/builtins_test.go holds the rows both judges answer).
func TestCall(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		fn   model.Fn
		args []any
		want any
		ok   bool
	}{
		{model.FnRound, []any{"2.345", "2"}, "2.34", true},
		{model.FnRound, []any{json.Number("3"), json.Number("0")}, "3", true},
		{model.FnRound, []any{"1", "13"}, nil, false},
		{model.FnRound, []any{"1", nil}, nil, false},
		{model.FnRound, []any{"abc", "1"}, nil, false},
		{model.FnTrim, []any{"\n a "}, "\n a", true},
		{model.FnLength, []any{"á"}, "2", true}, // code points, not graphemes
		{model.FnSplitPart, []any{"a,b", ",", strconv.Itoa(math.MaxInt32)}, "", true},
		{model.FnSplitPart, []any{"a,b", ",", strconv.Itoa(math.MaxInt32 + 1)}, nil, false},
		{model.FnSplitPart, []any{nil, "", "1"}, nil, false}, // the domain beats a NULL
		{model.FnConcat, []any{"a", 1}, nil, false},          // a number is not a text
		{model.FnConcat, []any{"a"}, nil, false},             // the wrong arity
		{model.FnConcat, []any{"a\x00", "b"}, nil, false},
		{"nothing", []any{"a"}, nil, false},
	} {
		got, ok := model.Call(c.fn, c.args)
		if ok != c.ok || got != c.want {
			t.Errorf("%s%v: %v, %v; want %v, %v", c.fn, c.args, got, ok, c.want, c.ok)
		}
	}
}
