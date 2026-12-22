data "rustfs_pool_preflight" "candidate" {
  volumes_spec = "/data /data2"
}

output "pool_preflight_ready" {
  value = data.rustfs_pool_preflight.candidate.ready
}
