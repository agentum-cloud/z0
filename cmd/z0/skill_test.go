// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/skills"
)

// anOldSkill is what z0 of another version has written.
const anOldSkill = "Of another version.\n`go generate ./...` writes this file again where the z0 in `go.mod` brings one.\n"

// held is everything under dir: the text of each file, where each link leads, and each directory. No link is followed.
func held(t *testing.T, dir string) map[string]string {
	t.Helper()
	all := map[string]string{}
	for _, name := range inside(t, dir) {
		file := filepath.Join(dir, name)
		info, err := os.Lstat(file)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case info.IsDir():
			all[name] = "a directory"
		case info.Mode().Perm() == 0:
			all[name] = "may not be read"
		case info.Mode().IsRegular():
			all[name] = text(t, dir, name)
		default:
			if all[name], err = os.Readlink(file); err != nil {
				t.Fatal(err)
			}
		}
	}
	return all
}

// TestTheSkillFollowsTheModule: init writes the skill of skills/ into an application, twice. When the application has that of another version, go generate, which
// runs the z0 of go.mod, writes its own, says so, and changes no other file, in the application or above it; -check does not touch it. Once more it does and
// says nothing, and a skill that was deleted stays away, one of the two or both.
func TestTheSkillFollowsTheModule(t *testing.T) {
	t.Parallel()
	m, want := madeShop(t), text(t, "../..", "skills/z0-business-app/SKILL.md")
	for _, file := range skillPaths {
		if text(t, m.dir, file) != want {
			t.Errorf("%s is not the skill of this release", file)
		}
	}
	above := filepath.Dir(m.dir)
	other := func(dirs ...string) {
		t.Helper()
		for _, dir := range dirs {
			for _, file := range skillPaths {
				put(t, filepath.Join(dir, file), anOldSkill)
			}
		}
	}
	other(m.dir, above) // (as in a larger repository)
	put(t, filepath.Join(above, "go.mod"), "module example.com/above\n\ngo 1.27\n")
	put(t, filepath.Join(m.dir, ".claude", "settings.json"), "mine")
	put(t, filepath.Join(m.dir, ".claude", "skills", "mine", "SKILL.md"), "mine")
	put(t, filepath.Join(m.dir, ".agents", "skills", "z0-business-app", "notes.md"), "mine")

	now := held(t, above)
	generate := func(when string, says int, args ...string) {
		t.Helper()
		out := m.goRun(t, args...)
		if n := strings.Count(out, "SKILL.md: written for this z0\n"); n != says || strings.Count(out, "SKILL.md") != n {
			t.Errorf("%s: %d files are said to be written, want %d:\n%s", when, n, says, out)
		}
		after := held(t, above)
		for name := range after {
			if after[name] != now[name] {
				t.Errorf("%s: %s is\n%.200s\nwant\n%.200s", when, name, after[name], now[name])
			}
		}
		if len(after) != len(now) {
			t.Errorf("%s: %d files, want %d", when, len(after), len(now))
		}
	}
	generate("-check", 0, "tool", "z0", "generate", "-check", "./z0/schema")
	for _, file := range skillPaths {
		now["shop/"+file] = want
	}
	generate("another version", 2, "generate", "./...")
	generate("once more", 0, "generate", "./...")

	other(m.dir)
	if err := os.Remove(filepath.Join(m.dir, skillPaths[0])); err != nil {
		t.Fatal(err)
	}
	delete(now, "shop/"+skillPaths[0])
	generate("one is deleted", 1, "generate", "./...")
	if err := os.RemoveAll(filepath.Join(m.dir, ".claude")); err != nil {
		t.Fatal(err)
	}
	now = held(t, above)
	generate("both are deleted", 0, "generate", "./...")
}

