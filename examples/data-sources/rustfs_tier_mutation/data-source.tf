# Read the latest active tier mutation for a tier (RustFS 1.1.0 or later;
# requires admin:ListTierAction). Set mutation_id to read one exact mutation by
# id instead. The read is a point-in-time observation; the provider never polls.
data "rustfs_tier_mutation" "latest" {
  tier = "COLD"
}

# One exact mutation, for example the mutation reported as active by the
# latest read or the mutation a cancel resource names.
# data "rustfs_tier_mutation" "by_id" {
#   tier        = "COLD"
#   mutation_id = data.rustfs_tier_mutation.latest.mutation_id
# }

output "tier_mutation_state" {
  value = {
    mutation_id = data.rustfs_tier_mutation.latest.mutation_id
    kind        = data.rustfs_tier_mutation.latest.kind
    state       = data.rustfs_tier_mutation.latest.state
    progress    = data.rustfs_tier_mutation.latest.progress_seq
    idle_millis = data.rustfs_tier_mutation.latest.idle_millis
  }
}
