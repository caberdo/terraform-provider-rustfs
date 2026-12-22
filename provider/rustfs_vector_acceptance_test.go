// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// S3 Vectors is a RustFS 1.1.0 feature. Every acceptance test below skips on
// older matrix cells before touching the server.
func testAccSkipUnlessVectorVectors(t *testing.T) {
	t.Helper()
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
}

func testAccVectorBucketConfig(name string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_vector_bucket" "test" {
  name = %q
}

data "rustfs_vector_buckets" "all" {
  depends_on = [rustfs_vector_bucket.test]
}
`, name)
}

// testAccVectorBucketListed checks that the vector_buckets data source lists
// the managed bucket by name with the same ARN and a creation time. The test
// runs in parallel with other vector tests, so the bucket is not necessarily
// entry 0.
func testAccVectorBucketListed() resource.TestCheckFunc {
	return func(s *terraform.State) error {
		bucketState, ok := s.RootModule().Resources["rustfs_vector_bucket.test"]
		if !ok {
			return fmt.Errorf("rustfs_vector_bucket.test not found in state")
		}
		bucketName := bucketState.Primary.Attributes["name"]
		bucketARN := bucketState.Primary.Attributes["arn"]
		listState, ok := s.RootModule().Resources["data.rustfs_vector_buckets.all"]
		if !ok {
			return fmt.Errorf("data.rustfs_vector_buckets.all not found in state")
		}
		count, err := strconv.Atoi(listState.Primary.Attributes["buckets.#"])
		if err != nil {
			return fmt.Errorf("data.rustfs_vector_buckets.all has no readable buckets count: %w", err)
		}
		for i := 0; i < count; i++ {
			prefix := fmt.Sprintf("buckets.%d.", i)
			if listState.Primary.Attributes[prefix+"name"] != bucketName {
				continue
			}
			if got := listState.Primary.Attributes[prefix+"arn"]; got != bucketARN {
				return fmt.Errorf("vector bucket %q listed with arn %q, want %q", bucketName, got, bucketARN)
			}
			if listState.Primary.Attributes[prefix+"created_at"] == "" {
				return fmt.Errorf("vector bucket %q listed without created_at", bucketName)
			}
			return nil
		}
		return fmt.Errorf("data.rustfs_vector_buckets.all did not list vector bucket %q (got %d buckets)", bucketName, count)
	}
}

func TestAccVectorBucketResource(t *testing.T) {
	testAccSkipUnlessVectorVectors(t)
	name := fmt.Sprintf("tf-test-vector-bucket-%d", acctest.RandInt())
	resourceName := "rustfs_vector_bucket.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccVectorBucketConfig(name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "name", name),
					resource.TestCheckResourceAttr(resourceName, "id", name),
					resource.TestCheckResourceAttrSet(resourceName, "arn"),
					resource.TestCheckResourceAttrSet(resourceName, "created_at"),
					resource.TestCheckResourceAttrSet("data.rustfs_vector_buckets.all", "buckets.0.name"),
					resource.TestCheckResourceAttrSet("data.rustfs_vector_buckets.all", "buckets.0.arn"),
					testAccVectorBucketListed(),
				),
			},
			{
				Config:             testAccVectorBucketConfig(name),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:                         resourceName,
				ImportState:                          true,
				ImportStateId:                        name,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
			},
		},
	})
}

func testAccVectorBucketPolicyConfig(bucketName, sid, action string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_vector_bucket" "test" {
  name = %q
}

resource "rustfs_vector_bucket_policy" "test" {
  vector_bucket = rustfs_vector_bucket.test.name

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = %q
      Effect    = "Allow"
      Principal = { AWS = ["arn:aws:iam::123456789012:root"] }
      Action    = [%q]
      Resource  = [rustfs_vector_bucket.test.arn]
    }]
  })
}
`, bucketName, sid, action)
}

