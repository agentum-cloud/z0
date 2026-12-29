// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"text/template"
	"time"

	"github.com/agentum-cloud/z0/internal/generate"
)

//go:embed template
var templates embed.FS

// The images of the application, each by its digest. The one of Go is the version in the go.mod of z0 (TestTheImagesArePinned).
const (
	goVersion     = "1.27.5"
	goImage       = "golang:" + goVersion + "@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a"
	postgresImage = "postgres:18.7@sha256:5bf055c7e002b432aea71501b03b09c53097f68e4456a87529efb48637fae579"
	mailpitImage  = "axllent/mailpit:v1.33.0@sha256:9b3a463be15354c0f0eba91697d80e3e0d8a5623ef0e627cacc836bc17fd5231"
)

// written is each file that init makes of a template. The two that hold a secret of this machine or say how to make one are for its owner alone.
var written = []struct {
	path, template string
	mode           fs.FileMode
}{
	{"main.go", "main.go", 0o644},
	{"deploy.go", "deploy.go", 0o644},
	{"platform_test.go", "platform_test.go", 0o644},
	{"z0/schema/invoice.go", "invoice.go", 0o644},
	{"z0/trail/main.go", "trail.go", 0o644},
	{"compose.yaml", "compose.yaml", 0o644},
	{"Dockerfile", "Dockerfile", 0o644},
	{".env", "env", 0o600},
	{".env.example", "env.example", 0o644},
	{".gitignore", "gitignore", 0o644},
	{".dockerignore", "dockerignore", 0o644},
	{"README.md", "README.md", 0o644},
	{"AGENTS.md", "AGENTS.md", 0o644},
}

const (
	repo = "github.com/agentum-cloud/z0"
	tool = repo + "/cmd/z0"
)

// modules are the modules of z0 that main.go lists.
var modules = []string{repo + "/contrib/audit", repo + "/contrib/identity", repo + "/contrib/mail", repo + "/contrib/settings", repo + "/contrib/ui"}

// refusal is an error of the request, not of the machine: exit 2.
type refusal string

func (r refusal) Error() string { return string(r) }

// starter is one application to make.
type starter struct {
	dir           string // where; "" is the directory init is called in
	module, owner string // "": go.mod's, or example.com/NAME; an address that only the inbox of the trial gets
	// get is the go commands that put z0 and its modules into go.mod (a test gives this checkout in place of a release)
	get func() ([][]string, error)
	out io.Writer
}

