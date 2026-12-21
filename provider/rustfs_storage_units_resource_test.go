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
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestStorageUnitsResourceSchema(t *testing.T) {
	sch := resourceSchemaOf(t, NewStorageUnitsResource())
	attrs := sch.GetAttributes()
	if len(attrs) != 2 {
		t.Errorf("expected 2 attributes, got %d", len(attrs))
	}
	units, ok := attrs["units"].(schema.StringAttribute)
	if !ok {
		t.Fatal("units must be a StringAttribute")
	}
	assertStringEnumValidator(t, units.Validators, "decimal", "bogus")
	for name, attr := range attrs {
		if attr.GetDescription() == "" {
			t.Errorf("attribute %s has no description", name)
		}
	}
}

func TestStorageUnitsResourceMetadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewStorageUnitsResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_storage_units" {
		t.Errorf("expected rustfs_storage_units, got %s", resp.TypeName)
	}
}

func storageUnitsModel(units string) *StorageUnitsResourceModel {
	return &StorageUnitsResourceModel{
		ID:    types.StringNull(),
		Units: types.StringValue(units),
	}
}

func TestStorageUnitsResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("create upserts and records fixed id", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, pathContains: "/storage-units", status: http.StatusOK, body: `{"mode":"decimal","can_update":true}`},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.create(storageUnitsModel("decimal"))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("id"), "storage-units")
		assertStateString(t, resp.State, path.Root("units"), "decimal")
		rec.assertRequest(t, "PUT")
	})

	t.Run("create failure writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "config update denied")},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		plan := storageUnitsModel("decimal")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error setting storage units", "config update denied")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("old server rejects before PUT", func(t *testing.T) {
		client, rec := routedClient(t, v110HealthinfoRoute("refs/tags/1.0.7"))
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		plan := storageUnitsModel("decimal")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Storage units are not available on this RustFS server", "RustFS 1.0.7")
		rec.assertNoRequest(t, "PUT")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("501 diagnostic carries route and version", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("nightly"),
			requestRoute{method: http.MethodGet, status: http.StatusNotImplemented, body: s3ErrorXML("NotImplemented", "no")},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.read(&StorageUnitsResourceModel{ID: types.StringValue("storage-units"), Units: types.StringValue("decimal")})
		assertDiagnosticDetail(t, resp.Diagnostics, "GET/PUT /rustfs/admin/v3/storage-units")
	})

	t.Run("read mirrors server value", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusOK, body: `{"mode":"binary","can_update":true}`},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.read(&StorageUnitsResourceModel{ID: types.StringValue("storage-units"), Units: types.StringValue("decimal")})
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("units"), "binary")
	})

	t.Run("read falls back to binary when server omits value", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusOK, body: ``},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.read(&StorageUnitsResourceModel{ID: types.StringValue("storage-units"), Units: types.StringNull()})
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("units"), "binary")
	})

	t.Run("read reports server error and keeps state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.read(&StorageUnitsResourceModel{ID: types.StringValue("storage-units"), Units: types.StringValue("decimal")})
		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading storage units", "AccessDenied")
		assertStatePresent(t, resp.State)
	})

	t.Run("create falls back to plan when response omits units", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusOK, body: ""},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.create(storageUnitsModel("decimal"))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("units"), "decimal")
	})

	t.Run("update changes units", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, pathContains: "/storage-units", status: http.StatusOK, body: `{"mode":"binary","can_update":true}`},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.update(storageUnitsModel("binary"), storageUnitsModel("decimal"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "PUT")
		assertStateString(t, resp.State, path.Root("units"), "binary")
	})

	t.Run("update failure keeps prior state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.update(storageUnitsModel("binary"), storageUnitsModel("decimal"))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error updating storage units", "AccessDenied")
		assertStateString(t, resp.State, path.Root("units"), "decimal")
	})

	t.Run("old server rejects update before PUT", func(t *testing.T) {
		client, rec := routedClient(t, v110HealthinfoRoute("refs/tags/1.0.7"))
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.update(storageUnitsModel("binary"), storageUnitsModel("decimal"))
		assertDiagnosticDetail(t, resp.Diagnostics, "RustFS 1.0.7")
		rec.assertNoRequest(t, "PUT")
	})

	t.Run("old server rejects delete before PUT", func(t *testing.T) {
		client, rec := routedClient(t, v110HealthinfoRoute("refs/tags/1.0.7"))
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.delete(storageUnitsModel("decimal"))
		assertDiagnosticDetail(t, resp.Diagnostics, "RustFS 1.0.7")
		rec.assertNoRequest(t, "PUT")
	})

	t.Run("delete resets to binary and emits warning", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, pathContains: "/storage-units", status: http.StatusOK, body: `{"mode":"binary","can_update":true}`},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.delete(storageUnitsModel("decimal"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "PUT")
		if len(resp.Diagnostics) != 1 || resp.Diagnostics[0].Severity().String() != "Warning" {
			t.Fatalf("expected one warning, got %v", resp.Diagnostics)
		}
		if !strings.Contains(resp.Diagnostics[0].Detail(), "no DELETE route") {
			t.Errorf("warning detail = %q", resp.Diagnostics[0].Detail())
		}
	})

	t.Run("delete reports reset failure", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPut, status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewStorageUnitsResource(), client)
		resp := h.delete(storageUnitsModel("decimal"))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error resetting storage units", "AccessDenied")
	})

	t.Run("import accepts fixed id and rejects others", func(t *testing.T) {
		r := NewStorageUnitsResource()
		importer := r.(resource.ResourceWithImportState)
		resp := &resource.ImportStateResponse{State: resourceState(t, resourceSchemaOf(t, r), storageUnitsModel("decimal"))}
		importer.ImportState(context.Background(), resource.ImportStateRequest{ID: "storage-units"}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("id"), "storage-units")

		empty := &resource.ImportStateResponse{State: resourceState(t, resourceSchemaOf(t, r), storageUnitsModel("decimal"))}
		importer.ImportState(context.Background(), resource.ImportStateRequest{ID: ""}, empty)
		requireNoDiagnostics(t, empty.Diagnostics)
		assertStateString(t, empty.State, path.Root("id"), "storage-units")

		bad := &resource.ImportStateResponse{State: resourceState(t, resourceSchemaOf(t, r), storageUnitsModel("decimal"))}
		importer.ImportState(context.Background(), resource.ImportStateRequest{ID: "other"}, bad)
		assertErrorDiagnostic(t, bad.Diagnostics, "Invalid storage units import ID", "storage-units")
	})

	t.Run("configure rejects foreign provider data", func(t *testing.T) {
		h := newCRUDHarness(t, NewStorageUnitsResource(), cannedClient(t, http.StatusOK, ""))
		resp := h.configure("not-a-client")
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
	})
}

func TestAccStorageUnits(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	resourceName := "rustfs_storage_units.test"

	tfresource.ParallelTest(t, tfresource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			client := testAccAdminClient()
			got, err := client.GetStorageUnits(context.Background())
			if err != nil {
				return err
			}
			if got.Units != "binary" {
				return fmt.Errorf("storage units after destroy = %q, want binary", got.Units)
			}
			return nil
		},
		Steps: []tfresource.TestStep{
			{
				Config: testAccStorageUnitsConfig("decimal"),
				Check:  tfresource.TestCheckResourceAttr(resourceName, "units", "decimal"),
			},
			{
				Config: testAccStorageUnitsConfig("binary"),
				Check:  tfresource.TestCheckResourceAttr(resourceName, "units", "binary"),
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateId:     "storage-units",
				ImportStateVerify: true,
			},
		},
	})
}

func testAccStorageUnitsConfig(units string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_storage_units" "test" {
  units = "%s"
}
`, units)
}
