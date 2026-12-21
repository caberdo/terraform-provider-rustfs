// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestAccS3TableBucket_basic(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})

	name := fmt.Sprintf("tf-acc-s3-table-%d", acctest.RandInt())
	otherName := fmt.Sprintf("tf-acc-s3-table-b-%d", acctest.RandInt())
	resourceName := "rustfs_s3_table_bucket.test"
	singleDataSource := "data.rustfs_s3_table_bucket.test"
	listDataSource := "data.rustfs_s3_table_buckets.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckS3TableBucketDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccS3TableBucketConfig(name),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "name", name),
					resource.TestCheckResourceAttrSet(resourceName, "arn"),
					resource.TestCheckResourceAttrSet(resourceName, "created_at"),
					resource.TestCheckResourceAttrSet(resourceName, "owner_account_id"),
					resource.TestCheckResourceAttrPair(singleDataSource, "name", resourceName, "name"),
					resource.TestCheckResourceAttrPair(singleDataSource, "arn", resourceName, "arn"),
					resource.TestCheckResourceAttrPair(singleDataSource, "created_at", resourceName, "created_at"),
					resource.TestCheckResourceAttrPair(singleDataSource, "owner_account_id", resourceName, "owner_account_id"),
					testAccCheckS3TableBucketListed(listDataSource, name),
				),
			},
			{
				Config:             testAccS3TableBucketConfig(name),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// name is create-only: changing it must plan a replacement.
				Config:             testAccS3TableBucketResourceOnly(otherName),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionReplace),
					},
				},
			},
			{
				ResourceName: resourceName,
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					rs, ok := s.RootModule().Resources[resourceName]
					if !ok {
						return "", fmt.Errorf("not found: %s", resourceName)
					}
					return rs.Primary.Attributes["arn"], nil
				},
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "arn",
			},
		},
	})
}

func TestAccS3TableBucket_nameValidation(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      testAccS3TableBucketResourceOnly("rustfs-v-reserved"),
				ExpectError: regexp.MustCompile(`reserved`),
			},
			{
				Config:      testAccS3TableBucketResourceOnly("Bad_Name"),
				ExpectError: regexp.MustCompile(`lowercase letters, digits and hyphens`),
			},
		},
	})
}

func TestAccS3TableBucketDataSource_absent(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})

	missing := fmt.Sprintf("tf-acc-s3-table-missing-%d", acctest.RandInt())
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig() + fmt.Sprintf(`
data "rustfs_s3_table_bucket" "missing" {
  name = %q
}
`, missing),
				ExpectError: regexp.MustCompile(`S3 table bucket not found`),
			},
		},
	})
}

func testAccS3TableBucketConfig(name string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_s3_table_bucket" "test" {
  name = %q
}

data "rustfs_s3_table_bucket" "test" {
  name = rustfs_s3_table_bucket.test.name
}

data "rustfs_s3_table_buckets" "test" {}
`, name)
}

func testAccS3TableBucketResourceOnly(name string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_s3_table_bucket" "test" {
  name = %q
}
`, name)
}

func testAccCheckS3TableBucketListed(dataSourceName, bucketName string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[dataSourceName]
		if !ok {
			return fmt.Errorf("not found: %s", dataSourceName)
		}
		for key, value := range rs.Primary.Attributes {
			if strings.HasSuffix(key, ".name") && value == bucketName {
				return nil
			}
		}
		return fmt.Errorf("table bucket %q is not listed by %s", bucketName, dataSourceName)
	}
}

func testAccCheckS3TableBucketDestroy(s *terraform.State) error {
	tables, err := testAccCheckS3TablesClient()
	if err != nil {
		return err
	}

	for _, rs := range s.RootModule().Resources {
		if rs.Type != "rustfs_s3_table_bucket" {
			continue
		}
		name := rs.Primary.Attributes["name"]
		if name == "" {
			continue
		}
		listed, err := listAllS3TableBuckets(context.Background(), tables, rustfs.TableBucketListOptions{
			Prefix: name,
			Type:   rustfs.TableBucketTypeCustomer,
		})
		if err != nil {
			return fmt.Errorf("listing table buckets to check destroy of %q: %w", name, err)
		}
		for _, bucket := range listed {
			if bucket.Name == name {
				return fmt.Errorf("S3 table bucket %q still exists with ARN %s", name, bucket.ARN)
			}
		}
	}
	return nil
}

func testAccCheckS3TablesClient() (rustfs.S3TablesClient, error) {
	resp, err := configureProviderValue(RustfsProviderModel{
		Endpoint:     types.StringNull(),
		AccessKey:    types.StringNull(),
		SecretKey:    types.StringNull(),
		AccessSecret: types.StringNull(),
		SessionToken: types.StringNull(),
		Ssl:          types.BoolNull(),
		Insecure:     types.BoolNull(),
	})
	if err != nil {
		return rustfs.S3TablesClient{}, err
	}
	if resp.Diagnostics.HasError() {
		return rustfs.S3TablesClient{}, fmt.Errorf("provider configure: %v", resp.Diagnostics)
	}
	client, ok := resp.ResourceData.(*AllClient)
	if !ok {
		return rustfs.S3TablesClient{}, fmt.Errorf("expected *AllClient in ResourceData, got %T", resp.ResourceData)
	}
	tables, err := newS3TablesClient(client)
	if err != nil {
		return rustfs.S3TablesClient{}, err
	}
	return tables, nil
}
