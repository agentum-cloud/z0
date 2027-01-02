// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// Skips checks the evidence as the caller, in the read operation's snapshot.
// No counts, keys or links are returned, even for the rows they can see.
func (o Ops) Skips() model.ReadOp {
	item := model.Record{"type": "object", "required": []string{"at", "reason"}, "properties": model.Record{
		"at": model.Record{"type": "string", "format": "date-time"}, "reason": model.Record{"type": "string", "enum": []string{"live_run", "unread", "not_matched"}}}}
	return model.ReadOp{Name: "skips", Summary: "See why a run did not start", Comment: "Send the record_id. Shows visible decisions from the last seven days.", Required: []string{"definition", "flow_id"},
		Body:   model.Record{"type": "object", "required": []string{"record_id"}, "additionalProperties": false, "properties": model.Record{"record_id": model.Record{"type": "string", "format": "uuid"}}},
		Answer: model.Record{"type": "object", "required": []string{"items"}, "properties": model.Record{"items": model.Record{"type": "array", "items": item}}},
		Run: func(ctx context.Context, rd model.Reader, _ model.Request, _ model.Asks, v, body model.Record) (model.Record, error) {
			id, _ := body["record_id"].(string)
			if _, ok := model.UUIDBytes(id); !ok || len(body) != 1 {
				return nil, &model.Answer{Status: 400, Code: model.CodeInvalidBody, Detail: "Send a record_id."}
			}
			id = strings.ToLower(id)
			items := []model.Record{}
			evidence := rd.(model.SkipEvidence)
			for _, n := range o.Requirements(v["definition"]) {
				if n.Phase != "before" || n.Operation != "get" {
					continue
				}
				source, err := evidence.Evidence(ctx, n.Resource, id, n.Fields...)
				if err != nil {
					return nil, err
				}
				if source == nil {
					break
				}
				skips, err := evidence.FlowSkips(ctx, v["id"].(string), v["flow_id"].(string), id)
				if err != nil {
					return nil, err
				}
				for _, s := range skips {
					items = append(items, model.Record{"at": model.TimeText(s.At), "reason": s.Reason})
				}
				break
			}
			return model.Record{"items": items}, nil
		}}
}
