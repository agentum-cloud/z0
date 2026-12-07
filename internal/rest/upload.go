// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// The limits of an upload, seams so that a test can shrink them. A read that waits longer than uploadIdle fails, and the whole
// upload has uploadIdle plus MaxSize at uploadRate: a client that sends 1 byte a second is cut, one that goes at the rate is not.
var (
	uploadIdle   = seam[time.Duration]{def: 30 * time.Second}
	uploadRate   = seam[int64]{def: model.UploadFloorRate} // bytes a second
	uploadAnswer = seam[time.Duration]{def: 60 * time.Second}
)

// markup are the declared types under which a body that looks like HTML or XML is accepted: a browser that opens such a file runs it.
var markup = []string{"text/html", "text/xml", "application/xml", "application/xhtml+xml", "image/svg+xml"}

// files is what the upload needs of the service: where the bytes go, and the rows of the files.
type files struct {
	st   model.Storage
	rows model.FileStore
}

// WithFiles gives the handler the storage of the bytes and the rows of the files; a resource with a File field needs it.
func WithFiles(st model.Storage, rows model.FileStore) Option {
	return func(o *options) { o.files = &files{st, rows} }
}

// upload answers POST /{plural}/{field}/upload: the raw body is the file. The order is the row pending, the bytes, the row stored; a
// failure after the first step takes the row and the bytes away again.
func (h resourceHandler) upload(w http.ResponseWriter, req *http.Request, name string) {
	a := model.ActorFrom(req.Context())
	switch {
	case a.Anonymous:
		unauthenticated(w, req)
		return
	case a.ID == "":
		problem(w, http.StatusForbidden, model.CodeRefused, textForbidden)
		return
	}
	ops := []model.Op{model.OpCreate, model.OpUpdate} // the operations the upload may stand for: with a token's scopes, those it holds
	if held, ok := model.ScopeCheckFrom(req.Context()); ok {
		ops = slices.DeleteFunc(ops, func(op model.Op) bool { return !slices.Contains(held, h.r.Plural+":"+string(op)) })
		if len(ops) == 0 {
			h.forbidden(w, req, &model.Refusal{Resource: h.r.Name, Scopes: []string{h.r.Plural + ":" + string(model.OpCreate)}})
			return
		}
	}
	if err := engine.MayUpload(req.Context(), h.store, h.r, ops); err != nil { // the rule of the resource, for an operation the token holds, before a row or a byte
		h.fail(w, req, err)
		return
	}
	f, _ := h.r.Field(name)
	mt, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || !slices.Contains(f.Accept, mt) {
		problem(w, http.StatusUnsupportedMediaType, codeUnsupportedMedia, "this file takes only the media types "+strings.Join(f.Accept, ", "))
		return
	}
	if req.ContentLength > f.MaxSize {
		tooLarge(w, f)
		return
	}
	rc := http.NewResponseController(w)
	now := time.Now()
	idle, answer := uploadIdle.Get(), uploadAnswer.Get()
	limit := idle + time.Duration(f.MaxSize/uploadRate.Get())*time.Second
	body := bufio.NewReader(http.MaxBytesReader(w, deadlineReader{rc, req.Body, idle, now.Add(limit)}, f.MaxSize))
	head, err := body.Peek(512)
	_ = rc.SetWriteDeadline(time.Now().Add(answer)) // the answer, whatever it is, may come long after the server's own write deadline began
	if _, big := errors.AsType[*http.MaxBytesError](err); big {
		tooLarge(w, f)
		return
	} else if err != nil && !errors.Is(err, io.EOF) {
		problem(w, http.StatusBadRequest, codeInvalidBody, "the body could not be read")
		return
	}
	if sniffed := http.DetectContentType(head); (strings.HasPrefix(sniffed, "text/html") || strings.HasPrefix(sniffed, "text/xml")) && !slices.Contains(markup, mt) {
		problem(w, http.StatusUnsupportedMediaType, codeUnsupportedMedia, "the body is HTML or XML, which this file's media type does not say")
		return
	}
	id, fname := model.NewID(), uploadName(req.Header.Get("Content-Disposition"))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), limit+answer)
	defer cancel()
	if err := h.files.rows.NewFile(ctx, model.FileRow{ID: id, Name: fname, ContentType: mt, CreatedBy: a.ID, CreatedAt: model.AtFrom(req.Context())}); err != nil {
		h.fail(w, req, err)
		return
	}
	size, sum, err := h.files.st.Put(ctx, id, body)
	if err == nil {
		err = h.files.rows.StoreFile(ctx, id, size, sum)
	}
	_ = rc.SetWriteDeadline(time.Now().Add(answer)) // a 413 or a 400 found late in the body is answered too
	if err != nil {
		h.undo(req, id)
		if _, big := errors.AsType[*http.MaxBytesError](err); big {
			tooLarge(w, f)
		} else if errors.Is(err, model.ErrFileNotPending) || ctx.Err() != nil {
			h.fail(w, req, err)
		} else if isRead(err) {
			problem(w, http.StatusBadRequest, codeInvalidBody, "the upload was cut or too slow")
		} else {
			h.fail(w, req, err)
		}
		return
	}
	reply(w, http.StatusCreated, map[string]any{"id": id, "name": fname, "size": size, "content_type": mt, "sha256": sum})
}

