// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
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

data "rustfs_vector_buckets" "all" {}
`, name)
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

func testAccVectorIndexConfig(bucketName string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_vector_bucket" "test" {
  name = %q
}

resource "rustfs_vector_index" "cosine" {
  vector_bucket   = rustfs_vector_bucket.test.name
  name            = "cosine-index"
  dimension       = 8
  distance_metric = "cosine"

  metadata_configuration {
    non_filterable_metadata_keys = ["private"]

    text_search_configurations = [{
      metadata_key = "body"
      language     = "en"
    }]
  }
}

resource "rustfs_vector_index" "euclidean" {
  vector_bucket   = rustfs_vector_bucket.test.name
  name            = "euclidean-index"
  dimension       = 4
  distance_metric = "euclidean"
}

data "rustfs_vector_indexes" "test" {
  vector_bucket = rustfs_vector_bucket.test.name
}
`, bucketName)
}

func TestAccVectorIndexResource(t *testing.T) {
	testAccSkipUnlessVectorVectors(t)
	bucketName := fmt.Sprintf("tf-test-vector-index-%d", acctest.RandInt())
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
resource "rustfs_vector_bucket" "test" {
  name = %q
}

resource "rustfs_vector_index" "test" {
  vector_bucket   = rustfs_vector_bucket.test.name
  name            = "drift-index"
  dimension       = 4
  distance_metric = "cosine"
}
`, bucketName)
}

func TestAccVectorIndex_outOfBandDelete(t *testing.T) {
	testAccSkipUnlessVectorVectors(t)
	bucketName := fmt.Sprintf("tf-test-vector-drift-%d", acctest.RandInt())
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
