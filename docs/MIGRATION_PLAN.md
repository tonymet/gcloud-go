# Implementation Plan: Migrate Google API Calls to Go Stdlib

## Goal Description
Currently, `gcloud-go` (`49 MB`) and `kms` (`26 MB`) binaries are large because they depend on `cloud.google.com/go/storage`, `cloud.google.com/go/kms`, `cloud.google.com/go/pubsub`, `cloud.google.com/go/auth`, `google.golang.org/api`, `google.golang.org/grpc`, `google.golang.org/protobuf`, and transitive OpenTelemetry/Envoy/CEL dependencies.

Migrating all Google Cloud API calls to Go standard library (`net/http`, `encoding/json`, `crypto/rsa`, `crypto/sha256`, `hash/crc32`) will eliminate all `cloud.google.com/go/*`, `google.golang.org/*`, and `go.opentelemetry.io/*` dependencies, drastically reducing binary size and compile time.

## User Review Required
- **ADC (Application Default Credentials) Scope**: The stdlib auth implementation will support the standard ADC chain:
  1. `GOOGLE_APPLICATION_CREDENTIALS` env var (Service Account JSON or Authorized User JSON)
  2. Well-known gcloud ADC file (`~/.config/gcloud/application_default_credentials.json`)
  3. GCE / Cloud Run Metadata Server (`http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token`)
- **Breaking / Signature Changes**:
  - `rest.AuthorizedHTTPClient` will no longer embed `*auth.Credentials`; it will use an internal `TokenSource` / `http.RoundTripper`.
  - `rest.StorageFilter` will take a lightweight `ObjectAttrs` struct (`Name`, `ContentType`) instead of `*storage.ObjectAttrs`.

## Proposed Changes

### 1. Stdlib Google Auth (`auth/adc.go`)
- `TokenSource` interface / struct with `sync.Mutex` caching (`access_token`, `expiry`).
- **Service Account JWT**: Sign RS256 JWT assertion using `crypto/rsa`, `crypto/sha256`, `encoding/pem`, `encoding/x509`, and exchange at `https://oauth2.googleapis.com/token`.
- **Authorized User**: Exchange `refresh_token`, `client_id`, `client_secret` at `https://oauth2.googleapis.com/token`.
- **Metadata Server**: `GET http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token` with `Metadata-Flavor: Google` header.
- **HTTP Transport**: Custom `http.RoundTripper` wrapping `http.DefaultTransport` that injects `Authorization: Bearer <token>`.

### 2. HTTP Client & Firebase Hosting (`rest/api_calls.go`)
- Remove `cloud.google.com/go/auth`, `cloud.google.com/go/auth/credentials`, and `cloud.google.com/go/auth/httptransport`.
- Update `AuthorizeClientDefault(ctx context.Context)` to use the new stdlib `auth` package.
- Keep all existing Firebase Hosting REST calls (`RestUploadFileList`, `RestVersionSetStatus`, `RestReleasesCreate`, `RestUploadFile`) unchanged in behavior.

### 3. Google Cloud Storage (`rest/storage.go`, `rest/storage_test.go`)
- Remove `cloud.google.com/go/storage`, `google.golang.org/api/iterator`, `google.golang.org/api/option`.
- Replace `AuthorizedStorageClient` to wrap `*AuthorizedHTTPClient` instead of `*storage.Client`.
- Define `type ObjectAttrs struct { Name string; ContentType string }`.
- **List objects**: `GET https://storage.googleapis.com/storage/v1/b/{bucket}/o?prefix={prefix}&fields=items(name,contentType),nextPageToken&pageToken={token}`
- **Download object**: `GET https://storage.googleapis.com/storage/v1/b/{bucket}/o/{url.PathEscape(name)}?alt=media`
- **Upload object**: `POST https://storage.googleapis.com/upload/storage/v1/b/{bucket}/o?uploadType=media&name={url.QueryEscape(name)}` with `Content-Type` header.
- Update `rest/storage_test.go` `storage.ObjectAttrs` references to `ObjectAttrs`.

### 4. Google Cloud KMS (`kms/kms.go`)
- Remove `cloud.google.com/go/auth/credentials`, `cloud.google.com/go/kms/apiv1`, `kmspb`, `google.golang.org/api/option`, `wrapperspb`.
- Use stdlib `auth` + `net/http` + `encoding/json` + `encoding/base64`:
  - `POST https://cloudkms.googleapis.com/v1/{name}:asymmetricSign`
  - Request JSON: `{"digest": {"sha256": "<base64>"}, "digestCrc32c": "<int64>"}`
  - Response JSON: `{"name": "...", "signature": "<base64>", "signatureCrc32c": "<int64>", "verifiedDigestCrc32c": true}`
  - Preserve CRC32C (Castagnoli) verification on both digest and signature.

### 5. Misc GCS & Pub/Sub (`misc/misc.go`)
- Remove `cloud.google.com/go/pubsub`, `cloud.google.com/go/storage`, `google.golang.org/api/iterator`.
- Replace `SetObject` and `SyncDown` with the new stdlib GCS client.
- Replace Pub/Sub topic publish with:
  - `POST https://pubsub.googleapis.com/v1/projects/{project}/topics/{topic}:publish`
  - Request JSON: `{"messages": [{"data": "<base64>"}]}`

### 6. Module Cleanup (`go.mod`, `go.sum`)
- Run `go mod tidy` to remove all `cloud.google.com/go/*`, `google.golang.org/*`, `go.opentelemetry.io/*`, and other transitive dependencies.
- Keep `golang.org/x/sync` and `golang.org/x/crypto/x509roots/fallback` (if still desired for scratch containers).

## Verification Plan
1. Run `go test -v ./...` (with unit tests using `httptest.Server` for auth, KMS, and GCS).
2. Verify `go.mod` has no `cloud.google.com/go` or `google.golang.org` dependencies via `go mod tidy && go list -m all`.
3. Build binaries and compare sizes against baseline (`gcloud-go`: 49 MB, `kms`: 26 MB):
   ```bash
   go build -o /tmp/gcloud-go ./cmd/gcloud-go && go build -o /tmp/kms ./cmd/kms && ls -lh /tmp/gcloud-go /tmp/kms
   ```
