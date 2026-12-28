package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/ui-page/z0/schema"
	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
)

// TestMain is the app itself when the test binary is run as `ddl`: the database of a test is made from it, as the README makes one.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "ddl" {
		main() // exits
	}
	_ = os.Setenv("Z0_OWNER", "ann") // the deploy declares the owner of the rules, once, before any test runs
	os.Exit(pgtest.Run(m))
}

// noScreen is a build that has the shape of one and no screen: what the tests with no browser ask is of the app, and needs no Node.
var noScreen = fstest.MapFS{
	"manifest.json":           {Data: []byte(`{"main.js":{"file":"main.js","isEntry":true}}`)},
	"main.js":                 {Data: []byte("0\n")},
	"THIRD-PARTY-NOTICES.txt": {Data: []byte("none")},
}

// rules is what ann, who owns the shop of these tests, puts in force: she, the mechanic, and ben, at the front desk, work with all the repairs, and only
// ann says that one is finished. kim has no row, so for kim there is no repair and no board.
//
//go:embed testdata/rules.json
var rules []byte

// shop is the app on a database of its own, with this build of the board and the rules in force.
func shop(t *testing.T, board fs.FS) *z0.App {
	t.Helper()
	tables, err := exec.Command(os.Args[0], "ddl").Output()
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, string(tables)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	login, err := trialLogin(func(name string) string { return map[string]string{"DEV_LOGIN": "1"}[name] })
	if err != nil {
		t.Fatal(err)
	}
	screens, err := pages(board)
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schema.All, append(login, screens, z0.WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if code, _ := ask(t, app, "ann", "GET", "/app/api/repairs", nil, 0); code != http.StatusForbidden {
		t.Errorf("before the owner has chosen anything she lists the repairs: %d", code)
	}
	if err := ownertest.PutInForce(app, ownertest.Bearer("ann"), rules); err != nil {
		t.Fatal(err)
	}
	return app
}

// ask is a request of somebody of the shop, with the headers a browser sends: a page is opened, and the API is called by the page.
func ask(t *testing.T, app http.Handler, who, method, path string, body any, version int) (int, string) {
	t.Helper()
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(b))
	r.RemoteAddr = "127.0.0.1:40000"
	r.AddCookie(&http.Cookie{Name: cookie, Value: who})
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if version > 0 {
		r.Header.Set("If-Match", fmt.Sprintf(`"%d"`, version))
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// fill takes bikes in, as ben, and takes some of them on, as ann.
func fill(t *testing.T, app http.Handler) {
	t.Helper()
	for i, r := range []struct {
		bike, customer, work string
		due                  int // days from today
		steps                []string
	}{
		{"Gazelle Orange, rear wheel", "Magdalena Wiśniewska", "Two spokes are broken. True the wheel.", 0, nil},
		{"Brompton M6L, gear cable", "Công ty Giao hàng Ánh Dương", "", 1, nil},
		{"Cargo bike Urban Arrow, brakes front and rear, and the light", "Kindergarten Sankt Nikolaus, attn. Frau Schröder-Weißenfels", "Bleed both. The light flickers.", 3, nil},
		{"Trek Marlin 7, service", "Ola Nordmann", "", 6, nil},
		{"Batavus Mambo, chain", "J. de Vries", "", -2, []string{"start"}},
		{"Canyon Ultimate, headset", "Sofía Hernández", "It knocks when braking.", 1, []string{"start"}},
		{"Kids' bike Puky 16, tyre", "Emre Yılmaz", "", 0, []string{"start", "finish"}},
		{"Giant Escape, bottom bracket", "Northside School", "", -1, []string{"start", "finish"}},
	} {
		code, made := ask(t, app, "ben", "POST", "/app/api/repairs", map[string]any{
			"number": fmt.Sprintf("R-%d", 1041+i), "bike": r.bike, "customer": r.customer, "work": r.work, "due_on": time.Now().AddDate(0, 0, r.due).Format(time.DateOnly)}, 0)
		var rec struct{ ID string }
		if code != http.StatusCreated || json.Unmarshal([]byte(made), &rec) != nil {
			t.Fatalf("a new repair: %d %s", code, made)
		}
		for v, step := range r.steps {
			if code, said := ask(t, app, "ann", "POST", "/app/api/repairs/"+rec.ID+"/"+step, map[string]any{}, v+1); code != http.StatusOK {
				t.Fatalf("%s: %d %s", step, code, said)
			}
		}
	}
}

// The board is a convenience, and the rows decide: who may not list the repairs has neither the page nor what it reads, and who is not the mechanic is not
// offered the step that is hers.
func TestTheRowsDecideTheBoard(t *testing.T) {
	t.Parallel()
	app := shop(t, noScreen)
	fill(t, app)
	for who, want := range map[string]int{"ann": 200, "ben": 200, "kim": 403} {
		if code, _ := ask(t, app, who, "GET", "/app/board", nil, 0); code != want {
			t.Errorf("%s opens the board: %d; want %d", who, code, want)
		}
		if code, _ := ask(t, app, who, "GET", "/app/api/repairs", nil, 0); code != want {
			t.Errorf("%s lists the repairs: %d; want %d", who, code, want)
		}
		if code, page := ask(t, app, who, "GET", "/app", nil, 0); code != 200 || strings.Contains(page, `"/board"`) != (want == 200) {
			t.Errorf("the first page of %s (%d) names the board: %t", who, code, strings.Contains(page, `"/board"`))
		}
	}
	_, list := ask(t, app, "ben", "GET", "/app/api/repairs?status=in_progress", nil, 0)
	var page struct{ Items []struct{ ID string } }
	if err := json.Unmarshal([]byte(list), &page); err != nil || len(page.Items) != 2 {
		t.Fatalf("the repairs in progress: %s", list)
	}
	path := "/app/api/repairs/" + page.Items[0].ID + "/finish"
	if code, said := ask(t, app, "ben", "POST", path, map[string]any{}, 2); code != 403 || !strings.Contains(said, "the-mechanic-says-it-is-finished") {
		t.Errorf("ben finishes a repair: %d %s", code, said)
	}
	if code, said := ask(t, app, "ann", "POST", path, map[string]any{}, 2); code != 200 {
		t.Errorf("ann finishes a repair: %d %s", code, said)
	}
}

// A clone has no build of the board: the program compiles, makes its tables, and says in one line what to do when it is to serve.
func TestWithNoBuildTheStartSaysWhatToDo(t *testing.T) {
	t.Parallel()
	if _, err := pages(fstest.MapFS{"README.txt": {Data: []byte("the placeholder")}}); !errors.Is(err, errNotBuilt) || strings.Contains(err.Error(), "\n") {
		t.Errorf("pages with the placeholder alone: %v", err)
	}
}

// The trial login lets anybody in, so it starts for nobody who did not ask for it, and on this machine alone.
func TestTheTrialLoginStartsWhereItIsAskedForAlone(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		login, listen string
		ok            bool
	}{"not asked for": {"", "", false}, "asked for": {"1", "", true}, "on the loopback": {"1", "127.0.0.1:9000", true}, "on every address": {"1", ":8080", false}, "on another": {"1", "192.0.2.1:8080", false}} {
		_, err := trialLogin(func(key string) string { return map[string]string{"DEV_LOGIN": c.login, "Z0_LISTEN": c.listen}[key] })
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The trial login serves a direct caller on this machine alone: a request with a forwarding header is not one, whatever its first line holds. It leads to a page
// of the app and to no other place.
func TestTheTrialLoginServesThisMachineAndLeadsToThisApp(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		remote string
		lines  []string
		want   int
	}{"direct": {"127.0.0.1:5000", nil, 200}, "another machine": {"192.0.2.1:5000", nil, 403}, "a proxy": {"127.0.0.1:5000", []string{"192.0.2.1"}, 403}, "an empty line first": {"127.0.0.1:5000", []string{"", "192.0.2.1"}, 403}} {
		r, w := httptest.NewRequest("GET", "/", nil), httptest.NewRecorder()
		r.RemoteAddr = c.remote
		for _, line := range c.lines {
			r.Header.Add("X-Forwarded-For", line)
		}
		thisMachineOnly(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", name, w.Code, c.want)
		}
	}
	for address, want := range map[string]string{"/app/board": "/app/board", "/app/repairs?status=ready": "/app/repairs?status=ready", "": "/app", "//evil.example": "/app", "/app/../logout": "/app", "/app/%2e%2e/logout": "/app"} {
		if got := pageOf(address); got != want {
			t.Errorf("a login for %q leads to %q, want %q", address, got, want)
		}
	}
}

// TestTheBoardInABrowser uses the board with a browser (contrib/ui/web/e2e/board.spec.ts, Playwright): `bin/check --web-e2e` builds the board, sets
// Z0_WEB_E2E, and any other run of this package skips it. A run is of one browser: Chromium, or WebKit with Z0_WEB_BROWSER=webkit. Z0_UI_PICTURES=<folder> takes the pictures instead.
func TestTheBoardInABrowser(t *testing.T) {
	t.Parallel()
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("the browser tests run under bin/check --web-e2e")
	}
	project := "board"
	switch {
	case os.Getenv("Z0_UI_PICTURES") != "":
		project = "board-pictures"
	case os.Getenv("Z0_WEB_BROWSER") == "webkit":
		project = "board-webkit"
	}
	args := []string{"exec", "playwright", "test", "--project=" + project}
	if only := os.Getenv("Z0_WEB_E2E"); only != "1" { // a part of the title of the tests to run, for the one who writes them
		args = append(args, "--grep", only)
	}
	board, err := fs.Sub(dist, "web/dist") // the real build: without one this fails, and is not skipped
	if err != nil {
		t.Fatal(err)
	}
	app := shop(t, board)
	fill(t, app)
	srv := httptest.NewTLSServer(app)
	t.Cleanup(srv.Close)
	cmd := exec.CommandContext(t.Context(), "pnpm", args...)
	cmd.Dir = "../../contrib/ui/web" // the browser tests of the web package
	cmd.Env = append(os.Environ(), "Z0_E2E_URL="+srv.URL)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the browser tests: %v", err)
	}
}
