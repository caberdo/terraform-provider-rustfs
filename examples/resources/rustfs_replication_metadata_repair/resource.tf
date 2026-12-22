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
