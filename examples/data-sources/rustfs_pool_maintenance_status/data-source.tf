data "rustfs_pool_maintenance_status" "current" {}

output "pool_maintenance" {
  value = {
    active = data.rustfs_pool_maintenance_status.current.active
    mode   = data.rustfs_pool_maintenance_status.current.mode
    pools  = data.rustfs_pool_maintenance_status.current.pools
  }
}
