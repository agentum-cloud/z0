// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command app is the application the end-to-end tests start as a process: one resource, ticket, on a memory store or on PostgreSQL (DATABASE_URL).
// E2E_BASE_PATH is the prefix a reverse proxy in front of it removes.
package main

import (
	"os"

	"github.com/agentum-cloud/z0"
)

// Ticket is a work item.
type Ticket struct{ z0.Schema }

// Fields lists the fields of a ticket.
func (Ticket) Fields() []z0.Field {
	return []z0.Field{
		z0.String("title").MinLen(3).MaxLen(20),
		z0.Enum("status").Values("open", "closed").Default("open").Optional().Filter(),
		z0.Int("priority").Min(1).Max(5).Default(3).Optional(),
		z0.Email("reporter").MaxLen(30).Optional(),
		z0.Bool("done").Default(false).Optional(),
	}
}

func main() { z0.Run([]z0.Interface{Ticket{}}, z0.WithBasePath(os.Getenv("E2E_BASE_PATH"))) }
