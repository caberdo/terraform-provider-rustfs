`rustfs_bucket` now accepts any region in a comma-separated RustFS 1.1.0
`RUSTFS_REGION` list for `create_bucket_configuration.location_constraint`,
including the `EU` alias whenever `eu-west-1` is one of the configured entries.
A mismatch fails before `CreateBucket` is sent and lists every accepted region
and alias.
