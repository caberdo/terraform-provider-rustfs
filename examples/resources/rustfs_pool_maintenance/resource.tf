# Enter deployment-wide pool maintenance mode while preparing a topology change.
# On RustFS 1.1.0 maintenance mode locks the startup configuration for an
# intended expand or decommission; destroying the resource exits maintenance.
resource "rustfs_pool_maintenance" "prepare_expand" {
  pool  = "/data"
  state = "maintenance"
  mode  = "expand"
}
