// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"
)

// TestPendingTTL: 24 hours at least, and for a field the time MaxSize takes at the floor rate plus an hour when that is longer.
func TestPendingTTL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		maxSize int64
		want    time.Duration
	}{{1 << 10, 24 * time.Hour}, {MaxFileSize, 24 * time.Hour}, {4 << 30, 73 * time.Hour}} {
		if got := PendingTTL(tc.maxSize); got < tc.want {
			t.Errorf("PendingTTL(%d) = %v, under %v", tc.maxSize, got, tc.want)
		}
	}
	if got := PendingTTL(MaxFileSize); got < time.Duration(MaxFileSize/UploadFloorRate)*time.Second+time.Hour {
		t.Errorf("a 1 GiB upload at the floor rate is doomed before it ends: %v", got)
	}
}
