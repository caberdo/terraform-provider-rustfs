The provider can now sign non-admin service requests with their own SigV4
service and signing region (default `us-east-1`, never the admin
`us-east-01` scope), caches the RustFS server version reported by
`/rustfs/admin/v3/healthinfo` for proactive capability gating, and adds the
shared v4 admin request helper and RustFS 1.1.0 acceptance version gate. This
foundation is internal plumbing for the RustFS 1.1.0 surfaces; existing
Terraform types, attributes and admin request behaviour are unchanged.
