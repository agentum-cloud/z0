package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
)

// psql is the psql of TestTheReadmeRuns: it sends what it reads to the database of the test.
func psql() error {
	ddl, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	c, err := pgx.Connect(context.Background(), os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	_, err = c.Exec(context.Background(), string(ddl))
	return err
}

// TestTheReadmeRuns runs the commands of README.md as they are written, in an empty database: the first block starts the app, the others are typed in a
// second terminal. Three programs stand for what this machine may not have or may have in use: `createdb` does nothing, `psql` is the one above, and `go run .`
// is this test binary, which is the app (TestMain), on a free port in place of 8080. What the README has Alice choose on the screen between the two is
// put in force as testdata/chosen.json, which the browser test holds to what the screen saves (orders.spec.ts).
func TestTheReadmeRuns(t *testing.T) {
	t.Parallel()
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile("(?s)```sh\n(.*?)```").FindAllStringSubmatch(string(readme), -1)
	if len(blocks) != 4 {
		t.Fatalf("README.md has %d sh blocks, this test runs 4", len(blocks))
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	at := free.Addr().String()
	_ = free.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stubs := t.TempDir()
	const written = "postgres://localhost/orders" // the database of the README, for which the test has one of its own
	dsn := pgtest.Scratch(t, "")
	in := fmt.Sprintf("#!/bin/sh\n[ \"$DATABASE_URL\" = "+written+" ] || { echo \"DATABASE_URL is '$DATABASE_URL'\" >&2; exit 1; }\nexport DATABASE_URL='%s' Z0_LISTEN=%s\n", dsn, at)
	for name, body := range map[string]string{
		"createdb": "#!/bin/sh\n[ \"$*\" = orders ]\n",
		"psql":     in + "[ \"$1\" = " + written + " ] || exit 1\nORDERS_DDL=psql exec '" + self + "'\n",
		"go":       in + `[ "$1 $2" = "run ." ] || exit 2; shift 2` + "\nORDERS_DDL=1 exec '" + self + `' "$@"` + "\n",
	} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sh := func(block string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), "sh", "-e", "-c", block)
		cmd.Env = []string{"PATH=" + stubs + ":" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")} // what the app needs, the block says: the stubs take another database and another port alone
		return cmd
	}
	var said bytes.Buffer
	app := sh(blocks[0][1])
	app.Stdout, app.Stderr = &said, &said
	app.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = app.Wait(); close(ended) }()
	stop := func() { _ = syscall.Kill(-app.Process.Pid, syscall.SIGKILL); <-ended }
	t.Cleanup(stop)

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	open := func(who string) (int, string) {
		r, _ := http.NewRequestWithContext(t.Context(), "GET", "http://"+at+"/app", nil)
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		r.Header.Set("Sec-Fetch-Dest", "document")
		if who != "" {
			r.AddCookie(&http.Cookie{Name: cookie, Value: who})
		}
		resp, err := client.Do(r)
		if err != nil {
			return 0, ""
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Location") + string(b)
	}
	tick, late := time.NewTicker(50*time.Millisecond), time.After(pgtest.Patience)
	defer tick.Stop()
	for code := 0; code == 0; code, _ = open("") {
		select {
		case <-tick.C:
		case <-ended:
			t.Fatalf("the app ended:\n%s", said.String())
		case <-late:
			stop()
			t.Fatalf("the app does not answer:\n%s", said.String())
		}
	}
	if code, to := open(""); code != http.StatusSeeOther || !strings.HasPrefix(to, "/login?") {
		t.Errorf("/app with no session: %d %s, want the login", code, to)
	}
	if code, page := open("alice"); code != http.StatusOK || !strings.Contains(page, "Northwind Orders") || !strings.Contains(page, "Alice Nguyen") {
		t.Errorf("/app as alice: %d", code)
	}

	to, err := url.Parse("http://" + at)
	if err != nil {
		t.Fatal(err)
	}
	served := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(to) }}
	list := httptest.NewRequest("GET", "http://localhost/orders", nil)
	w := httptest.NewRecorder()
	if served.ServeHTTP(w, ownertest.Bearer("alice")(list)); w.Code != http.StatusForbidden {
		t.Errorf("before anybody has chosen, alice lists the orders: %d %s", w.Code, w.Body)
	}
	chosen, err := os.ReadFile("testdata/chosen.json")
	if err != nil {
		t.Fatal(err)
	}
	const answers = `[{"name":"Customer","resource":"customer","table":{"template":{"name":"together"}}},
		{"name":"Order","resource":"order","table":{"template":{"name":"together","steps":{"pay":{"by":"somebody_else"}}}}}]`
	if err := ownertest.PutInForce(served, ownertest.Bearer("alice"), []byte(answers)); err != nil {
		t.Fatal(err)
	}
	db, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(t.Context()) }()
	var actual string
	var same bool
	if err := db.QueryRow(t.Context(), `SELECT saved::text, saved = $1::jsonb FROM (
		SELECT jsonb_agg(jsonb_build_object('name', d.name, 'resource', d.resource, 'table', v."table") ORDER BY d.resource) saved
		FROM decisions d JOIN decision_versions v ON v.id = d.active_version_id WHERE d.resource IN ('customer','order')
	) x`, string(chosen)).Scan(&actual, &same); err != nil {
		t.Fatal(err)
	}
	if !same {
		t.Errorf("the service saved %s", actual)
	}

	// the README shows each answer by itself; here they come one after the other
	typed := sh(strings.ReplaceAll(blocks[1][1]+blocks[2][1]+blocks[3][1], "localhost:8080", at) +
		"as bob -X POST " + at + "/orders/$ORDER/pay -H 'If-Match: \"1\"' | jq -r .status\n" + // "Give the command `bob`"
		"as bob '" + at + "/approval_requests?status=open' | jq '.items | length'\n")
	out, err := typed.CombinedOutput()
	if err != nil {
		t.Fatalf("the commands: %v\n%s", err, out)
	}
	rest := string(out)
	for _, want := range []string{`"row": "not-your-own"`, `"approvable": true`, `"row": "a-person-confirms"`, `"open"`, "paid", "1\n"} {
		var found bool
		if _, rest, found = strings.Cut(rest, want); !found {
			t.Fatalf("the answers have no %s in its place:\n%s", want, out)
		}
	}
}
