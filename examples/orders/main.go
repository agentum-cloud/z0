// Command orders serves the resources of its schema package. Who may do what is data in its database, which an owner puts in force: the program brings none, so
// a new one is closed until somebody has chosen (README.md).
package main

import (
	"fmt"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

//go:generate go tool z0 generate ./z0/schema

func main() {
	opts, err := options(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "orders:", err)
		os.Exit(2)
	}
	z0.Run(schema.All, opts...)
}

// options is, only when ORDERS_DEV_LOGIN is set, the trial login of dev.go with the screens of screens.go, which need somebody signed in.
// It reads the environment through getenv (os.Getenv in main), so a test gives it its own.
func options(getenv func(string) string) ([]z0.Option, error) {
	if getenv("ORDERS_DEV_LOGIN") == "" {
		return nil, nil // no login: a request with no user is refused (put z0.WithAuth here in a real application)
	}
	login, err := trialLogin(getenv("Z0_LISTEN"))
	if err != nil {
		return nil, err
	}
	pages, err := screens(schema.All, trialSession)
	if err != nil {
		return nil, err
	}
	return append(login, pages), nil
}
