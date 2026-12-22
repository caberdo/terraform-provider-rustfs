# List every customer table bucket in the S3 Tables control plane, sorted by
# name. Continuation tokens are followed until the server returns every page.
data "rustfs_s3_table_buckets" "all" {}

output "table_bucket_names" {
  value = [for bucket in data.rustfs_s3_table_buckets.all.table_buckets : bucket.name]
}
