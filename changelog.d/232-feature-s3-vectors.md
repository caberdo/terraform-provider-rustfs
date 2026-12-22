Add S3 Vectors support for RustFS 1.1.0 and later: `rustfs_vector_bucket`,
`rustfs_vector_bucket_policy`, `rustfs_vector_bucket_tags`, `rustfs_vector_index`,
`rustfs_vector_buckets` and `rustfs_vector_indexes`. Calls are signed with the
`s3vectors` service in the deployment region (default `us-east-1`, overridable
with `RUSTFS_REGION`) and gated on RustFS 1.1.0, so older servers fail with a
version-aware diagnostic before any request is sent. Index attributes are
immutable (every configurable attribute carries `RequiresReplace`) and import
uses `<vector_bucket>/<index_name>`; vector buckets import by name. The vector
bucket policy rejects malformed JSON at plan time and surfaces RustFS's 20 KiB
and wildcard-principal limits verbatim. The existing `rustfs_table_bucket`
resource is unchanged.
