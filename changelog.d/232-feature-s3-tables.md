Add the `rustfs_s3_table_bucket` resource and the `rustfs_s3_table_bucket` and
`rustfs_s3_table_buckets` data sources for the RustFS 1.1.0 S3 Tables control
plane (`/buckets`, signed as `s3tables`). The existing `rustfs_table_bucket`
resource is unchanged and still toggles the Iceberg REST catalog on an ordinary
S3 bucket; it is not an alias of the new resource.
