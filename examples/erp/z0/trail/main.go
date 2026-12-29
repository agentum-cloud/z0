// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command trail prints the function and the triggers by which contrib/audit keeps who changed what, one for each resource of the modules under z0/app. README.md applies it after
// the tables, and again after a change of a resource: what it prints may be applied any number of times.
package main

import (
	"fmt"
	"log"

	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/examples/erp/z0/app"
)

func main() {
	sql, err := audit.SQL(app.Audited())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(sql)
}
