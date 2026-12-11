// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package s3storage keeps the bytes of the files of a z0 app in an S3 bucket (AWS S3, MinIO, any service that speaks the S3 API),
// through gocloud.dev/blob. It lives in a module of its own so that z0 itself does not depend on the AWS SDK.
//
//	s, err := s3storage.New(ctx, s3storage.Config{Bucket: "files"})
//	...
//	z0.Run(schema.All, s.Plugin())
//
// The key of an object is the file id (the UUID that z0 gives) and nothing else; the name and the content type of the file stay in
// z0_files. Credentials are never configured here: they come from the AWS SDK's default chain (AWS_ACCESS_KEY_ID and
// AWS_SECRET_ACCESS_KEY, the shared config file, an instance or task role).
package s3storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"strings"

	"gocloud.dev/blob"
	_ "gocloud.dev/blob/s3blob" // registers the s3:// scheme
	"gocloud.dev/gcerrors"

	"github.com/agentum-cloud/z0"
)

// Plugin is what the app gives z0.Run: the bucket holds the bytes of the files. It keeps no handle: the adapter writes nothing as itself.
func (s *Storage) Plugin() z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: "s3", Storage: s})
	return o
}

// Config says where the files go.
type Config struct {
	// Bucket is the name of the bucket; it must exist, and may be read, written and deleted by the credentials. Required.
	Bucket string
	// Endpoint is the URL of an S3 compatible service (MinIO) instead of AWS. It must be https, except for a loopback host, and
	// holds no user name or password.
	Endpoint string
	// Region is the AWS region. Empty takes AWS_REGION (or the shared config), and "us-east-1" when an Endpoint is given.
	Region string
	// PathStyle puts the bucket in the path (http://host/bucket/key) instead of the host name; MinIO needs it.
	PathStyle bool
}

// Storage is a [z0.Storage] over one bucket.
type Storage struct{ b *blob.Bucket }

// New opens the bucket and checks once that it is accessible: an app with a wrong bucket or credentials stops at start.
func New(ctx context.Context, cfg Config) (*Storage, error) {
	if cfg.Bucket == "" {
		return nil, errors.New("s3storage: Config.Bucket is required")
	}
	q := url.Values{}
	if cfg.Endpoint == "" {
		// the SDK's chain reads these too: the same rule applies to them (their text is never in the message)
		for _, k := range []string{"AWS_ENDPOINT_URL_S3", "AWS_ENDPOINT_URL"} {
			if v := os.Getenv(k); v != "" {
				if err := checkEndpoint(v); err != nil {
					return nil, fmt.Errorf("%s: %w", k, err)
				}
			}
		}
	}
	if cfg.Endpoint != "" {
		if err := checkEndpoint(cfg.Endpoint); err != nil {
			return nil, err
		}
		q.Set("endpoint", cfg.Endpoint)
		q.Set("region", "us-east-1")
	}
	if cfg.Region != "" {
		q.Set("region", cfg.Region)
	}
	if cfg.PathStyle {
		q.Set("use_path_style", "true")
	}
	u := url.URL{Scheme: "s3", Host: cfg.Bucket, RawQuery: q.Encode()}
	b, err := blob.OpenBucket(ctx, u.String())
	if err != nil {
		return nil, fmt.Errorf("s3storage: open bucket %q: %w", cfg.Bucket, err)
	}
	if ok, err := b.IsAccessible(ctx); err != nil || !ok {
		_ = b.Close()
		return nil, fmt.Errorf("s3storage: bucket %q is not accessible: %w", cfg.Bucket, cmpErr(err))
	}
	return &Storage{b}, nil
}

func cmpErr(err error) error {
	if err == nil {
		return errors.New("no such bucket, or no right to it")
	}
	return err
}

// checkEndpoint refuses an endpoint that would send the objects, and the signed requests, in the clear over a network, or that
// carries a password in its text. Its own text is never in the message.
func checkEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("s3storage: Config.Endpoint is not a URL with a host")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return errors.New("s3storage: an endpoint is a scheme, a host and a port: no path, query or fragment")
	}
	if u.User != nil {
		return errors.New("s3storage: Config.Endpoint holds a user name or password: credentials come from the environment only")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if h := u.Hostname(); h != "localhost" && !net.ParseIP(h).IsLoopback() {
			return errors.New("s3storage: Config.Endpoint must be https unless the host is loopback")
		}
	default:
		return errors.New("s3storage: Config.Endpoint must be an https URL")
	}
	return nil
}

