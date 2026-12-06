// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package flow is the life of one record from end to end: a purchase order whose status moves (new, paid, shipped, cancelled), a policy
// (data) that says who may make each move and so which controls an actor sees, and two handlers that react to the move "pay": one charges a
// provider and writes the receipt back, one sends a notice. Each step of a handler has a key (Event.ID:handler:step), so delivery
// that repeats, or a handler that stops half way, never does an effect twice (docs/lifecycle.md, docs/outbox.md).
package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/agentum-cloud/z0"
)

// The actors. A token is its actor's id, to keep the example short: a real Verifier checks a signature.
const (
	Clerk   = "clara"    // creates, ships and cancels: a demo shortcut, see Order's Policy
	Manager = "mona"     // the same, and pays (never an order they created themselves)
	Admin   = "ada"      // reopens
	Bot     = "flow-bot" // the handlers' actor: never a token, they act as Bot through z0.WithActor
)

// API is the audience of the tokens.
const API = "https://api.example.com"

// policyScopes are the scopes a person needs to change the policy; a login has every scope here.
var policyScopes = []string{"decisions:read", "decisions:create", "decisions:update", "decisions:delete", "decision_versions:read", "decision_versions:create",
	"decision_versions:update", "decision_versions:delete", "decision_versions:discard", "decision_versions:activate", "decision_approvals:read",
	"decision_approvals:create", "decision_approvals:delete"}

// Verify is the Verifier of a TRIAL: the token is the actor, which anyone can write, so never serve it to anyone you do not trust. A real Verifier
// checks a signature. The three are persons, so they can change the policy (the owners of the engine name two of them).
func Verify(_ context.Context, token string) (z0.Principal, error) {
	switch token {
	case Clerk, Manager, Admin:
		return z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{API}, Scopes: policyScopes}, nil
	}
	return z0.Principal{}, z0.ErrInvalidToken
}

// Order is a purchase order. Its status moves only by the moves below, in the order they allow.
type Order struct{ z0.Schema }

// Fields lists the fields of an order. A visitor reads the status only because Public says so.
func (Order) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(20),
		z0.Int("total"), // in cents
		z0.Enum("status").Values("new", "paid", "shipped", "cancelled").Default("new").Strict(),
		z0.String("cancel_reason").MaxLen(200).Optional(),
		z0.String("receipt").MaxLen(100).Optional(), // written back by the handler charge
	}
}

// Moves lists the named steps of the status.
func (Order) Moves() []z0.Move {
	return []z0.Move{
		z0.MoveTo("pay", "status", "paid").From("new").HighImpact(),
		z0.MoveTo("ship", "status", "shipped").From("paid"),
		z0.MoveTo("cancel", "status", "cancelled").From("new", "paid").Input("cancel_reason"),
		z0.MoveAny("reopen", "status"),
	}
}

// Public is the key of a visitor: they may get one order (the status page), nothing else.
func (Order) Public() []z0.Op { return []z0.Op{z0.OpGet} }

// The rule of Order and Ledger is data: policy/seed.json, put in force at the first start (a visitor gets one order; the clerk and the manager create,
// ship and cancel; the manager pays, never an order they created; the admin reopens; the handlers' actor writes the receipt back and no other field).
// Clerk and Manager are named in the seed here only to keep the demo short. An app of your own keeps who is who in a membership resource, so a
// person changes role without a deploy (docs/who-is-who.md).

// Policy is a stub: the declaration of Public() asks the resource for a Policy(), and the engine decides every request of the app. It refuses
// everything, so an app that does not wire the engine has this resource closed.
func (Order) Policy() z0.Rule {
	return func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Deny(), nil }
}

// Ledger is a resource with no Public: a visitor is refused at the door (401), though its row allows all.
type Ledger struct{ z0.Schema }

// Fields lists the fields of a ledger entry.
func (Ledger) Fields() []z0.Field { return []z0.Field{z0.String("note").MaxLen(100)} }

// All is the schema of the app.
var All = []z0.Interface{Order{}, Ledger{}}

// engine is the resources and the options of the policy: the first start puts the tables of policy/seed.json in force, beside those of the
// decisions themselves, which the owners manage.
func engine() ([]z0.Interface, []z0.Option, error) {
	seed, err := os.ReadFile("policy/seed.json")
	if err != nil {
		return nil, nil, err
	}
	return All, []z0.Option{z0.WithDecisionTables([]string{Manager, Admin}), z0.WithSeed(seed)}, nil
}

// Schemas are All and the resources of the policy engine.
func Schemas() ([]z0.Interface, error) {
	schemas, _, err := engine()
	return schemas, err
}

