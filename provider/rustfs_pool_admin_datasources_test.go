// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// v110ReadPoolDataSource drives a data source Read against a client and returns the
// response; callers decode state with the concrete model type.
func v110ReadPoolDataSource(t *testing.T, d datasource.DataSource, client *AllClient, model any) *datasource.ReadResponse {
	t.Helper()
	configured, ok := d.(datasource.DataSourceWithConfigure)
	if !ok {
		t.Fatalf("%T does not implement DataSourceWithConfigure", d)
	}
	configResp := &datasource.ConfigureResponse{}
	configured.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: client}, configResp)
	requireNoDiagnostics(t, configResp.Diagnostics)

	sch := dataSourceSchemaOf(t, d)
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sch}}
	d.Read(context.Background(), datasource.ReadRequest{Config: dataSourceConfig(t, sch, model)}, resp)
	return resp
}

func emptyPoolMaintenanceStatusModel() PoolMaintenanceStatusDataSourceModel {
	return PoolMaintenanceStatusDataSourceModel{
		Pools: types.ListNull(types.ObjectType{AttrTypes: poolMaintenanceStatusPoolAttrTypes}),
	}
}

func TestPoolMaintenanceStatusDataSourceSchema(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewPoolMaintenanceStatusDataSource())
	for _, name := range []string{
		"id", "raw_json", "active", "mode", "entered_at", "entered_by", "reason", "config_locked",
		"config_file_path", "config_file_changed", "can_exit_maintenance", "ready_for_hot_reload",
		"last_error", "pools",
	} {
		attr, ok := sch.GetAttributes()[name]
		if !ok {
			t.Errorf("missing attribute %q", name)
			continue
		}
		if !attr.IsComputed() || attr.IsRequired() || attr.IsOptional() {
			t.Errorf("attribute %q must be Computed only", name)
		}
		if attr.GetDescription() == "" {
			t.Errorf("attribute %q has no description", name)
		}
	}
}

func TestPoolMaintenanceStatusDataSourceMetadata(t *testing.T) {
	resp := &datasource.MetadataResponse{}
	NewPoolMaintenanceStatusDataSource().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_pool_maintenance_status" {
		t.Errorf("expected rustfs_pool_maintenance_status, got %s", resp.TypeName)
	}
}

func TestPoolMaintenanceStatusDataSourceRead(t *testing.T) {
	t.Run("reports status and derived pools", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodGet, pathContains: "/pools/maintenance/status", status: http.StatusOK, body: providerPoolMaintenanceStatusActive},
		)
		resp := v110ReadPoolDataSource(t, NewPoolMaintenanceStatusDataSource(), client, emptyPoolMaintenanceStatusModel())
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "/pools/maintenance/status")

		var got PoolMaintenanceStatusDataSourceModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		if !got.Active.ValueBool() || got.Mode.ValueString() != "expand" || !got.CanExitMaintenance.ValueBool() {
			t.Errorf("got = %+v", got)
		}
		var pools []poolMaintenanceStatusPoolModel
		requireNoDiagnostics(t, got.Pools.ElementsAs(context.Background(), &pools, false))
		if len(pools) != 1 || pools[0].Name.ValueString() != "/data" || pools[0].State.ValueString() != "maintenance" {
			t.Errorf("pools = %+v", pools)
		}
		if got.RawJSON.ValueString() == "" {
			t.Error("raw_json missing")
		}
	})

	t.Run("old server reports diagnostic", func(t *testing.T) {
		client, _ := routedClient(t, v110HealthinfoRoute("refs/tags/1.0.7"))
		resp := v110ReadPoolDataSource(t, NewPoolMaintenanceStatusDataSource(), client, emptyPoolMaintenanceStatusModel())
		assertDiagnosticDetail(t, resp.Diagnostics, "RustFS 1.0.7")
	})
}

func emptyPoolConfigCheckModel() PoolConfigCheckDataSourceModel {
	volumes, _ := types.ListValueFrom(context.Background(), types.StringType, []string{})
	return PoolConfigCheckDataSourceModel{
		poolCandidateConfigModel: poolCandidateConfigModel{
			Mode:           types.StringNull(),
			Volumes:        volumes,
			VolumesSpec:    types.StringNull(),
			ConfigFilePath: types.StringNull(),
		},
		Messages:         types.ListNull(types.StringType),
		Errors:           types.ListNull(types.StringType),
		Warnings:         types.ListNull(types.StringType),
		CandidateVolumes: types.ListNull(types.StringType),
	}
}

func emptyPoolPreflightModel() PoolPreflightDataSourceModel {
	volumes, _ := types.ListValueFrom(context.Background(), types.StringType, []string{})
	return PoolPreflightDataSourceModel{
		poolCandidateConfigModel: poolCandidateConfigModel{
			Mode:           types.StringNull(),
			Volumes:        volumes,
			VolumesSpec:    types.StringNull(),
			ConfigFilePath: types.StringNull(),
		},
		Messages: types.ListNull(types.StringType),
		Errors:   types.ListNull(types.StringType),
		Warnings: types.ListNull(types.StringType),
	}
}

