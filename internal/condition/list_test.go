// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The two lists, values and path: parse, check and what bind builds. The judging tests run on PostgreSQL in internal/postgres (suite_*_test.go).

package condition

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

func listEnv(inputs []Input) Env {
	folder := model.Resource{Name: "folder", Fields: []model.Field{
		{Name: "parent_id", Type: model.Ref, Target: "folder", Optional: true},
		{Name: "owner_id", Type: model.Ref, Target: "group", Optional: true},
		{Name: "name", Type: model.String, Optional: true},
		{Name: "data", Type: model.JSON, Optional: true},
		{Name: "pin", Type: model.String, Secret: true, Optional: true},
	}}
	link := model.Resource{Name: "link", Fields: []model.Field{
		{Name: "child_id", Type: model.Ref, Target: "group", Optional: true},
		{Name: "parent_id", Type: model.Ref, Target: "group", Optional: true},
		{Name: "folder_id", Type: model.Ref, Target: "folder", Optional: true},
	}}
	file := model.Resource{Name: "file", Fields: []model.Field{
		{Name: "folder_id", Type: model.Ref, Target: "folder", Optional: true},
		{Name: "name", Type: model.String, Optional: true},
		{Name: "size", Type: model.Int, Optional: true},
	}}
	return Env{At: at, Inputs: inputs, Slots: map[string]Slot{
		Subject:                {Fields: fieldsOf(file)},
		ResourceSlot("folder"): {Fields: fieldsOf(folder)},
		ResourceSlot("link"):   {Fields: fieldsOf(link)},
		"actor":                {Fields: []Field{{Name: "id", Kind: "string"}}, Rec: map[string]any{"id": "bob"}},
	}}
}

const (
	pathUp    = `{"path":{"resource":"folder","edge":"parent_id","from":{"ref":"$record.folder_id"}}}`
	pathJoin  = `{"path":{"resource":"link","key":"child_id","edge":"parent_id","from":{"ref":"$actor.id"}}}`
	pathDown  = `{"path":{"resource":"folder","edge":"parent_id","down":true,"from":{"ref":"$record.folder_id"}}}`
	valueName = `{"values":{"resource":"folder","field":"name","where":{"field":"owner_id","eq":null}}}`
)

func parsed(inputs, doc string) ([]Input, Node, error) {
	in, err := ParseInputs([]byte(inputs))
	if err != nil {
		return nil, Node{}, err
	}
	n, err := ParseNode([]byte(doc))
	return in, n, err
}

func TestListsRoundTrip(t *testing.T) {
	t.Parallel()
	inputs := `[{"name":"up","value":` + pathUp + `},{"name":"groups","value":` + pathJoin + `},{"name":"names","value":` + valueName +
		`},{"name":"more","value":{"path":{"resource":"folder","edge":"parent_id","from":null}}},{"name":"dn","value":` + pathDown + `}]`
	doc := `{"all":[{"field":"folder_id","in":{"ref":"$input.up"}},{"field":"name","not_in":{"ref":"$input.names"}},{"field":"name","in":[{"ref":"$input.names"}]}]}`
	in, n, err := parsed(inputs, doc)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(in); string(b) != inputs {
		t.Errorf("inputs: %s", b)
	}
	if b, _ := json.Marshal(n); string(b) != doc {
		t.Errorf("condition: %s", b)
	}
}

