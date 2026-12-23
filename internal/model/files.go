// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"
)

// The statuses of a file row. A file is written pending, the bytes land only while it is pending, and it is stored once every
// chunk committed; a doomed one is what the sweep removes.
const (
	FilePending = "pending"
	FileStored  = "stored"
	FileDoomed  = "doomed"
)

// ChunkSize is the size of one chunk of the PostgreSQL storage: each chunk is its own transaction, so a retry never holds more.
const ChunkSize = 256 << 10

// MaxFileSize is the most a File field's MaxSize may be (1 GiB).
const MaxFileSize = 1 << 30

// FilesTable is the table of the files. It exists only in an app with a File field: the DDL, the Realm and the PostgreSQL
// Store take it as an extra table. The owner columns stay NULL until a record claims the file.
var FilesTable = Table{
	Name: "z0_files",
	Columns: []Column{
		{"id", "uuid", false}, {"name", "text", false}, {"content_type", "text", false}, {"size", "bigint", false}, {"sha256", "text", false},
		{"created_by", "text", false}, {"created_at", "timestamptz", false}, {"status", "text", false},
		{"owner_resource", "text", true}, {"owner_id", "uuid", true}, {"owner_field", "text", true}, {"released_at", "timestamptz", true},
	},
	PrimaryKey: []string{"id"},
	Indexes:    []Index{{Name: "z0_files_status_created_at_idx", Columns: []string{"status", "created_at"}}},
	Checks:     []Check{{"z0_files_check", "(status = ANY (ARRAY['" + FilePending + "'::text, '" + FileStored + "'::text, '" + FileDoomed + "'::text]))"}},
}

// FileChunksTable holds the bytes of the PostgreSQL storage, one row per chunk of ChunkSize. A chunk never outlives its file row.
var FileChunksTable = Table{
	Name:        "z0_file_chunks",
	Columns:     []Column{{"file_id", "uuid", false}, {"seq", "integer", false}, {"data", "bytea", false}},
	PrimaryKey:  []string{"file_id", "seq"},
	ForeignKeys: []ForeignKey{{Name: "z0_file_chunks_file_id_fkey", Column: "file_id", RefTable: "z0_files", Cascade: true}},
}

// HasFile says some resource of rs has a File field, so the file tables exist.
func HasFile(rs []Resource) bool {
	for _, r := range rs {
		for _, f := range r.Fields {
			if f.Type == File {
				return true
			}
		}
	}
	return false
}

// fileFault is the first fault in what a File field declares, or in a field that has what only a File may have.
func (f Field) fileFault() error {
	if f.Type != File {
		if f.MaxSize != 0 || f.Accept != nil {
			return fmt.Errorf("a MaxSize or Accept is for a File field")
		}
		return nil
	}
	switch {
	case f.MaxSize < 1 || f.MaxSize > MaxFileSize:
		return fmt.Errorf("a File needs a MaxSize of 1 byte to %d (1 GiB)", MaxFileSize)
	case len(f.Accept) == 0:
		return fmt.Errorf("a File needs Accept: the media types it takes, such as image/png")
	case f.Filter || f.Unique || f.Sort || f.Default != nil || f.Secret:
		return fmt.Errorf("a File field cannot be Filter, Sort, Unique or Secret or have a Default")
	case f.Title:
		return errTitleType
	}
	for _, t := range f.Accept {
		mt, params, err := mime.ParseMediaType(t)
		// exact types only: image/* would let a browser show an SVG inline, and a parameter is no part of what is compared
		if err != nil || len(params) != 0 || mt != t || strings.Contains(t, "*") || strings.Count(t, "/") != 1 || strings.HasPrefix(t, "/") || strings.HasSuffix(t, "/") {
			return fmt.Errorf("the Accept type %q is not an exact media type without parameters, such as image/png (no wildcard)", t)
		}
	}
	return nil
}

// ErrFileNotPending says a chunk was refused because its file row is no longer pending (a sweep doomed it, or it is gone): the
// bytes land only while the row is pending.
var ErrFileNotPending = errors.New("the file is no longer pending, so no more bytes are written")

// Storage keeps the bytes of the files; it is the interface of z0.Storage. The key is the file id and nothing else.
type Storage interface {
	Put(ctx context.Context, id string, r io.Reader) (size int64, sum string, err error)
	Open(ctx context.Context, id string) (io.ReadSeekCloser, error)
	Delete(ctx context.Context, id string) error
}

// FileRow is the row of z0_files an upload writes. A file is no resource: the row is kept by the Store, never in a Tx.
type FileRow struct {
	ID, Name, ContentType, CreatedBy string
	CreatedAt                        time.Time
}

