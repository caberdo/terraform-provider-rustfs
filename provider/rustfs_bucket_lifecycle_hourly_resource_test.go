// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const hourlyDocA = `{"version":1,"rules":[{"id":"cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}`
const hourlyDocB = `{"version":1,"rules":[{"id":"cache","status":"Enabled","hours":12,"filter":{"prefix":"cache/"}}]}`
const hourlyRevisionA = "11111111-1111-4111-8111-111111111111"
const hourlyRevisionB = "22222222-2222-4222-8222-222222222222"

func hourlyServerBody(revision, document string) string {
	// Turn the canonical update document into the server's response with its
	// server-managed revision inserted.
	return strings.Replace(document, `{"version":1,`, `{"version":1,"revision":"`+revision+`",`, 1)
}

func TestBucketLifecycleHourlyResourceSchema(t *testing.T) {
	sch := resourceSchemaOf(t, NewBucketLifecycleHourlyResource())
	attrs := sch.GetAttributes()
	for _, name := range []string{"bucket", "id", "document", "revision"} {
		if _, ok := attrs[name]; !ok {
			t.Errorf("missing attribute %q", name)
		}
		if attrs[name].GetDescription() == "" {
			t.Errorf("attribute %s has no description", name)
		}
	}
	bucket := attrs["bucket"].(schema.StringAttribute)
	if !hasRequiresReplace(bucket.PlanModifiers) {
		t.Error("bucket must require replacement")
	}
}

func TestBucketLifecycleHourlyResourceMetadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewBucketLifecycleHourlyResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_bucket_lifecycle_hourly" {
		t.Errorf("expected rustfs_bucket_lifecycle_hourly, got %s", resp.TypeName)
	}
}

func hourlyModel(bucket, document, revision string) *BucketLifecycleHourlyResourceModel {
	model := &BucketLifecycleHourlyResourceModel{
		Bucket:   types.StringValue(bucket),
		Document: types.StringValue(document),
		Id:       types.StringNull(),
		Revision: types.StringNull(),
	}
	if revision != "" {
		model.Revision = types.StringValue(revision)
	}
	return model
}

func TestBucketLifecycleHourlyResourceValidateConfig(t *testing.T) {
	t.Run("rejects invalid JSON", func(t *testing.T) {
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), cannedClient(t, http.StatusOK, ""))
		resp := h.validateConfig(hourlyModel("b", "not-json", ""))
		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid hourly lifecycle document", "valid JSON object")
	})

	t.Run("accepts valid object", func(t *testing.T) {
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), cannedClient(t, http.StatusOK, ""))
		resp := h.validateConfig(hourlyModel("b", hourlyDocA, ""))
		requireNoDiagnostics(t, resp.Diagnostics)
	})
}

func TestBucketLifecycleHourlyResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("create reads current revision then writes document", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, pathContains: "/buckets/bfx/lifecycle/hourly", status: http.StatusOK, body: hourlyServerBody(hourlyRevisionA, `{"version":1,"rules":[]}`)},
			requestRoute{method: http.MethodPut, pathContains: "/buckets/bfx/lifecycle/hourly", status: http.StatusOK, body: hourlyServerBody(hourlyRevisionB, hourlyDocA)},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		resp := h.create(hourlyModel("bfx", hourlyDocA, ""))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "GET")
		rec.assertRequest(t, "PUT")
		assertStateString(t, resp.State, path.Root("revision"), hourlyRevisionB)
		assertStateString(t, resp.State, path.Root("document"), hourlyDocA)
		assertStateString(t, resp.State, path.Root("id"), "bfx")
	})

	t.Run("create failure writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusOK, body: hourlyServerBody(hourlyRevisionA, `{"version":1,"rules":[]}`)},
			requestRoute{method: http.MethodPut, status: http.StatusBadRequest, body: s3ErrorXML("InvalidArgument", "hours must be positive")},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		plan := hourlyModel("bfx", hourlyDocA, "")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating bucket hourly lifecycle configuration", "hours must be positive")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("old server rejects with version diagnostic", func(t *testing.T) {
		client, rec := routedClient(t, v110HealthinfoRoute("refs/tags/1.0.7"))
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		plan := hourlyModel("bfx", hourlyDocA, "")
		resp := h.create(plan)
		assertDiagnosticDetail(t, resp.Diagnostics, "RustFS 1.0.7")
		rec.assertNoRequest(t, "PUT")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("501 diagnostic names v4 route", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("nightly"),
			requestRoute{method: http.MethodGet, status: http.StatusNotImplemented, body: s3ErrorXML("NotImplemented", "no")},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		plan := hourlyModel("bfx", hourlyDocA, "")
		resp := h.create(plan)
		assertDiagnosticDetail(t, resp.Diagnostics, "/rustfs/admin/v4/buckets/{bucket}/lifecycle/hourly")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("read mirrors server document and revision", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusOK, body: hourlyServerBody(hourlyRevisionB, hourlyDocB)},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		resp := h.read(hourlyModel("bfx", hourlyDocA, hourlyRevisionA))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("document"), hourlyDocB)
		assertStateString(t, resp.State, path.Root("revision"), hourlyRevisionB)
	})

	t.Run("read removes state when bucket is missing", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusNotFound, body: s3ErrorXML("NoSuchBucket", "gone")},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		resp := h.read(hourlyModel("bfx", hourlyDocA, hourlyRevisionA))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateRemoved(t, resp.State)
	})

	t.Run("read reports server error and keeps state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		resp := h.read(hourlyModel("bfx", hourlyDocA, hourlyRevisionA))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading bucket hourly lifecycle configuration", "AccessDenied")
		assertStatePresent(t, resp.State)
	})

	t.Run("update writes new document with prior revision", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusOK, body: hourlyServerBody(hourlyRevisionB, hourlyDocB)},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		resp := h.update(hourlyModel("bfx", hourlyDocB, ""), hourlyModel("bfx", hourlyDocA, hourlyRevisionA))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "PUT")
		assertStateString(t, resp.State, path.Root("document"), hourlyDocB)
		assertStateString(t, resp.State, path.Root("revision"), hourlyRevisionB)
	})

	t.Run("update conflict asks for refresh and keeps prior state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusPreconditionFailed, body: s3ErrorXML("PreconditionFailed", "stale revision")},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		resp := h.update(hourlyModel("bfx", hourlyDocB, ""), hourlyModel("bfx", hourlyDocA, hourlyRevisionA))
		assertErrorDiagnostic(t, resp.Diagnostics, "Hourly lifecycle configuration conflict", "terraform refresh")
		assertStateString(t, resp.State, path.Root("revision"), hourlyRevisionA)
		assertStateString(t, resp.State, path.Root("document"), hourlyDocA)
	})

	t.Run("delete clears with empty PUT and warns", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusOK, body: hourlyServerBody(hourlyRevisionB, `{"version":1,"rules":[]}`)},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		resp := h.delete(hourlyModel("bfx", hourlyDocA, hourlyRevisionA))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "PUT")
		if len(resp.Diagnostics) != 1 || resp.Diagnostics[0].Severity().String() != "Warning" {
			t.Fatalf("expected one warning, got %v", resp.Diagnostics)
		}
		if !strings.Contains(resp.Diagnostics[0].Detail(), "no DELETE route") {
			t.Errorf("warning detail = %q", resp.Diagnostics[0].Detail())
		}
	})

	t.Run("delete tolerates missing bucket", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusNotFound, body: s3ErrorXML("NoSuchBucket", "gone")},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		resp := h.delete(hourlyModel("bfx", hourlyDocA, hourlyRevisionA))
		requireNoDiagnostics(t, resp.Diagnostics)
	})

	t.Run("delete conflict reports refresh", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusPreconditionFailed, body: s3ErrorXML("PreconditionFailed", "stale revision")},
		)
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), client)
		resp := h.delete(hourlyModel("bfx", hourlyDocA, hourlyRevisionA))
		assertErrorDiagnostic(t, resp.Diagnostics, "Hourly lifecycle configuration conflict", "terraform refresh")
	})

	t.Run("import passes through bucket", func(t *testing.T) {
		r := NewBucketLifecycleHourlyResource()
		importer := r.(resource.ResourceWithImportState)
		resp := &resource.ImportStateResponse{State: resourceState(t, resourceSchemaOf(t, r), hourlyModel("bfx", hourlyDocA, hourlyRevisionA))}
		importer.ImportState(context.Background(), resource.ImportStateRequest{ID: "bfx"}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("bucket"), "bfx")
	})

	t.Run("configure rejects foreign provider data", func(t *testing.T) {
		h := newCRUDHarness(t, NewBucketLifecycleHourlyResource(), cannedClient(t, http.StatusOK, ""))
		resp := h.configure("not-a-client")
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
	})
}

func TestAccBucketLifecycleHourly(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	name := fmt.Sprintf("tf-test-hourly-%d", acctest.RandInt())
	resourceName := "rustfs_bucket_lifecycle_hourly.test"

	tfresource.ParallelTest(t, tfresource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckHourlyLifecycleDestroy,
		Steps: []tfresource.TestStep{
			{
				Config: testAccHourlyLifecycleConfig(name, hourlyDocA),
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr(resourceName, "document", hourlyDocA),
					testAccCheckHourlyLifecycleOnServer(name, hourlyDocA),
				),
			},
			{
				Config: testAccHourlyLifecycleConfig(name, hourlyDocB),
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr(resourceName, "document", hourlyDocB),
					testAccCheckHourlyLifecycleOnServer(name, hourlyDocB),
				),
			},
			{
				Config:             testAccHourlyLifecycleConfig(name, hourlyDocB),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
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

func testAccHourlyLifecycleConfig(bucket, document string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_bucket" "test" {
  name = "%s"
}

resource "rustfs_bucket_lifecycle_hourly" "test" {
  bucket     = rustfs_bucket.test.name
  document   = <<-JSON
%s
JSON
  depends_on = [rustfs_bucket.test]
}
`, bucket, document)
}

func testAccCheckHourlyLifecycleOnServer(bucket, wantDocument string) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		client := testAccAdminClient()
		got, err := client.GetBucketLifecycleHourly(context.Background(), bucket)
		if err != nil {
			return fmt.Errorf("read hourly lifecycle: %w", err)
		}
		if got.Document != wantDocument {
			return fmt.Errorf("document = %q, want %q", got.Document, wantDocument)
		}
		return nil
	}
}

func testAccCheckHourlyLifecycleDestroy(s *terraform.State) error {
	client := testAccAdminClient()
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "rustfs_bucket_lifecycle_hourly" {
			continue
		}
		bucket := rs.Primary.Attributes["bucket"]
		got, err := client.GetBucketLifecycleHourly(context.Background(), bucket)
		if err != nil {
			continue
		}
		if strings.TrimSpace(got.Document) != `{"version":1,"rules":[]}` {
			return fmt.Errorf("hourly lifecycle for %s was not cleared: %q", bucket, got.Document)
		}
	}
	return nil
}
