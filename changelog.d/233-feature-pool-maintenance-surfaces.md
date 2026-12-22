RustFS 1.1.0 pool reload control-plane surfaces: `rustfs_pool_maintenance` and
`rustfs_pools_reload` resources, and `rustfs_pool_maintenance_status`,
`rustfs_pool_config_check` and `rustfs_pool_preflight` data sources. They cover
maintenance mode, config-check, node/disk preflight and zero-downtime hot reload
and require `admin:Decommission`.