// isRead says err is a read of the body that failed (the client cut it, or a deadline passed), not a fault of the storage.
func isRead(err error) bool {
	var c interface{ Timeout() bool }
	return errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &c) && c.Timeout()
}

func tooLarge(w http.ResponseWriter, f model.Field) {
	problem(w, http.StatusRequestEntityTooLarge, codeBodyTooLarge, "this file takes at most "+strconv.FormatInt(f.MaxSize, 10)+" bytes")
}

// undo takes the row and the bytes of a failed upload away, whatever the client did to its request.
func (h resourceHandler) undo(req *http.Request, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), 10*time.Second)
	defer cancel()
	for _, err := range []error{h.files.st.Delete(ctx, id), h.files.rows.DropFile(ctx, id)} {
		if err != nil {
			slog.ErrorContext(req.Context(), "z0: a failed upload left a file behind", "resource", h.r.Name, "file", id, "error", err)
		}
	}
}

// uploadName is the base name of the filename in a Content-Disposition, or "file": a path, a name over 255 bytes, invalid UTF-8, a
// control character or a name with nothing to see in it (dots, spaces, invisible format characters) is never kept, and the characters that reorder text (right-to-left override and the other
// bidirectional controls, which make "a\u202egnp.exe" read as "aexe.png") are removed.
func uploadName(disposition string) string {
	_, params, _ := mime.ParseMediaType(disposition)
	n := path.Base(strings.ReplaceAll(params["filename"], `\`, "/"))
	if !utf8.ValidString(n) { // before the Map below, which turns invalid bytes into U+FFFD
		return "file"
	}
	n = strings.Map(func(r rune) rune {
		if bidi(r) {
			return -1
		}
		return r
	}, n)
	if strings.TrimFunc(n, func(r rune) bool { return r == '.' || unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) }) == "" || n == "/" || len(n) > 255 || strings.ContainsFunc(n, unicode.IsControl) {
		return "file"
	}
	return n
}

// bidi says r is a control of the direction of text: the marks, embeddings, overrides and isolates.
func bidi(r rune) bool {
	return r == 0x061c || r == 0x200e || r == 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}

// deadlineReader moves the read deadline of the connection before every read: idle from now, never past the end of the whole upload.
type deadlineReader struct {
	rc   *http.ResponseController
	r    io.ReadCloser
	idle time.Duration
	end  time.Time
}

func (d deadlineReader) Close() error { return d.r.Close() }

func (d deadlineReader) Read(p []byte) (int, error) {
	t := time.Now().Add(d.idle)
	if t.After(d.end) {
		t = d.end
	}
	_ = d.rc.SetReadDeadline(t) // a connection that has no deadline (a test recorder) is read without one
	return d.r.Read(p)
}
