package main

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// This file is a TRIAL login, never for a deployment. It asks for no password: whoever chooses a name is that person. It is off unless DEV_LOGIN=1, starts on
// this machine only and refuses a request that is not direct from it. In an app of your own the sign-in is contrib/identity (docs/identity.md), whose session
// takes the place of the one in main.go, or your own.

const (
	address = "http://localhost:8080"
	cookie  = "__Host-z0_session"
)

// person is somebody of the shop, by the name the login takes.
type person struct{ ID, Name, Does string }

var people = []person{
	{"ann", "Ann Kowalska", "repairs the bikes"},
	{"ben", "Ben Okafor", "is at the front desk"},
	{"kim", "Kim Larsen", "does the books, and has no rule about repairs"},
}

func trialVerify(_ context.Context, token string) (z0.Principal, error) {
	i := slices.IndexFunc(people, func(p person) bool { return p.ID == token })
	if i < 0 {
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{address}, Claims: map[string]any{"name": people[i].Name}}, nil
}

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

func login(w http.ResponseWriter, r *http.Request) {
	who, back := r.URL.Query().Get("as"), pageOf(r.URL.Query().Get("return"))
	if _, err := trialVerify(r.Context(), who); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = loginPage.Execute(w, map[string]any{"People": people, "Return": back})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookie, Value: who, Path: "/", MaxAge: 8 * 3600, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, back, http.StatusSeeOther) // #nosec G710 -- back is /app or a path under it (pageOf), so it stays on this host
}

func logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookie, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// loginRoutes are the way in and out of the trial.
func loginRoutes() z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: "trial_login", Routes: []z0.Route{
		{Method: http.MethodGet, Path: "/login", ID: "get_login", Summary: "Choose who you are", Public: true, Handler: http.HandlerFunc(login)},
		{Method: http.MethodPost, Path: "/logout", ID: "post_logout", Summary: "End the session", Public: true, Handler: http.HandlerFunc(logout)},
	}})
	return o
}

// trialLogin is the options of the trial. It refuses to start without DEV_LOGIN=1, and on an address that other machines reach.
func trialLogin(getenv func(string) string) ([]z0.Option, error) {
	if getenv("DEV_LOGIN") != "1" {
		return nil, errors.New("this example has a trial login with no password alone: start it with DEV_LOGIN=1, on your own machine")
	}
	if listen := getenv("Z0_LISTEN"); listen != "" {
		host, _, err := net.SplitHostPort(listen)
		if err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
			return nil, fmt.Errorf("DEV_LOGIN signs in anyone who chooses a name: Z0_LISTEN=%q is not a loopback address; listen on 127.0.0.1", listen)
		}
	}
	return []z0.Option{loginRoutes(), z0.WithAuth(address, trialVerify, "https://idp.invalid"), z0.WithMiddleware(thisMachineOnly)}, nil
}

// thisMachineOnly refuses a caller that is not on this machine, and a request with a forwarding header: behind a proxy here every caller looks local. A proxy or a
// tunnel that adds none is not seen, so never put one in front of the trial login.
func thisMachineOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		forwarded := slices.ContainsFunc([]string{"Forwarded", "X-Forwarded-For", "X-Real-IP"}, func(h string) bool { return len(r.Header.Values(h)) > 0 })
		if err != nil || !net.ParseIP(host).IsLoopback() || forwarded {
			http.Error(w, "the trial login serves only a caller on this machine, direct", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
