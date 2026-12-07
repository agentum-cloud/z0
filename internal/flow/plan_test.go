// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// pageReader answers a list with the next of its pages, and a get with its version (nil: not there).
type pageReader struct {
	version map[string]any
	pages   [][]map[string]any
	lists   int
}

func (p *pageReader) Get(string, string) (map[string]any, bool, error) {
	return p.version, p.version != nil, nil
}

func (p *pageReader) List(string, int, ...model.Cond) ([]map[string]any, error) {
	if p.lists >= len(p.pages) {
		return nil, errors.New("a page more than the test has")
	}
	p.lists++
	return p.pages[p.lists-1], nil
}

func rowsFrom(from, to int) (out []map[string]any) {
	for i := from; i < to; i++ {
		out = append(out, map[string]any{"id": strconv.Itoa(i), "created_at": time.Unix(int64(i), 0)})
	}
	return out
}

// TestPlanRefusedWithNoVersion: the plan is made from the definition of the run's version; a version that is not there is no definition, and the write is
// refused (not_found) instead of leaving `planned` true with no plan, which a run would end `compensated` on with its effects in place.
func TestPlanRefusedWithNoVersion(t *testing.T) {
	ctx := model.WithReader(context.Background(), &pageReader{})
	req := model.Request{Old: map[string]any{"id": "r", "status": RunCompensating, "flow_version_id": "v"}}
	rec := map[string]any{"status": RunCompensating, "planned": true}
	var fault model.FieldError
	if err := planning(ctx, req, rec); !errors.As(err, &fault) || fault.Code != "not_found" || rec["plan"] != nil {
		t.Errorf("the plan of a run with no version: %v, plan %v", err, rec["plan"])
	}
}

// TestAllStepsReadsEveryPage: a page that is full is followed by the next, which starts at the time of the last row (so repeats the rows made in that
// instant), and every row is there once. A full page with nothing new in it is an error, not a list that is cut short.
func TestAllStepsReadsEveryPage(t *testing.T) {
	p := &pageReader{pages: [][]map[string]any{rowsFrom(0, 200), rowsFrom(199, 399), rowsFrom(398, 420)}}
	got, err := allSteps(p, "r")
	if err != nil || len(got) != 420 || p.lists != 3 {
		t.Fatalf("%d rows, %d lists: %v", len(got), p.lists, err)
	}
	if _, err := allSteps(&pageReader{pages: [][]map[string]any{rowsFrom(0, 200), rowsFrom(0, 200)}}, "r"); err == nil {
		t.Error("a full page of rows seen already was taken as the end")
	}
}