// TestGenerateLeavesWhatIsNotItsSkill: a skill of another version that is no file of the application is not written: one that a link leads to, in the application or out of it, the skill
// of an application whose go.mod has another z0 than the program, and one in a tree that may not be written. Nor is a skill of the owner's own, which has not the
// line of z0. Each is said. What needs no change needs no word, with the ends of lines of Windows too. Every skill that z0 brings has the line.
func TestGenerateLeavesWhatIsNotItsSkill(t *testing.T) {
	t.Parallel()
	const old = anOldSkill
	if !bytes.Contains(skills.BusinessApp, itsOwn) {
		t.Errorf("the skill has not the line %q, by which the next version knows it", itsOwn)
	}
	link := func(to, at string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, at); err != nil {
			t.Fatal(err)
		}
	}
	mode := func(name string, m os.FileMode) {
		t.Helper()
		if err := os.Chmod(name, m); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		make  func(app, out string)
		mod   string // the line of go.mod, "" for the version of the program
		says  string // on stderr, "" for nothing
		wrote []string
	}{
		"a file": {func(app, _ string) { put(t, filepath.Join(app, skillPaths[1]), old) }, "", "", skillPaths[1:]},
		"a copy of the module cache": {func(app, _ string) {
			put(t, filepath.Join(app, skillPaths[0]), old)
			mode(filepath.Join(app, skillPaths[0]), 0o444)
		}, "require (\n\t" + repo + " v1.2.3 // ours\n)", "", skillPaths[:1]},
		"a link to the other of the two": {func(app, _ string) {
			put(t, filepath.Join(app, skillPaths[0]), old)
			link("../../.agents/skills/z0-business-app", filepath.Join(app, filepath.Dir(skillPaths[1])))
		}, "", "", skillPaths[:1]},
		"a file out of the application": {func(app, out string) {
			put(t, filepath.Join(out, "SKILL.md"), old)
			link(filepath.Join(out, "SKILL.md"), filepath.Join(app, skillPaths[0]))
		}, "", skillPaths[0] + ": left as it is: something else", nil},
		"a directory out of the application": {func(app, out string) {
			put(t, filepath.Join(out, "skills", "z0-business-app", "SKILL.md"), old)
			link(out, filepath.Join(app, ".claude"))
		}, "", "escapes", nil},
		"no skill in a directory out of the application": {func(app, out string) { link(out, filepath.Join(app, ".claude")) }, "", "", nil},
		"this skill out of the application": {func(app, out string) {
			put(t, filepath.Join(out, "SKILL.md"), string(skills.BusinessApp))
			link(out, filepath.Join(app, filepath.Dir(skillPaths[1])))
		}, "", "", nil},
		"a file of the owner's": {func(app, _ string) {
			put(t, filepath.Join(app, "AGENTS.md"), "mine")
			link("../../../AGENTS.md", filepath.Join(app, skillPaths[0]))
		}, "", "something else", nil},
		"a skill of the owner's own": {func(app, _ string) {
			put(t, filepath.Join(app, skillPaths[0]), "---\nname: z0-business-app\n---\n\nhow we work here")
			put(t, filepath.Join(app, skillPaths[1]), old)
		}, "", skillPaths[0] + ": left as it is: it is not the skill that z0 writes", skillPaths[1:]},
		"what the owner has beside it": {func(app, _ string) {
			put(t, filepath.Join(app, skillPaths[0]), old)
			put(t, filepath.Join(app, skillPaths[0]+".next"), "mine")
			put(t, filepath.Join(app, skillPaths[1]), old)
			put(t, filepath.Join(app, "AGENTS.md"), "mine")
			link("../../../AGENTS.md", filepath.Join(app, skillPaths[1]+".next"))
		}, "", "", skillPaths},
		"checked out by git on Windows": {func(app, _ string) {
			put(t, filepath.Join(app, skillPaths[0]), strings.ReplaceAll(string(skills.BusinessApp), "\n", "\r\n"))
			put(t, filepath.Join(app, skillPaths[1]), strings.ReplaceAll(old, "\n", "\r\n"))
		}, "", "", skillPaths[1:]},
		"a file that may not be read": {func(app, _ string) {
			put(t, filepath.Join(app, skillPaths[0]), old)
			mode(filepath.Join(app, skillPaths[0]), 0)
		}, "", "permission denied", nil},
		"a link to nothing":  {func(app, _ string) { link("none", filepath.Join(app, skillPaths[0])) }, "", "", nil},
		"a directory":        {func(app, _ string) { put(t, filepath.Join(app, skillPaths[0], "x"), old) }, "", "something else", nil},
		"another z0":         {func(app, _ string) { put(t, filepath.Join(app, skillPaths[0]), old) }, "require " + repo + " v1.2.30", "go.mod has another", nil},
		"a module of z0":     {func(app, _ string) { put(t, filepath.Join(app, skillPaths[0]), old) }, "require " + repo + "/contrib/ui v1.2.3", "go.mod has another", nil},
		"the skill, another": {func(app, _ string) { put(t, filepath.Join(app, skillPaths[0]), string(skills.BusinessApp)) }, "require " + repo + " v1.2.30", "", nil},
		"a tree that may not be written": {func(app, _ string) {
			put(t, filepath.Join(app, skillPaths[0]), old)
			dir := filepath.Join(app, filepath.Dir(skillPaths[0]))
			mode(dir, 0o500)
		}, "", "permission denied", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.Contains(name, "that may not be") && os.Geteuid() == 0 {
				t.Skip("root may")
			}
			top := t.TempDir()
			app, out := filepath.Join(top, "app"), filepath.Join(top, "out")
			if err := os.Mkdir(out, 0o755); err != nil {
				t.Fatal(err)
			}
			line := c.mod
			if line == "" {
				line = "require " + repo + " v1.2.3"
			}
			put(t, filepath.Join(app, "go.mod"), "module example.com/shop\n\ngo 1.27\n\n"+line+"\n")
			put(t, filepath.Join(app, "z0", "schema", "a.go"), "package schema\n")
			c.make(app, out)
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(app, filepath.Dir(skillPaths[0])), 0o700) }) // for TempDir to take away
			want := held(t, top)
			for _, file := range c.wrote {
				want["app/"+file] = string(skills.BusinessApp)
			}
			var stdout, stderr bytes.Buffer
			keepSkill(filepath.Join(app, "z0")+"/...", "v1.2.3", &stdout, &stderr)
			if got := held(t, top); !maps.Equal(got, want) {
				t.Errorf("it holds\n%q\nwant\n%q", got, want)
			}
			if n := strings.Count(stdout.String(), "written for this z0\n"); n != len(c.wrote) || c.says == "" && stderr.Len() != 0 || !strings.Contains(stderr.String(), c.says) {
				t.Errorf("it says %q and %q, want %d written and %q", stdout.String(), stderr.String(), len(c.wrote), c.says)
			}
		})
	}
}

