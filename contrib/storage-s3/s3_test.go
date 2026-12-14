// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package s3storage_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	s3storage "github.com/agentum-cloud/z0/contrib/storage-s3"
	"github.com/agentum-cloud/z0/storagetest"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const testSecret = "z0test-secret"

func endpoint() string {
	if e := os.Getenv("Z0_TEST_S3"); e != "" {
		return e
	}
	return "http://127.0.0.1:9464"
}

// minio gives the credentials of the test server to the SDK's default chain (as a deployment would) and the client that makes and
// empties the buckets. No server: the test is skipped, and fails when Z0_REQUIRE_S3 is set (bin/check sets it).
func minio(t *testing.T) *s3.Client {
	t.Helper()
	u, err := url.Parse(endpoint())
	if err != nil {
		t.Fatal(err)
	}
	if c, err := net.DialTimeout("tcp", u.Host, time.Second); err != nil {
		if os.Getenv("Z0_REQUIRE_S3") != "" {
			t.Fatalf("no S3 server at %s: %v (docker compose up -d minio)", u.Host, err)
		}
		t.Skipf("no S3 server at %s (docker compose up -d minio): %v", u.Host, err)
	} else {
		_ = c.Close()
	}
	for k, v := range map[string]string{"AWS_ACCESS_KEY_ID": "z0test", "AWS_SECRET_ACCESS_KEY": testSecret, "AWS_SESSION_TOKEN": "", "AWS_REGION": "us-east-1",
		"AWS_EC2_METADATA_DISABLED": "true", "AWS_CONFIG_FILE": os.DevNull, "AWS_SHARED_CREDENTIALS_FILE": os.DevNull} {
		t.Setenv(k, v) //testhygiene:ok the AWS SDK's default chain reads these from the process by design (it is what a deployment gives it): the one helper of the package
	}
	cfg, err := config.LoadDefaultConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s3.NewFromConfig(cfg, func(o *s3.Options) { o.BaseEndpoint = aws.String(endpoint()); o.UsePathStyle = true })
}

// bucket makes a bucket of its own, emptied and removed at the end of the test.
func bucket(t *testing.T) (string, *s3.Client) {
	t.Helper()
	c := minio(t)
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := "z0s3-" + hex.EncodeToString(b[:])
	if _, err := c.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: &name}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		for _, k := range keys(t, c, name) {
			_, _ = c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &name, Key: &k})
		}
		_, _ = c.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: &name})
	})
	return name, c
}

func keys(t *testing.T, c *s3.Client, bucket string) (ks []string) {
	t.Helper()
	p := s3.NewListObjectsV2Paginator(c, &s3.ListObjectsV2Input{Bucket: &bucket})
	for p.HasMorePages() {
		page, err := p.NextPage(context.Background())
		if err != nil {
			t.Fatalf("list %s: %v", bucket, err)
		}
		for _, o := range page.Contents {
			ks = append(ks, *o.Key)
		}
	}
	return ks
}

func cfgOf(name string) s3storage.Config {
	return s3storage.Config{Bucket: name, Endpoint: endpoint(), PathStyle: true}
}

func newStorage(t *testing.T) (*s3storage.Storage, string, *s3.Client) {
	t.Helper()
	name, c := bucket(t)
	s, err := s3storage.New(t.Context(), cfgOf(name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, name, c
}

// the contract every z0.Storage passes, against MinIO
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestContract(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) (storagetest.Storage, func() string) {
		s, _, _ := newStorage(t)
		return s, nil
	})
}

// a body that is cut, or a context that is canceled, leaves no object in the bucket: nothing for the caller to delete
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAFailedPutLeavesNoObject(t *testing.T) {
	s, name, c := newStorage(t)
	big := bytes.Repeat([]byte{1}, 12<<20) // over one part of the multipart upload, so a part has been sent before the failure
	if _, _, err := s.Put(t.Context(), "cut", io.MultiReader(bytes.NewReader(big), errReader{io.ErrUnexpectedEOF})); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("a cut body: %v", err)
	}
	if _, _, err := s.Put(t.Context(), "cut-small", io.MultiReader(strings.NewReader("ab"), errReader{io.ErrUnexpectedEOF})); err == nil {
		t.Fatal("a small cut body was kept")
	}
	ctx, cancel := context.WithCancel(t.Context())
	if _, _, err := s.Put(ctx, "canceled", io.MultiReader(bytes.NewReader(big), cancelReader{cancel}, bytes.NewReader(big))); !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled context: %v", err)
	}
	if ks := keys(t, c, name); len(ks) != 0 {
		t.Fatalf("a failed Put left objects: %v", ks)
	}
}

