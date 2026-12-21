# Evaluate advisory permissions for the credentials that sign the request
# (RustFS 1.1.0 or later). The route is semantically a read: it changes nothing,
# and its answers are credential-scoped and never authorize a later operation.
# The server accepts at most 128 checks and a JSON body of at most 64 KiB.
data "rustfs_account_permissions" "diagnostics" {
  checks = [
    "s3:ListBucket",
    "s3:GetObject",
    "s3:PutObject",
  ]
}

output "permission_decisions" {
  value = {
    for result in data.rustfs_account_permissions.diagnostics.results :
    result.check => {
      decision  = result.decision
      potential = result.potential
    }
  }
}

output "raw_permission_response" {
  value = data.rustfs_account_permissions.diagnostics.raw_json
}
