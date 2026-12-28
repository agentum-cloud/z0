// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"go/format"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
	"github.com/agentum-cloud/z0/skills"
)

// TestMain is `z0 init` itself when Z0_TEST_INIT names a checkout of z0: a process of its own, in the directory and with the environment that a test
// gives it, which takes z0 from the checkout and not from a release.
func TestMain(m *testing.M) {
	if root := os.Getenv("Z0_TEST_INIT"); root != "" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		code := runInit(ctx, os.Args[1:], os.Stdout, os.Stderr, func() ([][]string, error) {
			edit := []string{"mod", "edit", "-tool=" + tool, "-replace=" + repo + "=" + root, "-require=" + repo + "@v0.0.0"}
			for _, m := range modules {
				edit = append(edit, "-replace="+m+"="+filepath.Join(root, strings.TrimPrefix(m, repo)), "-require="+m+"@v0.0.0")
			}
			return [][]string{edit}, nil
		})
		stop()
		os.Exit(code)
	}
	code := pgtest.Run(m)
	if shop.dir != "" {
		_ = os.RemoveAll(shop.dir)
	}
	os.Exit(code)
}

// initIn is `z0 init args...` called in dir, with these variables beside those of the test.
func initIn(t testing.TB, dir string, env []string, args ...string) *exec.Cmd {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(os.Args[0], args...)
	c.Dir, c.Env = dir, append(append(os.Environ(), "GOFLAGS=", "Z0_TEST_INIT="+root), env...)
	return c
}

// said runs c and gives all it prints with its exit code.
func said(c *exec.Cmd) (string, int) {
	out, _ := c.CombinedOutput()
	return string(out), c.ProcessState.ExitCode()
}

// inside is every file and directory under dir.
func inside(t *testing.T, dir string) (names []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if rel, _ := filepath.Rel(dir, p); rel != "." {
			names = append(names, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// TestInitExitCodes: what cannot be an application is refused with exit 2 and a reason, whichever way it is asked, and the directory is left as it was:
// a name or a path of a module or an owner that would mean something in the program, the compose file or .env, a directory that holds something, a flag
// that is none.
func TestInitExitCodes(t *testing.T) {
	t.Parallel()
	const gomod = "module example.com/mine\n\ngo 1.27\n"
	for name, c := range map[string]struct {
		before map[string]string
		args   []string
		say    string
	}{
		"a full directory":         {map[string]string{"shop/notes.txt": "mine"}, []string{"shop"}, "shop is not empty"},
		"an empty repository":      {map[string]string{"shop/.git/HEAD": "ref: refs/heads/main\n"}, []string{"shop"}, "call init in it, with no name"},
		"a file of that name":      {map[string]string{"shop": "mine"}, []string{"shop"}, "shop"},
		"capitals":                 {nil, []string{"Shop"}, "cannot be the name"},
		"a digit first":            {nil, []string{"1shop"}, "cannot be the name"},
		"a space":                  {nil, []string{"my shop"}, "cannot be the name"},
		"a line of YAML":           {nil, []string{"shop\nservices: x"}, "cannot be the name"},
		"a quote":                  {nil, []string{`shop"`}, "cannot be the name"},
		"a word of SQL":            {nil, []string{"shop;drop"}, "cannot be the name"},
		"accents":                  {nil, []string{"cửa-hàng"}, "cannot be the name"},
		"a long name":              {nil, []string{strings.Repeat("a", 41)}, "cannot be the name"},
		"a module with a quote":    {nil, []string{"shop", "--module", `example.com/a"b`}, "malformed"},
		"a module with an import":  {nil, []string{"shop", "--module", "example.com/a\";import\"os"}, "malformed"},
		"an owner with a line":     {nil, []string{"shop", "--owner", "a@example.com\nAPP_KEK=1"}, "one address of mail"},
		"an owner with a dollar":   {nil, []string{"shop", "--owner", "$HOME@example.com"}, "one address of mail"},
		"two owners":               {nil, []string{"shop", "--owner", "a@example.com,b@example.com"}, "one address of mail"},
		"two names":                {nil, []string{"shop", "bar"}, "usage:"},
		"a flag that is none":      {nil, []string{"shop", "--port", "1"}, "usage:"},
		"here, with a program":     {map[string]string{"go.mod": gomod, "main.go": "package main\n"}, nil, "main.go already exists"},
		"here, with resources":     {map[string]string{"go.mod": gomod, "z0/x": ""}, nil, "z0 already exists"},
		"here, with secrets":       {map[string]string{"go.mod": gomod, ".env": "A=1"}, nil, ".env already exists"},
		"here, as another module":  {map[string]string{"go.mod": gomod}, []string{"--module", "example.com/other"}, "go.mod says example.com/mine"},
		"here, with the skill":     {map[string]string{"go.mod": gomod, skillPaths[1]: "mine"}, nil, skillPaths[1] + " already exists"},
		"here, by a dot":           {map[string]string{"go.mod": gomod, "deploy.go/x": ""}, []string{"."}, "deploy.go already exists"},
		"in no directory there is": {nil, []string{"none/shop"}, "none"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "here")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for file, text := range c.before {
				put(t, filepath.Join(dir, file), text)
			}
			before := inside(t, dir)
			out, code := said(initIn(t, dir, nil, c.args...))
			want := 2
			if strings.HasPrefix(name, "in no") || strings.HasPrefix(name, "a file") { // the machine's fault, not that of the words
				want = 1
			}
			if code != want || !strings.Contains(out, c.say) {
				t.Errorf("exit %d, want %d with %q:\n%s", code, want, c.say, out)
			}
			if after := inside(t, dir); !slices.Equal(after, before) {
				t.Errorf("the directory held %q and holds %q", before, after)
			}
			if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); c.before["go.mod"] != "" && (err != nil || string(b) != gomod) {
				t.Errorf("go.mod is changed: %q", b)
			}
		})
	}
}

