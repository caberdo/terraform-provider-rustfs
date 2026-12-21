data "rustfs_pool_config_check" "candidate" {
  volumes_spec = "/data /data2"
}

output "pool_config_verdict" {
  value = data.rustfs_pool_config_check.candidate.verdict
}
