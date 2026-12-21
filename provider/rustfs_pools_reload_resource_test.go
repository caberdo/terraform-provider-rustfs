// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestPoolsReloadResourceSchema(t *testing.T) {
	sch := resourceSchemaOf(t, NewPoolsReloadResource())
	attrs := sch.GetAttributes()
	for _, name := range []string{
		"id", "triggers", "mode", "volumes", "volumes_spec", "config_file_path", "require_maintenance",
		"reloaded", "aborted", "maintenance_exited", "zero_downtime", "previous_generation",
		"new_generation", "message", "raw_json",
	} {
		if _, ok := attrs[name]; !ok {
			t.Errorf("missing attribute %q", name)
		}
		if attrs[name].GetDescription() == "" {
			t.Errorf("attribute %s has no description", name)
		}
	}
	mode := attrs["mode"].(schema.StringAttribute)
	assertStringEnumValidator(t, mode.Validators, "expand", "drain")
}

func TestPoolsReloadResourceMetadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewPoolsReloadResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_pools_reload" {
		t.Errorf("expected rustfs_pools_reload, got %s", resp.TypeName)
	}
}

func poolsReloadModel(triggers types.Map) *PoolsReloadResourceModel {
	emptyVolumes, _ := types.ListValueFrom(context.Background(), types.StringType, []string{})
	return &PoolsReloadResourceModel{
		ID:                 types.StringNull(),
		Triggers:           triggers,
		Mode:               types.StringNull(),
		Volumes:            emptyVolumes,
		VolumesSpec:        types.StringNull(),
		ConfigFilePath:     types.StringNull(),
		RequireMaintenance: types.BoolNull(),
	}
}

func TestPoolsReloadResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("create posts reload and records result", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/reload", status: http.StatusOK, body: `{"reloaded":true,"aborted":false,"maintenanceExited":true,"zeroDowntime":true,"previousGeneration":3,"newGeneration":4,"message":"ok","completedAt":"2026-11-11T08:12:05Z"}`},
		)
		h := newCRUDHarness(t, NewPoolsReloadResource(), client)
		resp := h.create(poolsReloadModel(nullStringMap()))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "/pools/reload")
		assertStateString(t, resp.State, path.Root("id"), "pools-reload")
		assertStateString(t, resp.State, path.Root("message"), "ok")
		if len(resp.State.Raw.String()) == 0 {
			t.Fatal("state missing")
		}
		var got PoolsReloadResourceModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		if !got.Reloaded.ValueBool() || got.NewGeneration.ValueInt64() != 4 || got.RawJSON.ValueString() == "" {
			t.Errorf("result state = %+v", got)
		}
	})

	t.Run("trigger update re-runs reload", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/reload", status: http.StatusOK, body: `{"reloaded":true,"newGeneration":5,"message":"again"}`},
		)
		h := newCRUDHarness(t, NewPoolsReloadResource(), client)
		resp := h.update(poolsReloadModel(triggersMap(t, "run", "2")), poolsReloadModel(nullStringMap()))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "/pools/reload")
		assertStateString(t, resp.State, path.Root("message"), "again")
	})

	t.Run("create failure writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/reload", status: http.StatusConflict, body: s3ErrorXML("OperationAborted", "cluster is not in maintenance")},
		)
		h := newCRUDHarness(t, NewPoolsReloadResource(), client)
		plan := poolsReloadModel(nullStringMap())
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error reloading pools", "cluster is not in maintenance")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("old server rejects reload", func(t *testing.T) {
		client, rec := routedClient(t, v110HealthinfoRoute("refs/tags/1.0.7"))
		h := newCRUDHarness(t, NewPoolsReloadResource(), client)
		plan := poolsReloadModel(nullStringMap())
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Pools reload is not available on this RustFS server", "RustFS 1.0.7")
		rec.assertNoRequest(t, "/pools/reload")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("read echoes recorded result without request", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewPoolsReloadResource(), client)
		state := poolsReloadModel(nullStringMap())
		state.ID = types.StringValue("pools-reload")
		state.Message = types.StringValue("ok")
		resp := h.read(state)
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("message"), "ok")
		rec.assertNoRequest(t, "/pools/reload")
	})

	t.Run("delete is a no-op", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewPoolsReloadResource(), client)
		resp := h.delete(poolsReloadModel(nullStringMap()))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertNoRequest(t, "/pools/reload")
	})

	t.Run("configure rejects foreign provider data", func(t *testing.T) {
		h := newCRUDHarness(t, NewPoolsReloadResource(), cannedClient(t, http.StatusOK, ""))
		resp := h.configure("not-a-client")
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
	})
}

func TestAccPoolsReload(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	t.Skip("pool reload changes storage topology and needs a disposable multi-pool fixture")
}
