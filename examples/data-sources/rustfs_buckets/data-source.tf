# List every bucket the deployment holds, sorted by name. One ListBuckets call
# serves the whole list.
data "rustfs_buckets" "all" {}

# On RustFS 1.1.0 or later, paginate and filter with prefix/max_buckets. The
# continuation_token attribute is both an optional input (the token to fetch)
# and the computed next-page token from the response (null when complete).
data "rustfs_buckets" "page" {
  prefix      = "team-"
  max_buckets = 100
}

output "bucket_names" {
  value = [for bucket in data.rustfs_buckets.all.buckets : bucket.name]
}