func TestAccVectorBucketPolicyResource(t *testing.T) {
	testAccSkipUnlessVectorVectors(t)
	bucketName := fmt.Sprintf("tf-test-vector-policy-%d", acctest.RandInt())
	resourceName := "rustfs_vector_bucket_policy.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccVectorBucketPolicyConfig(bucketName, "AllowRead", "s3vectors:GetVectorBucket"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "vector_bucket", bucketName),
					resource.TestCheckResourceAttr(resourceName, "id", bucketName),
					resource.TestCheckResourceAttrSet(resourceName, "policy"),
				),
			},
			{
				Config: testAccVectorBucketPolicyConfig(bucketName, "AllowList", "s3vectors:ListIndexes"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "vector_bucket", bucketName),
					resource.TestCheckResourceAttrSet(resourceName, "policy"),
				),
			},
			{
				Config:             testAccVectorBucketPolicyConfig(bucketName, "AllowList", "s3vectors:ListIndexes"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:                         resourceName,
				ImportState:                          true,
				ImportStateId:                        bucketName,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "vector_bucket",
			},
			// Removing the policy resource destroys the policy while the vector
			// bucket stays managed.
			{
				Config: testAccVectorBucketConfig(bucketName),
			},
		},
	})
}

func testAccVectorBucketTagsConfig(bucketName string, tags string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_vector_bucket" "test" {
  name = %q
}

resource "rustfs_vector_bucket_tags" "test" {
  vector_bucket = rustfs_vector_bucket.test.name
  tags          = %s
}
`, bucketName, tags)
}

func TestAccVectorBucketTagsResource(t *testing.T) {
	testAccSkipUnlessVectorVectors(t)
	bucketName := fmt.Sprintf("tf-test-vector-tags-%d", acctest.RandInt())
	resourceName := "rustfs_vector_bucket_tags.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccVectorBucketTagsConfig(bucketName, `{ environment = "test", team = "platform" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "vector_bucket", bucketName),
					resource.TestCheckResourceAttr(resourceName, "tags.environment", "test"),
					resource.TestCheckResourceAttr(resourceName, "tags.team", "platform"),
				),
			},
			{
				// In-place tag update: change one value, remove one key and add
				// one key.
				Config: testAccVectorBucketTagsConfig(bucketName, `{ environment = "production", owner = "data" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "tags.environment", "production"),
					resource.TestCheckResourceAttr(resourceName, "tags.owner", "data"),
					resource.TestCheckNoResourceAttr(resourceName, "tags.team"),
				),
			},
			{
				Config:             testAccVectorBucketTagsConfig(bucketName, `{ environment = "production", owner = "data" }`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:                         resourceName,
				ImportState:                          true,
				ImportStateId:                        bucketName,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "vector_bucket",
			},
		},
	})
}

// testAccCreateVectorBucket creates a vector bucket out of band for tests
// whose resource is an index. RustFS 1.1.0 queues index retirement for
// background vector maintenance (disabled by default, discovery every 300s),
// so a vector bucket that ever held an index refuses DeleteVectorBucket with
// 409 ConflictException until that maintenance runs. Keeping the bucket out of
// Terraform state lets the index tests destroy their indexes cleanly; the
// ephemeral acceptance fixture removes the bucket with its data volume.
func testAccCreateVectorBucket(t *testing.T, name string) {
	t.Helper()
	admin := testAccAdminClient()
	service := admin.ForService(rustfs.ServiceS3Vectors, rustfs.WithSigningRegion(vectorServiceRegion()))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := service.CreateVectorBucket(ctx, name); err != nil {
		t.Fatalf("failed to create vector bucket %s out of band: %v", name, err)
	}
}

func testAccVectorIndexConfig(bucketName string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_vector_index" "cosine" {
  vector_bucket   = %q
  name            = "cosine-index"
  dimension       = 8
  distance_metric = "cosine"

  metadata_configuration = {
    non_filterable_metadata_keys = ["private"]

    text_search_configurations = [{
      metadata_key = "body"
      language     = "en"
    }]
  }
}

resource "rustfs_vector_index" "euclidean" {
  vector_bucket   = %q
  name            = "euclidean-index"
  dimension       = 4
  distance_metric = "euclidean"
}

data "rustfs_vector_indexes" "test" {
  vector_bucket = %q

  depends_on = [rustfs_vector_index.cosine, rustfs_vector_index.euclidean]
}
`, bucketName, bucketName, bucketName)
}

