# Override the ETag algorithm for one bucket (md5 or xxh3). Destroying the
# resource clears the override; the bucket itself is never deleted.
resource "rustfs_bucket" "cache" {
  name = "llm-kv-cache"
}

resource "rustfs_bucket_etag_algorithm" "cache" {
  bucket     = rustfs_bucket.cache.name
  algorithm  = "xxh3"
  depends_on = [rustfs_bucket.cache]
}
