// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package version

import (
	"runtime/debug"
	"testing"
)

func TestVersionComesFromTheMainModule(t *testing.T) {
	t.Parallel()
	main := func(v string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Path: "example.com/shop", Version: v}}
	}
	for name, c := range map[string]struct {
		bi   *debug.BuildInfo
		ok   bool
		want string
	}{
		"a tag":        {main("v1.2.3"), true, "v1.2.3"},
		"a pseudo":     {main("v0.0.0-20261127080000-abcdef123456+dirty"), true, "v0.0.0-20261127080000-abcdef123456+dirty"},
		"devel":        {main("(devel)"), true, "0.0.0-dev"},
		"empty":        {main(""), true, "0.0.0-dev"},
		"no build":     {nil, false, "0.0.0-dev"},
		"not ok":       {main("v1.2.3"), false, "0.0.0-dev"},
		"nil but ok":   {nil, true, "0.0.0-dev"},
		"no main info": {&debug.BuildInfo{}, true, "0.0.0-dev"},
	} {
		if got := Of(c.bi, c.ok); got != c.want {
			t.Errorf("%s: Of = %q, want %q", name, got, c.want)
		}
	}
}
