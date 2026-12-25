Bytes written by the encoder of v0.1.0 (encodeKept, sorted keys, made once and frozen) (the KeyRecord.Value of an Idempotency-Key, internal/rest/idem.go): a later version must still read them.
A file here is never regenerated: when the encoding changes, add a new file and keep these.
v2-unknown.json is a version that no release writes: it must be refused, never replayed.
