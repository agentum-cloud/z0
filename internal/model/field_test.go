package model

import "testing"

// ticket is a valid resource with a field of each kind of limit.
var ticket = Resource{
	Name:   "ticket",
	Plural: "tickets",
	Fields: []Field{
		{Name: "title", Type: String, Required: true, MinLength: 3, MaxLength: 20},
		{Name: "status", Type: String, Enum: []string{"open", "closed"}, Default: "open", Filter: true},
		{Name: "priority", Type: Int, Min: new(int64(1)), Max: new(int64(5)), Default: 3},
		{Name: "reporter", Type: Email, MaxLength: 30},
		{Name: "done", Type: Bool, Default: false},
		{Name: "points", Type: Int, Min: new(int64(0))}, // a bound of zero is a bound
	},
}

func TestFieldRulesAreHeldToTheType(t *testing.T) {
	if err := ticket.Validate(); err != nil {
		t.Fatalf("the ticket is valid: %v", err)
	}
	with := func(f Field) Resource {
		f.Name = "a"
		return Resource{Name: "t", Plural: "ts", Fields: []Field{f}}
	}
	cases := map[string]Field{
		"Enum on an Int":                   {Type: Int, Enum: []string{"1"}},
		"Enum that is empty":               {Type: String, Enum: []string{}},
		"Enum with a value twice":          {Type: String, Enum: []string{"a", "a"}},
		"Enum value that is no email":      {Type: Email, Enum: []string{"nobody"}},
		"Enum value longer than MaxLength": {Type: String, Enum: []string{"abcd"}, MaxLength: 3},
		"MinLength on a Bool":              {Type: Bool, MinLength: 1},
		"MaxLength below zero":             {Type: String, MaxLength: -1},
		"MinLength above MaxLength":        {Type: String, MinLength: 5, MaxLength: 4},
		"Min on a String":                  {Type: String, Min: new(int64(1))},
		"Min above Max":                    {Type: Int, Min: new(int64(5)), Max: new(int64(4))},
		"Default of the wrong type":        {Type: Int, Default: "3"},
		"Default that is a float":          {Type: Int, Default: 1.5},
		"Default outside Enum":             {Type: String, Enum: []string{"a"}, Default: "b"},
		"Default below Min":                {Type: Int, Min: new(int64(1)), Default: 0},
		"Default too short":                {Type: String, MinLength: 3, Default: "ab"},
		"Default on a Unique field":        {Type: String, Unique: true, Default: "x"},
		"Default that is no email":         {Type: Email, Default: "nobody"},
	}
	for name, f := range cases {
		if err := with(f).Validate(); err == nil {
			t.Errorf("%s should be refused", name)
		}
	}
	if err := with(Field{Type: Int, Min: new(int64(0)), Max: new(int64(0)), Default: 0}).Validate(); err != nil {
		t.Errorf("a range of one value, with its Default: %v", err)
	}
}
