// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeReader struct{ noReader }

type fakeWriter struct{ noWriter }

// clockReader is the Reader of a transaction that tells the database's clock.
type clockReader struct {
	noReader
	at time.Time
}

func (c clockReader) Now() (time.Time, error) { return c.at, nil }

// TestHookedIsTheOneKeyOfAHooksServices: InHook is true only where a Reader of a write in flight is carried (a Hook, a Match), false in a
// plain context (a Do) and in a question's, and each service answers what it was given or, outside a Hook, ErrNoReader and ErrNoWriter.
func TestHookedIsTheOneKeyOfAHooksServices(t *testing.T) {
	t.Parallel()
	var stepped, created, answered string
	hooked := WithHooked(context.Background(), &Hooked{
		Reader: fakeReader{}, Writer: fakeWriter{},
		Get:        func(context.Context, string, string) (map[string]any, bool, error) { return nil, true, nil },
		Step:       func(resource, _ string, _ map[string]any) error { stepped = resource; return nil },
		FlowAnswer: func(id string, _ map[string]any) error { answered = id; return nil },
		StepCreate: func(resource string, _ map[string]any) error { created = resource; return nil },
	})
	for _, c := range []struct {
		name string
		ctx  context.Context
		want bool
	}{
		{"a Do", context.Background(), false},
		{"a question", WithQuestion(context.Background()), false},
		{"a question inside a hook", WithHooked(WithQuestion(hooked), nil), false},
		{"a Hooked with no Reader", WithHooked(context.Background(), &Hooked{}), false},
		{"a hook", hooked, true},
		{"a match, which has a Reader only", WithHooked(context.Background(), &Hooked{Reader: fakeReader{}}), true},
	} {
		if got := InHook(c.ctx); got != c.want {
			t.Errorf("%s: InHook = %v, want %v", c.name, got, c.want)
		}
	}
	if _, ok := ReaderFrom(hooked).(fakeReader); !ok {
		t.Error("a hook's ReaderFrom is not the Reader it was given")
	}
	if _, ok := WriterFrom(hooked).(fakeWriter); !ok {
		t.Error("a hook's WriterFrom is not the Writer it was given")
	}
	if GetterFrom(hooked) == nil {
		t.Error("a hook's GetterFrom is nil")
	}
	if err := QueueStep(hooked, "run", "r", nil); err != nil || stepped != "run" {
		t.Errorf("QueueStep in a hook = %v (stepped %q), want the Step it was given", err, stepped)
	}
	if err := QueueFlowAnswer(hooked, "s", nil); err != nil || answered != "s" {
		t.Errorf("QueueFlowAnswer in a hook = %v (answered %q)", err, answered)
	}
	if err := QueueCreateStep(hooked, "task", nil); err != nil || created != "task" {
		t.Errorf("QueueCreateStep in a hook = %v (created %q), want the StepCreate it was given", err, created)
	}
	for name, ctx := range map[string]context.Context{
		"a Do": context.Background(), "a question": WithHooked(WithQuestion(hooked), nil),
		"a match": WithHooked(context.Background(), &Hooked{Reader: fakeReader{}}),
	} {
		if err := QueueStep(ctx, "run", "r", nil); !errors.Is(err, ErrNoWriter) {
			t.Errorf("%s: QueueStep = %v, want ErrNoWriter", name, err)
		}
		if err := QueueFlowAnswer(ctx, "s", nil); !errors.Is(err, ErrNoWriter) {
			t.Errorf("%s: QueueFlowAnswer = %v, want ErrNoWriter", name, err)
		}
		if err := QueueCreateStep(ctx, "task", nil); !errors.Is(err, ErrNoWriter) {
			t.Errorf("%s: QueueCreateStep = %v, want ErrNoWriter", name, err)
		}
		if _, err := NowFrom(ctx); !errors.Is(err, ErrNoReader) {
			t.Errorf("%s: NowFrom = %v, want ErrNoReader", name, err)
		}
		if _, ok := WriterFrom(ctx).(noWriter); !ok {
			t.Errorf("%s: WriterFrom is not noWriter", name)
		}
		if GetterFrom(ctx) != nil {
			t.Errorf("%s: GetterFrom is not nil", name)
		}
	}
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if got, err := NowFrom(WithHooked(context.Background(), &Hooked{Reader: clockReader{at: at}})); err != nil || !got.Equal(at) {
		t.Errorf("NowFrom of a hook = %v %v, want the clock of its transaction %v", got, err, at)
	}
	if _, _, err := ReaderFrom(WithHooked(WithQuestion(hooked), nil)).Get("x", "y"); !errors.Is(err, ErrNoReader) {
		t.Errorf("a question's ReaderFrom.Get = %v, want ErrNoReader", err)
	}
}
