resource "rustfs_vector_bucket" "example" {
  name = "example-vectors"
}

# Every configurable attribute carries RequiresReplace: CreateIndex takes the
# whole configuration and changing any attribute creates a new index. RustFS
# 1.1.0 supports float32 vectors, cosine/euclidean distance and ENHANCED mode.
# Metadata key and text-search collections are sets: order does not matter and
# an explicitly empty collection is preserved.
resource "rustfs_vector_index" "documents" {
  vector_bucket   = rustfs_vector_bucket.example.name
  name            = "documents"
  dimension       = 384
  distance_metric = "cosine"

  metadata_configuration = {
    non_filterable_metadata_keys = ["source_url"]

    text_search_configurations = [{
      metadata_key = "title"
      language     = "en"
    }]
  }
}

output "documents_index_arn" {
  value = rustfs_vector_index.documents.arn
}
