// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// W6-AF3 (PRIVACY-2), docs/identity.md "Retention of identity data": the copies of an address outside the user's edges leave by a window of their
// own. Core takes z0.data.keep_for on mail and invitation (no record names either), and refuses it on otp (Private: the prune and a parent's
// cascade delete a code).
func TestTheAddressCopiesTakeAKeepForWindow(t *testing.T) {
	t.Parallel()
	r := newMailRig(t, func(context.Context, mail.Message) error { return nil })
	ctx := r.app.Context(context.Background())
	for key, taken := range map[string]bool{"z0.data.keep_for@mail": true, "z0.data.keep_for@invitation": true, "z0.data.keep_for@otp": false} {
		if err := z0.CheckSetting(ctx, key, json.RawMessage(`86400000`)); (err == nil) != taken {
			t.Errorf("%s: %v, want taken %t", key, err, taken)
		}
	}
}
