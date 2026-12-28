package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

// This file is a TRIAL login, never for a deployment. It asks for no password: whoever chooses a name is that person. It is off unless ORDERS_DEV_LOGIN is
// set, starts on this machine only and refuses a request that is not direct from it. In an app of your own the sign-in is contrib/identity
// (docs/identity.md), whose session takes the place of trialSession, or your own.

const (
	audience = "http://localhost:8080"
	cookie   = "__Host-z0_session"
)

// person is somebody who signs in, by the name the login takes: the bearer token of the API, and the link of the login page.
type person struct{ ID, Name, Does string }

var people = []person{
	{"alice", "Alice Nguyen", "writes orders"},
	{"bob", "Bob Keller", "writes orders too, and pays those of others"},
	{agent, "Alice's AI", "does what Alice may do, and may ask to change a rule"},
}

// agent is the AI agent of alice: its writes are hers, through it. The rows that let alice change the policy match it too, so its token is bound: it holds
// the scopes of the customers, the orders and the products, and agentScopes.
const agent = "alice-agent"

// agentScopes are what the agent needs of the policy to find a rule, write a version of it and ask for that to be put in force. It may try to put one in
// force itself: the row a-person-confirms of z0's first tables refuses it, as every AI, until a person has approved its request. It has no scope to vote.
var agentScopes = []string{"decisions:list", "decisions:read", "decisions:activate", "decision_versions:read", "decision_versions:create", "approval_requests:create"}

// trialScopes are the scopes of the app, the policy's among them: a person has every one (z0 checks a token that holds a name of the catalogue).
var trialScopes = sync.OnceValues(func() ([]string, error) { return z0.Scopes(schema.All) })

// trialVerify is who a token is: it believes whatever the caller writes. A token serves the API and its MCP server (/mcp), and the session of the pages.
func trialVerify(_ context.Context, token string) (z0.Principal, error) {
	i := slices.IndexFunc(people, func(p person) bool { return p.ID == token })
	if i < 0 {
		return z0.Principal{}, z0.ErrInvalidToken
	}
	p := z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{audience, audience + "/mcp"}, Claims: map[string]any{"name": people[i].Name}}
	if token == agent {
		p.Actor, p.Via, p.Kind = "alice", agent, z0.KindAgent
	}
	scopes, err := trialScopes()
	if err != nil {
		return z0.Principal{}, err
	}
	for _, s := range scopes {
		resource, _, _ := strings.Cut(s, ":")
		if p.Kind == z0.KindPerson || slices.Contains([]string{"customers", "orders", "products"}, resource) || slices.Contains(agentScopes, s) {
			p.Scopes = append(p.Scopes, s)
		}
	}
	return p, nil
}

// trialSession is the session of the pages: the cookie of the login page holds the name of the person, as a bearer token does.
var trialSession = z0.Session{Cookie: cookie, Verify: trialVerify, Login: "/login"}

var loginPage = template.Must(template.New("login").Parse(`<!doctype html><html lang="en"><meta name="viewport" content="width=device-width"><title>Who are you?</title>
<h1>Who are you?</h1><p>A trial: it asks for no password.</p>
<ul>{{range .People}}<li><a href="/login?as={{.ID}}&amp;return={{$.Return}}">{{.Name}}</a>, who {{.Does}}</li>{{end}}</ul></html>
`))

// pageOf is the page of this app that an address names, with what it asks, and /app for any other place: of an address of another host the path alone is left.
func pageOf(address string) string {
	u, err := url.Parse(address)
	if err != nil || path.Clean(u.Path) != u.Path || !strings.HasPrefix(u.Path+"/", "/app/") {
		return "/app"
	}
	return (&url.URL{Path: u.Path, RawQuery: u.RawQuery}).String()
}

// rules is who may do what, a table for each resource.
//
//go:embed rules.json
var rules []byte

