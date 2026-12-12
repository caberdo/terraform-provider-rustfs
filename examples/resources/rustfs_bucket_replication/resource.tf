# Replication to a second RustFS deployment. RustFS identifies the destination
# by the ARN of a remote target registered on the source bucket; the legacy S3
# `role` element is sent empty and never names an IAM role.
resource "rustfs_bucket" "source" {
  name = "source-bucket"
}

resource "rustfs_bucket" "replica" {
  name = "replica-bucket"
}

resource "rustfs_bucket_versioning" "source" {
  bucket = rustfs_bucket.source.name
  status = "Enabled"
}

resource "rustfs_bucket_versioning" "replica" {
  bucket = rustfs_bucket.replica.name
  status = "Enabled"
}

resource "rustfs_remote_target" "replica" {
  bucket        = rustfs_bucket.source.name
  target_bucket = rustfs_bucket.replica.name
  endpoint      = "https://replica.example.com:9000"
  access_key    = "replicauser"
  secret_key    = "replicasecret"
  depends_on    = [rustfs_bucket_versioning.source, rustfs_bucket_versioning.replica]
}

resource "rustfs_bucket_replication" "example" {
  bucket = rustfs_bucket.source.name

  # Legacy S3 ReplicationConfiguration.Role. RustFS does not assume an IAM
  # role, and each rule below names its target in destination.bucket.
  role = ""

  rule = [
    {
      id       = "replicate-logs"
      priority = 1
      status   = "Enabled"

      filter = {
        prefix = "logs/"
      }

      delete_marker_replication = {
        status = "Enabled"
      }

      existing_object_replication = {
        status = "Enabled"
      }

      destination = {
        bucket = rustfs_remote_target.replica.arn
      }
    },
    {
      id       = "replicate-tagged"
      priority = 10
      status   = "Enabled"

      filter = {
        tag = {
          key   = "team"
          value = "core"
        }
      }

      delete_marker_replication = {
        status = "Disabled"
      }

      source_selection_criteria = {
        replica_modifications = {
          status = "Enabled"
        }
      }

      destination = {
        bucket = rustfs_remote_target.replica.arn
      }
    },
  ]
}
