// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// handleFixture is one resource "a" with a required field, so that a body of {} is invalid; no write below reaches the database (every
// refusal comes before the operation), so the Handles have no transaction.
func handleFixture() map[string]model.Resource {
	a := model.Resource{Name: "a", Plural: "as", Fields: []model.Field{{Name: "n", Type: model.String}}}
	return map[string]model.Resource{"a": a}
}

// A Do's Handle answers its refusals as errors of the call (plain text, no fault kept), and a Hook's Handle as a fault of its Writer that
// every later write answers: one dispatcher, two modes.
func TestTheHandleRefusesAsADoAndAsAHook(t *testing.T) {
	t.Parallel()
	do := func() *Handle { return NewHandle(t.Context(), nil, handleFixture(), model.Stamp{}) }
	hook := func(depth int) *Handle {
		q := &queue{chain: &chain{seen: map[[2]string]bool{}}, depth: depth}
		return newHookHandle(t.Context(), q, handleFixture())
	}
	id := model.NewID()
	seen := func(h *Handle) *Handle { h.chain.seen[[2]string{"a", model.CanonicalID(id)}] = true; return h }
	many := func(h *Handle) *Handle { h.chain.total = maxInner; return h }
	for _, c := range []struct {
		name     string
		h        *Handle
		write    func(h *Handle) error
		do, hook string // the text of the error (a Hook's is the fault's)
	}{
		{"unknown", do(), func(h *Handle) error { _, err := h.Delete("zz", "1"); return err }, "z0.Do: the app has no resource", ""},
		{"unknown hook", hook(0), func(h *Handle) error { _, err := h.Delete("zz", "1"); return err }, "", "the hook wrote to a resource the app does not have"},
		{"twice", seen(do()), func(h *Handle) error { _, err := h.Delete("a", id); return err }, "is written twice in one Do", ""},
		{"twice hook", seen(hook(0)), func(h *Handle) error { _, err := h.Delete("a", id); return err }, "", "the hook wrote a record this write already wrote"},
		{"many", many(do()), func(h *Handle) error { _, err := h.Delete("a", id); return err }, "more than 1000 writes", ""},
		{"many hook", many(hook(0)), func(h *Handle) error { _, err := h.Delete("a", id); return err }, "", "asked for too many writes"},
		{"deep hook", hook(maxDepth), func(h *Handle) error { _, err := h.Delete("a", id); return err }, "", "nested too deep"},
		{"invalid", do(), func(h *Handle) error { _, err := h.Create("a", map[string]any{}); return err }, "", ""},
		{"invalid hook", hook(0), func(h *Handle) error { _, err := h.Create("a", map[string]any{}); return err }, "", "the hook wrote an invalid a"},
	} {
		err := c.write(c.h)
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		if c.hook == "" { // a Do: the plain error of the call, no fault kept
			if _, isFault := err.(*HookRefusal); isFault || c.h.fault != nil || !strings.Contains(err.Error(), c.do) {
				t.Errorf("%s: %v (fault %v), want the plain error of a Do with %q", c.name, err, c.h.fault, c.do)
			}
			continue
		}
		hr, isFault := c.h.fault.(*HookRefusal) // a Hook: the fault of the Writer, which every later write answers
		if !isFault || !hr.fault || !strings.Contains(hr.Msg, c.hook) {
			t.Errorf("%s: fault %v, want one with %q", c.name, c.h.fault, c.hook)
			continue
		}
		if _, again := c.h.Delete("a", model.NewID()); again != c.h.fault {
			t.Errorf("%s: the next write answered %v, want the same fault", c.name, again)
		}
	}
}

// A Hook's Handle that is closed answers ErrNoWriter whatever the write, a fault before it or not.
func TestAClosedHookHandleAnswersErrNoWriter(t *testing.T) {
	t.Parallel()
	h := newHookHandle(t.Context(), &queue{chain: &chain{seen: map[[2]string]bool{}}}, handleFixture())
	_, _ = h.Delete("zz", "1") // a fault
	h.close()
	if _, err := h.Delete("a", model.NewID()); !errors.Is(err, model.ErrNoWriter) {
		t.Errorf("a write after close answered %v, want ErrNoWriter", err)
	}
}
