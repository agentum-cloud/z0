// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// raster are the stored types the open shows inline: a browser draws them and runs nothing in them. Never SVG or HTML.
var raster = []string{"image/jpeg", "image/png", "image/webp", "image/gif"}

// serveFile answers GET and HEAD /{plural}/{id}/{field}/download and /open. The record's own get runs first (its rule, its scope, a
// deleted record is not found), so a caller who cannot read the record cannot read the file, and the answer for a record that is hidden
// is the one for a record that is absent. The bytes then come under the STORED type, never one guessed from the name, with nosniff and
// a sandbox policy, so a browser that opens them runs nothing.
func (h resourceHandler) serveFile(w http.ResponseWriter, req *http.Request, field string, inline bool) {
	kind := "download"
	if inline {
		kind = "open"
	}
	ctx, err := engine.AsOperation(req.Context(), h.r, h.r.ScopeName("", kind+"_"+field)) // its own scope covers the get it makes; the rows still judge a get
	if err != nil {
		h.forbidden(w, req, err)
		return
	}
	rec, ok, _, err := engine.GetExpand(ctx, h.store, h.r, h.id(req), false, nil, nil)
	if err != nil {
		h.fail(w, req, err)
		return
	}
	meta, _ := rec[field].(map[string]any) // the get shows the metadata of the file, null when the record has none
	if !ok || meta == nil {
		problem(w, http.StatusNotFound, model.CodeNotFound, model.TextNotFound)
		return
	}
	id, _ := meta["id"].(string)
	ct, _ := meta["content_type"].(string)
	name, _ := meta["name"].(string)
	sum, _ := meta["sha256"].(string)
	if inline && !slices.Contains(raster, ct) {
		problem(w, http.StatusNotAcceptable, model.CodeNotAcceptable, "this file is not shown inline: download it")
		return
	}
	body, err := h.files.st.Open(ctx, id)
	if err != nil {
		slog.Error("z0: the bytes of a file are missing", "resource", h.r.Name, "field", field, "file", id, "err", err)
		problem(w, http.StatusNotFound, model.CodeNotFound, model.TextNotFound)
		return
	}
	defer func() { _ = body.Close() }()
	size, _ := meta["size"].(int64)
	if end, err := body.Seek(0, io.SeekEnd); err != nil || end != size { // chunks that are gone leave a row of the right size and no bytes
		slog.Error("z0: the bytes of a file are not the stored size", "resource", h.r.Name, "field", field, "file", id, "size", size, "found", end, "err", err)
		problem(w, http.StatusNotFound, model.CodeNotFound, model.TextNotFound)
		return
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		h.fail(w, req, err)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", ct)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	hd.Set("Cache-Control", "private")
	hd.Add("Vary", "Authorization")
	hd.Set("ETag", `"`+sum+`"`)
	disposition := "attachment"
	if inline {
		disposition = "inline"
	}
	if d := mime.FormatMediaType(disposition, map[string]string{"filename": name}); d != "" { // RFC 6266: filename* for a non-ASCII name
		disposition = d
	}
	hd.Set("Content-Disposition", disposition)
	http.ServeContent(w, req, "", time.Time{}, body)
}