func put(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestInitLeavesNothingHalfMade: with no network init says what it needed it for, and one that is stopped ends; neither leaves a file. An empty directory
// that was there stays, and so do the go.mod of a module that was there and what its owner has in .claude and .agents.
func TestInitLeavesNothingHalfMade(t *testing.T) {
	t.Parallel()
	offline := []string{"GOPROXY=off", "GOFLAGS=-modcacherw", "GOMODCACHE=" + t.TempDir()}
	dir := t.TempDir()
	out, code := said(initIn(t, dir, offline, "shop"))
	if code != 1 || !strings.Contains(out, "needs the network once, for z0 and the modules it stands on") || len(inside(t, dir)) != 0 {
		t.Errorf("with no network: exit %d, left %q\n%s", code, inside(t, dir), out)
	}
	put(t, filepath.Join(dir, "shop", "go.mod"), "module example.com/mine\n\ngo 1.27.5\n")
	put(t, filepath.Join(dir, "shop", ".claude", "settings.json"), "mine")
	put(t, filepath.Join(dir, "shop", ".agents", "skills", "z0-business-app", "notes.md"), "mine")
	before := held(t, dir)
	if out, code := said(initIn(t, filepath.Join(dir, "shop"), offline)); code != 1 || !strings.Contains(out, "needs the network once") || !maps.Equal(held(t, dir), before) {
		t.Errorf("in a module, with no network: exit %d, left %q\n%s", code, held(t, dir), out)
	}

	dir = t.TempDir()
	c := initIn(t, dir, nil, "shop")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	for start := time.Now(); time.Since(start) < pgtest.Patience; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "shop", ".env")); err == nil {
			break
		}
	}
	if err := c.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err == nil || len(inside(t, dir)) != 0 {
		t.Errorf("an init that is stopped: %v, left %q", err, inside(t, dir))
	}
}

