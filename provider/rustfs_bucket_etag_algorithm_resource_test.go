// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func v110HealthinfoRoute(version string) requestRoute {
	return requestRoute{
		method:       http.MethodGet,
		pathContains: "/admin/v3/healthinfo",
		status:       http.StatusOK,
		body:         `{"version":"` + version + `"}`,
	}
}

func TestBucketETagAlgorithmResourceSchema(t *testing.T) {
	sch := resourceSchemaOf(t, NewBucketETagAlgorithmResource())
	for _, name := range []string{"bucket", "algorithm", "id"} {
		if _, ok := sch.GetAttributes()[name]; !ok {
			t.Errorf("missing attribute %q", name)
		}
	}
	bucket := sch.GetAttributes()["bucket"].(schema.StringAttribute)
	if !hasRequiresReplace(bucket.PlanModifiers) {
		t.Error("bucket must require replacement")
	}
	algorithm := sch.GetAttributes()["algorithm"].(schema.StringAttribute)
	assertStringEnumValidator(t, algorithm.Validators, "xxh3", "bogus")
	if len(algorithm.PlanModifiers) != 0 {
		t.Error("algorithm must update in place")
	}
	for name, attr := range sch.GetAttributes() {
		if attr.GetDescription() == "" {
			t.Errorf("attribute %s has no description", name)
		}
	}
}

func TestBucketETagAlgorithmResourceMetadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewBucketETagAlgorithmResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_bucket_etag_algorithm" {
		t.Errorf("expected rustfs_bucket_etag_algorithm, got %s", resp.TypeName)
	}
}

func etagModel(algorithm string) *BucketETagAlgorithmResourceModel {
	return &BucketETagAlgorithmResourceModel{
		Bucket:    types.StringValue("tf-test"),
		Algorithm: types.StringValue(algorithm),
		Id:        types.StringNull(),
	}
}

func TestBucketETagAlgorithmResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("create sets algorithm and records state", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, pathContains: "/bucket-etag/tf-test", status: http.StatusOK, body: `{"bucket":"tf-test","algorithm":"xxh3"}`},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.create(etagModel("xxh3"))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("algorithm"), "xxh3")
		assertStateString(t, resp.State, path.Root("id"), "tf-test")
		rec.assertRequest(t, "PUT")
	})

	t.Run("create failure writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusBadRequest, body: s3ErrorXML("InvalidArgument", "invalid ETag algorithm")},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		plan := etagModel("bogus")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating bucket ETag algorithm", "invalid ETag algorithm")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("old server rejects with version diagnostic before PUT", func(t *testing.T) {
		client, rec := routedClient(t, v110HealthinfoRoute("refs/tags/1.0.7"))
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		plan := etagModel("xxh3")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Bucket ETag algorithm is not available on this RustFS server", "RustFS 1.0.7")
		rec.assertNoRequest(t, "PUT")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("501 diagnostic names route and version", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("nightly"),
			requestRoute{method: http.MethodPut, status: http.StatusNotImplemented, body: s3ErrorXML("NotImplemented", "not implemented")},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		plan := etagModel("xxh3")
		resp := h.create(plan)
		assertDiagnosticDetail(t, resp.Diagnostics, "GET/PUT/DELETE /rustfs/admin/v3/bucket-etag/{bucket}")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("read mirrors server algorithm", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, pathContains: "/bucket-etag/tf-test", status: http.StatusOK, body: `{"bucket":"tf-test","algorithm":"md5"}`},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.read(etagModel("xxh3"))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("algorithm"), "md5")
	})

	t.Run("read removes state when no override exists", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusOK, body: `{"bucket":"tf-test","algorithm":null}`},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.read(etagModel("xxh3"))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateRemoved(t, resp.State)
	})

	t.Run("read removes state on missing bucket", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusNotFound, body: s3ErrorXML("NoSuchBucket", "gone")},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.read(etagModel("xxh3"))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateRemoved(t, resp.State)
	})

	t.Run("read bare 404 keeps state instead of treating it as missing", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusNotFound, body: ""},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.read(etagModel("xxh3"))
		assertDiagnosticDetail(t, resp.Diagnostics, "/rustfs/admin/v3/bucket-etag/{bucket}")
		assertStatePresent(t, resp.State)
	})

	t.Run("read reports other failures and keeps state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.read(etagModel("xxh3"))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading bucket ETag algorithm", "AccessDenied")
		assertStatePresent(t, resp.State)
	})

	t.Run("update changes algorithm in place", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, pathContains: "/bucket-etag/tf-test", status: http.StatusOK, body: `{"bucket":"tf-test","algorithm":"md5"}`},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.update(etagModel("md5"), etagModel("xxh3"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "PUT")
		assertStateString(t, resp.State, path.Root("algorithm"), "md5")
	})

	t.Run("update failure keeps prior state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.update(etagModel("md5"), etagModel("xxh3"))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error updating bucket ETag algorithm", "AccessDenied")
		assertStateString(t, resp.State, path.Root("algorithm"), "xxh3")
	})

	t.Run("delete clears override and tolerates missing bucket", func(t *testing.T) {
		for name, route := range map[string]requestRoute{
			"removed":     {method: http.MethodDelete, status: http.StatusOK},
			"bucket gone": {method: http.MethodDelete, status: http.StatusNotFound, body: s3ErrorXML("NoSuchBucket", "gone")},
		} {
			t.Run(name, func(t *testing.T) {
				client, rec := routedClient(t, v110HealthinfoRoute("refs/tags/1.1.0"), route)
				h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
				resp := h.delete(etagModel("xxh3"))
				requireNoDiagnostics(t, resp.Diagnostics)
				rec.assertRequest(t, "DELETE")
			})
		}
	})

	t.Run("delete bare 404 is an error not a silent success", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodDelete, status: http.StatusNotFound, body: ""},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.delete(etagModel("xxh3"))
		assertDiagnosticDetail(t, resp.Diagnostics, "/rustfs/admin/v3/bucket-etag/{bucket}")
	})

	t.Run("delete tolerates structured InternalError bucket not found", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodDelete, status: http.StatusInternalServerError, body: s3ErrorXML("InternalError", "failed to capture bucket incarnation: Bucket not found: tf-test")},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.delete(etagModel("xxh3"))
		requireNoDiagnostics(t, resp.Diagnostics)
	})

	t.Run("delete reports real server errors", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodDelete, status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), client)
		resp := h.delete(etagModel("xxh3"))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error deleting bucket ETag algorithm", "AccessDenied")
	})

	t.Run("import passes through bucket", func(t *testing.T) {
		r := NewBucketETagAlgorithmResource()
		importer := r.(resource.ResourceWithImportState)
		resp := &resource.ImportStateResponse{State: resourceState(t, resourceSchemaOf(t, r), etagModel("xxh3"))}
		importer.ImportState(context.Background(), resource.ImportStateRequest{ID: "tf-test"}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("bucket"), "tf-test")
	})

	t.Run("configure rejects foreign provider data", func(t *testing.T) {
		h := newCRUDHarness(t, NewBucketETagAlgorithmResource(), cannedClient(t, http.StatusOK, ""))
		resp := h.configure("not-a-client")
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
	})
}

