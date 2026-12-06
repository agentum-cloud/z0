// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore

import (
	"fmt"
	"slices"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// rowKey names a row of the outbox: a write leaves one per handler.
type rowKey struct{ id, handler string }

// outbox is the rows by (id, handler) and their keys in the order they were written, which breaks a tie of due times.
type outbox struct {
	rows  map[rowKey]model.Message
	order []rowKey
}

// put sets the row and takes it back at rollback.
func (tx *memTx) put(m model.Message) {
	k := rowKey{m.ID, m.Handler}
	prev, had := tx.s.outbox.rows[k]
	tx.undos = append(tx.undos, func() {
		if had {
			tx.s.outbox.rows[k] = prev
		} else {
			delete(tx.s.outbox.rows, k)
			tx.s.outbox.order = slices.DeleteFunc(tx.s.outbox.order, func(o rowKey) bool { return o == k })
		}
	})
	if !had {
		tx.s.outbox.order = append(tx.s.outbox.order, k)
	}
	tx.s.outbox.rows[k] = m
}

func (tx *memTx) Enqueue(m model.Message) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	if _, ok := tx.s.outbox.rows[rowKey{m.ID, m.Handler}]; ok {
		return fmt.Errorf("memstore: the message %q exists for the handler %q", m.ID, m.Handler)
	}
	if err := model.CheckTags(m.Tags); err != nil {
		return err
	}
	m.Status, m.Attempts, m.Due = model.MsgPending, 0, m.At
	if len(m.Tags) == 0 { // nil for none, as PostgreSQL reads NULL
		m.Tags = nil
	} else {
		m.Tags = slices.Clone(m.Tags)
	}
	tx.put(m)
	return nil
}

func (tx *memTx) Claim(runner, handler string, now time.Time, lease time.Duration) (model.Message, bool, error) {
	if !tx.write {
		return model.Message{}, false, model.ErrReadOnly
	}
	var best *model.Message
	for _, k := range tx.s.outbox.order {
		m := tx.s.outbox.rows[k]
		if m.Handler != handler || m.LastError == model.MatchFailedError {
			continue
		}
		if m.Status == model.MsgPending && !m.Due.After(now) || m.Status == model.MsgClaimed && !m.ClaimedUntil.After(now) {
			if best == nil || m.Due.Before(best.Due) {
				best = &m
			}
		}
	}
	if best == nil {
		return model.Message{}, false, nil
	}
	m := *best
	m.Status, m.ClaimedBy, m.ClaimedUntil, m.Attempts = model.MsgClaimed, runner, now.Add(lease), m.Attempts+1
	tx.put(m)
	return copyOut(m), true, nil
}

// copyOut is the row as it leaves the store: its tags are a copy, so a handler that changes them changes nothing stored.
func copyOut(m model.Message) model.Message {
	m.Tags = slices.Clone(m.Tags)
	return m
}

// held is the row when it is claimed by runner.
func (tx *memTx) held(id, handler, runner string) (model.Message, bool, error) {
	if !tx.write {
		return model.Message{}, false, model.ErrReadOnly
	}
	m, ok := tx.s.outbox.rows[rowKey{id, handler}]
	return m, ok && m.Status == model.MsgClaimed && m.ClaimedBy == runner, nil
}

// Done delivers the row whoever holds it, unless it is delivered already (see the PostgreSQL store).
func (tx *memTx) Done(id, handler, _ string) (bool, error) {
	if !tx.write {
		return false, model.ErrReadOnly
	}
	m, ok := tx.s.outbox.rows[rowKey{id, handler}]
	if !ok || m.Status == model.MsgDelivered {
		return false, nil
	}
	m.Status, m.ClaimedBy, m.ClaimedUntil = model.MsgDelivered, "", time.Time{}
	tx.put(m)
	return true, nil
}

func (tx *memTx) Retry(id, handler, runner string, due time.Time, lastErr string) (bool, error) {
	m, ok, err := tx.held(id, handler, runner)
	if !ok {
		return false, err
	}
	m.Status, m.Due, m.ClaimedBy, m.ClaimedUntil, m.LastError = model.MsgPending, due, "", time.Time{}, model.HandlerError(lastErr)
	tx.put(m)
	return true, nil
}

// Wait gives the attempt of the claim back: the handler asked to be called again at due, which is no failure.
func (tx *memTx) Wait(id, handler, runner string, due time.Time) (bool, error) {
	m, ok, err := tx.held(id, handler, runner)
	if !ok {
		return false, err
	}
	m.Status, m.Due, m.ClaimedBy, m.ClaimedUntil, m.Attempts = model.MsgPending, due, "", time.Time{}, m.Attempts-1
	tx.put(m)
	return true, nil
}

func (tx *memTx) Bury(id, handler, runner, lastErr string) (bool, error) {
	m, ok, err := tx.held(id, handler, runner)
	if !ok {
		return false, err
	}
	m.Status, m.ClaimedBy, m.ClaimedUntil, m.LastError = model.MsgDead, "", time.Time{}, model.HandlerError(lastErr)
	tx.put(m)
	return true, nil
}

func (tx *memTx) Message(id, handler string) (model.Message, bool, error) {
	m, ok := tx.s.outbox.rows[rowKey{id, handler}]
	return copyOut(m), ok, nil
}

func (tx *memTx) PurgeOutbox(before time.Time) (int, error) {
	if !tx.write {
		return 0, model.ErrReadOnly
	}
	rows, order := tx.s.outbox.rows, tx.s.outbox.order
	kept := make([]rowKey, 0, len(order))
	n := 0
	for _, k := range order {
		if m := rows[k]; m.Status == model.MsgDelivered && m.At.Before(before) {
			tx.undos = append(tx.undos, func() { rows[k] = m })
			delete(rows, k)
			n++
		} else {
			kept = append(kept, k)
		}
	}
	if n > 0 {
		tx.undos = append(tx.undos, func() { tx.s.outbox.order = order })
		tx.s.outbox.order = kept
	}
	return n, nil
}

func (tx *memTx) AppendOperatorLog(row model.OperatorLogRow) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	n := len(tx.s.opLog)
	tx.undos = append(tx.undos, func() { tx.s.opLog = tx.s.opLog[:n] })
	tx.s.opLog = append(tx.s.opLog, row)
	return nil
}
