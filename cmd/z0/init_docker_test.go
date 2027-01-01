// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// proxy serves the modules of this checkout as a proxy of Go does, each as its archive, at the version v, and nothing else (404: go asks the next one).
func proxy(t *testing.T, v string) http.Handler {
	t.Helper()
	list, err := exec.Command("git", "-C", "../..", "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		t.Fatal(err)
	}
	files := strings.Split(strings.Trim(string(list), "\x00"), "\x00")
	roots := []string{""} // the directories of the modules
	for _, f := range files {
		if dir, ok := strings.CutSuffix(f, "/go.mod"); ok {
			roots = append(roots, dir+"/")
		}
	}
	mux := http.NewServeMux()
	for _, m := range append([]string{repo}, modules...) {
		dir := strings.TrimPrefix(strings.TrimPrefix(m, repo)+"/", "/")
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		for _, f := range files {
			name, in := strings.CutPrefix(f, dir)
			info, err := os.Lstat(filepath.Join("../..", f))
			if !in || err != nil || !info.Mode().IsRegular() || slices.ContainsFunc(roots, func(r string) bool { return len(r) > len(dir) && strings.HasPrefix(f, r) }) {
				continue
			}
			w, err := z.Create(m + "@" + v + "/" + name)
			if err == nil {
				_, err = io.WriteString(w, text(t, "../..", f))
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		info := []byte(`{"Version":"` + v + `","Time":"2026-01-01T00:00:00Z"}`)
		for path, body := range map[string][]byte{"@v/list": []byte(v + "\n"), "@latest": info, "@v/" + v + ".info": info, "@v/" + v + ".mod": []byte(text(t, "../..", dir+"go.mod")), "@v/" + v + ".zip": b.Bytes()} {
			mux.HandleFunc("GET /"+m+"/"+path, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
		}
	}
	return mux
}

// TestAStrangerStartsAnApplication: the three commands of docs/start.md, in an empty directory, by somebody who has Go and Docker and nothing of z0: go gets
// it from the archives of its modules. Two things differ from the page: `latest` is this checkout, and the ports are free ones. Beside it a second
// application of the same name. Then the first minutes, a second start, a new beginning, what is in the image, and the image alone, as on a server. bin/check asks for it: it takes minutes.
func TestAStrangerStartsAnApplication(t *testing.T) {
	t.Parallel()
	if os.Getenv("Z0_TEST_DOCKER") == "" {
		t.Skip("Z0_TEST_DOCKER is not set: bin/check sets it")
	}
	if out, err := exec.Command("docker", "version").CombinedOutput(); err != nil {
		t.Skipf("no Docker: %s", out)
	}

	// a build of Docker reaches this machine by its bridge on Linux, and by a name in a virtual machine
	host, listen := "host.docker.internal", "127.0.0.1:0"
	if runtime.GOOS == "linux" {
		out, err := exec.Command("docker", "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}").Output()
		if err != nil {
			t.Fatal(err)
		}
		host = strings.TrimSpace(string(out))
		listen = net.JoinHostPort(host, "0")
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		t.Fatal(err)
	}
	// a version of this run alone: go keeps what it got of one, and so does the cache of Docker's builds
	version := fmt.Sprintf("v0.99.%d", time.Now().Unix())
	srv := &http.Server{Handler: proxy(t, version), ReadHeaderTimeout: time.Minute}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	dir := t.TempDir()
	cache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	const next = ",https://proxy.golang.org"
	m := machine{t: t, dir: dir, commands: threeCommands(t, "docs/start.md"),
		goFrom:     "http://" + ln.Addr().String() + ",file://" + strings.TrimSpace(string(cache)) + "/cache/download" + next,
		dockerFrom: "http://" + net.JoinHostPort(host, port) + next}

	// two applications of one name, side by side: the second is made and started while the first is
	one := m.make("one")
	if mod := text(t, one.dir, "go.mod"); strings.Count(mod, repo) != 2+len(modules) || strings.Count(mod, " "+version) != 1+len(modules) || strings.Contains(mod, "replace") {
		t.Errorf("go.mod does not hold the release that made it, alone:\n%s", mod)
	}
	one.up()
	two := m.make("two")
	put(t, filepath.Join(two.dir, ".env.app"), "BUILDER_FLAG=example\n")
	put(t, filepath.Join(two.dir, "z0/migrations/29990101000000_filter.sql"), "-- atlas:txmode none\nCREATE INDEX CONCURRENTLY by_customer ON invoices(customer);\n")
	two.up()
	one.serves()
	ann, bob, invoice := firstMinutes(t, one.api, one.inbox, one.owner)
	two.serves()
	lan := two.api.owner(two.inbox, two.owner, "eleven red umbrellas")
	if out := two.api.want(403, lan.token, "GET", "/invoices", ""); !strings.Contains(out, "no rule is in force for invoice") {
		t.Errorf("the second application of the name has the rule of the first: %s", out)
	}
	two.api.chooses(lan, "invoice", eachTheirOwn(t))
	if list := two.api.want(200, lan.token, "GET", "/invoices", ""); strings.Contains(list, "A-1") {
		t.Errorf("the second application of the name has the records of the first: %s", list)
	}
	env := two.docker(`docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$(docker compose ps -q app)"`)
	if !strings.Contains(env, "BUILDER_FLAG=example") || regexp.MustCompile(`(?m)^(DB_PASSWORD|MIGRATOR_PASSWORD|Z0_(INSTALLER_DATABASE_URL|MIGRATOR_DATABASE_URL|TEST_PG|DEV_DATABASE_URL))=`).MatchString(env) {
		t.Error("wrong environment in the app container")
	}
	two.docker(`set -e
docker compose exec -T trial-db psql -U migrator -d app -c 'ALTER TABLE invoices RENAME TO bills'
docker compose run --rm --no-deps migrate
docker compose exec -T trial-db psql -U migrator -d app -c 'ALTER TABLE bills RENAME TO invoices'`)
	two.stop()
	two.docker("docker compose down --volumes") // which begins again, for the second alone
	if left, err := exec.Command("docker", "volume", "ls", "--quiet", "--filter", "label=com.docker.compose.project="+two.project).Output(); err != nil || len(left) != 0 {
		t.Errorf("a new beginning finds the volume %s (%v)", left, err)
	}
	one.api.want(200, ann.token, "GET", invoice, "")

	one.stop()
	one.up() // the same people and records
	one.serves()
	one.api.want(200, one.api.signIn(one.owner, ann.password).token, "GET", invoice, "")
	bob = one.api.signIn(bob.email, bob.password)
	one.api.want(404, bob.token, "GET", invoice, "")
	// a change of the resource, by the commands of the page: the database takes a second migration, and the container the new image (Compose 2.38 with a
	// new Buildx builds it and leaves the old container running, but for --force-recreate)
	mine := "/invoices/" + member(t, one.api.want(201, bob.token, "POST", "/invoices", strings.Replace(anInvoice, "A-1", "B-2", 1)), "id")
	for _, b := range blocksOf(text(t, "../..", "docs/start.md")) {
		if strings.HasPrefix(b[1], "// Package schema") {
			put(t, filepath.Join(one.dir, "z0", "schema", "invoice.go"), b[1]+"\n")
		} else if strings.Contains(b[1], "_cancel*.sql") || strings.Contains(b[1], "migrate diff") {
			one.docker(b[1])
		}
	}
	one.serves()
	one.api.want(403, one.api.signIn(bob.email, bob.password).token, "POST", mine+"/cancel", `{}`, "If-Match", `"1"`) // the rule in force does not know the action
	one.api.want(200, one.api.signIn(one.owner, ann.password).token, "POST", mine+"/cancel", `{}`, "If-Match", `"1"`)

	for name, want := range map[string]int{"localhost": 200, "evil.example": 403} { // a page of another site, whose name is made this machine's
		api{t, string(one.inbox)}.want(want, "", "GET", "/api/v1/messages", "", "Host", name)
	}
	thePorts(t, one.docker)
	theImage(t, one.project+"-app", variables(t, one.dir)["APP_KEK"])
	theServer(t, one)
	one.stop()
}

// machine is where the stranger works.
type machine struct {
	t                  *testing.T
	dir                string
	commands           []string // the three of the page
	goFrom, dockerFrom string   // GOPROXY here, and in a build of Docker
}

// trial is one application that the three commands made.
type trial struct {
	machine
	dir, project, owner string
	api                 api
	inbox               inbox
	run                 *exec.Cmd // docker compose up, which goes on until it is stopped
	ended               chan struct{}
	log                 string
	begun               time.Time
}

func (m machine) command(in, proxies, line string) *exec.Cmd {
	c := exec.CommandContext(m.t.Context(), "sh", "-c", line)
	c.Dir = in
	c.Env = append(os.Environ(), "GOFLAGS=-modcacherw", "GOMODCACHE="+filepath.Join(m.dir, "modules"), "GONOSUMDB="+repo+","+repo+"/*", "GOPROXY="+proxies)
	return c
}

// make is the first command, in a directory of its own, and .env with free ports, for this machine may use those of the page, and an owner of its own.
func (m machine) make(name string) *trial {
	t := m.t
	t.Helper()
	work := filepath.Join(m.dir, name)
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	begun := time.Now()
	out, code := said(m.command(work, m.goFrom, m.commands[0]))
	if code != 0 {
		t.Fatalf("%s: exit %d\n%s", m.commands[0], code, out)
	}
	t.Logf("%s: %s\n%s", m.commands[0], time.Since(begun).Round(time.Second), out)
	a := &trial{machine: m, dir: filepath.Join(work, "shop"), owner: name + "-" + ownerOf(t)}
	env := strings.Replace(text(t, a.dir, ".env"), "owner@example.test", a.owner, 1)
	for _, port := range []string{"8080", "8025", "5433"} {
		word := regexp.MustCompile(`\b` + port + `\b`) // (the secrets beside it are random, and may hold the same digits)
		if n := len(word.FindAllString(env, -1)); n != 1 {
			t.Errorf(".env says the port %s %d times, and whoever changes it changes one", port, n)
		}
		env = word.ReplaceAllString(env, freePort(t))
	}
	put(t, filepath.Join(a.dir, ".env"), env)
	is := variables(t, a.dir)
	a.project, a.api, a.inbox = is["COMPOSE_PROJECT_NAME"], api{t, is["PUBLIC_URL"]}, inbox("http://localhost:"+is["INBOX_PORT"])
	t.Cleanup(func() {
		clean := exec.Command("docker", "compose", "down", "--volumes", "--rmi", "local", "--remove-orphans", "--timeout", "5") // (the context of the test has ended by now)
		clean.Dir = a.dir
		if out, err := clean.CombinedOutput(); err != nil {
			t.Errorf("docker compose down: %v\n%s", err, out)
		}
	})
	return a
}

// docker runs commands of a page in the application.
func (a *trial) docker(lines string) string {
	a.t.Helper()
	out, code := said(a.command(a.dir, a.dockerFrom, lines))
	if code != 0 {
		a.t.Fatalf("%s: exit %d\n%s", lines, code, out)
	}
	return out
}

// up begins the third command.
func (a *trial) up() {
	a.t.Helper()
	log, err := os.CreateTemp(a.machine.dir, "up-")
	if err != nil {
		a.t.Fatal(err)
	}
	c, ended := a.command(a.dir, a.dockerFrom, "exec "+a.commands[2]), make(chan struct{})
	c.Stdout, c.Stderr = log, log
	if err := c.Start(); err != nil {
		a.t.Fatal(err)
	}
	go func() { _ = c.Wait(); close(ended) }()
	a.run, a.ended, a.log, a.begun = c, ended, log.Name(), time.Now()
}

// serves waits until the application answers.
func (a *trial) serves() {
	t := a.t
	t.Helper()
	for !answered(a.api.base + "/healthz") {
		select {
		case <-a.ended:
			t.Fatalf("%s ended:\n%s", a.commands[2], text(t, "", a.log))
		case <-time.After(200 * time.Millisecond):
		}
		if time.Since(a.begun) > 15*time.Minute {
			t.Fatalf("%s serves nothing:\n%s", a.commands[2], text(t, "", a.log))
		}
	}
	t.Logf("%s in %s: %s", a.commands[2], a.project, time.Since(a.begun).Round(time.Second))
}

// stop is Ctrl-C.
func (a *trial) stop() {
	t := a.t
	t.Helper()
	if err := a.run.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.ended:
	case <-time.After(3 * time.Minute):
		t.Fatalf("Ctrl-C does not end %s:\n%s", a.commands[2], text(t, "", a.log))
	}
	if strings.Contains(text(t, "", a.log), variables(t, a.dir)["APP_KEK"]) {
		t.Error("the log holds the key")
	}
}

// theServer is the image without its compose file, with a database of its own and no variable but those that .env.example says a server sets: it answers
// beyond its container, and behind a proxy it knows its visitors apart.
func theServer(t *testing.T, a *trial) {
	t.Helper()
	const name = "shop.example.com"
	is := variables(t, a.dir)
	server := map[string]string{"PUBLIC_URL": "https://" + name, "TRUSTED_PROXIES": "10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16", // (how Docker's bridge shows this machine)
		"Z0_OWNER": "lan@example.com", "APP_KEK": randomHex(32), "SMTP_URL": "smtps://shop:none@smtp.example.com", "MAIL_FROM": "Shop <noreply@example.com>",
		"DATABASE_URL":            "postgres://server_business:" + is["BUSINESS_PASSWORD"] + "@trial-db:5432/server",
		"Z0_CONTROL_DATABASE_URL": "postgres://server_control:" + is["CONTROL_PASSWORD"] + "@trial-db:5432/server"}
	_, listed, _ := strings.Cut(text(t, a.dir, ".env.example"), "a server sets these, and DATABASE_URL")
	set := []string{"DATABASE_URL", "Z0_CONTROL_DATABASE_URL"}
	for _, m := range regexp.MustCompile(`(?m)^(\w+)=`).FindAllStringSubmatch(listed, -1) {
		set = append(set, m[1])
	}
	slices.Sort(set)
	if ours := slices.Sorted(maps.Keys(server)); !slices.Equal(set, ours) {
		t.Fatalf(".env.example says that a server sets %q, and this one has %q", set, ours)
	}
	a.docker("docker compose exec -T trial-db createdb -U app server && docker compose run --rm --no-deps -e DATABASE_URL=" + server["DATABASE_URL"] + " -e Z0_CONTROL_DATABASE_URL=" + server["Z0_CONTROL_DATABASE_URL"] + " -e Z0_INSTALLER_DATABASE_URL=postgres://app:" + is["DB_PASSWORD"] + "@trial-db:5432/server -e Z0_MIGRATOR_DATABASE_URL=postgres://server_migrator:" + is["MIGRATOR_PASSWORD"] + "@trial-db:5432/server platform && cat z0/migrations/*.sql | docker compose exec -T trial-db psql -q -U server_migrator -d server -v ON_ERROR_STOP=1 -1")
	container := a.project + "-server"
	args := []string{"run", "--detach", "--name", container, "--network", a.project + "_default", "--publish", "127.0.0.1::8080"}
	for k, v := range server {
		args = append(args, "--env", k+"="+v)
	}
	defer func() { _ = exec.Command("docker", "rm", "--force", container).Run() }()
	if out, err := exec.Command("docker", append(args, a.project+"-app")...).CombinedOutput(); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	at, err := exec.Command("docker", "port", container, "8080/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	site := api{t, "http://" + strings.TrimSpace(string(at))}
	answers(t, site.base, func() string { out, _ := said(exec.Command("docker", "logs", container)); return out })
	site.want(200, "", "GET", "/login?return=/app", "", "Host", name)
	site.want(403, "", "GET", "/login?return=/app", "", "Host", "www.example.com")
	server["APP_KEK"], server["APP_KEK_PREVIOUS"] = randomHex(32), server["APP_KEK"] // the key changes, by the image alone: the first signing key is sealed again
	rewrap := []string{"run", "--rm", "--network", a.project + "_default"}
	for k, v := range server {
		rewrap = append(rewrap, "--env", k+"="+v)
	}
	if out, code := said(exec.Command("docker", append(rewrap, a.project+"-app", "rewrap")...)); code != 0 || !strings.Contains(out, "rewrap: 1 values sealed again") {
		t.Errorf("rewrap in the image: exit %d\n%s", code, out)
	}
	if got := site.crowd("Host", name); got != http.StatusUnauthorized {
		t.Errorf("behind a proxy, after the wrong passwords of a stranger, somebody else is answered %d, want 401", got)
	}
}

func answered(address string) bool {
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(address)
	if err == nil {
		_ = resp.Body.Close()
	}
	return err == nil && resp.StatusCode == http.StatusOK
}

// theImage holds the program and the certificates, is run by nobody in particular, and has no source, no .env and no key in it or in its history.
func theImage(t *testing.T, image, key string) {
	t.Helper()
	docker := func(args ...string) []byte {
		t.Helper()
		out, err := exec.Command("docker", args...).Output()
		if err != nil {
			t.Fatalf("docker %v: %v", args, err)
		}
		return out
	}
	if user := strings.TrimSpace(string(docker("image", "inspect", "--format", "{{.Config.User}}", image))); user != "65532:65532" {
		t.Errorf("the image runs as %q", user)
	}
	if all := append(docker("image", "inspect", image), docker("image", "history", "--no-trunc", image)...); bytes.Contains(all, []byte(key)) || bytes.Contains(all, []byte("DB_PASSWORD")) {
		t.Error("the image was made with a secret")
	}
	id := strings.TrimSpace(string(docker("create", "--name", image+"-look", image)))
	defer docker("rm", id)
	content := docker("export", id)
	if bytes.Contains(content, []byte(key)) {
		t.Error("the image holds the key")
	}
	ours := regexp.MustCompile(`^(app|etc/|etc/ssl/|etc/ssl/certs/|etc/ssl/certs/ca-certificates\.crt)$`)
	docks := regexp.MustCompile(`^(\.dockerenv|(dev|proc|sys)/.*|etc/(hostname|hosts|mtab|resolv\.conf))$`) // what Docker puts into every container
	found := 0
	for r := tar.NewReader(bytes.NewReader(content)); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if ours.MatchString(h.Name) {
			found++
		} else if !docks.MatchString(h.Name) {
			t.Errorf("the image holds %s", h.Name)
		}
	}
	if found != 5 {
		t.Errorf("%d of the 5 things the image holds", found)
	}
}

// thePorts are three, and Docker gives each to this machine alone.
func thePorts(t *testing.T, docker func(string) string) {
	t.Helper()
	var open []string
	for d := json.NewDecoder(strings.NewReader(docker("docker compose ps --format json"))); ; {
		var c struct {
			Service    string
			Publishers []struct {
				URL           string
				PublishedPort int
			}
		}
		if err := d.Decode(&c); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		for _, p := range c.Publishers {
			if p.PublishedPort != 0 {
				open = append(open, c.Service)
				if p.URL != "127.0.0.1" {
					t.Errorf("%s is open at %q", c.Service, p.URL)
				}
			}
		}
	}
	slices.Sort(open)
	if !slices.Equal(open, []string{"app", "trial-db", "trial-inbox"}) {
		t.Errorf("the services with a port: %q", open)
	}
}
