package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/memberships/z0/schema"
	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
)

// rules is what the owner of these tests puts in force: a team table for the docs, and what is the admin's.
//
//go:embed testdata/rules.json
var rules []byte

// TestMain lets the test binary print the DDL of the app: the database of a PostgreSQL test is made from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("MEMBERSHIPS_DDL") != "" {
		main() // exits
	}
	os.Exit(m.Run())
}

// scratch makes a database of its own on the PostgreSQL of Z0_TEST_PG, and drops it with the test; the test is skipped when none answers.
func scratch(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("no PostgreSQL: %v", err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// postgres makes a database from the DDL the app prints, and returns the option that gives the app its pool.
func postgres(t *testing.T) z0.Option {
	t.Helper()
	dsn := scratch(t)
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), "MEMBERSHIPS_DDL=1")
	ddl, err := cmd.Output()
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, string(ddl)); err != nil {
		t.Fatalf("apply the ddl: %v", err)
	}
	_ = c.Close(ctx)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // runs after the app is closed
	return z0.WithPool(pool)
}

const resource = "https://api.example.com"

// api is an app with the rules of these tests in force. do sends a request as an actor, "" being nobody. An api with tokens
// takes the actor as the bearer token, which the verifier turns into a Principal: that is where an agent acts Via.
type api struct {
	t      *testing.T
	app    *z0.App
	tokens bool
}

func newAPI(t *testing.T, store z0.Option, opts ...z0.Option) api {
	t.Helper()
	app, err := z0.New(schema.All, slices.Concat([]z0.Option{store}, opts)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	admin := func(r *http.Request) *http.Request { return r.WithContext(z0.WithActor(r.Context(), "admin")) }
	if len(opts) > 0 { // with a login
		admin = ownertest.Bearer("admin")
	}
	if err := ownertest.PutInForce(app, admin, rules); err != nil {
		t.Fatal(err)
	}
	return api{t: t, app: app}
}

func (a api) send(actor, method, path, body, ifMatch string) (int, string, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	if a.tokens && actor != "" {
		req.Header.Set("Authorization", "Bearer "+actor)
	} else {
		req = req.WithContext(z0.WithActor(req.Context(), actor))
	}
	w := httptest.NewRecorder()
	a.app.ServeHTTP(w, req)
	return w.Code, w.Body.String(), w.Header().Get("ETag")
}

// do is send for a request that needs no If-Match, or whose record the actor cannot read: a write then carries the first version,
// which z0 checks after the rule, so a refusal is the rule's and not the precondition's.
func (a api) do(actor, method, path, body string) (int, string) {
	tag := ""
	if method == "PATCH" || method == "DELETE" {
		tag = `"1"`
		if code, _, etag := a.send(actor, "GET", path, "", ""); code == 200 {
			tag = etag // the record as the actor reads it
		}
	}
	code, out, _ := a.send(actor, method, path, body, tag)
	return code, out
}

// create makes a record as the actor and returns its id.
func (a api) create(actor, path, body string) string {
	a.t.Helper()
	code, out := a.do(actor, "POST", path, body)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(out), &rec); err != nil || code != 201 {
		a.t.Fatalf("POST %s: %d %s", path, code, out)
	}
	return rec.ID
}

func (a api) status(actor, method, path, body string, want int) {
	a.t.Helper()
	if got, out := a.do(actor, method, path, body); got != want {
		a.t.Errorf("%s %s as %q: %d %s, want %d", method, path, actor, got, out, want)
	}
}

// refused is a write the table refuses on a record the actor can get: 403 that names the decision and the winning row
// (docs/policy-engine-draft.md §4); no row allows it, so the row is the default.
func (a api) refused(actor, method, path, body string) {
	a.t.Helper()
	code, out := a.do(actor, method, path, body)
	if code != 403 || !strings.Contains(out, `"decision":"team-doc"`) || !strings.Contains(out, `"row":"default"`) {
		a.t.Errorf("%s %s as %q: %d %s, want 403 by the default row of team-doc", method, path, actor, code, out)
	}
}

// world: mona manages team A; ann is a member of A and of B; bob is a member of A; dee is a member of B only; cy is in no team.
type world struct {
	api
	teamA, teamB, docA, docB, annOnA string
}

// eachWorld runs f on PostgreSQL (skipped when none answers) with a world of its own.
func eachWorld(t *testing.T, f func(t *testing.T, w world), opts ...z0.Option) {
	f(t, newWorld(t, postgres(t), opts...))
}

func newWorld(t *testing.T, store z0.Option, opts ...z0.Option) world {
	w := world{api: newAPI(t, store, opts...)}
	w.tokens = len(opts) > 0 // an app with WithAuth takes the actor as a token
	w.teamA = w.create("admin", "/teams", `{"name":"A"}`)
	w.teamB = w.create("admin", "/teams", `{"name":"B"}`)
	w.create("admin", "/memberships", `{"user":"mona","team_id":"`+w.teamA+`","role":"manager"}`)
	w.annOnA = w.create("admin", "/memberships", `{"user":"ann","team_id":"`+w.teamA+`"}`)
	w.create("admin", "/memberships", `{"user":"bob","team_id":"`+w.teamA+`"}`)
	w.create("admin", "/memberships", `{"user":"ann","team_id":"`+w.teamB+`"}`)
	w.create("admin", "/memberships", `{"user":"dee","team_id":"`+w.teamB+`"}`)
	w.docA = w.create("mona", "/docs", `{"title":"a","team_id":"`+w.teamA+`"}`)
	w.docB = w.create("ann", "/docs", `{"title":"b","team_id":"`+w.teamB+`"}`)
	return w
}

