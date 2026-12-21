# List every S3 Vectors vector bucket, sorted by name. The provider follows
# nextToken across all pages.
data "rustfs_vector_buckets" "all" {}

output "vector_bucket_names" {
  value = [for bucket in data.rustfs_vector_buckets.all.buckets : bucket.name]
}
