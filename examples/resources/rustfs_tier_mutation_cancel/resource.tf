# Destructive action: request cancellation of a tier mutation (RustFS 1.1.0 or
# later; requires admin:SetTierAction). Cancellation cannot be undone and may
# interrupt data relocation; data already relocated is not moved back.
#
# This is a one-shot action resource. Read only echoes the recorded result and
# never calls DELETE again; Delete does nothing on the server. Every attribute
# forces replacement, and changing a trigger deliberately requests cancellation
# once more for the same mutation. It is not retried automatically; monitor the
# mutation with data.rustfs_tier_mutation.
resource "rustfs_tier_mutation_cancel" "cancel_cold_update" {
  tier        = "COLD"
  mutation_id = "6f1c2c3a-6c5d-4e6f-9a7b-8c9d0e1f2a3b"

  triggers = {
    incident = "INC-1042"
  }
}
