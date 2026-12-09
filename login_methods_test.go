// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"slices"
	"strings"
	"testing"

	dec "github.com/agentum-cloud/z0/internal/decision"
)

// WithLoginMethods gives the judge the methods a $request.amr cell may name: the union over the modules that declare, and a name that is not one
// word of at most 255 bytes is a setup error, as for a scope of WithDecisionTables.
func TestWithLoginMethods(t *testing.T) {
	t.Parallel()
	var c config
	WithLoginMethods("pwd", "otp")(&c)
	WithLoginMethods("mfa")(&c)
	if c.decisionsErr != nil {
		t.Fatal(c.decisionsErr)
	}
	got := dec.New(nil, dec.Core{}, c.decisions).App().LoginMethods
	if slices.Sort(got); !slices.Equal(got, []string{"mfa", "otp", "pwd"}) {
		t.Errorf("the judge's methods: %v", got)
	}
	for name, bad := range map[string]string{"empty": "", "two words": "mfa otp", "a tab": "mfa\t", "long": strings.Repeat("a", 256)} {
		var c config
		WithLoginMethods(bad)(&c)
		if err := c.check(nil); err == nil || !strings.Contains(err.Error(), "WithLoginMethods") {
			t.Errorf("%s: %v", name, err)
		}
		if len(c.decisions.LoginMethods) != 0 {
			t.Errorf("%s: kept %v", name, c.decisions.LoginMethods)
		}
	}
}
