Destroying `rustfs_notification_target` uses the canonical RustFS 1.1.0
`DELETE /rustfs/admin/v3/target/{target_type}/{target_name}` route and keeps
the legacy `.../reset` alias as a fallback on 1.0.x servers.
`rustfs_bucket_notification` and `rustfs_bucket_logging` use the
configuration-only `DELETE /{bucket}?notification` and `DELETE /{bucket}?logging`
routes on RustFS 1.1.0 or later, falling back to the empty-PUT disable on
1.0.x. No schema changes; destroy stays idempotent when the configuration or
bucket is already absent.
