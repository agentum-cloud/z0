// Command memberships serves teams, their memberships and the docs of a team: who is who is data of the application, and who may do what is
// data too, which an owner puts in force: a new one is closed.
package main

import (
	"fmt"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/memberships/z0/schema"
)

//go:generate go tool z0 generate ./z0/schema

func main() {
	opts, err := options()
	if err != nil {
		fmt.Fprintln(os.Stderr, "memberships:", err)
		os.Exit(2)
	}
	z0.Run(schema.All, opts...)
}

// options is, only when MEMBERSHIPS_DEV_LOGIN is set, the trial login of dev.go.
func options() ([]z0.Option, error) {
	if os.Getenv("MEMBERSHIPS_DEV_LOGIN") == "" {
		return nil, nil // no login: a request with no user is refused (put z0.WithAuth here in a real application)
	}
	return trialLogin(os.Getenv("Z0_LISTEN"))
}
