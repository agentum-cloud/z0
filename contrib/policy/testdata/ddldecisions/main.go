// Command ddldecisions prints the DDL of the app of the decision tables alone: go run ./testdata/ddldecisions ddl > testdata/schema_decisions.sql
package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
)

func main() {
	s, opts, err := policy.Decisions(nil)
	if err != nil {
		panic(err)
	}
	z0.Run(s, opts...)
}
