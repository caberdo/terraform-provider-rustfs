`rustfs_bucket_lifecycle_hourly` manages hourly lifecycle rules through the
RustFS 1.1.0 v4 admin API with optimistic concurrency (`revision`/If-Match).
Conflicts ask for a refresh instead of overwriting another writer; destroying
clears the rules with an empty PUT because no DELETE route exists.