func TestListsRefused(t *testing.T) {
	t.Parallel()
	up := `[{"name":"x","value":` + pathUp + `}]`
	value := func(v string) string { return `[{"name":"x","value":` + v + `}]` }
	path := func(m string) string { return value(`{"path":{` + m + `}}`) }
	for name, tc := range map[string]struct{ inputs, doc, code string }{
		// parse
		"a list in a row":      {`[]`, `{"field":"name","eq":` + valueName + `}`, FaultNotScalar},
		"a list in a where":    {value(`{"count":{"resource":"folder","where":{"field":"name","eq":` + valueName + `}}}`), isNull, FaultNotScalar},
		"in a ref of no input": {up, `{"field":"folder_id","in":{"ref":"$actor.id"}}`, FaultWrongType},
		"in a bad ref":         {up, `{"field":"folder_id","in":{"ref":"x"}}`, FaultBadReference},
		"in an object":         {up, `{"field":"folder_id","in":{"now":"1h"}}`, FaultWrongType},
		"values with no field": {value(`{"values":{"resource":"folder"}}`), isNull, FaultMissingField},
		"values with an edge":  {value(`{"values":{"resource":"folder","field":"name","edge":"parent_id"}}`), isNull, FaultUnknownKey},
		"path with no from":    {path(`"resource":"folder","edge":"parent_id"`), isNull, FaultMissingField},
		"path with a where":    {path(`"resource":"folder","edge":"parent_id","from":null,"where":{}`), isNull, FaultUnknownKey},
		"down with a key":      {path(`"resource":"link","key":"child_id","edge":"parent_id","down":true,"from":null`), isNull, FaultKindMismatch},
		"down not a boolean":   {path(`"resource":"folder","edge":"parent_id","down":"yes","from":null`), isNull, FaultWrongType},
		"from a JSON list":     {path(`"resource":"folder","edge":"parent_id","from":[]`), isNull, FaultNotScalar},
		// values
		"values of no resource": {value(`{"values":{"resource":"nope","field":"name"}}`), isNull, FaultUnknownPath},
		"values of no field":    {value(`{"values":{"resource":"folder","field":"nope"}}`), isNull, FaultUnknownPath},
		"values of a secret":    {value(`{"values":{"resource":"folder","field":"pin"}}`), isNull, FaultSecretField},
		"values of JSON":        {value(`{"values":{"resource":"folder","field":"data"}}`), isNull, FaultKindMismatch},
		// path
		"path of no resource":    {path(`"resource":"nope","edge":"parent_id","from":null`), isNull, FaultUnknownPath},
		"path of no edge":        {path(`"resource":"folder","edge":"nope","from":null`), isNull, FaultUnknownPath},
		"edge is no edge":        {path(`"resource":"folder","edge":"name","from":null`), isNull, FaultKindMismatch},
		"edge is the id":         {path(`"resource":"folder","edge":"id","from":null`), isNull, FaultKindMismatch},
		"self edge elsewhere":    {path(`"resource":"folder","edge":"owner_id","from":null`), isNull, FaultKindMismatch},
		"no such key":            {path(`"resource":"link","key":"nope","edge":"parent_id","from":null`), isNull, FaultUnknownPath},
		"key is no edge":         {path(`"resource":"link","key":"id","edge":"parent_id","from":null`), isNull, FaultKindMismatch},
		"key and edge apart":     {path(`"resource":"link","key":"folder_id","edge":"parent_id","from":null`), isNull, FaultKindMismatch},
		"from a string":          {path(`"resource":"folder","edge":"parent_id","from":{"ref":"$record.name"}`), isNull, FaultKindMismatch},
		"from a number":          {path(`"resource":"folder","edge":"parent_id","from":{"+":[1,2]}`), isNull, FaultKindMismatch},
		"from a list of strings": {`[{"name":"n","value":` + valueName + `},{"name":"x","value":{"path":{"resource":"folder","edge":"parent_id","from":{"ref":"$input.n"}}}}]`, isNull, FaultKindMismatch},
		"from a nested list":     {path(`"resource":"folder","edge":"parent_id","from":` + pathUp), isNull, FaultNotScalar},
		// where a list may be read
		"eq a list":            {up, `{"field":"folder_id","eq":{"ref":"$input.x"}}`, FaultNotScalar},
		"a list among values":  {up, `{"field":"folder_id","in":[{"ref":"$input.x"}]}`, FaultNotScalar},
		"a list tested":        {up, `{"field":"$input.x","eq":null}`, FaultNotScalar},
		"a list added":         {`[{"name":"x","value":` + pathUp + `},{"name":"y","value":{"+":[{"ref":"$input.x"},1]}}]`, isNull, FaultNotScalar},
		"a list renamed":       {`[{"name":"x","value":` + pathUp + `},{"name":"y","value":{"ref":"$input.x"}}]`, isNull, FaultNotScalar},
		"a list in arithmetic": {value(`{"+":[` + valueName + `,1]}`), isNull, FaultNotScalar},
		"in a scalar input":    {value(`1`), `{"field":"folder_id","in":{"ref":"$input.x"}}`, FaultNotScalar},
		"in a NULL input":      {value(`null`), `{"field":"folder_id","in":{"ref":"$input.x"}}`, FaultNotScalar},
		"in no input":          {`[]`, `{"field":"folder_id","in":{"ref":"$input.x"}}`, FaultUnknownPath},
		"in of another kind":   {value(valueName), `{"field":"folder_id","in":{"ref":"$input.x"}}`, FaultKindMismatch},
		"in on a string field": {value(valueName), `{"field":"name","in":{"ref":"$input.x"}}`, FaultKindMismatch},
	} {
		in, n, err := parsed(tc.inputs, tc.doc)
		if err == nil {
			err = n.Check(decl(listEnv(nil)), in...)
		}
		if err == nil || !strings.Contains(strings.Join(codes(err), " "), tc.code) {
			t.Errorf("%s: %v (want %s)", name, err, tc.code)
		}
	}
}