// TestWhatInitWrites: every file, as gofmt has the Go ones; the program short, with a line for each module; the keys of this machine for its owner alone,
// in no other file and not printed, and no two applications with the same; git leaves them out, and so does the image; every port is this machine's.
func TestWhatInitWrites(t *testing.T) {
	t.Parallel()
	dir := madeShop(t).dir
	for _, file := range inside(t, dir) {
		if !strings.HasSuffix(file, ".go") {
			continue
		}
		src := text(t, dir, file)
		if want, err := format.Source([]byte(src)); err != nil || string(want) != src {
			t.Errorf("%s is not as gofmt writes it (%v)", file, err)
		}
	}
	program := text(t, dir, "main.go")
	if n := strings.Count(program, "\n"); n > 50 {
		t.Errorf("main.go has %d lines, want 50 at most", n)
	}
	if n := strings.Count(program, `"Shop"`); n != 1 {
		t.Errorf("main.go says the name %d times", n)
	}
	if !strings.HasPrefix(text(t, dir, "go.mod"), "module example.com/shop\n\ngo "+goVersion+"\n") {
		t.Errorf("go.mod:\n%s", text(t, dir, "go.mod"))
	}
	if n := len(strings.Split(text(t, dir, "README.md"), "\n")); n > 60 {
		t.Errorf("README.md has %d lines: one screen", n)
	}

	links := 0 // (the program of the tests is of a checkout: main)
	for _, file := range inside(t, dir) {
		b, _ := os.ReadFile(filepath.Join(dir, file)) // (a directory is empty)
		for _, m := range regexp.MustCompile(`https://github\.com/agentum-cloud/z0/blob/main/([\w/.-]+\.md)`).FindAllSubmatch(b, -1) {
			links++
			if _, err := os.Stat(filepath.Join("../..", string(m[1]))); err != nil {
				t.Errorf("%s links a page that is not there: %s", file, m[1])
			}
		}
	}
	if links < 4 {
		t.Errorf("%d links to the documentation", links)
	}

	env := variables(t, dir)
	info, err := os.Stat(filepath.Join(dir, ".env"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf(".env: %v, %v", info.Mode(), err)
	}
	for _, name := range []string{"APP_KEK", "DB_PASSWORD"} {
		secret := env[name]
		if !regexp.MustCompile(`^([0-9a-f]{32}){1,2}$`).MatchString(secret) || strings.Contains(shop.said, secret) {
			t.Errorf("%s is no fresh key, or init prints it: %s", name, shop.said)
		}
		for _, file := range inside(t, dir) {
			if b, _ := os.ReadFile(filepath.Join(dir, file)); file != ".env" && bytes.Contains(b, []byte(secret)) {
				t.Errorf("%s holds %s", file, name)
			}
		}
		if !strings.Contains(text(t, dir, ".env.example"), "\n"+name+"=\n") {
			t.Errorf(".env.example gives a value of %s", name)
		}
	}
	for name := range env {
		if !strings.Contains(text(t, dir, ".env.example"), "\n"+name+"=") {
			t.Errorf(".env.example does not say what %s is", name)
		}
	}
	if len(env["APP_KEK"]) != 64 {
		t.Error("the key is not 32 bytes")
	}

	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %s", out)
	}
	list, err := exec.Command("git", "-C", dir, "ls-files", "--others", "--exclude-standard").Output()
	if files := strings.Fields(string(list)); err != nil || slices.Contains(files, ".env") || !slices.Contains(files, ".env.example") || !slices.Contains(files, "main.go") {
		t.Errorf("what git would take (%v): %q", err, files)
	}
	for _, name := range []string{".env", ".agents", ".claude"} {
		if !slices.Contains(strings.Fields(text(t, dir, ".dockerignore")), name) {
			t.Errorf(".dockerignore does not hold %s", name)
		}
	}
	ports := regexp.MustCompile(`(?m)^ *ports: \["([^"]*)"\]$`).FindAllStringSubmatch(text(t, dir, "compose.yaml"), -1)
	if len(ports) != 3 || strings.Count(text(t, dir, "compose.yaml"), "ports:") != len(ports) {
		t.Errorf("the ports of compose.yaml: %q", ports)
	}
	for _, p := range ports {
		if !strings.HasPrefix(p[1], "127.0.0.1:") {
			t.Errorf("the network reaches the port %s", p[1])
		}
	}
}

// TestInitHere: with no name the application is made in the directory one is in, whose go.mod says what the module is, and what else is there stays; the
// name is that of the directory, and the flags may stand on either side of it.
func TestInitHere(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "my-shop")
	put(t, filepath.Join(dir, "go.mod"), "module example.com/a/v2 // ours\n\ngo 1.27.5\n")
	put(t, filepath.Join(dir, "notes.txt"), "mine")
	put(t, filepath.Join(dir, ".claude", "settings.json"), "mine")
	if out, code := said(initIn(t, dir, nil, "--owner", "lan@example.com")); code != 0 || strings.Contains(out, "cd ") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for file, want := range map[string]string{
		"main.go": `"example.com/a/v2/z0/schema"`, "deploy.go": "https://my-shop.example.com", "compose.yaml": "# my-shop on your own machine", ".env": "\nZ0_OWNER=lan@example.com\n",
		".env.example": "\nCOMPOSE_PROJECT_NAME=my-shop\n", "README.md": "# My shop\n", "go.mod": "module example.com/a/v2 // ours\n", "notes.txt": "mine",
		".claude/settings.json": "mine", skillPaths[0]: string(skills.BusinessApp), skillPaths[1]: string(skills.BusinessApp),
	} {
		if !strings.Contains(text(t, dir, file), want) {
			t.Errorf("%s does not say %q:\n%s", file, want, text(t, dir, file))
		}
	}
	one, other := variables(t, dir), variables(t, madeShop(t).dir)
	if one["APP_KEK"] == other["APP_KEK"] || one["DB_PASSWORD"] == other["DB_PASSWORD"] {
		t.Error("two applications have the same key")
	}
	if name := one["COMPOSE_PROJECT_NAME"]; !regexp.MustCompile(`^my-shop-[0-9a-f]{4}$`).MatchString(name) || strings.Contains(text(t, dir, "compose.yaml"), "\nname:") {
		t.Errorf("the project of docker compose is %q: another application of the name would take its database", name)
	}
}