func TestPoolConfigCheckDataSourceSchema(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewPoolConfigCheckDataSource())
	for _, name := range []string{
		"id", "mode", "volumes", "volumes_spec", "config_file_path", "verdict", "valid", "summary",
		"messages", "errors", "warnings", "transition_kind", "can_exit_maintenance", "checked_at",
		"source", "config_sha256", "candidate_volumes", "raw_json",
	} {
		attr, ok := sch.GetAttributes()[name]
		if !ok {
			t.Errorf("missing attribute %q", name)
			continue
		}
		if attr.GetDescription() == "" {
			t.Errorf("attribute %q has no description", name)
		}
	}
	mode := sch.GetAttributes()["mode"]
	if !mode.IsOptional() || !mode.IsComputed() {
		t.Errorf("mode must be optional+computed: %+v", mode)
	}
}

func TestPoolConfigCheckDataSourceMetadata(t *testing.T) {
	resp := &datasource.MetadataResponse{}
	NewPoolConfigCheckDataSource().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_pool_config_check" {
		t.Errorf("expected rustfs_pool_config_check, got %s", resp.TypeName)
	}
}

func TestPoolConfigCheckDataSourceRead(t *testing.T) {
	t.Run("reports valid verdict and messages", func(t *testing.T) {
		client, rec := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/config/check", status: http.StatusOK, body: `{"valid":true,"canExitMaintenance":true,"checkedAt":"2026-11-11T08:12:05Z","source":"request","mode":"expand","transitionKind":"expand","candidateVolumes":["/data"],"errors":[],"warnings":["warn"],"summary":"valid"}`},
		)
		resp := v110ReadPoolDataSource(t, NewPoolConfigCheckDataSource(), client, emptyPoolConfigCheckModel())
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "/pools/config/check")
		var got PoolConfigCheckDataSourceModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		if got.Verdict.ValueString() != "valid" || !got.Valid.ValueBool() || got.Summary.ValueString() != "valid" {
			t.Errorf("got = %+v", got)
		}
		if got.RawJSON.ValueString() == "" {
			t.Error("raw_json missing")
		}
	})

	t.Run("invalid verdict carries errors before warnings", func(t *testing.T) {
		client, _ := routedClient(t,
			v110HealthinfoRoute("refs/tags/1.1.0"),
			requestRoute{method: http.MethodPost, pathContains: "/pools/config/check", status: http.StatusOK, body: `{"valid":false,"errors":["e1"],"warnings":["w1"],"summary":"bad"}`},
		)
		resp := v110ReadPoolDataSource(t, NewPoolConfigCheckDataSource(), client, emptyPoolConfigCheckModel())
		requireNoDiagnostics(t, resp.Diagnostics)
		var got PoolConfigCheckDataSourceModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		if got.Verdict.ValueString() != "invalid" {
			t.Errorf("verdict = %q", got.Verdict.ValueString())
		}
		var messages []string
		requireNoDiagnostics(t, got.Messages.ElementsAs(context.Background(), &messages, false))
		if len(messages) != 2 || messages[0] != "e1" || messages[1] != "w1" {
			t.Errorf("messages = %v", messages)
		}
	})

	t.Run("unsupported route diagnostic names server version", func(t *testing.T) {
		client, _ := routedClient(t, v110HealthinfoRoute("refs/tags/1.0.7"))
		resp := v110ReadPoolDataSource(t, NewPoolConfigCheckDataSource(), client, emptyPoolConfigCheckModel())
		assertDiagnosticDetail(t, resp.Diagnostics, "POST /rustfs/admin/v3/pools/config/check")
	})
}

func TestPoolPreflightDataSourceSchema(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewPoolPreflightDataSource())
	for _, name := range []string{
		"id", "mode", "volumes", "volumes_spec", "config_file_path", "ready", "can_exit_maintenance",
		"ready_for_hot_reload", "maintenance_active", "summary", "messages", "errors", "warnings",
		"checked_at", "config_check_valid", "raw_json",
	} {
		attr, ok := sch.GetAttributes()[name]
		if !ok {
			t.Errorf("missing attribute %q", name)
			continue
		}
		if attr.GetDescription() == "" {
			t.Errorf("attribute %q has no description", name)
		}
	}
}

func TestPoolPreflightDataSourceMetadata(t *testing.T) {
	resp := &datasource.MetadataResponse{}
	NewPoolPreflightDataSource().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_pool_preflight" {
		t.Errorf("expected rustfs_pool_preflight, got %s", resp.TypeName)
	}
}

func TestPoolPreflightDataSourceRead(t *testing.T) {
	client, rec := routedClient(t,
		v110HealthinfoRoute("refs/tags/1.1.0"),
		requestRoute{method: http.MethodPost, pathContains: "/pools/preflight", status: http.StatusOK, body: `{"ready":true,"canExitMaintenance":true,"readyForHotReload":true,"checkedAt":"2026-11-11T08:12:05Z","maintenanceActive":true,"configCheck":{"valid":true,"mode":"expand"},"errors":[],"warnings":[],"summary":"ready"}`},
	)
	resp := v110ReadPoolDataSource(t, NewPoolPreflightDataSource(), client, emptyPoolPreflightModel())
	requireNoDiagnostics(t, resp.Diagnostics)
	rec.assertRequest(t, "/pools/preflight")
	var got PoolPreflightDataSourceModel
	requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
	if !got.Ready.ValueBool() || !got.ReadyForHotReload.ValueBool() || !got.MaintenanceActive.ValueBool() ||
		!got.ConfigCheckValid.ValueBool() || got.Summary.ValueString() != "ready" {
		t.Errorf("got = %+v", got)
	}
	if got.RawJSON.ValueString() == "" {
		t.Error("raw_json missing")
	}
}

func TestAccPoolDataSources(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	t.Skip("pool maintenance, config-check and preflight surfaces require a disposable multi-pool fixture")
}
