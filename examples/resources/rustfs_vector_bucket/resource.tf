# S3 Vectors requires RustFS 1.1.0 or later. Vector bucket calls are signed with
# service s3vectors in the deployment region: RUSTFS_REGION defaults to
# us-east-1, uses its first entry when comma-separated, falls back to us-east-1
# for invalid values, and must match the server region. Names are 3-63
# lowercase letters, digits or hyphens.
resource "rustfs_vector_bucket" "example" {
  name = "example-vectors"
}

output "vector_bucket_arn" {
  value = rustfs_vector_bucket.example.arn
}
