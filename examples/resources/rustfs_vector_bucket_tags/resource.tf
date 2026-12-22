resource "rustfs_vector_bucket" "example" {
  name = "example-vectors"
}

# This resource manages the complete tag set (at most 50 tags). Tag changes are
# applied in place with the minimal TagResource/UntagResource delta.
resource "rustfs_vector_bucket_tags" "example" {
  vector_bucket = rustfs_vector_bucket.example.name

  tags = {
    environment = "production"
    team        = "platform"
  }
}
