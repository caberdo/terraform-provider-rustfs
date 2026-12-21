// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

const providerPoolMaintenanceStatusActive = `{
  "epoch": 1,
  "active": true,
  "mode": "expand",
  "canExitMaintenance": true,
  "readyForHotReload": true,
  "activePools": [{"poolIndex": 0, "cmdLine": "/data"}]
}`

const providerPoolMaintenanceStatusNormal = `{
  "epoch": 1,
  "active": false,
  "canExitMaintenance": false,
  "readyForHotReload": false,
  "activePools": [{"poolIndex": 0, "cmdLine": "/data"}]
}`

func TestPoolMaintenanceResourceSchema(t *testing.T) {
	sch := resourceSchemaOf(t, NewPoolMaintenanceResource())
	attrs := sch.GetAttributes()
	for _, name := range []string{"pool", "state", "mode", "id"} {
		if _, ok := attrs[name]; !ok {
			t.Errorf("missing attribute %q", name)
		}
		if attrs[name].GetDescription() == "" {
			t.Errorf("attribute %s has no description", name)
		}
	}
	pool := attrs["pool"].(schema.StringAttribute)
	if !hasRequiresReplace(pool.PlanModifiers) {
		t.Error("pool must require replacement")
	}
	state := attrs["state"].(schema.StringAttribute)
	assertStringEnumValidator(t, state.Validators, "maintenance", "paused")
	mode := attrs["mode"].(schema.StringAttribute)
	assertStringEnumValidator(t, mode.Validators, "decommission", "drain")
}

func TestPoolMaintenanceResourceMetadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewPoolMaintenanceResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_pool_maintenance" {
		t.Errorf("expected rustfs_pool_maintenance, got %s", resp.TypeName)
	}
}

func poolMaintenanceModel(state, mode string) *PoolMaintenanceResourceModel {
	model := &PoolMaintenanceResourceModel{
		Pool:  types.StringValue("/data"),
		State: types.StringValue(state),
		Mode:  types.StringNull(),
		Id:    types.StringNull(),
	}
	if mode != "" {
		model.Mode = types.StringValue(mode)
	}
	return model
}

func TestPoolMaintenanceResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("create maintenance enters with mode", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/maintenance/enter", status: http.StatusOK, body: providerPoolMaintenanceStatusActive},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.create(poolMaintenanceModel("maintenance", "expand"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "/pools/maintenance/enter")
		assertStateString(t, resp.State, path.Root("id"), "/data")
		assertStateString(t, resp.State, path.Root("state"), "maintenance")
		assertStateString(t, resp.State, path.Root("mode"), "expand")
	})

	t.Run("create maintenance defaults mode to expand", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/maintenance/enter", status: http.StatusOK, body: providerPoolMaintenanceStatusActive},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.create(poolMaintenanceModel("maintenance", ""))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "/pools/maintenance/enter")
		assertStateString(t, resp.State, path.Root("mode"), "expand")
	})

	t.Run("create normal exits and tolerates already normal", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/maintenance/exit", status: http.StatusConflict, body: s3ErrorXML("OperationAborted", "cluster is not currently in pool maintenance mode")},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.create(poolMaintenanceModel("normal", ""))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "/pools/maintenance/exit")
		assertStateString(t, resp.State, path.Root("state"), "normal")
	})

	t.Run("create failure writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/maintenance/enter", status: http.StatusConflict, body: s3ErrorXML("OperationAborted", "rebalance in progress")},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		plan := poolMaintenanceModel("maintenance", "expand")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error setting pool maintenance state", "rebalance in progress")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("old server rejects with version diagnostic", func(t *testing.T) {
		client, rec := routedClient(t, v110HealthinfoRoute("refs/tags/1.0.7"))
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		plan := poolMaintenanceModel("maintenance", "expand")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Pool maintenance is not available on this RustFS server", "RustFS 1.0.7")
		rec.assertNoRequest(t, "/pools/maintenance/enter")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("read converges from status", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, pathContains: "/pools/maintenance/status", status: http.StatusOK, body: providerPoolMaintenanceStatusActive},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.read(poolMaintenanceModel("normal", ""))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("state"), "maintenance")
		assertStateString(t, resp.State, path.Root("mode"), "expand")
	})

	t.Run("read normalizes inactive status", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, pathContains: "/pools/maintenance/status", status: http.StatusOK, body: providerPoolMaintenanceStatusNormal},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.read(poolMaintenanceModel("maintenance", "expand"))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("state"), "normal")
	})

	t.Run("read keeps state when pool list omits tracked pool", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, pathContains: "/pools/maintenance/status", status: http.StatusOK, body: `{"active":false,"activePools":[{"cmdLine":"/other"}]}`},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.read(poolMaintenanceModel("maintenance", "expand"))
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStatePresent(t, resp.State)
		assertStateString(t, resp.State, path.Root("state"), "normal")
	})

	t.Run("read reports server error and keeps state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, pathContains: "/pools/maintenance/status", status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.read(poolMaintenanceModel("maintenance", "expand"))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading pool maintenance status", "AccessDenied")
		assertStatePresent(t, resp.State)
	})

	t.Run("update switches state", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/maintenance/exit", status: http.StatusOK, body: `{"reloaded":true,"maintenanceExited":true}`},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.update(poolMaintenanceModel("normal", ""), poolMaintenanceModel("maintenance", "expand"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "/pools/maintenance/exit")
		assertStateString(t, resp.State, path.Root("state"), "normal")
	})

	t.Run("update failure keeps prior state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/maintenance/exit", status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.update(poolMaintenanceModel("normal", ""), poolMaintenanceModel("maintenance", "expand"))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error updating pool maintenance state", "AccessDenied")
		assertStateString(t, resp.State, path.Root("state"), "maintenance")
	})

	t.Run("delete exits and treats already normal as no-op", func(t *testing.T) {
		for name, route := range map[string]requestRoute{
			"exited":         {method: http.MethodPost, pathContains: "/pools/maintenance/exit", status: http.StatusOK, body: `{"maintenanceExited":true}`},
			"already normal": {method: http.MethodPost, pathContains: "/pools/maintenance/exit", status: http.StatusConflict, body: s3ErrorXML("OperationAborted", "cluster is not currently in pool maintenance mode")},
		} {
			t.Run(name, func(t *testing.T) {
				client, rec := routedClient(t, v110HealthinfoRoute("refs/tags/1.1.0"), route)
				h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
				resp := h.delete(poolMaintenanceModel("maintenance", "expand"))
				requireNoDiagnostics(t, resp.Diagnostics)
				rec.assertRequest(t, "/pools/maintenance/exit")
			})
		}
	})

	t.Run("delete rejects old server before exit", func(t *testing.T) {
		client, rec := routedClient(t, v110HealthinfoRoute("refs/tags/1.0.7"))
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.delete(poolMaintenanceModel("maintenance", "expand"))
		assertErrorDiagnostic(t, resp.Diagnostics, "Pool maintenance is not available on this RustFS server", "RustFS 1.0.7")
		rec.assertNoRequest(t, "/pools/maintenance/exit")
	})

	t.Run("delete reports server error", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/maintenance/exit", status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), client)
		resp := h.delete(poolMaintenanceModel("maintenance", "expand"))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error exiting pool maintenance", "AccessDenied")
	})

	t.Run("import requires pool name", func(t *testing.T) {
		r := NewPoolMaintenanceResource()
		importer := r.(resource.ResourceWithImportState)
		resp := &resource.ImportStateResponse{State: resourceState(t, resourceSchemaOf(t, r), poolMaintenanceModel("normal", ""))}
		importer.ImportState(context.Background(), resource.ImportStateRequest{ID: "/data"}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("pool"), "/data")

		bad := &resource.ImportStateResponse{State: resourceState(t, resourceSchemaOf(t, r), poolMaintenanceModel("normal", ""))}
		importer.ImportState(context.Background(), resource.ImportStateRequest{ID: ""}, bad)
		assertErrorDiagnostic(t, bad.Diagnostics, "Invalid pool maintenance import ID", "storage pool name")
	})

	t.Run("configure rejects foreign provider data", func(t *testing.T) {
		h := newCRUDHarness(t, NewPoolMaintenanceResource(), cannedClient(t, http.StatusOK, ""))
		resp := h.configure("not-a-client")
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
	})
}

