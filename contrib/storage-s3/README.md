# s3storage: the files of a z0 app in an S3-compatible service

```go
s, err := s3storage.New(ctx, s3storage.Config{Bucket: "files"})
if err != nil { log.Fatal(err) }
z0.Run(schema.All, s.Plugin())
```

Tagged with each minor release of z0, and by itself for a fix. A name may change in any minor release, with a line in the CHANGELOG, and no clock runs for it until v1.0.0 ([stability](../../docs/stability.md)).

Without the plugin the bytes of a file live in PostgreSQL. With this adapter they live in a bucket; the name, the type, the
claim and the sweep stay in `z0_files`, and the core's file semantics do not change.

## Setup

- **AWS**: `Config{Bucket: "files", Region: "eu-central-1"}`. The bucket must exist; the credentials need `s3:GetObject`,
  `s3:PutObject`, `s3:DeleteObject` and `s3:ListBucket` on it. `New` checks the bucket once and fails fast.
- **Another S3-compatible service**: `Config{Bucket: "files", Endpoint: "https://s3.example.com", PathStyle: true}`. The tests
  of this module run against Versity Gateway; AWS and MinIO are not tested. The
  endpoint is a scheme, a host and a port (no path, query or fragment) and must be `https`, except for a loopback host
  (`http://127.0.0.1:9000`), and holds no user name or password. `AWS_ENDPOINT_URL` and `AWS_ENDPOINT_URL_S3`, which the AWS SDK
  reads when `Endpoint` is empty, are held to the same rule.
- **Credentials** come only from the AWS SDK's default chain: `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`, the shared
  config file, or an instance or task role. No field of `Config` holds a key, and no error text carries one.

The key of an object is the file id (the UUID z0 gives) and nothing else: no prefix, no file name. Objects are written as
`application/octet-stream` with no user metadata. A Put streams with unknown length and aborts the write when the body is cut,
so a failed upload leaves no object. `Open` reads by range, so a `Range` download does not read the whole object.

## Tests

The tests use the S3 server of `compose.yaml` (Versity Gateway, `docker compose up -d s3`, `127.0.0.1:9464`, test
credentials; `Z0_TEST_S3` overrides). Without one they skip; `bin/check` sets `Z0_REQUIRE_S3=1`, and then a missing server
fails the gate.

## What this does not do

- **An orphan object.** A Put still streaming when the sweep deletes its row writes an object nobody holds. An object store has
  nothing transactional; the time to live of a pending upload exceeds `MaxSize` at 16 KiB a second, which keeps this rare, and
  the rest needs a bucket lifecycle rule or a reconcile listing (not built).
- **An incomplete multipart upload.** A Put aborts its upload when the body is cut or the context is canceled. When the network
  itself dies mid-upload nothing can carry the abort, so the parts stay in the bucket: no object, but stored and billed. Give the
  bucket a lifecycle rule `AbortIncompleteMultipartUpload` (one day is enough).
- No `Copy`, and no signed URLs (the core does not offer them).
- The AWS SDK writes one line to standard error (`Skipped validation of multipart checksum`) each time an object that was uploaded
  in parts is read in full; it is the SDK's notice and does not mean an error.
- Server-side encryption and KMS keys are the bucket's configuration.
- An object above 5 GiB needs multipart tuning; z0's `MaxSize` is at most 1 GiB.

This is a module of its own (`github.com/agentum-cloud/z0/contrib/storage-s3`) so that z0 does not depend on the AWS SDK. Its
third-party modules and licences are in `THIRD_PARTY.md`.
