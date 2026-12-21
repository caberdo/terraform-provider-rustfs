# Hourly lifecycle configuration for short-lived objects. Destroying the
# resource clears the rules with an empty PUT because RustFS has no DELETE route.
resource "rustfs_bucket" "runner_cache" {
  name = "runner-cache"
}

resource "rustfs_bucket_lifecycle_hourly" "runner_cache" {
  bucket = rustfs_bucket.runner_cache.name
  document = <<-JSON
{"version":1,"rules":[{"id":"runner-cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}
JSON
  depends_on = [rustfs_bucket.runner_cache]
}
