resource "rustfs_vector_bucket" "example" {
  name = "example-vectors"
}

# The provider rejects malformed JSON at plan time. RustFS enforces a 20 KiB
# document limit and rejects wildcard/public principals on Allow statements.
resource "rustfs_vector_bucket_policy" "example" {
  vector_bucket = rustfs_vector_bucket.example.name

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "AllowRead"
      Effect    = "Allow"
      Principal = { AWS = ["arn:aws:iam::123456789012:root"] }
      Action    = ["s3vectors:GetVectorBucket", "s3vectors:ListIndexes"]
      Resource  = [rustfs_vector_bucket.example.arn]
    }]
  })
}
