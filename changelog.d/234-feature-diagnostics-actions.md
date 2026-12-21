`rustfs_version_check` and `rustfs_account_permissions` expose the RustFS 1.1.0
admin diagnostics: the server's version check and credential-scoped advisory
permission checks (including `potential_json` when a server reports a
non-boolean potential). `rustfs_tier_mutation` reads a tier mutation's status
with nullable progress fields, `rustfs_tier_mutation_cancel` requests
cancellation of one tier mutation, and `rustfs_replication_metadata_repair`
runs one confirmed replication metadata repair, forwarding the operator's
`evidence_json` byte-for-byte with the signed evidence digest header. All five
require RustFS 1.1.0 or later and fail with version-aware diagnostics on older
servers. The action resources are one-shot: Read never repeats a mutation,
Delete is a no-op, and the actions are not retried automatically. The
replication metadata repair route contract, query fields, evidence JSON shapes
and `x-rustfs-replication-evidence-sha256` header were derived from upstream
`rustfs/rustfs` tag 1.1.0 admin handlers and still need live 1.1.0 probe
confirmation before being treated as frozen.