// TestTheDatabaseReadsTheMigrations: whatever the umask of who calls init, the migrations are for everybody to read, for in the container the user of the
// database is somebody else; the keys are for their owner alone.
func TestTheDatabaseReadsTheMigrations(t *testing.T) {
	t.Parallel()
	c := initIn(t, t.TempDir(), nil, "shop")
	c.Path, c.Args = "/bin/sh", append([]string{"sh", "-c", `umask 077; exec "$0" "$@"`, c.Path}, c.Args[1:]...)
	if out, code := said(c); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for file, want := range map[string]fs.FileMode{"z0/migrations": 0o755, "z0/migrations/*": 0o644, ".env": 0o600} {
		found, err := filepath.Glob(filepath.Join(c.Dir, "shop", file))
		if err != nil || len(found) == 0 {
			t.Fatalf("no %s (%v)", file, err)
		}
		for _, f := range found {
			if info, err := os.Stat(f); err != nil || info.Mode().Perm() != want {
				t.Errorf("%s: %v, %v; want %v", f, info.Mode(), err, want)
			}
		}
	}
}

// pointer is the command by which the AGENTS.md of the application says where the guide of its z0 is.
func (m made) pointer(t *testing.T) string {
	t.Helper()
	_, cmd, _ := strings.Cut(text(t, m.dir, "AGENTS.md"), "\n    ")
	cmd, _, _ = strings.Cut(cmd, "\n")
	return cmd
}

// guide is the directory that the pointer prints.
func (m made) guide(t *testing.T) string {
	t.Helper()
	c := exec.Command("sh", "-c", m.pointer(t))
	c.Dir, c.Env = m.dir, append(os.Environ(), "GOPROXY=off", "GOFLAGS=")
	out, err := c.Output()
	if err != nil {
		t.Fatalf("%q: %v", m.pointer(t), err)
	}
	return strings.TrimSpace(string(out))
}

// TestThePointerFindsTheGuide: in an application whose z0 is a directory, as this one is, with a vendor/ and without, the pointer prints the directory that has
// the guide, and changes no file. The skill has the same command.
func TestThePointerFindsTheGuide(t *testing.T) {
	t.Parallel()
	m := madeShop(t)
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if skill := text(t, root, "skills/z0-business-app/SKILL.md"); !strings.Contains(skill, "\n"+m.pointer(t)+"\n") {
		t.Errorf("the skill does not say %q", m.pointer(t))
	}
	held := func() (all string) {
		for _, file := range []string{"go.mod", "go.sum", "AGENTS.md"} {
			all += text(t, m.dir, file)
		}
		return all
	}
	for _, vendor := range []bool{false, true} {
		if vendor {
			m.goRun(t, "mod", "vendor")
		}
		before := held()
		if at := m.guide(t); at != root {
			t.Errorf("vendor/ %t: the pointer prints %q, want %s", vendor, at, root)
		}
		text(t, m.guide(t), "AGENTS.md")
		if held() != before {
			t.Errorf("vendor/ %t: the pointer changes a file", vendor)
		}
	}
}

// aSecondApart says that the two migrations of one change have not the same second in their names: which of two that have is applied first is chance.
func aSecondApart(t *testing.T, files []string) {
	t.Helper()
	const stamp = len("20060102150405")
	if len(files) != 2 || filepath.Base(files[0])[:stamp] == filepath.Base(files[1])[:stamp] {
		t.Errorf("the migrations of one change are %q, want two with a second between them", files)
	}
}