func TestAMemberReadsAndWritesTheDocsOfHerTeams(t *testing.T) {
	t.Parallel()
	eachWorld(t, func(t *testing.T, w world) {
		if code, body := w.do("ann", "GET", "/docs", ""); code != 200 || strings.Count(body, `"title"`) != 2 {
			t.Errorf("ann is a member of A and B and lists both docs: %d %s", code, body)
		}
		if code, body := w.do("bob", "GET", "/docs", ""); code != 200 || strings.Count(body, `"title"`) != 1 {
			t.Errorf("bob is a member of A only and lists one doc: %d %s", code, body)
		}
		w.status("bob", "PATCH", "/docs/"+w.docA, `{"title":"a2"}`, 200)
		w.status("bob", "POST", "/docs", `{"title":"new","team_id":"`+w.teamA+`"}`, 201)
		w.status("bob", "POST", "/docs", `{"title":"new","team_id":"`+w.teamB+`"}`, 403) // not a team of bob's
	})
}

func TestANonMemberSeesNothing(t *testing.T) {
	t.Parallel()
	eachWorld(t, func(t *testing.T, w world) {
		for _, who := range []string{"cy", "mona"} { // cy has no membership; mona is no member of B
			doc := w.docA
			if who == "mona" {
				doc = w.docB
			}
			w.status(who, "GET", "/docs/"+doc, "", 404)
		}
		if code, body := w.do("dee", "GET", "/docs", ""); code != 200 || strings.Contains(body, `"title":"a"`) {
			t.Errorf("dee lists only the docs of B: %d %s", code, body)
		}
		w.status("dee", "GET", "/docs/"+w.docA, "", 404)
		w.status("dee", "PATCH", "/docs/"+w.docA, `{"title":"x"}`, 404)
	})
}

func TestOnlyAManagerDeletes(t *testing.T) {
	t.Parallel()
	eachWorld(t, func(t *testing.T, w world) {
		w.refused("bob", "DELETE", "/docs/"+w.docA, "") // a member of A, no manager anywhere: reads the doc, may not delete it
		w.refused("ann", "DELETE", "/docs/"+w.docA, "")
		w.status("mona", "GET", "/docs/"+w.docB, "", 404)    // manages A only: the doc of B is not there for her
		w.status("mona", "DELETE", "/docs/"+w.docB, "", 404) // and not for her delete either
		w.status("mona", "DELETE", "/docs/"+w.docA, "", 204)
		w.status("mona", "GET", "/docs/"+w.docA, "", 404)
	})
}

// A member cannot undo the delete of a manager: the restore of a doc is the manager's, like its delete.
func TestOnlyAManagerRestores(t *testing.T) {
	t.Parallel()
	eachWorld(t, func(t *testing.T, w world) {
		w.status("mona", "DELETE", "/docs/"+w.docA, "", 204)
		restore := `{"operations":[{"resource":"docs","op":"restore","id":"` + w.docA + `","if_match":2}]}`
		w.refused("bob", "POST", "/batch", restore)
		w.status("dee", "POST", "/batch", restore, 404) // dee cannot get a doc of A
		w.status("mona", "POST", "/batch", restore, 200)
		w.status("bob", "GET", "/docs/"+w.docA, "", 200)
	})
}

// A team is its id, not its name: a member of another team that is called "A" too sees nothing of the docs of this one, in a list, a get, a
// filter or an order; and a patch that moves a doc to another team is judged on both teams.
func TestAMemberOfAnotherTeamOfTheSameNameSeesNothingAndNoWriteMovesADocAcrossTeams(t *testing.T) {
	t.Parallel()
	eachWorld(t, func(t *testing.T, w world) {
		other := w.create("admin", "/teams", `{"name":"A"}`)
		w.create("admin", "/memberships", `{"user":"zed","team_id":"`+other+`"}`)
		w.status("zed", "GET", "/docs/"+w.docA, "", 404)
		for _, q := range []string{"", "?team_id=" + w.teamA, "?sort=created_at", "?sort=-created_at"} {
			if code, body := w.do("zed", "GET", "/docs"+q, ""); code != 200 || strings.Contains(body, `"title"`) {
				t.Errorf("zed lists the docs of another team through %q: %d %s", q, code, body)
			}
		}
		w.status("bob", "PATCH", "/docs/"+w.docA, `{"team_id":"`+w.teamB+`"}`, 403) // the new team is not bob's
		w.status("ann", "PATCH", "/docs/"+w.docA, `{"team_id":"`+w.teamB+`"}`, 200) // ann is in both
		w.status("bob", "GET", "/docs/"+w.docA, "", 404)                            // and the doc is no longer bob's
	})
}

