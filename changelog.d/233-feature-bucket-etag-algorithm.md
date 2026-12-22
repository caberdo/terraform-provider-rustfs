`rustfs_bucket_etag_algorithm` manages the per-bucket ETag algorithm override on
RustFS 1.1.0 and later (`md5` or `xxh3`). Destroying it clears the override and
leaves the bucket untouched.
