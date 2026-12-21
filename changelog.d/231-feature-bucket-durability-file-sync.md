`rustfs_bucket_durability` now accepts `mode = "file-sync"` on RustFS 1.1.0
and later. Applying `file-sync` to an older server fails with a version-aware
diagnostic naming the server version before the durability route is called;
`strict`, `relaxed` and `none` keep their existing behaviour.
