// Command memberships serves teams, their memberships and the docs of a team: who is who is data of the application.
package main

import (
	"net"
	"net/http"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/memberships/z0/schema"
)

//go:generate go tool z0 generate ./z0/schema

func main() { z0.Run(schema.All, z0.WithMiddleware(devLogin)) }

// devLogin is a demo login of two users, from the header X-Dev-User: it believes whatever the caller writes, so it serves only a
// caller on this machine, and never behind a reverse proxy: every caller there comes from this machine, so anyone could send
// X-Dev-User: admin. A real application puts z0.WithAuth here, and z0.WithActor is then called by z0 from the verified token.
func devLogin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || !net.ParseIP(host).IsLoopback() {
			http.Error(w, "the dev login serves only this machine", http.StatusForbidden)
			return
		}
		switch user := r.Header.Get("X-Dev-User"); user {
		case "admin", "mona":
			r = r.WithContext(z0.WithActor(r.Context(), user))
		case "":
			// no header: no actor, which every rule of this application refuses
		default:
			http.Error(w, "unknown user", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
