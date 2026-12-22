`rustfs_storage_units` manages the deployment-wide storage-unit display preference
on RustFS 1.1.0 and later (`binary` or `decimal`). Destroying it writes the
documented default `binary` back, because the server has no DELETE route.
