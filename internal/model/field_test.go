// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
	"time"
)

// ticket is a valid resource with a field of each kind of limit.
var ticket = Resource{
	Name:   "ticket",
	Plural: "tickets",
	Fields: []Field{
		{Name: "title", Type: String, MinLength: 3, MaxLength: 20},
		{Name: "status", Type: String, MaxLength: 100, Optional: true, Enum: []string{"open", "closed"}, Default: "open", Filter: true},
		{Name: "priority", Type: Int, Optional: true, Min: new(int64(1)), Max: new(int64(5)), Default: 3},
		{Name: "reporter", Type: Email, Optional: true, MaxLength: 30},
		{Name: "done", Type: Bool, Optional: true, Default: false},
		{Name: "points", Type: Int, Optional: true, Min: new(int64(0))}, // a bound of zero is a bound
	},
}

func TestFieldRulesAreHeldToTheType(t *testing.T) {
	t.Parallel()
	if err := ticket.Validate(); err != nil {
		t.Fatalf("the ticket is valid: %v", err)
	}
	with := func(f Field) Resource {
		f.Name = "a"
		return Resource{Name: "t", Plural: "ts", Fields: []Field{f}}
	}
	cases := map[string]Field{
		"Enum on an Int":                    {Type: Int, Optional: true, Enum: []string{"1"}},
		"Enum that is empty":                {Type: String, Optional: true, Enum: []string{}},
		"Enum with a value twice":           {Type: String, Optional: true, Enum: []string{"a", "a"}},
		"Enum value that is no email":       {Type: Email, Optional: true, Enum: []string{"nobody"}},
		"Enum value longer than MaxLength":  {Type: String, Optional: true, Enum: []string{"abcd"}, MaxLength: 3},
		"MinLength on a Bool":               {Type: Bool, Optional: true, MinLength: 1},
		"MaxLength below zero":              {Type: String, Optional: true, MaxLength: -1},
		"MinLength above MaxLength":         {Type: String, Optional: true, MinLength: 5, MaxLength: 4},
		"MinLength above the 4,000 default": {Type: String, Optional: true, MinLength: 5000},
		"Min on a String":                   {Type: String, Optional: true, Min: new(int64(1))},
		"Min above Max":                     {Type: Int, Optional: true, Min: new(int64(5)), Max: new(int64(4))},
		"Default of the wrong type":         {Type: Int, Optional: true, Default: "3"},
		"Default that is a float":           {Type: Int, Optional: true, Default: 1.5},
		"Default outside Enum":              {Type: String, Optional: true, Enum: []string{"a"}, Default: "b"},
		"Default below Min":                 {Type: Int, Optional: true, Min: new(int64(1)), Default: 0},
		"Default too short":                 {Type: String, Optional: true, MinLength: 3, Default: "ab"},
		"Default on a Unique field":         {Type: String, MaxLength: 100, Optional: true, Unique: true, Default: "x"},
		"Default that is no email":          {Type: Email, Optional: true, Default: "nobody"},
	}
	for name, f := range cases {
		if err := with(f).Validate(); err == nil {
			t.Errorf("%s should be refused", name)
		}
	}
	if err := with(Field{Type: Int, Optional: true, Min: new(int64(0)), Max: new(int64(0)), Default: 0}).Validate(); err != nil {
		t.Errorf("a range of one value, with its Default: %v", err)
	}
}

// The message of a MinLength above the effective maximum says which maximum it is.
func TestMinLengthAboveTheMaximumSaysWhichOne(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		f    Field
		want string
	}{
		{Field{Name: "a", Type: String, MinLength: 30, MaxLength: 20}, "the MinLength (30) is more than the MaxLength (20)"},
		{Field{Name: "a", Type: String, MinLength: 5000}, "the MinLength (5000) is more than 4000, the longest a string without a MaxLength takes"},
	} {
		if err := tc.f.validateRules(); err == nil || err.Error() != tc.want {
			t.Errorf("%+v: %v, want %q", tc.f, err, tc.want)
		}
	}
}

// A Time Default given as a time.Time is refused with a message that says what to give.
func TestATimeDefaultThatIsATimeSaysItIsAnRFC3339String(t *testing.T) {
	t.Parallel()
	f := Field{Name: "at", Type: Time, Optional: true, Default: time.Now()}
	if err := f.validateRules(); err == nil || !strings.Contains(err.Error(), "RFC 3339 string") {
		t.Errorf("got %v, want a message that names an RFC 3339 string", err)
	}
}
