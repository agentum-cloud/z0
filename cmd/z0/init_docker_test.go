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
// it from the archives of its modules. Two things differ from the page: `latest` is this checkout, and the ports are free ones, for this machine
// may use those of the page. Then the first minutes, a second start, a new beginning, and what is in the image. bin/check asks for it: it takes minutes.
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

	project, dir := "z0-init-test-"+randomHex(4), t.TempDir()
	cache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	stranger := func(in string, proxies string) func(line string) *exec.Cmd {
		return func(line string) *exec.Cmd {
			c := exec.CommandContext(t.Context(), "sh", "-c", line)
			c.Dir = in
			c.Env = append(os.Environ(), "GOFLAGS=-modcacherw", "GOMODCACHE="+filepath.Join(dir, "modules"), "GONOSUMDB="+repo+","+repo+"/*", "GOPROXY="+proxies, "COMPOSE_PROJECT_NAME="+project)
			return c
		}
	}
	const next = ",https://proxy.golang.org"
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	goThere := stranger(work, "http://"+ln.Addr().String()+",file://"+strings.TrimSpace(string(cache))+"/cache/download"+next)
	commands := threeCommands(t, "docs/start.md")
	begun := time.Now()
	out, code := said(goThere(commands[0]))
	if code != 0 {
		t.Fatalf("%s: exit %d\n%s", commands[0], code, out)
	}
	t.Logf("%s: %s\n%s", commands[0], time.Since(begun).Round(time.Second), out)
	shop := filepath.Join(work, "shop")
	if mod := text(t, shop, "go.mod"); strings.Count(mod, repo) != 2+len(modules) || strings.Count(mod, " "+version) != 1+len(modules) || strings.Contains(mod, "replace") {
		t.Errorf("go.mod does not hold the release that made it, alone:\n%s", mod)
	}

	// the port of the page is taken here, maybe
	ports, owner := map[string]string{"8080": freePort(t), "8025": freePort(t), "5433": freePort(t)}, ownerOf(t)
	env := strings.Replace(text(t, shop, ".env"), "owner@example.test", owner, 1)
	for was, is := range ports {
		env = strings.ReplaceAll(env, was, is)
	}
	put(t, filepath.Join(shop, ".env"), env)
	key := variables(t, shop)["APP_KEK"]

	docker := stranger(shop, "http://"+net.JoinHostPort(host, port)+next)
	// up is the third command, which goes on until it is stopped, and the first minutes on what it serves
	up := func() (stop func()) {
		t.Helper()
		log, err := os.Create(filepath.Join(dir, "up-"+randomHex(2)))
		if err != nil {
			t.Fatal(err)
		}
		c := docker("exec " + commands[2])
		c.Stdout, c.Stderr = log, log
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		ended := make(chan struct{})
		go func() { _ = c.Wait(); close(ended) }()
		begun := time.Now()
		for !answered("http://localhost:" + ports["8080"] + "/healthz") {
			select {
			case <-ended:
				t.Fatalf("%s ended:\n%s", commands[2], text(t, "", log.Name()))
			case <-time.After(200 * time.Millisecond):
			}
			if time.Since(begun) > 15*time.Minute {
				t.Fatalf("%s serves nothing:\n%s", commands[2], text(t, "", log.Name()))
			}
		}
		t.Logf("%s: %s", commands[2], time.Since(begun).Round(time.Second))
		return func() {
			t.Helper()
			if err := c.Process.Signal(os.Interrupt); err != nil { // Ctrl-C
				t.Fatal(err)
			}
			select {
			case <-ended:
			case <-time.After(3 * time.Minute):
				t.Fatalf("Ctrl-C does not end %s:\n%s", commands[2], text(t, "", log.Name()))
			}
			if strings.Contains(text(t, "", log.Name()), key) {
				t.Error("the log holds the key")
			}
		}
	}
	t.Cleanup(func() {
		c := docker("docker compose down --volumes --rmi local --remove-orphans --timeout 5")
		c.Cancel = nil
		clean := exec.Command("sh", "-c", c.Args[2]) // (the context of the test has ended by now)
		clean.Dir, clean.Env = c.Dir, c.Env
		if out, err := clean.CombinedOutput(); err != nil {
			t.Errorf("docker compose down: %v\n%s", err, out)
		}
	})
	a, in := api{t, "http://localhost:" + ports["8080"]}, inbox("http://localhost:"+ports["8025"])
	stop := up()
	ann, bob, invoice := firstMinutes(t, a, in, owner)
	stop()

	stop = up() // the same people and records
	a.want(200, a.signIn(owner, ann.password).token, "GET", invoice, "")
	bob = a.signIn(bob.email, bob.password)
	a.want(404, bob.token, "GET", invoice, "")
	// a change of the resource, by the commands of the page: the database takes a second migration
	mine := "/invoices/" + member(t, a.want(201, bob.token, "POST", "/invoices", strings.Replace(anInvoice, "A-1", "B-2", 1)), "id")
	for _, b := range blocksOf(text(t, "../..", "docs/start.md")) {
		if strings.HasPrefix(b[1], "// Package schema") {
			put(t, filepath.Join(shop, "z0", "schema", "invoice.go"), b[1]+"\n")
		} else if strings.Contains(b[1], "_cancel.sql") || strings.Contains(b[1], "migrate diff") {
			if out, code := said(docker(b[1])); code != 0 {
				t.Fatalf("%s: exit %d\n%s", b[1], code, out)
			}
		}
	}
	answers(t, a.base, func() string { out, _ := said(docker("docker compose logs app")); return out })
	bob = a.signIn(bob.email, bob.password) // a token holds the actions there were when it was made
	a.want(200, bob.token, "POST", mine+"/cancel", `{}`, "If-Match", `"1"`)

	theImage(t, project+"-app", key)
	thePorts(t, docker)
	stop()

	if out, code := said(docker("docker compose down --volumes")); code != 0 {
		t.Fatalf("docker compose down --volumes: exit %d\n%s", code, out)
	}
	stop = up() // from the beginning
	a.want(401, "", "POST", "/auth/login", `{"email":"`+owner+`","password":"`+ann.password+`"}`)
	stop()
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
func thePorts(t *testing.T, docker func(string) *exec.Cmd) {
	t.Helper()
	out, err := docker("docker compose ps --format json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var open []string
	for d := json.NewDecoder(bytes.NewReader(out)); ; {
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
