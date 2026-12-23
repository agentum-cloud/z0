// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// sessionNote is an app's resource that names a session.
type sessionNote struct{ z0.Schema }

func (sessionNote) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(100)} }
func (sessionNote) Edges() []z0.Edge   { return []z0.Edge{z0.To("session", Session{})} }

// The start refuses an app whose schema names a session, naming the field and why (session_settle ends a session outside the reference
// check); the module's own token, whose live rows session_settle reads, is no such edge, so the module's schemas start.
func TestTheStartRefusesAnEdgeToSession(t *testing.T) {
	t.Parallel()
	m, err := New(context.Background(), nil, Config{Prefix: "/auth", Resource: "https://api.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if _, err := SQL(m.Resources()); err != nil {
		t.Fatalf("the module's own schemas are refused: %v", err)
	}
	_, err = NewApp(append(m.Resources(), sessionNote{}), m.Plugin())
	if err == nil || !strings.Contains(err.Error(), "session_note.session_id") || !strings.Contains(err.Error(), "outside the reference check") {
		t.Fatalf("an app with an edge to session: %v, want the refusal naming session_note.session_id", err)
	}
}
