Update the acceptance fixture's Terraform CLI pin from `1.11.4` to `1.17.3`, the
current stable release, so acceptance runs no longer warn that the pinned CLI
is out of date. The provider itself still targets Terraform 1.0+ (plugin
protocol 6.0).
