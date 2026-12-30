// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// openRequests is a transaction whose every list is the rows given; any other call panics (the embedded Tx is nil).
type openRequests struct {
	model.Tx
	rows []model.Record
}

func (o openRequests) List(string, model.Query) ([]model.Record, error) { return o.rows, nil }

// A write of the declaration that is refused fails the declaration, naming what it was: the cancel of an open approval request on a
// hand-over (ApprovalRequest.declare_voids_requests: a request left open would still count the votes of the owners that are gone), and the
// save of a seed flow at the first install. The writes here are refused because the app has no such resource; no transaction is reached.
func TestARefusedWriteOfTheDeclarationFailsIt(t *testing.T) {
	t.Parallel()
	ctx, none := context.Background(), map[string]model.Resource{}
	tx := openRequests{rows: []model.Record{{"id": "0f8fad5b-d9cb-469f-a165-70867728950e", "created_at": "2026-12-20T00:00:00Z"}}}
	if err := cancelRequests(ctx, tx, none, model.Stamp{}); err == nil || !strings.Contains(err.Error(), "cancel of an approval request") {
		t.Errorf("a refused cancel: %v, want the declaration's error", err)
	}
	j := New(nil, nil, Options{Seed: []SeedDoc{{JSON: []byte(`[{"name":"f","definition":{"steps":[]}}]`)}}})
	if err := j.putFlows(ctx, nil, none, map[string]string{"f": "0f8fad5b-d9cb-469f-a165-70867728950e"}, nil, model.Stamp{}); err == nil || !strings.Contains(err.Error(), "the seed flow f") {
		t.Errorf("a refused seed flow: %v, want the declaration's error naming it", err)
	}
}

// A table that is refused is the program's fault, and says that nothing was written; an error of the database is neither.
func TestOnlyARefusedTableIsTheProgramsFault(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"a hook's no":    {fmt.Errorf("x: %w", &engine.HookRefusal{Msg: "no"}), true},
		"a bad record":   {&engine.Invalid{Msg: "no"}, true},
		"the database's": {errors.New("the connection is gone"), false},
	} {
		err := tableFault("the seed table of r", c.err)
		if _, is := errors.AsType[*SeedRefusal](err); is != c.want || !errors.Is(err, c.err) && errors.Unwrap(c.err) == nil || strings.Contains(err.Error(), refusedWhole) != c.want {
			t.Errorf("%s: %v, a refusal %t, want %t", name, err, is, c.want)
		}
	}
}

func TestARefusedSeedNamesEachFieldAtStart(t *testing.T) {
	t.Parallel()
	refusal := &engine.HookRefusal{Msg: "two fields are refused", Errs: []model.FieldError{
		{Field: "/table/inputs", Detail: "a Private resource reads no input"},
		{Field: "/table/rows/0/when", Detail: "no record here"},
	}}
	err := tableFault("the seed table of r", refusal)
	if !errors.Is(err, refusal) || !strings.Contains(err.Error(), "/table/inputs: a Private resource reads no input") ||
		!strings.Contains(err.Error(), "/table/rows/0/when: no record here") {
		t.Fatalf("lost the refusal or its reasons: %v", err)
	}
}
