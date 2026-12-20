// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// W5-C L4: a mark only rises. The Hook of user writes the mark of an action as the instant of the request, or one microsecond above the stored
// mark when that is not above it, so a mark equal to the instant (or ahead of it) still rises and a token made one second after the stored
// mark is under the new one. A mark far behind the instant takes the instant. A disable writes the mark end_sessions writes; outside the engine it
// is refused, since it reads the owner set (the last live owner) in the write's transaction, which a bare call has not.
func TestAMarkEqualToTheStoredOneStillRises(t *testing.T) {
	t.Parallel()
	hook := identity.User{}.Hook()
	if err := hook(context.Background(), z0.Request{Op: z0.OpPatch, Action: "disable", Old: map[string]any{"id": "x"}}, map[string]any{}); err == nil {
		t.Error("a disable outside the engine passed without reading the owners")
	}
	for _, action := range []string{"end_sessions", "factor_reset"} {
		mark := map[string]string{"end_sessions": "sessions_valid_after", "disable": "sessions_valid_after", "factor_reset": "factors_reset_at"}[action]
		for _, tc := range []struct {
			name  string
			old   time.Time
			ahead bool
		}{
			{"a mark an hour ahead", time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond), true},
			{"a mark an hour behind", time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond), false},
		} {
			rec := map[string]any{}
			req := z0.Request{Op: z0.OpPatch, Action: action, Old: map[string]any{mark: tc.old, "disabled_at": nil}}
			if err := hook(context.Background(), req, rec); err != nil {
				t.Fatalf("%s, %s: %v", action, tc.name, err)
			}
			got, err := time.Parse(time.RFC3339Nano, rec[mark].(string))
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.ahead && !got.Equal(tc.old.Add(time.Microsecond)):
				t.Errorf("%s, %s: the mark is %s, want one microsecond above %s", action, tc.name, got, tc.old)
			case !tc.ahead && !got.After(tc.old.Add(time.Minute)):
				t.Errorf("%s, %s: the mark is %s, want the instant of the request", action, tc.name, got)
			}
		}
	}
}
