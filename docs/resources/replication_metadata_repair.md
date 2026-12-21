---
page_title: "rustfs_replication_metadata_repair Resource - rustfs"
subcategory: ""
description: |-
  Run one RustFS replication metadata repair.
  RustFS 1.1.0 or later is required. The operations are destructive: they rewrite replica metadata or tags on the replication target. confirm must repeat the safety target (legacy_metadata for the legacy operation, or the exact bucket for replica_tags and replica_metadata); a missing, empty or mismatched confirm fails validation and sends no request.
  Routes on RustFS 1.1.0:
  legacy_metadata calls POST /rustfs/admin/v3/replication/legacy-metadata with required query bucket, key, arn and versionId (from version_id). evidence_json is an optional operator-supplied LegacyReplicaRepairEvidence JSON object; when omitted the request carries no body (the legacy repair without audited evidence).
  replica_tags calls POST /rustfs/admin/v3/replication/replica-tags/{bucket} with required operator-supplied ReplicaTagRepairRequest JSON in evidence_json.
  replica_metadata calls POST /rustfs/admin/v3/replication/replica-metadata/{bucket} with required operator-supplied LegacyReplicaRepairEvidence JSON in evidence_json.
  When evidence_json is sent the provider forwards the exact bytes, computes x-rustfs-replication-evidence-sha256 from those bytes, and signs the request so the SigV4 SignedHeaders cover that digest header. The provider never fabricates evidence or signatures and never retries, polls or loops. version_id reports the target version returned in the x-amz-version-id response header for the signed replica routes.
  The resource is a one-shot action, not managed state: Read only echoes the recorded result, Delete does nothing on the server, and every configurable attribute forces replacement. Change triggers to deliberately run the same repair once more.
---

# rustfs_replication_metadata_repair Resource

Run one RustFS replication metadata repair.

RustFS 1.1.0 or later is required. The operations are destructive: they rewrite replica metadata or tags on the replication target. `confirm` must repeat the safety target (`legacy_metadata` for the legacy operation, or the exact `bucket` for `replica_tags` and `replica_metadata`); a missing, empty or mismatched `confirm` fails validation and sends no request.

Routes on RustFS 1.1.0:

`legacy_metadata` calls `POST /rustfs/admin/v3/replication/legacy-metadata` with required query `bucket`, `key`, `arn` and `versionId` (from `version_id`). `evidence_json` is an optional operator-supplied `LegacyReplicaRepairEvidence` JSON object; when omitted the request carries no body (the legacy repair without audited evidence).

`replica_tags` calls `POST /rustfs/admin/v3/replication/replica-tags/{bucket}` with required operator-supplied `ReplicaTagRepairRequest` JSON in `evidence_json`.

`replica_metadata` calls `POST /rustfs/admin/v3/replication/replica-metadata/{bucket}` with required operator-supplied `LegacyReplicaRepairEvidence` JSON in `evidence_json`.

When `evidence_json` is sent the provider forwards the exact bytes, computes `x-rustfs-replication-evidence-sha256` from those bytes, and signs the request so the SigV4 SignedHeaders cover that digest header. The provider never fabricates evidence or signatures and never retries, polls or loops. `version_id` reports the target version returned in the `x-amz-version-id` response header for the signed replica routes.

The resource is a one-shot action, not managed state: Read only echoes the recorded result, Delete does nothing on the server, and every configurable attribute forces replacement. Change `triggers` to deliberately run the same repair once more.

## Example Usage