func TestAccBucketETagAlgorithm(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	name := fmt.Sprintf("tf-test-etag-%d", acctest.RandInt())
	resourceName := "rustfs_bucket_etag_algorithm.test"

	tfresource.ParallelTest(t, tfresource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBucketETagDestroy,
		Steps: []tfresource.TestStep{
			{
				Config: testAccBucketETagConfig(name, "xxh3"),
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr(resourceName, "algorithm", "xxh3"),
					testAccCheckBucketETagOnServer(name, "xxh3"),
				),
			},
			{
				Config: testAccBucketETagConfig(name, "md5"),
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr(resourceName, "algorithm", "md5"),
					testAccCheckBucketETagOnServer(name, "md5"),
				),
			},
			{
				ResourceName:                         resourceName,
				ImportStateId:                        name,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "bucket",
			},
		},
	})
}

func testAccBucketETagConfig(bucket, algorithm string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_bucket" "test" {
  name = "%s"
}

resource "rustfs_bucket_etag_algorithm" "test" {
  bucket     = rustfs_bucket.test.name
  algorithm  = "%s"
  depends_on = [rustfs_bucket.test]
}
`, bucket, algorithm)
}

func testAccCheckBucketETagOnServer(bucket, want string) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		client := testAccAdminClient()
		got, err := client.GetBucketETagAlgorithm(context.Background(), bucket)
		if err != nil {
			return fmt.Errorf("read ETag algorithm: %w", err)
		}
		if got.Algorithm != want {
			return fmt.Errorf("ETag algorithm = %q, want %q", got.Algorithm, want)
		}
		return nil
	}
}

func testAccCheckBucketETagDestroy(s *terraform.State) error {
	client := testAccAdminClient()
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "rustfs_bucket_etag_algorithm" {
			continue
		}
		bucket := rs.Primary.Attributes["bucket"]
		got, err := client.GetBucketETagAlgorithm(context.Background(), bucket)
		if err != nil {
			if rustfs.IsAPIErrorCode(err, "NoSuchBucket") {
				continue
			}
			return fmt.Errorf("read ETag algorithm for %s during destroy check: %w", bucket, err)
		}
		if got.Algorithm != "" {
			return fmt.Errorf("ETag algorithm override for %s still exists: %q", bucket, got.Algorithm)
		}
	}
	return nil
}
