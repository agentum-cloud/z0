// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0"
)

// A mint outside a Hook has no transaction to read the database's clock in: it is refused and stamps no end, never one from the zero time.
func TestAMintOutsideAHookIsRefused(t *testing.T) {
	t.Parallel()
	rec := map[string]any{}
	if err := (APIKey{}).mint(context.Background(), z0.Principal{Actor: "u"}, rec, string(z0.KindAgent)); err == nil || rec["expires_at"] != nil {
		t.Errorf("a mint outside a Hook: %v, expires_at %v; want an error and no end", err, rec["expires_at"])
	}
}