// FileStore is what a Store gives the files: their rows, each change one SERIALIZABLE transaction (retried as any write), and the
// storage it comes with. A Store of an app with no File field is never asked.
type FileStore interface {
	// NewFile writes the row pending, with size 0 and no sum.
	NewFile(ctx context.Context, f FileRow) error
	// StoreFile sets the row stored with its size and sum, only while it is pending: ErrFileNotPending otherwise.
	StoreFile(ctx context.Context, id string, size int64, sum string) error
	// DropFile deletes the row, and with it the chunks of the PostgreSQL storage; no row is no error.
	DropFile(ctx context.Context, id string) error
	// DoomFiles is the first step of the sweep: ONE conditional statement in one transaction that marks doomed every unclaimed file
	// that is too old (pending from cutPending, stored never claimed from cutIdle on created_at, released from cutIdle on
	// released_at) and returns the ids, at most limit; the ids of rows already doomed come back too, so a failed delete is retried. A
	// claimed file is never doomed, and a doomed one can no longer be claimed.
	DoomFiles(ctx context.Context, cutPending, cutIdle time.Time, limit int) ([]string, error)
	// DeleteDoomed deletes the rows of ids that are doomed, in one transaction (the chunks go with them), and returns the ids it
	// deleted. A row that is not doomed is left alone.
	DeleteDoomed(ctx context.Context, ids []string) ([]string, error)
	// DefaultStorage is the storage of the bytes when the app gave none.
	DefaultStorage() Storage
}

// The time to live of a file nobody holds. A pending upload has at least UploadFloorRate bytes a second, so its time to live is
// the time MaxSize takes at that rate plus an hour, or FileTTL when that is longer: a pending upload that still moves is never doomed.
const (
	FileTTL         = 24 * time.Hour
	UploadFloorRate = 16 << 10 // bytes a second
	SweepLimit      = 1000     // the most files a run dooms
)

// PendingTTL is how long a pending upload of a File field of maxSize may stay.
func PendingTTL(maxSize int64) time.Duration {
	return max(FileTTL, time.Duration(maxSize/UploadFloorRate)*time.Second+time.Hour)
}

// MaxFileField is the largest MaxSize of a File field of rs.
func MaxFileField(rs []Resource) (n int64) {
	for _, r := range rs {
		for _, f := range r.Fields {
			if f.Type == File {
				n = max(n, f.MaxSize)
			}
		}
	}
	return n
}

// SweepFiles removes the files nobody holds: it dooms first, then deletes only the ids the doom returned. The bytes go first (a
// doomed row is unclaimable and unreadable, so nothing can want them), then the row: a failed Delete leaves the doomed row, and the
// next run tries it again. It returns how many rows it deleted; maxSize is the largest MaxSize of a File field.
// Law: Files.sweep_never_deletes_attached
func SweepFiles(ctx context.Context, rows FileStore, st Storage, now time.Time, maxSize int64) (int, error) {
	ids, err := rows.DoomFiles(ctx, now.Add(-PendingTTL(maxSize)), now.Add(-FileTTL), SweepLimit)
	if err != nil {
		return 0, err
	}
	var gone []string
	var first error
	for _, id := range ids {
		if err := st.Delete(ctx, id); err != nil {
			first = cmp.Or(first, err)
			continue
		}
		gone = append(gone, id)
	}
	if len(gone) == 0 {
		return 0, first
	}
	del, err := rows.DeleteDoomed(ctx, gone)
	return len(del), cmp.Or(err, first)
}

// FileTx is what the Tx of a Store with files adds: the claim of a file by a record and its release, both inside the record's own
// write. The engine asks for it only when a record has a File field.
type FileTx interface {
	// ClaimFile makes the record (resource, id) the owner of file, in ONE conditional statement: it changes the row only while the
	// file is stored, has no owner, was uploaded by actor, and its stored content type is one of accept and its size at most maxSize (the
	// claiming field's own limits, so a field never holds a file it would have refused). It says whether it did; false for every other
	// case (another's file, one held, pending or doomed, none, or over a limit), so a caller can tell no one of them from another.
	ClaimFile(file, actor, resource, id, field string, accept []string, maxSize int64) (bool, error)
	// ReleaseFile sets the owner NULL and released_at, only if the record (resource, id) holds the file through field. It deletes
	// no byte: only the sweep does.
	ReleaseFile(file, resource, id, field string, at time.Time) error
	// FileMeta reads the stored files among ids, by id: what a record's File field shows in every answer.
	FileMeta(ids []string) (map[string]FileMeta, error)
}

// FileMeta is what a File field is in an answer: the id, the name, the size, the stored content type and the sha256 of the bytes.
type FileMeta struct {
	ID, Name, ContentType, SHA256 string
	Size                          int64
}

// Value is the JSON object of the file in a record.
func (m FileMeta) Value() map[string]any {
	return map[string]any{"id": m.ID, "name": m.Name, "size": m.Size, "content_type": m.ContentType, "sha256": m.SHA256}
}

// FileFields are the File fields of r, in order.
func (r Resource) FileFields() []Field {
	var out []Field
	for _, f := range r.Fields {
		if f.Type == File {
			out = append(out, f)
		}
	}
	return out
}
