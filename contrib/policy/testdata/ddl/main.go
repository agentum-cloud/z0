package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
)

func main() {
	s, err := policy.Schemas(nil)
	if err != nil {
		panic(err)
	}
	z0.Run(s, policy.Options()...)
}
