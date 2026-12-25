// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestARequestOnAnOutboxRowTakesTheRowReadBeforeItsTransaction: Prefetch reads the row a create of an approval_request names once, by its
// canonical id, when the operation is one of an outbox resource; target stamps the request from that read alone (its version is the row's
// revision), refuses a row the read did not find as an unknown reference, and refuses a request no route read first (a Do) with the
// server's own error, never by reading the outbox in its transaction (W6-OV H-1; OverridePaths.outbox_right_revision).
func TestARequestOnAnOutboxRowTakesTheRowReadBeforeItsTransaction(t *testing.T) {
	t.Parallel()
	out := model.Resource{Name: "outbox_message", Plural: model.OutboxViewName, ReadOnly: true}
	ops := model.Catalogue(out)
	if !out.OnOutbox() || len(ops) == 0 {
		t.Fatalf("the test's resource is no outbox resource with operations: %v %d", out.OnOutbox(), len(ops))
	}
	peers := map[string]model.Resource{out.Name: out}
	id := "0F8FAD5B-D9CB-469F-A165-70867728950E"
	canon := model.CanonicalID(id)
	var asked []string
	read := func(_ context.Context, r model.Resource, id string) (model.Record, bool, error) {
		asked = append(asked, r.Name+"/"+id)
		return model.Record{"id": id, "version": json.Number("7")}, id == canon, nil
	}
	ctx := Prefetch(context.Background(), peers, model.Record{"operation": ops[0].ID, "record_id": id}, read)
	if len(asked) != 1 || asked[0] != out.Name+"/"+canon {
		t.Fatalf("Prefetch read %v, want the one row %s", asked, canon)
	}
	if got, ok := outsideReads(ctx)[out.Name+"/"+canon]; !ok || !got.found {
		t.Fatalf("the context holds no read of the row: %v", outsideReads(ctx))
	}

	op := operation{model.Operation{ID: ops[0].ID, On: model.OnRecord}, out}
	rec := map[string]any{"record_id": id}
	cur, err := target(ctx, op, rec)
	if err != nil || cur["id"] != canon || rec["record_version"] != json.Number("7") {
		t.Fatalf("target of a read row: %v %v %v, want the row at revision 7", cur, rec["record_version"], err)
	}

	other := "1f8fad5b-d9cb-469f-a165-70867728950e" // read, not found: the requester may not read it, or it is not there
	ctx = Prefetch(ctx, peers, model.Record{"operation": ops[0].ID, "record_id": other}, read)
	var fe model.FieldError
	if _, err := target(ctx, op, map[string]any{"record_id": other}); !errors.As(err, &fe) || fe.Code != model.CodeUnknownReference {
		t.Fatalf("target of a row not found: %v, want %s", err, model.CodeUnknownReference)
	}

	_, err = target(context.Background(), op, map[string]any{"record_id": id})
	if err == nil || errors.As(err, &fe) || !strings.Contains(err.Error(), "never in a Do") {
		t.Fatalf("target of a row no route read: %v, want the server's error", err)
	}
}
