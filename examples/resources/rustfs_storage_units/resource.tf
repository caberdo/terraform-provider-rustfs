# Deployment-wide storage-unit display preference for the RustFS Console.
# Destroying the resource writes the documented default binary back.
resource "rustfs_storage_units" "example" {
  units = "decimal"
}