func TestAccPoolMaintenance(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	pool := os.Getenv("RUSTFS_POOL_MAINTENANCE_TEST_POOL")
	if pool == "" {
		t.Skip("set RUSTFS_POOL_MAINTENANCE_TEST_POOL to a pool on a disposable multi-pool RustFS 1.1.0 fixture; maintenance mode is deployment-wide")
	}
	mode := os.Getenv("RUSTFS_POOL_MAINTENANCE_TEST_MODE")
	if mode == "" {
		mode = "expand"
	}
	config := testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_pool_maintenance" "test" {
  pool  = %q
  state = "maintenance"
  mode  = %q
}
`, pool, mode)
	tfresource.Test(t, tfresource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: config,
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr("rustfs_pool_maintenance.test", "id", pool),
					tfresource.TestCheckResourceAttr("rustfs_pool_maintenance.test", "state", "maintenance"),
					tfresource.TestCheckResourceAttr("rustfs_pool_maintenance.test", "mode", mode),
				),
			},
		},
	})
}

func TestPoolMaintenanceAlreadyNormalRequiresStructuredAPIError(t *testing.T) {
	if poolMaintenanceAlreadyNormal(nil) {
		t.Error("nil error must not be treated as already normal")
	}
	if poolMaintenanceAlreadyNormal(errors.New("cluster is not currently in pool maintenance mode")) {
		t.Error("plain error text must not be treated as already normal")
	}
	if poolMaintenanceAlreadyNormal(&rustfs.APIError{Code: "InternalError", StatusCode: 500, Message: "cluster is not currently in pool maintenance mode"}) {
		t.Error("unrelated APIError code must not be treated as already normal")
	}
	if poolMaintenanceAlreadyNormal(&rustfs.APIError{Code: "OperationAborted", StatusCode: 409, Message: "something else"}) {
		t.Error("unrelated message must not be treated as already normal")
	}
	if !poolMaintenanceAlreadyNormal(&rustfs.APIError{Code: "OperationAborted", StatusCode: 409, Message: "cluster is not currently in pool maintenance mode"}) {
		t.Error("structured OperationAborted should be treated as already normal")
	}
	if !poolMaintenanceAlreadyNormal(&rustfs.APIError{Code: "Conflict", StatusCode: 409, Message: "Cluster is not currently in pool maintenance mode."}) {
		t.Error("structured Conflict should be treated as already normal")
	}
}
