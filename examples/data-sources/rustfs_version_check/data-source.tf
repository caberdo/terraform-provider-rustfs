# Read the server's own version check (RustFS 1.1.0 or later; requires
# admin:ServerInfo). The latest version and update availability depend on the
# server's update source and on the credentials signing the request.
data "rustfs_version_check" "current" {}

output "rustfs_version" {
  value = {
    current          = data.rustfs_version_check.current.current_version
    latest           = data.rustfs_version_check.current.latest_version
    update_available = data.rustfs_version_check.current.update_available
    raw              = data.rustfs_version_check.current.raw_json
  }
}
