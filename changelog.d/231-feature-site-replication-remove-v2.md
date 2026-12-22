`rustfs_site_replication` now removes peers through the RustFS 1.1.0 durable
remove-v2 flow: it probes capabilities, runs a dry-run for the requested site
list, and executes with the returned operation id and preflight token. Servers
that do not advertise remove-v2 (1.0.x) keep using the legacy remove route;
after a successful dry-run the provider never falls back to legacy removal,
and unexpected capability-probe errors are reported instead of being hidden by
a fallback.
