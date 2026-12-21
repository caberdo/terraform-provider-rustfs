# S3 Tables control-plane table bucket (RustFS 1.1.0 or later).
# This is distinct from rustfs_table_bucket, which toggles the Iceberg REST
# catalog on an existing ordinary S3 bucket instead of creating a table bucket.
resource "rustfs_s3_table_bucket" "analytics" {
  name = "analytics-lake"
}

output "table_bucket_arn" {
  value = rustfs_s3_table_bucket.analytics.arn
}

output "table_bucket_created_at" {
  value = rustfs_s3_table_bucket.analytics.created_at
}