// Close releases the connections of the bucket.
func (s *Storage) Close() error { return s.b.Close() }

// Put streams r (of any length) into the object of id and returns its size and SHA-256 in hex. A read error, a cut body or a canceled
// ctx aborts the upload before it is closed, so no object is made.
func (s *Storage) Put(ctx context.Context, id string, r io.Reader) (int64, string, error) {
	if err := checkID(id); err != nil {
		return 0, "", err
	}
	wctx, abort := context.WithCancel(context.WithoutCancel(ctx))
	defer abort()
	w, err := s.b.NewWriter(wctx, id, &blob.WriterOptions{ContentType: "application/octet-stream"})
	if err != nil {
		return 0, "", fmt.Errorf("s3storage: put: %w", err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), ctxReader{ctx, r})
	if err != nil {
		abort() // before Close: a Close of a live writer finishes the object
		_ = w.Close()
		return 0, "", err
	}
	if err := w.Close(); err != nil {
		return 0, "", fmt.Errorf("s3storage: put: %w", err)
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// ctxReader stops a copy when ctx is done: the writer has a context of its own.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// Open returns the object of id; an error that wraps [io/fs.ErrNotExist] when there is none. The bytes are read from S3 in a range
// that starts where the reader is, so a Seek and a Range request do not read the whole object.
func (s *Storage) Open(ctx context.Context, id string) (io.ReadSeekCloser, error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	a, err := s.b.Attributes(ctx, id)
	if err != nil {
		return nil, mapErr(id, err)
	}
	return &object{ctx: ctx, b: s.b, id: id, size: a.Size}, nil
}

// Delete removes the object of id; no object is no error.
func (s *Storage) Delete(ctx context.Context, id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if err := s.b.Delete(ctx, id); err != nil && gcerrors.Code(err) != gcerrors.NotFound {
		return fmt.Errorf("s3storage: delete: %w", err)
	}
	return nil
}

// checkID refuses an id that is empty or holds a slash: "/x" and "//x" would land on the key "x". The core gives UUIDs only.
func checkID(id string) error {
	if id == "" || strings.Contains(id, "/") {
		return fmt.Errorf("s3storage: the id is empty or holds a slash: %w", fs.ErrInvalid)
	}
	return nil
}

func mapErr(id string, err error) error {
	if gcerrors.Code(err) == gcerrors.NotFound {
		return fmt.Errorf("s3storage: %s: %w", id, fs.ErrNotExist)
	}
	return fmt.Errorf("s3storage: %w", err)
}

// object reads one object lazily: a ranged read opens at the first Read after a Seek.
type object struct {
	ctx       context.Context
	b         *blob.Bucket
	id        string
	size, pos int64
	cur       *blob.Reader
}

func (o *object) Read(p []byte) (int, error) {
	if o.pos >= o.size {
		return 0, io.EOF
	}
	if o.cur == nil {
		r, err := o.b.NewRangeReader(o.ctx, o.id, o.pos, -1, nil)
		if err != nil {
			return 0, mapErr(o.id, err)
		}
		o.cur = r
	}
	n, err := o.cur.Read(p)
	o.pos += int64(n)
	return n, err
}

func (o *object) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += o.pos
	case io.SeekEnd:
		off += o.size
	case io.SeekStart:
	default:
		return 0, errors.New("s3storage: bad whence")
	}
	if off < 0 {
		return 0, errors.New("s3storage: seek before the start")
	}
	if off != o.pos {
		if err := o.drop(); err != nil {
			return 0, err
		}
		o.pos = off
	}
	return off, nil
}

func (o *object) drop() error {
	c := o.cur
	o.cur = nil
	if c == nil {
		return nil
	}
	return c.Close()
}

func (o *object) Close() error { return o.drop() }
