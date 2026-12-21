# Look up one control-plane table bucket by exact name.
data "rustfs_s3_table_bucket" "analytics" {
  name = "analytics-lake"
}

output "table_bucket_arn" {
  value = data.rustfs_s3_table_bucket.analytics.arn
}

output "table_bucket_owner" {
  value = data.rustfs_s3_table_bucket.analytics.owner_account_id
}
