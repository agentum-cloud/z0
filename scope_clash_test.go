// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"
)

// Binder has a File field, an action and a declared scope that a test sets, to make two operations name one scope.
type Binder struct{ Schema }

func (Binder) Fields() []Field {
	return []Field{File("receipt").Optional().MaxSize(10).Accept("image/png")}
}

var (
	binderActions []Action
	binderScopes  []string
)

func (Binder) Actions() []Action { return binderActions }
func (Binder) Scopes() []string  { return binderScopes }

// TestTwoOperationsNeverShareAScope: the start refuses a resource in which two operations (or an operation and a name Scopes() declares) need
// one scope name, whatever made the name: `open_receipt` is the scope of the open of the File field "receipt", so an action of that name would
// let the holder of one run the other (Scopes.one_op_one_scope).
//
//testhygiene:serial writes binderActions, package state other tests share; writes binderScopes, package state other tests share
func TestTwoOperationsNeverShareAScope(t *testing.T) {
	for name, c := range map[string]struct {
		acts   []Action
		scopes []string
	}{
		"an action named like the open of a file":     {acts: []Action{Act("open_receipt")}},
		"an action named like the upload of a file":   {acts: []Action{Act("upload_receipt")}},
		"an action named like the download of a file": {acts: []Action{Act("download_receipt")}},
		"a declared name that an operation needs":     {scopes: []string{"binders:list"}},
		"a declared name twice":                       {scopes: []string{"binders:audit", "binders:audit"}},
	} {
		binderActions, binderScopes = c.acts, c.scopes
		for what, run := range map[string]func() error{
			"Scopes":     func() error { _, err := Scopes([]Interface{Binder{}}); return err },
			"Operations": func() error { _, err := Operations([]Interface{Binder{}}); return err },
		} {
			if err := run(); err == nil || !strings.Contains(err.Error(), "one operation, one scope") {
				t.Errorf("%s, %s: %v", name, what, err)
			}
		}
	}
	binderActions, binderScopes = []Action{Act("scan_receipt")}, []string{"binders:audit"}
	if _, err := Scopes([]Interface{Binder{}}); err != nil {
		t.Errorf("distinct names: %v", err)
	}
	if _, err := Operations([]Interface{Binder{}}); err != nil {
		t.Errorf("distinct names: %v", err)
	}
}
