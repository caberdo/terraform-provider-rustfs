// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &PoolMaintenanceStatusDataSource{}

func NewPoolMaintenanceStatusDataSource() datasource.DataSource {
	return &PoolMaintenanceStatusDataSource{}
}

type PoolMaintenanceStatusDataSource struct {
	client *AllClient
}

type poolMaintenanceStatusPoolModel struct {
	Name  types.String `tfsdk:"name"`
	State types.String `tfsdk:"state"`
}

var poolMaintenanceStatusPoolAttrTypes = map[string]attr.Type{
	"name":  types.StringType,
	"state": types.StringType,
}

type PoolMaintenanceStatusDataSourceModel struct {
	ID                 types.String `tfsdk:"id"`
	RawJSON            types.String `tfsdk:"raw_json"`
	Active             types.Bool   `tfsdk:"active"`
	Mode               types.String `tfsdk:"mode"`
	EnteredAt          types.String `tfsdk:"entered_at"`
	EnteredBy          types.String `tfsdk:"entered_by"`
	Reason             types.String `tfsdk:"reason"`
	ConfigLocked       types.Bool   `tfsdk:"config_locked"`
	ConfigFilePath     types.String `tfsdk:"config_file_path"`
	ConfigFileChanged  types.Bool   `tfsdk:"config_file_changed"`
	CanExitMaintenance types.Bool   `tfsdk:"can_exit_maintenance"`
	ReadyForHotReload  types.Bool   `tfsdk:"ready_for_hot_reload"`
	LastError          types.String `tfsdk:"last_error"`
	Pools              types.List   `tfsdk:"pools"`
}

func (d *PoolMaintenanceStatusDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pool_maintenance_status"
}

func (d *PoolMaintenanceStatusDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	description := "Read pool maintenance status from RustFS 1.1.0 or later " +
		"(GET /rustfs/admin/v3/pools/maintenance/status). The status is deployment-wide: `active` and " +
		"`mode` describe maintenance mode, while `pools` lists the pools the server reports with their " +
		"derived maintenance state. `raw_json` is the verbatim response. Requires " +
		"`admin:ServerInfo` or `admin:Decommission`."
	resp.Schema = schema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Data source identifier.",
			},
			"raw_json": schema.StringAttribute{
				Computed:    true,
				Description: "Raw JSON response as returned by the server.",
			},
			"active": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the deployment is currently in pool maintenance mode.",
			},
			"mode": schema.StringAttribute{
				Computed:    true,
				Description: "Intended topology reload mode while maintenance is active: `expand` or `decommission`.",
			},
			"entered_at": schema.StringAttribute{
				Computed:    true,
				Description: "When maintenance mode was entered (RFC3339).",
			},
			"entered_by": schema.StringAttribute{
				Computed:    true,
				Description: "Masked access key that entered maintenance mode.",
			},
			"reason": schema.StringAttribute{
				Computed:    true,
				Description: "Operator-supplied reason for entering maintenance mode.",
			},
			"config_locked": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the startup configuration is locked by maintenance mode.",
			},
			"config_file_path": schema.StringAttribute{
				Computed:    true,
				Description: "Path of the server's startup configuration file.",
			},
			"config_file_changed": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the startup configuration file changed since maintenance mode was entered.",
			},
			"can_exit_maintenance": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the server considers it safe to exit maintenance mode now.",
			},
			"ready_for_hot_reload": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the last preflight found the deployment ready for a hot reload.",
			},
			"last_error": schema.StringAttribute{
				Computed:    true,
				Description: "Most recent maintenance or reload error reported by the server.",
			},
			"pools": schema.ListNestedAttribute{
				Computed: true,
				Description: "Pools reported by the server. When the server lists active pool geometry only, " +
					"state is derived from the deployment-wide maintenance flag.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Pool name (the pool command line, or the name the server reports).",
						},
						"state": schema.StringAttribute{
							Computed:    true,
							Description: "Pool maintenance state reported or derived by the provider: `normal` or `maintenance`.",
						},
					},
				},
			},
		},
	}
}

func (d *PoolMaintenanceStatusDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*AllClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *AllClient, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}
	d.client = client
}

func (d *PoolMaintenanceStatusDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	status, err := d.client.RustClient.GetPoolMaintenanceStatus(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading pool maintenance status",
			"Could not read pool maintenance status: "+err.Error(),
		)
		return
	}

	pools := make([]poolMaintenanceStatusPoolModel, 0, len(status.Pools))
	for _, pool := range status.Pools {
		pools = append(pools, poolMaintenanceStatusPoolModel{
			Name:  types.StringValue(pool.Name),
			State: types.StringValue(pool.State),
		})
	}
	poolList, diags := types.ListValueFrom(ctx, types.ObjectType{AttrTypes: poolMaintenanceStatusPoolAttrTypes}, pools)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	state := PoolMaintenanceStatusDataSourceModel{
		ID:                 types.StringValue("pool-maintenance-status"),
		RawJSON:            types.StringValue(status.RawJSON),
		Active:             types.BoolValue(status.Active),
		Mode:               stringFromOptional(status.Mode),
		EnteredAt:          stringPtrValue(status.EnteredAt),
		EnteredBy:          stringPtrValue(status.EnteredBy),
		Reason:             stringPtrValue(status.Reason),
		ConfigLocked:       types.BoolValue(status.ConfigLocked),
		ConfigFilePath:     stringPtrValue(status.ConfigFilePath),
		ConfigFileChanged:  types.BoolValue(status.ConfigFileChanged),
		CanExitMaintenance: types.BoolValue(status.CanExitMaintenance),
		ReadyForHotReload:  types.BoolValue(status.ReadyForHotReload),
		LastError:          stringPtrValue(status.LastError),
		Pools:              poolList,
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func stringFromOptional(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

func stringPtrValue(value *string) types.String {
	if value == nil {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

func init() {
	registerDataSource(NewPoolMaintenanceStatusDataSource)
}
