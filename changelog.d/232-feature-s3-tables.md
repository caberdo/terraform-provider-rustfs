Add the `rustfs_s3_table_bucket` resource and the `rustfs_s3_table_bucket` and
`rustfs_s3_table_buckets` data sources for the RustFS 1.1.0 S3 Tables control
plane (`/buckets`, signed as `s3tables`). The `s3tables` signing region follows
the first entry of `RUSTFS_REGION` (default `us-east-1`), and the table bucket
ARN region must match it. The existing `rustfs_table_bucket` resource is
unchanged and still toggles the Iceberg REST catalog on an ordinary S3 bucket;
it is not an alias of the new resource.
