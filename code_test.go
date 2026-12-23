// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Code reads the code of a refusal of a Tx's write: unknown_reference for an edge that names a record that is not there, "" for the usual invalid
// body (it has no code of its own), and "" for any other error, nil included.
func TestCodeIsTheCodeOfAnInvalidBody(t *testing.T) {
	t.Parallel()
	ctx := referencedApp(t, []Interface{NamedNode{}})
	write := func(rec map[string]any) error {
		return Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Create("named_node", rec); return err })
	}
	err := write(map[string]any{"parent_id": model.NewID()})
	if !errors.Is(err, ErrInvalid) || Code(err) != "unknown_reference" {
		t.Errorf("a reference to no record: %v, code %q, want ErrInvalid and unknown_reference", err, Code(err))
	}
	err = write(map[string]any{"nope": 1})
	if !errors.Is(err, ErrInvalid) || Code(err) != "" {
		t.Errorf("an unknown member: %v, code %q, want ErrInvalid and no code", err, Code(err))
	}
	if c := Code(ErrNotFound); c != "" {
		t.Errorf("Code(ErrNotFound) = %q, want empty", c)
	}
	if c := Code(nil); c != "" {
		t.Errorf("Code(nil) = %q, want empty", c)
	}
}
