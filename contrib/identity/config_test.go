// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"
	"time"
)

// With no option the lifetimes and the prefix are the ones the documents give.
func TestTheDefaultsOfTheOptions(t *testing.T) {
	t.Parallel()
	o, err := newOptions(nil)
	if err != nil {
		t.Fatal(err)
	}
	const oneDay = 24 * time.Hour
	for name, d := range map[string][2]time.Duration{
		"an access token": {o.access, time.Hour}, "a refresh token unused": {o.idle, 30 * oneDay}, "a login": {o.absolute, 90 * oneDay}, "the reuse grace": {o.grace, 10 * time.Second},
		"a key": {o.maxKey, 90 * oneDay}, "the age of the JWKS": {o.jwksAge, 10 * time.Minute}, "a retired key": {o.retiredWindow, oneDay},
	} {
		if d[0] != d[1] {
			t.Errorf("%s: %v, want %v", name, d[0], d[1])
		}
	}
	if o.prefix != "/app" || o.appName != "" {
		t.Errorf("the pages of the application: %q %q", o.prefix, o.appName)
	}
	if _, err := newOptions([]Option{WithPagesPrefix("/app/")}); err == nil {
		t.Error("a prefix core refuses is accepted")
	}
}