// the key is the id and nothing else, the object has the one content type and no user metadata
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestTheKeyIsTheID(t *testing.T) {
	s, name, c := newStorage(t)
	id := "0a1b2c3d-1111-4222-8333-444455556666"
	if _, _, err := s.Put(t.Context(), id, strings.NewReader("<html>")); err != nil {
		t.Fatal(err)
	}
	if ks := keys(t, c, name); len(ks) != 1 || ks[0] != id {
		t.Fatalf("keys = %v", ks)
	}
	h, err := c.HeadObject(t.Context(), &s3.HeadObjectInput{Bucket: &name, Key: &id})
	if err != nil {
		t.Fatal(err)
	}
	if aws.ToString(h.ContentType) != "application/octet-stream" || len(h.Metadata) != 0 {
		t.Fatalf("content type %q, metadata %v", aws.ToString(h.ContentType), h.Metadata)
	}
}

// a reader opened on a big object reads a range without the rest: the bytes after a Seek come from a ranged GET
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestOpenReadsOnlyTheRangeAsked(t *testing.T) {
	s, _, _ := newStorage(t)
	body := bytes.Repeat([]byte("0123456789"), 1<<20) // 10 MB
	if _, _, err := s.Put(t.Context(), "big", bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	r, err := s.Open(t.Context(), "big")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if _, err := r.Seek(-4, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	got, err := io.ReadAll(r)
	if err != nil || string(got) != "6789" {
		t.Fatalf("tail = %q %v", got, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("the last four bytes took over two seconds")
	}
}

// the Config is checked before anything is sent: no bucket, an http endpoint off loopback, a password in the endpoint; an error never
// holds the endpoint's text or a credential, and a bucket that is not there stops New
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestNewRefusesWhatItShould(t *testing.T) {
	minio(t)
	for name, cfg := range map[string]s3storage.Config{
		"no bucket":         {Endpoint: endpoint(), PathStyle: true},
		"http off loopback": {Bucket: "b", Endpoint: "http://s3.example.com:9000"},
		"http by name":      {Bucket: "b", Endpoint: "http://minio:9000"},
		"a password":        {Bucket: "b", Endpoint: "https://admin:hunter2@s3.example.com"},
		"a path":            {Bucket: "b", Endpoint: "http://127.0.0.1:1/SECRETPATH?token=SECRETQ", PathStyle: true},
		"a path only":       {Bucket: "b", Endpoint: "http://127.0.0.1:1/SECRETPATH"},
		"a query":           {Bucket: "b", Endpoint: "http://127.0.0.1:1?token=SECRETQ"},
		"a fragment":        {Bucket: "b", Endpoint: "http://127.0.0.1:1/#SECRETF"},
		"ftp":               {Bucket: "b", Endpoint: "ftp://s3.example.com"},
		"no such bucket":    {Bucket: "z0s3-does-not-exist", Endpoint: endpoint(), PathStyle: true},
	} {
		_, err := s3storage.New(t.Context(), cfg)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		for _, leak := range []string{"hunter2", "SECRETPATH", "SECRETQ", "SECRETF", testSecret, "z0test"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("%s: the error holds %q: %v", name, leak, err)
			}
		}
	}
	for _, ok := range []string{"http://localhost:9000", "http://127.0.0.1:9000", "http://[::1]:9000", "https://s3.example.com"} {
		if err := tryEndpoint(t, ok); err != nil && strings.Contains(err.Error(), "must be https") {
			t.Errorf("%s: refused: %v", ok, err)
		}
	}
}

// tryEndpoint is New against an endpoint nothing listens on: only a refusal by the check itself says "must be https".
func tryEndpoint(t *testing.T, ep string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err := s3storage.New(ctx, s3storage.Config{Bucket: "b", Endpoint: ep})
	return err
}

// an app over PostgreSQL keeps the bytes of its files in the bucket: upload, claim, download with a Range, release
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAppFilesInTheBucket(t *testing.T) {
	appFilesInTheBucket(t)
}

var _ z0.Storage = (*s3storage.Storage)(nil)

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

type cancelReader struct{ cancel func() }

func (c cancelReader) Read([]byte) (int, error) { c.cancel(); return 0, io.EOF }

// the SDK's own endpoint variables are held to the same rule as Config.Endpoint, and no text of them comes back
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestTheSDKEndpointVariablesAreChecked(t *testing.T) {
	for _, k := range []string{"AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_S3"} {
		t.Setenv(k, "http://plain-http.invalid:9000/SECRETPATH") //testhygiene:ok New reads the SDK's endpoint variables from the process by design; this is their one test
		_, err := s3storage.New(t.Context(), s3storage.Config{Bucket: "b"})
		if err == nil || strings.Contains(err.Error(), "SECRETPATH") || strings.Contains(err.Error(), "plain-http") {
			t.Errorf("%s: %v", k, err)
		}
		t.Setenv(k, "") //testhygiene:ok the reset of the variable above
	}
}

// an id with a slash or none would land on the key of another id ("/x" and "//x" are "x")
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAnIdThatIsNotAKeyIsRefused(t *testing.T) {
	s, _, _ := newStorage(t)
	for _, id := range []string{"", "/x", "//x", "a/b"} {
		if _, _, err := s.Put(t.Context(), id, strings.NewReader("x")); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Put %q: %v", id, err)
		}
		if _, err := s.Open(t.Context(), id); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Open %q: %v", id, err)
		}
		if err := s.Delete(t.Context(), id); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Delete %q: %v", id, err)
		}
	}
}
