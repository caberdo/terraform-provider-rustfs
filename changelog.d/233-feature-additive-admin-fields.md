Additive RustFS 1.1.0 fields on existing types: `rustfs_buckets` gains
prefix/max_buckets/continuation_token/bucket_region inputs and
continuation_token/is_truncated/bucket region outputs; `rustfs_quota` gains
`metadata_reload`; `rustfs_scanner_status` gains the `delete_recovery_*`
attributes. Older servers keep returning null/empty values.
