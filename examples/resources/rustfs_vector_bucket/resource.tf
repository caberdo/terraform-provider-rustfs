# S3 Vectors requires RustFS 1.1.0 or later. Vector bucket calls are signed with
# service s3vectors in the deployment region (default us-east-1, or
# RUSTFS_REGION). Names are 3-63 lowercase letters, digits or hyphens.
resource "rustfs_vector_bucket" "example" {
  name = "example-vectors"
}

output "vector_bucket_arn" {
  value = rustfs_vector_bucket.example.arn
}
