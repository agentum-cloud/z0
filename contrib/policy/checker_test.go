// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"runtime/debug"
	"testing"
)

// The checker of a build tells two builds with another check apart, and is empty when the build cannot say.
func TestCheckerOfABuild(t *testing.T) {
	z0 := func(v, sum string) *debug.Module {
		return &debug.Module{Path: "github.com/agentum-cloud/z0", Version: v, Sum: sum}
	}
	pol := func(v, sum string) *debug.Module {
		return &debug.Module{Path: "github.com/agentum-cloud/z0/contrib/policy", Version: v, Sum: sum}
	}
	app := debug.Module{Path: "example.test/app", Version: "(devel)"}
	build := func(main debug.Module, deps []*debug.Module, settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{Main: main, Deps: deps, Settings: settings}
	}
	rev := func(r string) debug.BuildSetting { return debug.BuildSetting{Key: "vcs.revision", Value: r} }
	dirty := debug.BuildSetting{Key: "vcs.modified", Value: "true"}

	a := checkerOf(build(app, []*debug.Module{z0("v0.5.0", "h1:aaa"), pol("v0.5.0", "h1:bbb")}, rev("r1")))
	if a == "" {
		t.Fatal("a versioned dependency with a sum says what it is")
	}
	if b := checkerOf(build(app, []*debug.Module{z0("v0.5.1", "h1:ccc"), pol("v0.5.0", "h1:bbb")}, rev("r1"))); b == "" || b == a {
		t.Fatalf("another release of z0 is another checker: %q %q", a, b)
	}
	if b := checkerOf(build(app, []*debug.Module{z0("v0.5.0", "h1:aaa"), pol("v0.5.0", "h1:bbb")}, rev("r2"))); b == a {
		t.Fatal("another revision of the tree is another checker")
	}
	// the toolchain and the modules the check compares through are part of it: the standard library and golang.org/x/text decide verdicts too
	text := func(v, sum string) *debug.Module {
		return &debug.Module{Path: "golang.org/x/text", Version: v, Sum: sum}
	}
	deps := []*debug.Module{z0("v0.5.0", "h1:aaa"), pol("v0.5.0", "h1:bbb"), text("v0.20.0", "h1:ttt")}
	withGo := func(goVersion string, deps []*debug.Module) string {
		bi := build(app, deps, rev("r1"))
		bi.GoVersion = goVersion
		return checkerOf(bi)
	}
	base := withGo("go1.25.0", deps)
	if base == "" || base == a {
		t.Fatalf("x/text is part of the checker: %q %q", base, a)
	}
	if got := withGo("go1.26.1", deps); got == "" || got == base {
		t.Errorf("another Go toolchain is another checker: %q %q", base, got)
	}
	if got := withGo("go1.25.0", []*debug.Module{z0("v0.5.0", "h1:aaa"), pol("v0.5.0", "h1:bbb"), text("v0.30.0", "h1:uuu")}); got == "" || got == base {
		t.Errorf("another golang.org/x/text is another checker: %q %q", base, got)
	}
	if got := withGo("go1.25.0", []*debug.Module{z0("v0.5.0", "h1:aaa"), pol("v0.5.0", "h1:bbb"), {Path: "golang.org/x/text", Version: "v0.20.0"}}); got != "" {
		t.Errorf("x/text with no sum says nothing of its code: %q", got)
	}
	for name, bi := range map[string]*debug.BuildInfo{
		"a directory replace":                 build(app, []*debug.Module{{Path: "github.com/agentum-cloud/z0", Version: "v0.0.0", Replace: &debug.Module{Path: "../z0"}}, pol("v0.5.0", "h1:bbb")}, rev("r1")),
		"a modified tree":                     build(app, []*debug.Module{z0("v0.5.0", "h1:aaa")}, rev("r1"), dirty),
		"a development main with no revision": build(debug.Module{Path: "github.com/agentum-cloud/z0/contrib/policy", Version: "(devel)"}, nil),
		"no module of z0 at all":              build(app, nil, rev("r1")),
	} {
		if got := checkerOf(bi); got != "" {
			t.Errorf("%s: the build cannot say what it is, got %q", name, got)
		}
	}
	main := debug.Module{Path: "github.com/agentum-cloud/z0/contrib/policy", Version: "(devel)"}
	if got := checkerOf(build(main, nil, rev("r1"))); got == "" || got == checkerOf(build(main, nil, rev("r2"))) {
		t.Fatalf("a development main with a revision is told by its revision: %q", got)
	}
}