// TestInitWritesThroughNoLinkThatLeadsAway: a .claude that is a link out of the directory, or to nothing, is refused before anything is written.
func TestInitWritesThroughNoLinkThatLeadsAway(t *testing.T) {
	t.Parallel()
	for _, to := range []string{"../out", "none"} {
		top := t.TempDir()
		put(t, filepath.Join(top, "out", "settings.json"), "mine")
		if err := os.Mkdir(filepath.Join(top, "shop"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, filepath.Join(top, "shop", ".claude")); err != nil {
			t.Fatal(err)
		}
		before := held(t, top)
		out, code := said(initIn(t, filepath.Join(top, "shop"), []string{"GOPROXY=off"}))
		if code != 2 || !strings.Contains(out, "cannot be used") || !maps.Equal(held(t, top), before) {
			t.Errorf(".claude leads to %s: exit %d, left %q\n%s", to, code, held(t, top), out)
		}
	}
}

// TestInitLeavesTheSkillThatIsThere: who has the skill already, as `npx skills add` lays it, a file and a link to its directory, or a text of their own, gets an application
// around it, and the other of the two paths; an init that fails leaves what was there and nothing else.
func TestInitLeavesTheSkillThatIsThere(t *testing.T) {
	t.Parallel()
	for _, linked := range []bool{true, false} {
		dir := filepath.Join(t.TempDir(), "shop")
		put(t, filepath.Join(dir, skillPaths[0]), anOldSkill)
		if linked {
			if err := os.MkdirAll(filepath.Join(dir, ".claude", "skills"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../../.agents/skills/z0-business-app", filepath.Join(dir, filepath.Dir(skillPaths[1]))); err != nil {
				t.Fatal(err)
			}
		}
		before := held(t, dir)
		if out, code := said(initIn(t, dir, []string{"GOPROXY=off", "GOFLAGS=-modcacherw", "GOMODCACHE=" + t.TempDir()})); code != 1 || !maps.Equal(held(t, dir), before) {
			t.Errorf("linked %t, with no network: exit %d, left %q\n%s", linked, code, held(t, dir), out)
		}
		if err := writeSkill(dir); err != nil {
			t.Fatal(err)
		}
		if !linked {
			before[".claude"], before[".claude/skills"], before[".claude/skills/z0-business-app"] = "a directory", "a directory", "a directory"
			before[skillPaths[1]] = string(skills.BusinessApp)
		}
		if after := held(t, dir); !maps.Equal(after, before) {
			t.Errorf("linked %t: it holds\n%q\nwant\n%q", linked, after, before)
		}
	}
}