// TestInitIsOfItsOwnRelease: the application gets the z0 that made it, its tool too, and its modules at the newest fix of the same minor release, or at the same commit;
// a z0 that go get cannot find is refused before anything is written.
func TestInitIsOfItsOwnRelease(t *testing.T) {
	t.Parallel()
	for version, modulesAt := range map[string]string{
		"v0.8.0": "v0.8", "v0.8.12": "v0.8", "v1.2.3": "v1.2", "v0.9.0-rc.1": "v0.9", "v0.10.0": "v0.10", "v0.10.1": "v0.10",
		"v0.7.1-0.20261226093000-1899e5ad0123":      "1899e5ad0123",
		"v0.9.0-rc.1.0.20261226093000-1899e5ad0123": "1899e5ad0123",
		"": "", "(devel)": "", "v0.7.1-0.20261226093000-1899e5ad0123+dirty": "",
	} {
		got, err := pins(debug.Module{Path: repo, Version: version})
		if modulesAt == "" {
			if err == nil {
				t.Errorf("%q: %q, want a refusal", version, got)
			}
			continue
		}
		if err != nil || len(got) != 3 || !slices.Equal(got[0], []string{"get", repo + "@" + version}) || !slices.Equal(got[1], []string{"get", "-tool", tool + "@" + version}) || len(got[2]) != 1+len(modules) ||
			slices.ContainsFunc(got[2][1:], func(m string) bool { return !strings.HasSuffix(m, "@"+modulesAt) }) {
			t.Errorf("%q: %q, %v; want the modules at %s", version, got, err, modulesAt)
		}
	}
	if _, err := pins(debug.Module{Path: repo, Version: "v0.8.0", Replace: &debug.Module{Path: "../z0"}}); err == nil {
		t.Error("a z0 that go.mod replaces is taken for its release")
	}
}

// TestWhatInitWritesLinksToItsRelease: the documents are of the z0 that made the application, by its tag or its commit, and of main for a checkout.
func TestWhatInitWritesLinksToItsRelease(t *testing.T) {
	t.Parallel()
	for at, m := range map[string]debug.Module{
		"v0.10.0": {Path: repo, Version: "v0.10.0"}, "v0.9.0-rc.1": {Path: repo, Version: "v0.9.0-rc.1"}, "1899e5ad0123": {Path: repo, Version: "v0.7.1-0.20261226093000-1899e5ad0123"},
		"main": {Path: repo, Version: "(devel)"},
	} {
		dir, links := t.TempDir(), 0
		values := map[string]string{"Docs": docsOf(m)}
		for _, name := range []string{"Name", "Title", "Module", "Owner", "Key", "Password", "Suffix", "Golang", "Postgres", "Mailpit"} {
			values[name] = "x"
		}
		for _, f := range written {
			if err := write(dir, f.path, f.template, f.mode, values); err != nil {
				t.Fatal(err)
			}
			got := text(t, dir, f.path)
			links += strings.Count(got, "https://github.com/agentum-cloud/z0/blob/"+at+"/docs/")
			if strings.Count(got, "/blob/") != strings.Count(got, "/blob/"+at+"/docs/") {
				t.Errorf("of %s: %s links to another version:\n%s", at, f.path, got)
			}
		}
		if links != 6 {
			t.Errorf("of %s: %d links, want 6", at, links)
		}
	}
	if got := docsOf(debug.Module{Path: repo, Version: "v0.10.0", Replace: &debug.Module{Path: "../z0"}}); got != docsOf(debug.Module{}) {
		t.Errorf("a z0 that go.mod replaces links to %s", got)
	}
}

// TestTheImagesArePinned: every image of the compose file and of the Dockerfile is named by its version and its digest, and the one of Go is the version
// that z0 needs.
func TestTheImagesArePinned(t *testing.T) {
	t.Parallel()
	mod, err := os.ReadFile("../../go.mod")
	if err != nil || !strings.Contains(string(mod), "\ngo "+goVersion+"\n") {
		t.Errorf("the application is built with Go %s, and the go.mod of z0 says another (%v)", goVersion, err)
	}
	dir := madeShop(t).dir
	if _, tag, _ := strings.Cut(mailpitImage, "mailpit:v"); !strings.HasPrefix(tag, "1.") || !strings.Contains(text(t, dir, "compose.yaml"), "MP_ALLOWED_HOSTS: localhost") {
		t.Error("the inbox answers a page of another site, whose name is made this machine's")
	}
	images := regexp.MustCompile(`(?m)^(?:FROM| +image:) (\S+)`).FindAllStringSubmatch(text(t, dir, "Dockerfile")+text(t, dir, "compose.yaml"), -1)
	pinned := regexp.MustCompile(`^[a-z/]+:v?\d+\.\d+[.\d]*@sha256:[0-9a-f]{64}$`)
	for _, m := range images {
		if m[1] != "scratch" && !pinned.MatchString(m[1]) {
			t.Errorf("the image %s floats", m[1])
		}
	}
	if len(images) != 4 {
		t.Errorf("%d images, want 4: %q", len(images), images)
	}
}