```terraform
# Destructive action: run one RustFS replication metadata repair (RustFS 1.1.0
# or later). A repair rewrites replica metadata or tags on the replication
# target and cannot be undone.
#
# confirm must repeat the safety target: legacy_metadata for the legacy
# operation, or the exact bucket for replica_tags and replica_metadata. A
# missing, empty or mismatched value sends no request.
#
# The provider forwards evidence_json byte-for-byte, computes
# x-rustfs-replication-evidence-sha256 from those bytes and signs the request
# so SigV4 covers that header. It never fabricates evidence or signatures.
#
# This is a one-shot action resource. Read only echoes the recorded result and
# never resends the repair; Delete does nothing on the server. Every attribute
# forces replacement, and changing a trigger deliberately runs the same repair
# once more.
resource "rustfs_replication_metadata_repair" "legacy_metadata" {
  operation  = "legacy_metadata"
  bucket     = "photos"
  key        = "uploads/image.jpg"
  arn        = "arn:rustfs:replication:us-east-1:peer:photos"
  version_id = "4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b"
  confirm    = "legacy_metadata"

  # Optional operator-supplied LegacyReplicaRepairEvidence JSON object. Omit
  # evidence_json to send no body (legacy repair without audited evidence).
  # evidence_json = jsonencode({ ... })

  triggers = {
    ticket = "OPS-2042"
  }
}

# Signed replica tag repair. RustFS 1.1.0 expects a ReplicaTagRepairRequest
# JSON object in evidence_json.
# resource "rustfs_replication_metadata_repair" "replica_tags" {
#   operation = "replica_tags"
#   bucket    = "photos"
#   confirm   = "photos"
#
#   evidence_json = jsonencode({
#     key               = "uploads/image.jpg"
#     version_id        = "4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b"
#     etag              = "\"abc\""
#     tagging_timestamp = "2026-10-19T06:31:51Z"
#     tags              = [{ key = "env", value = "prod" }]
#   })
#
#   triggers = {
#     ticket = "OPS-2043"
#   }
# }

# Signed audited replica metadata repair. RustFS 1.1.0 expects a
# LegacyReplicaRepairEvidence JSON object in evidence_json.
# resource "rustfs_replication_metadata_repair" "replica_metadata" {
#   operation = "replica_metadata"
#   bucket    = "photos"
#   confirm   = "photos"
#
#   evidence_json = jsonencode({
#     key            = "uploads/image.jpg"
#     source_release = "1.0.5"
#     source         = { ... }
#     target         = { ... }
#     repair         = { kind = "tags", source_tag_request_id = "...", source_tagging_timestamp = "..." }
#   })
#
#   triggers = {
#     ticket = "OPS-2044"
#   }
# }
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `bucket` (String) Bucket the repair targets. Required for every operation: the legacy route takes it as the `bucket` query parameter and the signed routes take it as a path segment.
- `confirm` (String) Safety interlock: must repeat `legacy_metadata` for the legacy operation, or the exact `bucket` for `replica_tags` and `replica_metadata`. A null, empty or mismatched value fails validation and sends no request.
- `operation` (String) Repair operation to run: `legacy_metadata` (legacy replica metadata repair with query-addressed object), `replica_tags` (signed replica tag repair for `bucket`) or `replica_metadata` (signed audited replica metadata repair for `bucket`).

### Optional

- `arn` (String) Replication target ARN for the `legacy_metadata` query. Required and non-empty for `legacy_metadata`; must be omitted for `replica_tags` and `replica_metadata`.
- `evidence_json` (String) Operator-supplied JSON evidence or repair document forwarded byte-for-byte as the POST body. Required for `replica_tags` (`ReplicaTagRepairRequest`) and `replica_metadata` (`LegacyReplicaRepairEvidence`); optional for `legacy_metadata` (omit to send no body). Must be a JSON object when set. The provider computes the evidence SHA-256 header and signs it; it never fabricates evidence or signatures.
- `key` (String) Object key for the `legacy_metadata` query. Required and non-empty for `legacy_metadata`; must be omitted for `replica_tags` and `replica_metadata`, whose object facts live in `evidence_json`.
- `triggers` (Map of String) Arbitrary values that are not sent to the server. Change one to run the same repair once more; without a change Terraform does not repeat it.
- `version_id` (String) Source object version id for the `legacy_metadata` query (`versionId` on the wire). Required and non-empty for `legacy_metadata`; must be omitted for `replica_tags` and `replica_metadata`, where it is computed from the `x-amz-version-id` response header when the server reports one.

### Read-Only

- `id` (String) Resource identifier, `<operation>/<bucket>`.
- `job_id` (String) Job or operation identifier the server returned, when it reported one. Null when the server returned no identifier; the request is not polled.
- `outcome` (String) Outcome or result the server reported for the repair, when present. Null when the server returned no outcome.
- `raw_json` (String) Raw response body the repair route returned, including fields the provider does not model. Empty when the server returned no body.
- `status` (String) Status the server reported for the repair, when present. Null when the server returned no status.
