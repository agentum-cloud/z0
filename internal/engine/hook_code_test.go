// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// A Hook is the code of its resource's owner: the mark of its context is the owner's (core's for a core resource, the plugin's for a plugin's,
// none for the app's), set again whatever mark the context of the write it is called for carried (a Do of another owner's code).
// Law: Sealed.hook_opens_own
func TestAHooksCodeMarkIsItsResourcesOwnerWhateverContextWroteTheRecord(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		owners []string
		want   string
	}{
		"the app's resource":   {nil, ""},
		"a plugin's resource":  {[]string{"keeper"}, "keeper"},
		"a core resource":      {[]string{model.CoreOwner}, model.CoreOwner},
		"a resource, no owner": {[]string{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			thing := model.Resource{Name: "thing", Plural: "things", Owners: c.owners, Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
			thing.Hook = func(ctx context.Context, _ model.Request, _ map[string]any) error {
				got = append(got, model.CodeFrom(ctx))
				return nil
			}
			rs := model.Link([]model.Resource{thing})
			for _, from := range []string{"", "other", model.NoOwner, model.CoreOwner} { // the write's context carries another owner's code
				got = nil
				ctx := model.WithCode(t.Context(), from)
				err := testdb.NewStore(t, rs...).Do(ctx, func(tx model.Tx) error {
					_, err := engine.OpCreate(ctx, tx, rs[0], model.Record{}, model.Stamp{})
					return err
				})
				if err != nil || len(got) != 1 || got[0] != c.want {
					t.Errorf("a write from the code %q: the Hook ran under %q (%v), want %q", from, got, err, c.want)
				}
			}
		})
	}
}
