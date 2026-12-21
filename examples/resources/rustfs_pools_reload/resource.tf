# Trigger a pool hot reload as a one-shot action resource. Change triggers to
# run the reload again; destroying the resource does not change server state.
resource "rustfs_pools_reload" "reload" {
  triggers = {
    run = "after-expansion"
  }
}
