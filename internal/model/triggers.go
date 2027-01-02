// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"
)

const FieldOneRunPerRecord = "one_run_per_record"

// LiveRunWhere is shared by the partial unique index and the delivery read.
func LiveRunWhere() string {
	return "((" + LiveSQL + ") AND " + FieldOneRunPerRecord + " AND (status = ANY (ARRAY['" + strings.Join(LiveRun, "'::text, '") + "'::text])))"
}

// The date key spans versions. Keep its deciding version only while the
// evidence is visible. No reference holds a record or run past erase.
// Law: FlowDelivery.history
var TriggerTable = Table{
	Name:       "z0_flow_triggers",
	Columns:    []Column{{"trigger_key", "text", false}, {"result", "text", false}, {"decided_at", "timestamptz", true}, {"version_id", "uuid", true}, {"record_id", "uuid", true}, {"run_id", "uuid", true}},
	PrimaryKey: []string{"trigger_key"},
	Checks:     []Check{{"z0_flow_triggers_result_check", "(result = ANY (ARRAY['started'::text, 'live_run'::text, 'unread'::text, 'not_matched'::text]))"}},
	Indexes:    []Index{{Name: "z0_flow_triggers_record_idx", Columns: []string{"record_id", "decided_at"}, Where: "(record_id IS NOT NULL)"}},
}

// DateDigest also has a SQL form in DatePage. PostgreSQL stores microseconds.
// The last part keeps a sub-microsecond offset, including a negative one.
func DateDigest(flow, record string, due time.Time) string {
	key := fmt.Sprintf("at:%s:%s:%d:%d", flow, record, due.UnixMicro(), due.Nanosecond()%1000)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

type DateSkip struct{ Key, Reason, Record string }

type Skip struct {
	At     time.Time
	Reason string
}

type SkipEvidence interface {
	FlowSkips(context.Context, string, string, string) ([]Skip, error)
	Evidence(context.Context, string, string, ...string) (Record, error)
}

type TriggerTx interface {
	TriggerDecided(key string) (bool, error)
	LiveRun(flow, record string) (string, error)
	DecideTrigger(key, result, version, record, run string) error
	DatePage(resource, field, flow, after string, from, to time.Time, offset time.Duration) ([]string, error)
	SkipDates(version string, skips []DateSkip) ([]string, error)
	FlowSkips(version, flow, record string, scope []Where) ([]Skip, error)
}
