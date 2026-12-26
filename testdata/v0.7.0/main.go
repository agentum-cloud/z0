// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The program that made the databases of this directory with the release v0.7.0 of z0, which keeps no table z0_known: an application of its own
// resource harbour, and the module crew of two resources, sailor and lookout. It is built in a worktree of the tag, never here:
//
//	git worktree add --detach $W v0.7.0 && mkdir $W/cmd/fixture && cp testdata/v0.7.0/main.go $W/cmd/fixture && cd $W
//	go run ./cmd/fixture ddl >ddl.sql                               # the tables of both, which every database below was made with
//	Z0_OWNER=ann go run ./cmd/fixture start                         # alone.sql: the application was installed without the module
//	Z0_OWNER=ann CREW=1 go run ./cmd/fixture start                  # tried.sql: alone.sql, then a start with the module, refused
//	Z0_OWNER=ann CREW=1 LOOKOUT=closed go run ./cmd/fixture start   # half.sql: alone.sql, then a start with the module without a table of lookout, refused
//	Z0_OWNER=ann CREW=1 LOOKOUT=closed go run ./cmd/fixture start   # listed.sql: installed with that module
//	go run ./cmd/fixture start                                      # ownerless.sql: installed without the module, and nobody was declared an owner
//
// Each .sql but ddl.sql holds the INSERT lines of `pg_dump --data-only --column-inserts` after that start.
package main

import (
	"fmt"
	"os"

	"github.com/agentum-cloud/z0"
)

type Harbour struct{ z0.Schema }

func (Harbour) Fields() []z0.Field { return []z0.Field{z0.String("n").MaxLen(20)} }

type Sailor struct{ z0.Schema }

func (Sailor) Fields() []z0.Field { return []z0.Field{z0.String("n").MaxLen(20)} }

type Lookout struct{ z0.Schema }

func (Lookout) Fields() []z0.Field { return []z0.Field{z0.String("n").MaxLen(20)} }

func table(name string) string {
	return `{"name":"` + name + `s","resource":"` + name + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}}`
}

func main() {
	opts := []z0.Option{z0.WithSeed([]byte("[" + table("harbour") + "]"))}
	if os.Getenv("CREW") != "" || os.Args[1] == "ddl" {
		p := z0.Plugin{Name: "crew", Schemas: []z0.Interface{Sailor{}, Lookout{}}, Seed: []byte("[" + table("sailor") + "," + table("lookout") + "]"),
			Handler: z0.Handler{Needs: []z0.Need{{Resource: "sailor", Op: z0.OpCreate}}}}
		if os.Getenv("LOOKOUT") == "closed" {
			p.Seed = []byte("[" + table("sailor") + "]")
		}
		_, o := z0.WithPlugin(p)
		opts = append(opts, o)
	}
	if os.Args[1] == "ddl" {
		z0.Run([]z0.Interface{Harbour{}}, opts...)
		return
	}
	a, err := z0.New([]z0.Interface{Harbour{}}, opts...)
	if err != nil {
		fmt.Fprintln(os.Stderr, "refused:", err)
		return
	}
	a.Close()
}
