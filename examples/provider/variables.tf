variable "rustfs_secret" {
  description = "Secret key for the RustFS user. Prefer setting RUSTFS_SECRET in the environment."
  type        = string
  sensitive   = true
}

variable "rustfs_session_token" {
  description = "Optional session token for temporary STS credentials. Prefer setting RUSTFS_SESSION_TOKEN in the environment."
  type        = string
  sensitive   = true
  default     = null
}
