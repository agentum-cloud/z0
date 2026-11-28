// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import "testing"

func TestKeyValueDSNPasswordIsRedacted(t *testing.T) {
	got := keyPassword.ReplaceAllString("host=h user=z0 password='a b' dbname=d", "${1}xxxxx")
	if got != "host=h user=z0 password=xxxxx dbname=d" {
		t.Fatal(got)
	}
}