// What bind builds for each form, and for the in that reads it.
func TestListsBound(t *testing.T) {
	t.Parallel()
	in, _, err := parsed(`[{"name":"up","value":`+pathUp+`},{"name":"groups","value":`+pathJoin+`},{"name":"names","value":`+valueName+
		`},{"name":"more","value":{"path":{"resource":"folder","edge":"parent_id","from":{"ref":"$input.up"}}}},{"name":"none","value":{"path":{"resource":"folder","edge":"parent_id","from":null}}},{"name":"dn","value":`+pathDown+`}]`, isNull)
	if err != nil {
		t.Fatal(err)
	}
	env := listEnv(in)
	w := walker{slots: env.Slots, at: at}
	w.define(in)
	if err := w.f.err(); err != nil {
		t.Fatal(err)
	}
	up, groups, names, more := w.bound["up"], w.bound["groups"], w.bound["names"], w.bound["more"]
	for _, o := range []operand{up, groups, names, more, w.bound["none"]} {
		if !o.list {
			t.Fatalf("not a list: %+v", o.e)
		}
	}
	if up.kind != "ref" || up.e.Op != model.ExprPath || up.e.Resource != "folder" || up.e.Key != "" || up.e.Field != "parent_id" || up.e.Args[0].Op != model.ExprOuter {
		t.Errorf("self edge: %+v", up.e)
	}
	if groups.e.Key != "child_id" || groups.e.Field != "parent_id" || groups.e.Args[0].Op != model.ExprLit || groups.e.Args[0].Value != noRecordID {
		t.Errorf("join: %+v from %+v", groups.e, groups.e.Args[0])
	}
	if names.kind != "string" || names.e.Op != model.ExprValues || names.e.Field != "name" || len(names.e.Conds) != 1 {
		t.Errorf("values: %+v", names.e)
	}
	if dn := w.bound["dn"].e; !dn.Down || up.e.Down || dn.Canon() == up.e.Canon() || dn.Field != "parent_id" || dn.Key != "" {
		t.Errorf("down: %+v, up %+v", dn, up.e)
	}
	if more.e.Args[0] != up.e {
		t.Errorf("a path from a list: %+v", more.e.Args[0])
	}
	if from := w.bound["none"].e.Args[0]; from.Op != model.ExprLit || from.Value != nil {
		t.Errorf("an empty from: %+v", from)
	}

	_, n, err := parsed(`[]`, `{"field":"folder_id","not_in":{"ref":"$input.up"}}`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := n.Bind(env)
	if err != nil {
		t.Fatal(err)
	}
	if want := model.CondExpr("folder_id", nil, model.NotIn, up.e); !reflect.DeepEqual(got, want) {
		t.Errorf("not_in: %+v", got)
	}
}

// A list read before it is declared cannot be computed: unknown, never the empty list.
func TestAListReadBeforeItsDeclarationIsUnknown(t *testing.T) {
	t.Parallel()
	in, _, err := parsed(`[{"name":"x","value":{"count":{"resource":"folder","where":{"field":"id","not_in":{"ref":"$input.up"}}}}},{"name":"up","value":`+pathUp+`}]`, isNull)
	if err != nil {
		t.Fatal(err)
	}
	w := walker{slots: listEnv(nil).Slots, at: at}
	w.define(in)
	if err := w.f.err(); err != nil {
		t.Fatal(err)
	}
	if got, want := w.bound["x"].e.Conds, []model.Cond{model.CondTri(model.TriUnknown)}; !reflect.DeepEqual(got, want) {
		t.Errorf("a later list: %+v", got)
	}
}

// A flow declares the slot "input": it holds values, and no list.
func TestAFlowInputIsNoList(t *testing.T) {
	t.Parallel()
	_, n, err := parsed(`[]`, `{"field":"$actor.id","in":{"ref":"$input.x"}}`)
	if err != nil {
		t.Fatal(err)
	}
	env := listEnv(nil)
	env.Slots[InputSlot] = Slot{Fields: []Field{{Name: "x", Kind: "string"}}, Rec: map[string]any{"x": "a"}}
	if _, err := n.Bind(env); err == nil || !strings.Contains(strings.Join(codes(err), " "), FaultNotScalar) {
		t.Errorf("a flow: %v", err)
	}
}
