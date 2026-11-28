// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore

import (
	"fmt"
	"slices"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// outbox is the messages by id and their ids in the order they were written, which breaks a tie of due times.
type outbox struct {
	rows  map[string]model.Message
	order []string
}

// put sets the message and takes it back at rollback.
func (tx *memTx) put(m model.Message) {
	prev, had := tx.s.outbox.rows[m.ID]
	tx.undos = append(tx.undos, func() {
		if had {
			tx.s.outbox.rows[m.ID] = prev
		} else {
			delete(tx.s.outbox.rows, m.ID)
			tx.s.outbox.order = slices.DeleteFunc(tx.s.outbox.order, func(id string) bool { return id == m.ID })
		}
	})
	if !had {
		tx.s.outbox.order = append(tx.s.outbox.order, m.ID)
	}
	tx.s.outbox.rows[m.ID] = m
}

func (tx *memTx) Enqueue(m model.Message) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	if _, ok := tx.s.outbox.rows[m.ID]; ok {
		return fmt.Errorf("memstore: the message %q exists", m.ID)
	}
	m.Status, m.Attempts, m.Due = model.MsgPending, 0, m.At
	tx.put(m)
	return nil
}

func (tx *memTx) Claim(runner string, now time.Time, lease time.Duration, max int) (model.Message, bool, error) {
	if !tx.write {
		return model.Message{}, false, model.ErrReadOnly
	}
	var best *model.Message
	for _, id := range tx.s.outbox.order {
		m := tx.s.outbox.rows[id]
		switch {
		case m.Status == model.MsgClaimed && !m.ClaimedUntil.After(now) && m.Attempts >= max:
			m.Status, m.ClaimedBy, m.LastError = model.MsgDead, "", "the lease ended after the last attempt"
			tx.put(m)
		case m.Attempts >= max:
		case m.Status == model.MsgPending && !m.Due.After(now), m.Status == model.MsgClaimed && !m.ClaimedUntil.After(now):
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
	return m, true, nil
}

// held is the message when it is claimed by runner.
func (tx *memTx) held(id, runner string) (model.Message, bool, error) {
	if !tx.write {
		return model.Message{}, false, model.ErrReadOnly
	}
	m, ok := tx.s.outbox.rows[id]
	return m, ok && m.Status == model.MsgClaimed && m.ClaimedBy == runner, nil
}

func (tx *memTx) Done(id, runner string) (bool, error) {
	m, ok, err := tx.held(id, runner)
	if !ok {
		return false, err
	}
	m.Status, m.ClaimedBy, m.ClaimedUntil = model.MsgDelivered, "", time.Time{}
	tx.put(m)
	return true, nil
}

func (tx *memTx) Retry(id, runner string, due time.Time, lastErr string) (bool, error) {
	m, ok, err := tx.held(id, runner)
	if !ok {
		return false, err
	}
	m.Status, m.Due, m.ClaimedBy, m.ClaimedUntil, m.LastError = model.MsgPending, due, "", time.Time{}, lastErr
	tx.put(m)
	return true, nil
}

func (tx *memTx) Bury(id, runner, lastErr string) (bool, error) {
	m, ok, err := tx.held(id, runner)
	if !ok {
		return false, err
	}
	m.Status, m.ClaimedBy, m.ClaimedUntil, m.LastError = model.MsgDead, "", time.Time{}, lastErr
	tx.put(m)
	return true, nil
}

func (tx *memTx) Message(id string) (model.Message, bool, error) {
	m, ok := tx.s.outbox.rows[id]
	return m, ok, nil
}

func (tx *memTx) PurgeOutbox(before time.Time) (int, error) {
	if !tx.write {
		return 0, model.ErrReadOnly
	}
	n := 0
	for _, id := range slices.Clone(tx.s.outbox.order) {
		if m := tx.s.outbox.rows[id]; m.Status == model.MsgDelivered && m.At.Before(before) {
			rows, order := tx.s.outbox.rows, slices.Clone(tx.s.outbox.order)
			tx.undos = append(tx.undos, func() { rows[id], tx.s.outbox.order = m, order })
			delete(rows, id)
			tx.s.outbox.order = slices.DeleteFunc(tx.s.outbox.order, func(x string) bool { return x == id })
			n++
		}
	}
	return n, nil
}
