// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"sync"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// The bytes of a file are chunks of model.ChunkSize in z0_file_chunks, never a column of a record. A chunk is inserted only while the
// file row is pending (one statement), so a row the sweep doomed gets no more bytes, and the key of the chunks is the file id. The statement
// runs at READ COMMITTED and holds the file row FOR SHARE: a doom of the row waits for the chunk's commit (and the wipe after it deletes the
// chunk), and a chunk that waited for a doom reads the row again at its latest version, finds it doomed and writes nothing. Without the lock
// the EXISTS reads the row at the statement's snapshot, pending, and the bytes land after the wipe.
// Law: Files.stale_put_outlives_wipe
const (
	chunkInsert = `INSERT INTO z0_file_chunks (file_id, seq, data) SELECT $1, $2, $3 WHERE EXISTS (SELECT 1 FROM z0_files WHERE id = $1 AND status = '` + model.FilePending + `' FOR SHARE)`
	chunkSizes  = `SELECT octet_length(data) FROM z0_file_chunks WHERE file_id = $1 ORDER BY seq`
	chunkRead   = `SELECT data FROM z0_file_chunks WHERE file_id = $1 AND seq = $2`
	fileExists  = `SELECT EXISTS (SELECT 1 FROM z0_files WHERE id = $1)`
)

// Files is the storage of the bytes in PostgreSQL. It implements z0.Storage over the tables of a Store.
type Files struct{ s *Store }

// Files returns the storage of s; the file tables must exist (the app has a File field).
func (s *Store) Files() *Files { return &Files{s} }

// Put streams r into chunks, one READ COMMITTED transaction each (chunkInsert: a 1 GiB file is 4096 of them, and a chunk decides by its own
// file row alone, which it locks): the body is never read inside a transaction, and a rerun of a chunk's transaction writes the bytes it already
// holds, never reads r again. The file row must be pending.
func (f *Files) Put(ctx context.Context, id string, r io.Reader) (int64, string, error) {
	h, buf, total := sha256.New(), make([]byte, model.ChunkSize), int64(0)
	for seq := int32(0); ; seq++ {
		n, err := fill(r, buf)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, "", err // a body cut short (io.ErrUnexpectedEOF of the reader) is a failure, never the end of the file
		}
		if n > 0 {
			chunk := buf[:n]
			if err := f.s.readCommitted(ctx, func(tx pgx.Tx) error {
				ct, err := tx.Exec(ctx, chunkInsert, id, seq, chunk)
				if err == nil && ct.RowsAffected() == 0 {
					err = model.ErrFileNotPending
				}
				return err
			}); err != nil {
				return 0, "", err
			}
			h.Write(chunk)
			total += int64(n)
		}
		if err != nil { // io.EOF
			return total, hex.EncodeToString(h.Sum(nil)), nil
		}
	}
}

// fill reads r into buf until buf is full or r fails; unlike io.ReadFull it says io.EOF only when r did, so the reader's own
// io.ErrUnexpectedEOF is not taken for a short last chunk.
func fill(r io.Reader, buf []byte) (n int, err error) {
	for n < len(buf) && err == nil {
		var m int
		m, err = r.Read(buf[n:])
		n += m
	}
	return n, err
}

// Open returns the bytes of a file; fs.ErrNotExist when there is no such file row. It reads a chunk when it is needed and keeps one.
func (f *Files) Open(ctx context.Context, id string) (io.ReadSeekCloser, error) {
	var ok bool
	if err := f.s.pool.QueryRow(ctx, fileExists, id).Scan(&ok); err != nil {
		return nil, err
	}
	if !ok {
		return nil, fs.ErrNotExist
	}
	rows, err := f.s.pool.Query(ctx, chunkSizes, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	c := &chunked{f: f, ctx: ctx, id: id, cur: -1}
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		c.ends = append(c.ends, c.size+int64(n))
		c.size += int64(n)
	}
	return c, rows.Err()
}

// Delete removes the chunks of the file; the row is the sweep's. It is no error when there are none. One statement at READ COMMITTED: the sweep
// calls it only after the doom committed, and no chunk of a doomed row is in flight then (each held the row FOR SHARE, so the doom waited for it).
func (f *Files) Delete(ctx context.Context, id string) error {
	return f.s.readCommitted(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM z0_file_chunks WHERE file_id = $1`, id)
		return err
	})
}

// chunked reads and seeks across chunks; ends[i] is where chunk i ends.
type chunked struct {
	mu        sync.Mutex
	f         *Files
	ctx       context.Context
	id        string
	ends      []int64
	size, pos int64
	cur       int // the chunk in data, -1 for none
	data      []byte
}

func (c *chunked) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pos >= c.size {
		return 0, io.EOF
	}
	i := 0
	for c.ends[i] <= c.pos {
		i++
	}
	if c.cur != i {
		if err := c.f.s.pool.QueryRow(c.ctx, chunkRead, c.id, i).Scan(&c.data); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, fs.ErrNotExist // the chunk went away between Open and now
			}
			return 0, err
		}
		c.cur = i
	}
	start := c.ends[i] - int64(len(c.data))
	n := copy(p, c.data[c.pos-start:])
	c.pos += int64(n)
	return n, nil
}

func (c *chunked) Seek(off int64, whence int) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		off += c.pos
	case io.SeekEnd:
		off += c.size
	default:
		return 0, errors.New("seek: invalid whence")
	}
	if off < 0 {
		return 0, errors.New("seek: negative position")
	}
	c.pos = off
	return off, nil
}

func (c *chunked) Close() error { return nil }
