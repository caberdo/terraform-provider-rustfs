# List every index in one vector bucket, sorted by index name. Set prefix to a
# plain index-name prefix to narrow the listing.
data "rustfs_vector_indexes" "all" {
  vector_bucket = "example-vectors"
}

output "vector_index_names" {
  value = [for index in data.rustfs_vector_indexes.all.indexes : index.index_name]
}
