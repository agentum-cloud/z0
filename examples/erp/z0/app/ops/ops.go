// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package ops is the operations of the ERP: sales (a quote's discount approval, case 1; the shop's orders, paid, shipped and invoiced in one run,
// case 17), purchasing (a requisition, its purchase order and the match of the vendor's bill against the order and the receipts, line by line,
// case 2), stock (the moves, the stored level and the reorder when the level is crossed, case 3) and contracts (approval, e-signature and
// renewal, case 12). Who may do what, and the flows, are seed/ops.json; the values no writer chooses (a line's price, an order's total, a
// payment's amount, a stock level) are ops.sql, the SQL of [Plugin]. The one logic in Go is the Hook of a stock move (stock.go); the handler ops
// (here) is the integration with the three outside parties: the payment gateway, the carrier and the e-signature service.
package ops

import (
	"bytes"
	"context"
	_ "embed" // ops.sql
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/agentum-cloud/z0"
)

// Plugin is the ops module's plugin: its SQL and the handler named ops, which sends a new payment intent to the gateway, a new shipment to the
// carrier and a new signature request to the e-signature service, at the address the party's record party_connection holds, and marks the
// record sent with the party's reference. The party deduplicates by the key it is given (the record's id), so a delivery that comes again
// sends nothing twice.
func Plugin() z0.Option {
	var h z0.Handler
	h, opt := z0.WithPlugin(z0.Plugin{Name: "ops", SQL: func([]z0.Interface) (string, error) { return sqlText, nil }, Handler: z0.Handler{
		Resources: []string{"payment_intent", "shipment", "signature_request"}, Runners: 8, Attempts: 10, Lease: time.Minute,
		Match: func(_ context.Context, r z0.Request) []string {
			if r.Op == z0.OpCreate {
				return []string{"send"}
			}
			return nil
		},
		Func: func(ctx context.Context, _ http.Handler, e z0.Event) error { return send(ctx, h, e) },
	}})
	return opt
}

// sqlText is the module's one SQL file: the values the database gives (the price of a line, the total of an order, the amount of a payment, the
// stock on hand), which every writer obeys.
//
//go:embed ops.sql
var sqlText string

// parties are the outside party each resource of the handler is sent to.
var parties = map[string]string{"payment_intent": "gateway", "shipment": "carrier", "signature_request": "esign"}

// PartyConnection is where the handler ops sends a party's records, and who that party is when it calls back. A URL the server calls is an SSRF
// surface and the caller is who may capture a payment, deliver a shipment or sign a contract, so only the owner writes it: the seed has no table
// for it (closed), and the owner puts in force the row that names them (a seed cannot name the owners).
type PartyConnection struct{ z0.Schema }

// Fields of a connection.
func (PartyConnection) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("party").Values("gateway", "carrier", "esign").Unique().Filter(),
		z0.URL("url").Comment("The address the party's records are posted to."),
		z0.String("caller").MaxLen(64).Optional().Comment("The user id of the party's machine client, which calls back (a capture, a delivery, a signature)."),
	}
}

// Message is what a party is sent: Key is the id of the record (the party's idempotency key), Amount the payment's.
type Message struct {
	Key    string `json:"key"`
	Party  string `json:"party"`
	Amount string `json:"amount,omitempty"`
}

// Answer is what a party answers: its reference, and for a payment the instant its link expires.
type Answer struct {
	Ref       string `json:"ref"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// send reads the new record and the party's address in one Do, posts the message outside any transaction, and marks the record sent with the
// party's reference in a second Do. A record that is no longer pending (a redelivery after the mark) sends nothing.
func send(ctx context.Context, h z0.Handler, e z0.Event) error {
	as := z0.AsHandler(h)
	party := parties[e.Resource]
	var m Message
	var url string
	err := z0.Do(ctx, as, func(tx z0.Tx) error {
		url = ""
		rec, ok, err := tx.Get(e.Resource, e.RecordID)
		if err != nil || !ok || rec["status"] != "pending" {
			return err
		}
		conns, err := tx.List("party_connection", 1, z0.Eq("party", party))
		if err != nil {
			return err
		}
		if len(conns) == 0 {
			return fmt.Errorf("the app has no %s connection", party) // retried: the record waits for the owner's connection
		}
		m = Message{Key: e.RecordID, Party: party}
		m.Amount, _ = rec["amount"].(string)
		url, _ = conns[0]["url"].(string)
		return nil
	})
	if err != nil || url == "" {
		return err
	}
	a, err := post(ctx, url, m)
	if err != nil {
		return err
	}
	return z0.Do(ctx, as, func(tx z0.Tx) error {
		rec, ok, err := tx.Get(e.Resource, e.RecordID)
		if err != nil || !ok || rec["status"] != "pending" {
			return err
		}
		in := map[string]any{"ref": a.Ref}
		if a.ExpiresAt != "" {
			in["expires_at"] = a.ExpiresAt
		}
		_, err = tx.Action(e.Resource, e.RecordID, "mark_sent", in)
		return err
	})
}

// maxAnswer bounds what post reads of a party's answer, a reference and an instant.
const maxAnswer = 64 << 10

// client posts to the parties. It never follows a redirect: a 3xx is the last response, which post refuses, so a moved or compromised party
// cannot send the server's request, its body and its key, anywhere else. It gives up after 30 s, the body included. It has no private-address
// dialer: the owner, who alone writes the address, may host a party on a private network.
var client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// post sends m to the party at url and answers the party's answer.
func post(ctx context.Context, url string, m Message) (Answer, error) {
	var a Answer
	body, err := json.Marshal(m)
	if err != nil {
		return a, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return a, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", m.Key)
	res, err := client.Do(req) // #nosec G107 G704 -- the address is the record party_connection, which only the owner writes; no redirect is followed
	if err != nil {
		return a, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return a, fmt.Errorf("the %s answered %d", m.Party, res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(&a); err != nil {
		return a, fmt.Errorf("the %s's answer: %w", m.Party, err)
	}
	if a.Ref == "" {
		return a, fmt.Errorf("the %s answered no reference", m.Party)
	}
	return a, nil
}