// Options are the options of the app: the tokens, visitors, and the two handlers of the resource "order".
func Options(fx *Effects) ([]z0.Option, error) {
	opts := []z0.Option{
		z0.WithAuth(API, Verify, "https://idp.example.com"),
		z0.WithAnonymous(),
		z0.WithHandler(z0.Handler{Name: "charge", Func: fx.Charge, Resources: []string{"order"}}),
		z0.WithHandler(z0.Handler{Name: "notify", Func: fx.Notify, Resources: []string{"order"}}),
	}
	if os.Getenv("Z0_STORE") == "memory" {
		slog.Warn("flow: Z0_STORE=memory: the policy is read from policy/seed.json, which the memory store does not run, so every resource is closed; use PostgreSQL")
	}
	_, eng, err := engine()
	return append(opts, eng...), err
}

// Provider is the payment provider: it is given the key of the step and must answer a key it has seen with the answer it gave.
type Provider func(ctx context.Context, key string, cents int64) (receipt string, err error)

// Effects is what the handlers did and need. Rows is the handler's own table of finished steps, keyed by step: a real handler keeps
// it in its database, in the transaction of its effect where it can.
type Effects struct {
	Provider Provider
	// BeforeStore, when it returns an error, stops a step after its effect and before its row is kept: a crash at the worst moment.
	BeforeStore func(key string) error
	Sent        atomic.Int64 // notices sent

	mu   sync.Mutex
	rows map[string]string
}

// Step does do once for key: the stored answer if the step is finished, else do, then the answer is kept.
// ponytail: two deliveries of one event at the same time may both run do; two instances may run one event at once after a lease ends; a database row with a unique key closes it.
func (f *Effects) Step(key string, do func() (string, error)) (string, error) {
	f.mu.Lock()
	v, ok := f.rows[key]
	f.mu.Unlock()
	if ok {
		return v, nil
	}
	v, err := do()
	if err != nil {
		return "", err
	}
	if f.BeforeStore != nil {
		if err := f.BeforeStore(key); err != nil {
			return "", err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rows == nil {
		f.rows = map[string]string{}
	}
	f.rows[key] = v
	return v, nil
}

// Charge is the handler of the move "pay": step 1 asks the provider (key Event.ID:charge:1), step 2 writes the receipt back to the
// order through the API as Bot (key Event.ID:charge:2). A failure of either returns the error: the event is delivered again, and the
// steps that are finished are not done again.
//
// The receipt is written at the version the order has when the handler reads it, not the version of the event: the order may move on (a
// clerk ships it) while the provider is down and the event waits. If it moves after the read, the write is a 412, and a conflict is a
// retry, never "done": the error brings the event again, which reads the order again and keeps the receipt (the step is finished).
func (f *Effects) Charge(ctx context.Context, api http.Handler, e z0.Event) error {
	if e.Move != "pay" || e.Actor == Bot {
		return nil
	}
	o, err := readOrder(ctx, api, e.RecordID)
	if err != nil {
		return err
	}
	key := e.ID + ":charge:1"
	receipt, err := f.Step(key, func() (string, error) { return f.Provider(ctx, key, o.Total) })
	if err != nil {
		return err
	}
	if o.Receipt == receipt { // an earlier delivery wrote it: the version has moved, and another If-Match under the key is 422 key_reused
		return nil
	}
	code, body := call(ctx, api, "PATCH", "/orders/"+e.RecordID, `{"receipt":"`+receipt+`"}`, map[string]string{
		"If-Match":        fmt.Sprintf(`"%d"`, o.Version),
		"Idempotency-Key": e.ID + ":charge:2",
	})
	if code/100 != 2 {
		return fmt.Errorf("write the receipt: %d %s", code, body)
	}
	return nil
}

type orderNow struct {
	Total, Version int64
	Receipt        string
}

func readOrder(ctx context.Context, api http.Handler, id string) (o orderNow, err error) {
	code, body := call(ctx, api, "GET", "/orders/"+id, "", nil)
	if code != http.StatusOK || json.Unmarshal([]byte(body), &o) != nil {
		return o, fmt.Errorf("read the order: %d %s", code, body)
	}
	return o, nil
}

// Notify is the second handler of the move "pay": one step (key Event.ID:notify:1) that counts a notice.
func (f *Effects) Notify(_ context.Context, _ http.Handler, e z0.Event) error {
	if e.Move != "pay" {
		return nil
	}
	_, err := f.Step(e.ID+":notify:1", func() (string, error) {
		f.Sent.Add(1)
		return "sent", nil
	})
	return err
}

func call(ctx context.Context, api http.Handler, method, path, body string, hdr map[string]string) (int, string) {
	req := httptest.NewRequestWithContext(z0.WithActor(ctx, Bot), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}
