# Destructive action: run one RustFS replication metadata repair (RustFS 1.1.0
# or later). A repair rewrites replica metadata or tags on the replication
# target and cannot be undone.
#
# confirm must repeat the target of the operation: legacy_metadata for the
# non-bucket-scoped legacy repair, or the exact bucket for replica_tags and
# replica_metadata. A mismatch sends no request.
#
# This is a one-shot action resource. Read only echoes the recorded result and
# never resends the repair; Delete does nothing on the server. Every attribute
# forces replacement, and changing a trigger deliberately runs the same repair
# once more. The provider never fabricates evidence signatures.
resource "rustfs_replication_metadata_repair" "legacy_preview" {
  operation = "legacy_metadata"
  confirm   = "legacy_metadata"
  dry_run   = true

  triggers = {
    ticket = "OPS-2042"
  }
}

# resource "rustfs_replication_metadata_repair" "replica_tags" {
#   operation = "replica_tags"
#   bucket    = "photos"
#   confirm   = "photos"
#
#   triggers = {
#     ticket = "OPS-2043"
#   }
# }