func TestAccVectorIndexResource(t *testing.T) {
	testAccSkipUnlessVectorVectors(t)
	bucketName := fmt.Sprintf("tf-test-vector-index-%d", acctest.RandInt())
	testAccCreateVectorBucket(t, bucketName)
	cosineName := "rustfs_vector_index.cosine"
	euclideanName := "rustfs_vector_index.euclidean"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccVectorIndexConfig(bucketName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(cosineName, "distance_metric", "cosine"),
					resource.TestCheckResourceAttr(cosineName, "data_type", "float32"),
					resource.TestCheckResourceAttr(cosineName, "dimension", "8"),
					resource.TestCheckResourceAttrSet(cosineName, "arn"),
					resource.TestCheckResourceAttrSet(cosineName, "creation_time"),
					resource.TestCheckResourceAttrSet(cosineName, "index_mode"),
					resource.TestCheckResourceAttr(euclideanName, "distance_metric", "euclidean"),
					resource.TestCheckResourceAttr(euclideanName, "dimension", "4"),
					resource.TestCheckResourceAttrSet("data.rustfs_vector_indexes.test", "indexes.0.index_name"),
					resource.TestCheckResourceAttrSet("data.rustfs_vector_indexes.test", "indexes.0.index_arn"),
				),
			},
			{
				Config:             testAccVectorIndexConfig(bucketName),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:                         cosineName,
				ImportState:                          true,
				ImportStateId:                        bucketName + "/cosine-index",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
			},
		},
	})
}

func testAccVectorIndexTextSearchConfig(bucketName string, entries string, extra string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_vector_index" "test" {
  vector_bucket   = %q
  name            = "text-index"
  dimension       = 4
  distance_metric = "cosine"

  metadata_configuration = {
    non_filterable_metadata_keys = ["private", "internal"]
    text_search_configurations = [
%s
    ]
  }
%s
}
`, bucketName, entries, extra)
}

const testAccVectorTextSearchEntriesOrdered = `      {
        metadata_key = "body"
        language     = "fr"
      },
      {
        metadata_key = "title"
        language     = "en"
      },
      {
        metadata_key = "summary"
      },`

const testAccVectorTextSearchEntriesReordered = `      {
        metadata_key = "summary"
      },
      {
        metadata_key = "title"
        language     = "en"
      },
      {
        metadata_key = "body"
        language     = "fr"
      },`

const testAccVectorTextSearchEntriesOmittedLanguage = `      {
        metadata_key = "title"
      },
      {
        metadata_key = "body"
      },
      {
        metadata_key = "summary"
      },`

func TestAccVectorIndexTextSearchSetPlanning(t *testing.T) {
	testAccSkipUnlessVectorVectors(t)
	bucketName := fmt.Sprintf("tf-test-vector-sets-%d", acctest.RandInt())
	testAccCreateVectorBucket(t, bucketName)
	resourceName := "rustfs_vector_index.test"
	orderedConfig := testAccVectorIndexTextSearchConfig(bucketName, testAccVectorTextSearchEntriesOrdered, "")
	reorderedConfig := testAccVectorIndexTextSearchConfig(bucketName, testAccVectorTextSearchEntriesReordered, "")
	omittedLanguageConfig := testAccVectorIndexTextSearchConfig(bucketName, testAccVectorTextSearchEntriesOmittedLanguage, "")
	expectNoChanges := resource.ConfigPlanChecks{
		PostApplyPreRefresh: []plancheck.PlanCheck{
			plancheck.ExpectEmptyPlan(),
			plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionNoop),
		},
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: orderedConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "name", "text-index"),
					resource.TestCheckResourceAttr(resourceName, "metadata_configuration.non_filterable_metadata_keys.#", "2"),
					resource.TestCheckResourceAttr(resourceName, "metadata_configuration.text_search_configurations.#", "3"),
					resource.TestCheckTypeSetElemNestedAttrs(resourceName,
						"metadata_configuration.text_search_configurations.*", map[string]string{
							"metadata_key": "body",
							"language":     "fr",
						}),
					resource.TestCheckTypeSetElemNestedAttrs(resourceName,
						"metadata_configuration.text_search_configurations.*", map[string]string{
							"metadata_key": "title",
							"language":     "en",
						}),
					resource.TestCheckTypeSetElemNestedAttrs(resourceName,
						"metadata_configuration.text_search_configurations.*", map[string]string{
							"metadata_key": "summary",
							"status":       "ACTIVE",
						}),
				),
			},
			{
				Config:             orderedConfig,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
				ConfigPlanChecks:   expectNoChanges,
			},
			{
				// Reordering the configured set entries must not change the plan.
				Config:             reorderedConfig,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
				ConfigPlanChecks:   expectNoChanges,
			},
			{
				// Omitting language on entries that had an explicit value preserves
				// the prior state value (Optional+Computed) instead of clearing it.
				Config:             omittedLanguageConfig,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
				ConfigPlanChecks:   expectNoChanges,
			},
			{
				Config: reorderedConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "metadata_configuration.non_filterable_metadata_keys.#", "2"),
					resource.TestCheckResourceAttr(resourceName, "metadata_configuration.text_search_configurations.#", "3"),
					resource.TestCheckTypeSetElemNestedAttrs(resourceName,
						"metadata_configuration.text_search_configurations.*", map[string]string{
							"metadata_key": "body",
							"language":     "fr",
						}),
					resource.TestCheckTypeSetElemNestedAttrs(resourceName,
						"metadata_configuration.text_search_configurations.*", map[string]string{
							"metadata_key": "title",
							"language":     "en",
						}),
				),
			},
		},
	})
}

func testAccVectorIndexEmptyMetadataConfig(bucketName string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_vector_index" "empty" {
  vector_bucket   = %q
  name            = "empty-metadata-index"
  dimension       = 3
  distance_metric = "euclidean"

  metadata_configuration = {
    non_filterable_metadata_keys = []
    text_search_configurations   = []
  }
}
`, bucketName)
}

