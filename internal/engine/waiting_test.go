// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// goneTx is a transaction of a database that answers no read any more.
type goneTx struct {
	model.Tx
	err error
}

func (g goneTx) Get(string, string) (model.Record, bool, error) { return nil, false, g.err }

// askWaits asks, as core does, a create that the rule refuses, whose second question (does it wait for the approval of others) is answered by waits, and
// gives the refusal as the rule made it and the answer.
func askWaits(t *testing.T, tx model.Tx, waits model.WaitsFunc) (*model.Refusal, error) {
	t.Helper()
	r := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "text", Type: model.String, Optional: true}}, Waits: waits,
		Judge: func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
			d := model.Deny()
			d.Why = &model.Why{Table: "note", Row: "needs-a-vote", Code: model.CodeForbidden}
			return d, nil
		}}
	peers := map[string]model.Resource{"note": model.Link([]model.Resource{r})[0]}
	said := model.Judged{Waits: true}
	ctx := model.WithAsked(model.WithActor(t.Context(), model.Actor{ID: "ana"}), &said)
	err := engine.AllowedIn(ctx, tx, peers, model.Request{Resource: "note", Op: model.OpCreate, New: model.Record{"text": "x"}})
	return said.Refusal, err
}

// An error of the database in the second question takes the place of the refusal, so that the transaction is run again: it is never answered as a no.
// Law: Controls.unanswered_no_word
func TestWhatWaitsEndsWithTheErrorOfTheDatabase(t *testing.T) {
	t.Parallel()
	gone := errors.New("the connection is gone")
	ref, err := askWaits(t, goneTx{err: gone}, func(_ context.Context, rd model.Reader, _ model.Request, _ model.Record, _ string, _ func(model.Cond) (bool, error)) (bool, error) {
		_, _, err := rd.Get("note", "00000000-0000-4000-8000-000000000001")
		return false, err
	})
	if !errors.Is(err, gone) || errors.Is(err, model.ErrForbidden) || ref != nil {
		t.Errorf("the answer is %v with the refusal %v, want the error of the database alone", err, ref)
	}
}

// A second question that cannot be answered leaves the refusal as it is, with no word, and says so in the log, for nobody else is told.
// Law: Controls.unanswered_no_word
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAnUnansweredSecondQuestionGivesNoWordAndIsLogged(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	ref, err := askWaits(t, goneTx{}, func(context.Context, model.Reader, model.Request, model.Record, string, func(model.Cond) (bool, error)) (bool, error) {
		return true, errors.New("a table nobody can compute")
	})
	if !errors.Is(err, model.ErrForbidden) || ref == nil || ref.Approvable {
		t.Errorf("the answer is %v with the refusal %+v, want the refusal with no word", err, ref)
	}
	if !strings.Contains(logs.String(), "z0: policy error") || !strings.Contains(logs.String(), "a table nobody can compute") {
		t.Errorf("the log is %q, want the error that nobody was told", logs.String())
	}
	if ref, _ = askWaits(t, goneTx{}, func(context.Context, model.Reader, model.Request, model.Record, string, func(model.Cond) (bool, error)) (bool, error) {
		return true, nil
	}); ref == nil || !ref.Approvable {
		t.Errorf("a question answered yes: the refusal is %+v, want the word", ref)
	}
}