// openShop is Alice's first day, done for her: as an owner she makes the rule of each resource, saves a version of it and puts that in force, as anybody does on
// the screen or through the API. A resource that has a rule in force is left as it is, so what she and Bob change stays. It takes two transactions, for one writes a
// record once; when it is stopped between them, the next start finds a rule with nothing in force, and saves a version again.
func openShop(ctx context.Context) error {
	var tables []struct {
		Name, Resource string
		Table          map[string]any
	}
	if err := json.Unmarshal(rules, &tables); err != nil {
		return err
	}
	alice, made := z0.As(z0.Principal{Actor: "alice", Kind: z0.KindPerson}), map[any]any{} // each new rule, by its id, with its version
	err := z0.Do(ctx, alice, func(tx z0.Tx) error {
		clear(made) // (a transaction may run again)
		for _, t := range tables {
			there, err := tx.List("decision", 1, z0.Eq("resource", t.Resource))
			if err != nil {
				return err
			}
			var rule map[string]any
			if len(there) == 0 {
				if rule, err = tx.Create("decision", map[string]any{"name": t.Name, "resource": t.Resource}); err != nil {
					return err
				}
			} else if rule = there[0]; rule["active_version_id"] != nil {
				continue
			}
			version, err := tx.Create("decision_version", map[string]any{"decision_id": rule["id"], "table": t.Table, "reason": "The rules of the trial"})
			if err != nil {
				return err
			}
			made[rule["id"]] = version["id"]
		}
		return nil
	})
	if errors.Is(err, z0.ErrForbidden) {
		return fmt.Errorf("alice puts the rules of the trial in force, so she has to be an owner: Z0_OWNER=alice,bob (%w)", err)
	}
	if err != nil || len(made) == 0 {
		return err
	}
	if err := z0.Do(ctx, alice, func(tx z0.Tx) error {
		for rule, version := range made {
			if _, err := tx.Action("decision", rule.(string), "activate", map[string]any{"active_version_id": version}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	log.Print("the rules of the trial are in force, as if alice had chosen them: rules.json")
	return nil
}

// loginRoutes are the way in and out of the trial: /login offers these people and signs in the one who is chosen, a POST to /logout ends the session. start, when there is one,
// is run before anybody comes in.
func loginRoutes(people []person, start func(context.Context) error) z0.Option {
	set := func(w http.ResponseWriter, value string, age int) {
		http.SetCookie(w, &http.Cookie{Name: cookie, Value: value, Path: "/", MaxAge: age, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	login := func(w http.ResponseWriter, r *http.Request) {
		who, back := r.URL.Query().Get("as"), pageOf(r.URL.Query().Get("return"))
		if !slices.ContainsFunc(people, func(p person) bool { return p.ID == who }) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = loginPage.Execute(w, map[string]any{"People": people, "Return": back})
			return
		}
		set(w, who, 8*3600)
		http.Redirect(w, r, back, http.StatusSeeOther) // #nosec G710 -- back is /app or a path under it (pageOf), so it stays on this host
	}
	logout := func(w http.ResponseWriter, r *http.Request) {
		set(w, "", -1)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}
	_, o := z0.WithPlugin(z0.Plugin{Name: "trial_login", Start: start, Routes: []z0.Route{
		{Method: http.MethodGet, Path: "/login", ID: "get_login", Summary: "Choose who you are", Public: true, Handler: http.HandlerFunc(login)},
		{Method: http.MethodPost, Path: "/logout", ID: "post_logout", Summary: "End the session", Public: true, Handler: http.HandlerFunc(logout)},
	}})
	return o
}

// trialLogin is the trial login of ORDERS_DEV_LOGIN: it refuses to start unless the app listens on this machine only (Z0_LISTEN, empty is
// localhost:8080), and it refuses every request that is not from this machine or that carries a forwarding header.
func trialLogin(listen string) ([]z0.Option, error) {
	if listen != "" {
		host, _, err := net.SplitHostPort(listen)
		if err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
			return nil, fmt.Errorf("ORDERS_DEV_LOGIN signs in anyone who names alice or bob: Z0_LISTEN=%q is not a loopback address; unset the variable or listen on 127.0.0.1", listen)
		}
	}
	return []z0.Option{loginRoutes(people, openShop), z0.WithAuth(audience, trialVerify, "https://idp.invalid"), z0.WithMiddleware(thisMachineOnly)}, nil
}

var errNotHere = errors.New("the trial login serves only a caller on this machine, direct")

// thisMachineOnly refuses a caller that is not on this machine and any request that carries a forwarding header: behind a reverse proxy on the
// same host every caller would look local. A proxy or a tunnel that adds none of these headers is not seen, and whoever reaches it signs in as
// alice: never put one in front of the trial login.
func thisMachineOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		forwarded := slices.ContainsFunc([]string{"Forwarded", "X-Forwarded-For", "X-Real-IP"}, func(h string) bool { return len(r.Header.Values(h)) > 0 }) // an empty one too
		if err != nil || !net.ParseIP(host).IsLoopback() || forwarded {
			http.Error(w, errNotHere.Error(), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