func TestALeaverIsRefusedAtOnce(t *testing.T) {
	t.Parallel()
	eachWorld(t, func(t *testing.T, w world) {
		w.status("bob", "GET", "/docs/"+w.docA, "", 200)
		w.status("admin", "PATCH", "/memberships/"+w.annOnA, `{"active":false}`, 200)
		w.status("ann", "GET", "/docs/"+w.docA, "", 404) // still a member of B, no longer of A
		w.status("bob", "GET", "/docs/"+w.docA, "", 200)
		// the memberships are the admin's: mona is refused a read (403), and a record she may not change is not there for her (404)
		w.status("mona", "GET", "/memberships/"+w.annOnA, "", 403)
		w.status("mona", "PATCH", "/memberships/"+w.annOnA, `{"role":"manager"}`, 404)
		w.status("mona", "DELETE", "/memberships/"+w.annOnA, "", 404)
		if id := w.create("admin", "/memberships", `{"user":"eve","team_id":"`+w.teamA+`","active":false}`); id == "" {
			t.Fatal("no id")
		}
		w.status("eve", "GET", "/docs/"+w.docA, "", 404) // an inactive membership is none
	})
}

func TestAnAgentActingForAMemberIsAllowedAsTheMember(t *testing.T) {
	t.Parallel()
	verify := func(_ context.Context, token string) (z0.Principal, error) {
		if person, ok := strings.CutSuffix(token, "-agent"); ok { // a key of kind agent: Actor is the person, Via the agent
			return z0.Principal{Actor: person, Via: token, Kind: z0.KindAgent, Audience: []string{resource}}, nil
		}
		return z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{resource}}, nil
	}
	eachWorld(t, func(t *testing.T, w world) {
		for _, who := range []string{"ann", "ann-agent"} {
			w.status(who, "GET", "/docs/"+w.docB, "", 200)
			w.status(who, "PATCH", "/docs/"+w.docB, `{"title":"b2"}`, 200)
			w.refused(who, "DELETE", "/docs/"+w.docB, "")
		}
		w.status("cy-agent", "GET", "/docs/"+w.docB, "", 404) // an agent has the rights of its person, and cy has none
		w.status("", "GET", "/docs", "", 401)
	}, z0.WithAuth(resource, verify, "https://idp.example.com"))
}

func TestTheEmptyActorIsRefused(t *testing.T) {
	t.Parallel()
	eachWorld(t, func(t *testing.T, w world) {
		w.status("", "GET", "/docs", "", 403)
		w.status("", "GET", "/docs/"+w.docA, "", 403)
		w.status("", "POST", "/docs", `{"title":"x","team_id":"`+w.teamA+`"}`, 403)
		w.status("", "GET", "/teams", "", 403)
		w.status("cy", "POST", "/teams", `{"name":"mine"}`, 403)
		w.status("", "POST", "/memberships", `{"user":"x","team_id":"`+w.teamA+`"}`, 403)
	})
}

// The trial login (MEMBERSHIPS_DEV_LOGIN): the bearer token names a user of the demo, any other name is refused, and a caller that is not on this
// machine, or that a proxy forwarded, is refused.
func TestTheTrialLoginServesOnlyThisMachine(t *testing.T) {
	t.Parallel()
	login, err := trialLogin("")
	if err != nil {
		t.Fatal(err)
	}
	a := newAPI(t, postgres(t), login...)
	do := func(remote, user string, hdr ...string) int {
		req := httptest.NewRequest("GET", "/memberships", nil)
		req.Host, req.RemoteAddr = "localhost", remote
		if user != "" {
			req.Header.Set("Authorization", "Bearer "+user)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Add(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		a.app.ServeHTTP(w, req)
		return w.Code
	}
	for _, c := range []struct {
		remote, user string
		hdr          []string
		want         int
	}{
		{"127.0.0.1:5000", "admin", nil, 200}, {"[::1]:5000", "admin", nil, 200}, {"127.0.0.1:5000", "mona", nil, 403}, {"127.0.0.1:5000", "", nil, 401},
		{"127.0.0.1:5000", "eve", nil, 401}, {"192.0.2.1:5000", "admin", nil, 403}, {"127.0.0.1:5000", "admin", []string{"X-Forwarded-For", "192.0.2.1"}, 403},
		{"127.0.0.1:5000", "admin", []string{"X-Forwarded-For", "", "X-Forwarded-For", "192.0.2.1"}, 403}, {"127.0.0.1:5000", "admin", []string{"Forwarded", ""}, 403}, {"127.0.0.1:5000", "admin", []string{"X-Real-IP", ""}, 403},
	} {
		if got := do(c.remote, c.user, c.hdr...); got != c.want {
			t.Errorf("%s as %q %v: %d, want %d", c.remote, c.user, c.hdr, got, c.want)
		}
	}
	if _, err := trialLogin("0.0.0.0:8080"); err == nil {
		t.Error("the trial login starts on a public address")
	}
}
