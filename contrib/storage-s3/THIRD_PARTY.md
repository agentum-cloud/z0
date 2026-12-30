# Third-party software

Every module linked into contrib/storage-s3 (a module of its own) besides z0 itself, with the license of its LICENSE file.
This file is written by `bin/licenses`; `bin/licenses -check` fails when it is out of date.

- `github.com/hashicorp/hcl/v2` is MPL-2.0, a copyleft license that applies to its own files. z0 uses it unmodified, through Atlas.
- `github.com/modelcontextprotocol/go-sdk` is Apache-2.0 for new contributions, and some files are still under MIT while the
  project moves from one license to the other.
- z0 itself is Apache-2.0 (see LICENSE and NOTICE).

| Module | Version | License |
|---|---|---|
| ariga.io/atlas | v1.4.0 | Apache-2.0 |
| github.com/agentum-cloud/z0 | v0.13.0 | Apache-2.0 |
| github.com/agext/levenshtein | v1.2.1 | Apache-2.0 |
| github.com/apparentlymart/go-textseg/v13 | v13.0.0 | MIT (its table generators Apache-2.0) |
| github.com/apparentlymart/go-textseg/v15 | v15.0.0 | MIT (its table generators Apache-2.0) |
| github.com/aws/aws-sdk-go-v2 | v1.47.3 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream | v1.7.22 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/config | v1.33.9 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/credentials | v1.20.9 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/feature/ec2/imds | v1.20.3 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager | v0.4.16 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/internal/configsources | v1.5.6 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 | v2.8.6 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/internal/v4a | v1.5.6 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding | v1.13.21 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/service/internal/checksum | v1.11.7 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/service/internal/presigned-url | v1.14.6 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/service/internal/s3shared | v1.20.6 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/service/s3 | v1.114.3 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/service/signin | v1.10.4 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/service/sso | v1.38.4 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/service/ssooidc | v1.43.4 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/service/sts | v1.51.4 | Apache-2.0 |
| github.com/aws/smithy-go | v1.28.5 | Apache-2.0 |
| github.com/bmatcuk/doublestar | v1.3.4 | MIT |
| github.com/cespare/xxhash/v2 | v2.3.0 | MIT |
| github.com/go-logr/logr | v1.4.4 | Apache-2.0 |
| github.com/go-logr/stdr | v1.2.2 | Apache-2.0 |
| github.com/go-openapi/inflect | v0.19.0 | MIT |
| github.com/google/go-cmp | v0.7.0 | BSD-3-Clause |
| github.com/google/jsonschema-go | v0.4.3 | MIT |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| github.com/google/wire | v0.7.0 | Apache-2.0 |
| github.com/googleapis/gax-go/v2 | v2.27.0 | BSD-3-Clause |
| github.com/hashicorp/hcl/v2 | v2.13.0 | MPL-2.0 |
| github.com/jackc/pgpassfile | v1.0.0 | MIT |
| github.com/jackc/pgservicefile | v0.0.0-20240606120523-5a60cdf6a761 | MIT |
| github.com/jackc/pgx/v5 | v5.13.0 | MIT |
| github.com/jackc/puddle/v2 | v2.2.3 | MIT |
| github.com/mitchellh/go-wordwrap | v0.0.0-20150314170334-ad45545899c7 | MIT |
| github.com/modelcontextprotocol/go-sdk | v1.8.0 | Apache-2.0 (files still MIT) |
| github.com/segmentio/asm | v1.1.3 | MIT |
| github.com/segmentio/encoding | v0.5.4 | MIT |
| github.com/yosida95/uritemplate/v3 | v3.0.2 | BSD-3-Clause |
| github.com/zclconf/go-cty | v1.14.4 | MIT |
| github.com/zclconf/go-cty-yaml | v1.1.0 | Apache-2.0 |
| go.opentelemetry.io/auto/sdk | v1.2.1 | Apache-2.0 |
| go.opentelemetry.io/otel | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/log | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/metric | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/sdk | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/sdk/metric | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/trace | v1.47.0 | Apache-2.0 |
| gocloud.dev | v0.49.0 | Apache-2.0 |
| golang.org/x/net | v0.64.0 | BSD-3-Clause |
| golang.org/x/oauth2 | v0.37.0 | BSD-3-Clause |
| golang.org/x/sync | v0.25.0 | BSD-3-Clause |
| golang.org/x/sys | v0.50.0 | BSD-3-Clause |
| golang.org/x/text | v0.44.0 | BSD-3-Clause |
| golang.org/x/time | v0.16.0 | BSD-3-Clause |
| golang.org/x/xerrors | v0.0.0-20240903120638-7835f813f4da | BSD-3-Clause |
| google.golang.org/api | v0.308.0 | BSD-3-Clause |
| google.golang.org/genproto/googleapis/rpc | v0.0.0-20261019180522-ce908d29299b | Apache-2.0 |
| google.golang.org/grpc | v1.84.0 | Apache-2.0 |
| google.golang.org/protobuf | v1.36.12 | BSD-3-Clause |
| gopkg.in/yaml.v3 | v3.0.1 | MIT and Apache-2.0 |