// A name goes into the program, the compose file and the address of a module as it is.
var goodName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// An address goes into .env, which both a shell and docker compose read, and where a comma would begin another owner.
var goodOwner = regexp.MustCompile(`^[A-Za-z0-9._+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)

// create writes the application: its files, its go.mod with the tool in it, and its first migration. When it cannot, it leaves the directory as it was.
func (s starter) create(ctx context.Context) (err error) {
	if filepath.Clean(s.dir) == "." {
		s.dir = "" // the directory it is called in, said with a dot
	}
	dir, err := filepath.Abs(s.dir)
	if err != nil {
		return err
	}
	name := filepath.Base(dir)
	if !goodName.MatchString(name) {
		return refusal(fmt.Sprintf("%q cannot be the name of an application: at most 40 small letters, digits, - and _, and a letter first, such as z0 init shop", name))
	}
	owner := cmp.Or(s.owner, "owner@example.test")
	if !goodOwner.MatchString(owner) {
		return refusal("--owner is one address of mail, such as you@example.com")
	}
	get, err := s.get()
	if err != nil {
		return err
	}
	if _, err := exec.LookPath("go"); err != nil {
		return errors.New("init needs the go command: https://go.dev/dl")
	}
	undo, err := s.claim(dir)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, undo())
		}
	}()

	run := goIn(ctx, dir)
	module, err := generate.ModulePath(filepath.Join(dir, "go.mod"))
	switch {
	case errors.As(err, new(generate.NoModule)):
		module = cmp.Or(s.module, "example.com/"+name)
		if out, err := run("mod", "init", module); err != nil {
			return refusal(fmt.Sprintf("--module %q: %s", module, bytes.TrimSpace(out)))
		}
		if _, err := run("mod", "edit", "-go="+goVersion); err != nil { // not the version of the go that runs: the image of the Dockerfile builds it
			return err
		}
	case err != nil:
		return err
	case s.module != "" && s.module != module:
		return refusal(fmt.Sprintf("--module %s: go.mod says %s", s.module, module))
	}
	key, password := randomHex(32), randomHex(16)
	values := map[string]string{"Name": name, "Title": title(name), "Module": module, "Owner": owner, "Key": key, "Password": password, "Business": randomHex(32), "Control": randomHex(32), "Migrator": randomHex(32), "Suffix": randomHex(2),
		"Golang": goImage, "Postgres": postgresImage, "Mailpit": mailpitImage, "Docs": docsOf(debug.Module{})}
	if info, ok := debug.ReadBuildInfo(); ok {
		values["Docs"] = docsOf(info.Main)
	}
	for _, f := range written {
		if err := write(dir, f.path, f.template, f.mode, values); err != nil {
			return err
		}
	}
	if err := writeSkill(dir); err != nil {
		return err
	}
	schema := filepath.Join(dir, "z0", "schema")
	if _, err := generate.Generate(schema); err != nil {
		return err
	}
	say(s.out, "z0 init: fetching z0 and its modules")
	for _, args := range append(get, []string{"mod", "tidy"}) {
		if out, err := run(args...); err != nil {
			return fmt.Errorf("go %s: %w\n%s\nz0 init needs the network once, for z0 and the modules it stands on (GOPROXY says from where): nothing is left behind",
				strings.Join(args, " "), err, bytes.TrimSpace(out))
		}
	}
	say(s.out, "z0 init: compiling "+name+", which writes its first migration")
	if err := s.migrate(ctx, dir, key); err != nil {
		return err
	}
	say(s.out, "z0 init: "+name+" is made. Next:\n")
	if s.dir != "" {
		say(s.out, "    cd "+s.dir)
	}
	say(s.out, "    docker compose up\n\nThen open http://localhost:8080/forgot in Chrome or Firefox, give "+owner+
		", and take the code from the inbox at http://localhost:8025. Choose a password, and sign in. "+
		"Nobody may use the invoices yet: open them, and choose who may. README.md says the rest.")
	return nil
}

// migrate writes the first migration as the application itself prints its tables, so it is right for the modules that were fetched, whichever they are,
// and the triggers of the trail beside it.
func (s starter) migrate(ctx context.Context, dir, key string) error {
	tmp, err := os.MkdirTemp("", "z0-init-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	app, trail := filepath.Join(tmp, "app"), filepath.Join(tmp, "trail")
	for exe, pkg := range map[string]string{app: ".", trail: "./z0/trail"} {
		if out, err := goIn(ctx, dir)("build", "-o", exe, pkg); err != nil {
			return fmt.Errorf("go build %s: %w\n%s", pkg, err, bytes.TrimSpace(out))
		}
	}
	ask := func(exe string, args ...string) ([]byte, error) {
		c := exec.CommandContext(ctx, exe, args...) // #nosec G204 -- the program built a line ago
		c.Dir, c.Env = dir, append(os.Environ(), "Z0_PROTECTED=1", "PUBLIC_URL=http://localhost:8080", "APP_KEK="+key, "SMTP_URL=smtp://localhost", "MAIL_FROM=noreply@example.test")
		var said bytes.Buffer
		c.Stderr = &said
		out, err := c.Output()
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w\n%s", filepath.Base(exe), strings.Join(args, " "), err, bytes.TrimSpace(said.Bytes()))
		}
		return out, nil
	}
	migrations, at := filepath.Join(dir, "z0", "migrations"), time.Now().UTC()
	if err := os.MkdirAll(migrations, 0o755); err != nil { // #nosec G301 -- as the other directories of the project
		return err
	}
	for i, f := range []struct{ name, exe, arg string }{{"initial", app, "ddl"}, {"trail", trail, ""}} { // (files of their own: migrate diff reads the text of a plugin to the end of its file)
		sql, err := ask(f.exe, strings.Fields(f.arg)...)
		if err != nil {
			return err
		}
		file := at.Add(time.Duration(i)*time.Second).Format("20060102150405") + "_" + f.name + ".sql"
		if err := os.WriteFile(filepath.Join(migrations, file), sql, 0o644); err != nil { // #nosec G306 -- project source; the user of the database's image reads it
			return err
		}
	}
	if _, err := ask(app, "migrate", "hash"); err != nil {
		return err
	}
	// whatever the umask: in the container the user of the database, who is somebody else, reads them
	err = os.Chmod(migrations, 0o755) // #nosec G302 -- the SQL of the project, no secret in it
	files, readErr := os.ReadDir(migrations)
	for _, f := range files {
		err = errors.Join(err, os.Chmod(filepath.Join(migrations, f.Name()), 0o644)) // #nosec G302 -- as above
	}
	return errors.Join(err, readErr)
}

// claim says that dir can take the application, makes it when it is not there, and gives what puts it back as it was.
func (s starter) claim(dir string) (undo func() error, err error) {
	if s.dir != "" { // a directory of its own
		err := os.Mkdir(dir, 0o755) // #nosec G301 -- the source tree of a project, readable like any directory git makes
		switch {
		case err == nil:
			return func() error { return os.RemoveAll(dir) }, nil
		case !errors.Is(err, fs.ErrExist):
			return nil, err
		}
		if in, err := os.ReadDir(dir); err != nil {
			return nil, err
		} else if len(in) > 0 {
			return nil, refusal(s.dir + " is not empty: nothing written. If it holds a .git or a go.mod alone, call init in it, with no name")
		}
	}
	tops := map[string]bool{}
	for _, f := range written {
		top, _, _ := strings.Cut(f.path, "/")
		tops[top] = true
		if _, err := os.Lstat(filepath.Join(dir, top)); err == nil {
			return nil, refusal(top + " already exists in " + dir + ": nothing written")
		}
	}
	undoSkill, err := claimSkill(dir)
	if err != nil {
		return nil, err
	}
	was := map[string][]byte{} // go.mod and go.sum may be there: `go mod init` and `go get -tool` came before
	for _, name := range []string{"go.mod", "go.sum"} {
		b, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- the project the operator runs z0 in
		if err == nil {
			was[name] = b
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return func() error {
		err := undoSkill()
		for top := range tops {
			err = errors.Join(err, os.RemoveAll(filepath.Join(dir, top)))
		}
		for _, name := range []string{"go.mod", "go.sum"} {
			if b, there := was[name]; there {
				err = errors.Join(err, os.WriteFile(filepath.Join(dir, name), b, 0o644)) // #nosec G306 -- as the go command writes them
			} else {
				err = errors.Join(err, os.RemoveAll(filepath.Join(dir, name)))
			}
		}
		return err
	}, nil
}

// write makes one file of its template.
func write(dir, path, from string, mode fs.FileMode, values map[string]string) error {
	t, err := template.New(from+".tmpl").Option("missingkey=error").ParseFS(templates, "template/"+from+".tmpl")
	if err != nil {
		return err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, values); err != nil {
		return err
	}
	to := filepath.Join(dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil { // #nosec G301 -- the source tree of a project, readable like any directory git makes
		return err
	}
	return os.WriteFile(to, b.Bytes(), mode)
}

// goIn runs the go command in dir, for the module there and no workspace around it.
func goIn(ctx context.Context, dir string) func(args ...string) ([]byte, error) {
	return func(args ...string) ([]byte, error) {
		c := exec.CommandContext(ctx, "go", args...) // #nosec G204 -- the arguments are of this file, but for the path of the module, which go checks
		c.Dir, c.Env = dir, append(os.Environ(), "GOWORK=off")
		return c.CombinedOutput()
	}
}

// commit is the end of a version that is no tag: go run ...@develop.
var commit = regexp.MustCompile(`[.-]\d{14}-([0-9a-f]{12})$`)

// release is how the application gets the z0 that runs here ([pins]).
func release() ([][]string, error) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return nil, errors.New("this z0 does not know its version")
	}
	return pins(info.Main)
}

// pins is the go commands that put z0 at the version of m into go.mod, and its modules at the newest fix of the same minor release: they are tagged with
// each minor release, and one of them alone for a fix. Of a commit that has no tag they are the ones of the commit.
func pins(m debug.Module) ([][]string, error) {
	if m.Version == "" || m.Version == "(devel)" || m.Replace != nil || strings.Contains(m.Version, "+") {
		return nil, refusal("this z0 was built from a checkout, which go get cannot find: go run " + tool + "@latest init NAME")
	}
	query, _, _ := strings.Cut(m.Version, "-")
	if major, rest, ok := strings.Cut(query, "."); ok {
		minor, _, _ := strings.Cut(rest, ".")
		query = major + "." + minor
	}
	if c := commit.FindStringSubmatch(m.Version); c != nil {
		query = c[1]
	}
	of := []string{"get"}
	for _, module := range modules {
		of = append(of, module+"@"+query)
	}
	return [][]string{{"get", repo + "@" + m.Version}, {"get", "-tool", tool + "@" + m.Version}, of}, nil
}

// docsOf is where the documents of the z0 m are read: at its tag or its commit, so that they go on describing what the application was made with, and on
// main for a checkout, which has no name there.
func docsOf(m debug.Module) string {
	at := m.Version
	if _, err := pins(m); err != nil {
		at = "main"
	} else if c := commit.FindStringSubmatch(at); c != nil {
		at = c[1]
	}
	return "https://" + repo + "/blob/" + at + "/docs/"
}

// title is the name as people read it: my-shop is "My shop".
func title(name string) string {
	words := strings.NewReplacer("-", " ", "_", " ").Replace(name)
	return strings.ToUpper(words[:1]) + words[1:]
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails (Go 1.24)
	return hex.EncodeToString(b)
}
