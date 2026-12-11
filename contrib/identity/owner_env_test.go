// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// bareNew is the start of an app that has no owner (identity.NewOwned takes the lock every start of an app takes).
func bareNew(rs []z0.Interface, opts ...z0.Option) (*z0.App, error) {
	return identity.NewOwned("", rs, opts...)
}
