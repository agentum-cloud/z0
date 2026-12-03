// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// claimFiles keeps the law of the files inside the record's own write: a File field that changed is released (the old file) and claimed
// (the new one), each by one conditional statement of the Store, so two writers of one file cannot both win under SERIALIZABLE and a
// refused write leaves no claim. A claim that does not change a row is one answer, whatever the reason (the file is another's, held,
// pending, doomed or absent): the client cannot tell them apart. It runs after the Rule and the Hook accepted the record. A delete keeps
// the claim (a restore brings the file back) and a restore changes no field.
func claimFiles(ctx context.Context, tx model.Tx, r model.Resource, old, rec model.Record, by model.Stamp) error {
	fields := r.FileFields()
	if len(fields) == 0 {
		return nil
	}
	ft, ok := tx.(model.FileTx)
	if !ok {
		return errors.New("z0: the store keeps no files")
	}
	id, _ := rec["id"].(string)
	actor := model.ActorFrom(ctx).ID
	var errs []FieldError
	for _, f := range fields {
		was, _ := old[f.Name].(string)
		now, _ := rec[f.Name].(string)
		if was == now {
			continue
		}
		if was != "" {
			if err := ft.ReleaseFile(was, r.Name, id, f.Name, by.At); err != nil {
				return err
			}
		}
		if now == "" {
			continue
		}
		claimed, err := ft.ClaimFile(now, actor, r.Name, id, f.Name, f.Accept, f.MaxSize)
		if err != nil {
			return err
		}
		if !claimed {
			errs = append(errs, FieldError{Field: "/" + f.Name, Code: model.CodeFileUnavailable, Detail: "field " + `"` + f.Name + `"` + " must name a file you uploaded that no record holds yet and that the field takes"})
		}
	}
	if errs == nil {
		return nil
	}
	return newInvalid(errs)
}

// withFileMeta is recs with each File field of r shown as the metadata of its file ({id, name, size, content_type, sha256}), read in
// the transaction tx; null stays null. A record is cloned before it is changed, for a stored record is never changed in place. It
// runs after Hide on every answer (a get, a page, a write's result, an embedded target), and on no message of the outbox.
func withFileMeta(tx model.Tx, r model.Resource, recs []model.Record) error {
	fields := r.FileFields()
	if len(fields) == 0 || len(recs) == 0 {
		return nil
	}
	ft, ok := tx.(model.FileTx)
	if !ok {
		return errors.New("z0: the store keeps no files")
	}
	var ids []string
	for _, rec := range recs {
		for _, f := range fields {
			if id, _ := rec[f.Name].(string); id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	meta, err := ft.FileMeta(ids)
	if err != nil {
		return err
	}
	for i, rec := range recs {
		var out model.Record
		for _, f := range fields {
			id, _ := rec[f.Name].(string)
			if id == "" {
				continue
			}
			if out == nil {
				out = maps.Clone(rec)
			}
			if m, ok := meta[id]; ok {
				out[f.Name] = m.Value()
			} else {
				out[f.Name] = nil
			}
		}
		if out != nil {
			recs[i] = out // #nosec G602 -- i ranges over recs
		}
	}
	return nil
}

// fileMetaOf is withFileMeta of one record.
func fileMetaOf(tx model.Tx, r model.Resource, rec model.Record) (model.Record, error) {
	one := []model.Record{rec}
	err := withFileMeta(tx, r, one)
	return one[0], err
}

// answer is what a write or a read tells of rec: with no Secret, and a File field as its metadata.
func answer(tx model.Tx, r model.Resource, rec model.Record) (model.Record, error) {
	return fileMetaOf(tx, r, model.Hide(r, rec))
}