func TestAccVectorIndexExplicitEmptyMetadata(t *testing.T) {
	testAccSkipUnlessVectorVectors(t)
	bucketName := fmt.Sprintf("tf-test-vector-empty-%d", acctest.RandInt())
	testAccCreateVectorBucket(t, bucketName)
	resourceName := "rustfs_vector_index.empty"
	cfg := testAccVectorIndexEmptyMetadataConfig(bucketName)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "name", "empty-metadata-index"),
					resource.TestCheckResourceAttr(resourceName, "metadata_configuration.non_filterable_metadata_keys.#", "0"),
					resource.TestCheckResourceAttr(resourceName, "metadata_configuration.text_search_configurations.#", "0"),
				),
			},
			{
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
						plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionNoop),
					},
				},
			},
		},
	})
}

func testAccDeleteVectorIndexOutOfBand(t *testing.T, bucketName, indexName string) resource.TestCheckFunc {
	t.Helper()
	return func(*terraform.State) error {
		admin := testAccAdminClient()
		service := admin.ForService(rustfs.ServiceS3Vectors, rustfs.WithSigningRegion(vectorServiceRegion()))
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := service.DeleteVectorIndex(ctx, bucketName, indexName); err != nil {
			return fmt.Errorf("failed to delete index %s/%s out of band: %w", bucketName, indexName, err)
		}
		return nil
	}
}

func testAccVectorIndexDriftConfig(bucketName string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_vector_index" "test" {
  vector_bucket   = %q
  name            = "drift-index"
  dimension       = 4
  distance_metric = "cosine"
}
`, bucketName)
}

func TestAccVectorIndex_outOfBandDelete(t *testing.T) {
	testAccSkipUnlessVectorVectors(t)
	bucketName := fmt.Sprintf("tf-test-vector-drift-%d", acctest.RandInt())
	testAccCreateVectorBucket(t, bucketName)
	indexName := "rustfs_vector_index.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccVectorIndexDriftConfig(bucketName),
				Check:  resource.TestCheckResourceAttr(indexName, "name", "drift-index"),
			},
			{
				Config:             testAccVectorIndexDriftConfig(bucketName),
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccDeleteVectorIndexOutOfBand(t, bucketName, "drift-index"),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(indexName, plancheck.ResourceActionCreate),
					},
				},
			},
			{
				Config: testAccVectorIndexDriftConfig(bucketName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(indexName, "name", "drift-index"),
					resource.TestCheckResourceAttrSet(indexName, "arn"),
				),
			},
		},
	})
}
