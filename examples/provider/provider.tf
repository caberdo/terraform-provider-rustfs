terraform {
  required_providers {
    rustfs = {
      source = "caberdo/rustfs"
    }
  }
}

provider "rustfs" {
  # endpoint can also be set via RUSTFS_ENDPOINT env var
  endpoint = "127.0.0.1:9001"
  # access_key can also be set via RUSTFS_USER env var
  access_key = "admin"
  # secret_key can also be set via RUSTFS_SECRET env var
  secret_key = var.rustfs_secret
  # session_token is optional; it is only needed with temporary STS credentials
  # and can also be set via RUSTFS_SESSION_TOKEN env var
  session_token = var.rustfs_session_token
}
