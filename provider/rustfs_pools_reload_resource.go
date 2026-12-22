// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &PoolsReloadResource{}

func NewPoolsReloadResource() resource.Resource {
	return &PoolsReloadResource{}
}

type PoolsReloadResource struct {
	client *AllClient
}

type PoolsReloadResourceModel struct {
	ID                 types.String `tfsdk:"id"`
	Triggers           types.Map    `tfsdk:"triggers"`
	Mode               types.String `tfsdk:"mode"`
	Volumes            types.List   `tfsdk:"volumes"`
	VolumesSpec        types.String `tfsdk:"volumes_spec"`
	ConfigFilePath     types.String `tfsdk:"config_file_path"`
	RequireMaintenance types.Bool   `tfsdk:"require_maintenance"`
	Reloaded           types.Bool   `tfsdk:"reloaded"`
	Aborted            types.Bool   `tfsdk:"aborted"`
	MaintenanceExited  types.Bool   `tfsdk:"maintenance_exited"`
	ZeroDowntime       types.Bool   `tfsdk:"zero_downtime"`
	PreviousGeneration types.Int64  `tfsdk:"previous_generation"`
	NewGeneration      types.Int64  `tfsdk:"new_generation"`
	Message            types.String `tfsdk:"message"`
	RawJSON            types.String `tfsdk:"raw_json"`
}

func (r *PoolsReloadResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pools_reload"
}

func (r *PoolsReloadResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Trigger a zero-downtime pool hot reload in RustFS 1.1.0 or later " +
		"(POST /rustfs/admin/v3/pools/reload). This is an action resource, not managed state: Create " +
		"posts the request, Read echoes the recorded result and Delete is a no-op. Every configurable " +
		"attribute forces replacement, so changing `triggers` or any request field runs the reload " +
		"again without a server-side destroy. The server requires maintenance mode unless " +
		"`require_maintenance = false`. Reloading changes the storage topology; run " +
		"`rustfs_pool_preflight` first. Requires `admin:Decommission`."
	resp.Schema = schema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Reload trigger identifier.",
			},
			"triggers": schema.MapAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Description: "Arbitrary values not sent to the server. Change one to run the reload again.",
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.RequiresReplace(),
				},
			},
			"mode": schema.StringAttribute{
				Optional:    true,
				Description: "Intended reload mode: `expand` or `decommission`.",
				Validators: []validator.String{
					stringvalidator.OneOf("expand", "decommission"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"volumes": schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
				Description: "Target volume endpoints (a full replacement pool list).",
				PlanModifiers: []planmodifier.List{
					listplanmodifier.RequiresReplace(),
				},
			},
			"volumes_spec": schema.StringAttribute{
				Optional:    true,
				Description: "Target volume specification string, as accepted by RUSTFS_VOLUMES.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"config_file_path": schema.StringAttribute{
				Optional:    true,
				Description: "Startup configuration file path to reload.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"require_maintenance": schema.BoolAttribute{
				Optional:    true,
				Description: "Whether the server requires maintenance mode before reloading (server default true).",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.RequiresReplace(),
				},
			},
			"reloaded": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the server applied a new topology generation.",
			},
			"aborted": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the server aborted the reload without applying changes.",
			},
			"maintenance_exited": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether maintenance mode was exited as part of the reload.",
			},
			"zero_downtime": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the reload completed without a write outage.",
			},
			"previous_generation": schema.Int64Attribute{
				Computed:    true,
				Description: "Topology generation before the reload.",
			},
			"new_generation": schema.Int64Attribute{
				Computed:    true,
				Description: "Topology generation after the reload.",
			},
			"message": schema.StringAttribute{
				Computed:    true,
				Description: "Human-readable result message the server returned.",
			},
			"raw_json": schema.StringAttribute{
				Computed:    true,
				Description: "Raw JSON result as returned by the server.",
			},
		},
	}
}

func (r *PoolsReloadResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*AllClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *AllClient, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}
	r.client = client
}

func (r *PoolsReloadResource) runReload(ctx context.Context, model *PoolsReloadResourceModel, diagnostics *diag.Diagnostics) {
	request := rustfs.PoolReloadRequest{}
	if !model.Mode.IsNull() && !model.Mode.IsUnknown() {
		request.Mode = model.Mode.ValueString()
	}
	if !model.VolumesSpec.IsNull() && !model.VolumesSpec.IsUnknown() {
		request.VolumesSpec = model.VolumesSpec.ValueString()
	}
	if !model.ConfigFilePath.IsNull() && !model.ConfigFilePath.IsUnknown() {
		request.ConfigFilePath = model.ConfigFilePath.ValueString()
	}
	if !model.RequireMaintenance.IsNull() && !model.RequireMaintenance.IsUnknown() {
		value := model.RequireMaintenance.ValueBool()
		request.RequireMaintenance = &value
	}
	if !model.Volumes.IsNull() && !model.Volumes.IsUnknown() {
		var volumes []string
		diagnostics.Append(model.Volumes.ElementsAs(ctx, &volumes, false)...)
		if diagnostics.HasError() {
			return
		}
		request.Volumes = volumes
	}

	if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeaturePoolsReload); err != nil {
		var unsupported *rustfs.UnsupportedFeatureError
		if errors.As(err, &unsupported) {
			diagnostics.AddError(
				"Pools reload is not available on this RustFS server",
				unsupported.Error()+". Upgrade RustFS to 1.1.0 or later, or remove the rustfs_pools_reload resource from the configuration.",
			)
			return
		}
		diagnostics.AddError("Error reloading pools", "Could not reload pools: "+err.Error())
		return
	}

	result, err := r.client.RustClient.ReloadPools(ctx, request)
	if err != nil {
		var unsupported *rustfs.UnsupportedFeatureError
		if errors.As(err, &unsupported) {
			diagnostics.AddError(
				"Pools reload is not available on this RustFS server",
				unsupported.Error()+". Upgrade RustFS to 1.1.0 or later, or remove the rustfs_pools_reload resource from the configuration.",
			)
			return
		}
		diagnostics.AddError("Error reloading pools", "Could not reload pools: "+err.Error())
		return
	}

	model.ID = types.StringValue("pools-reload")
	model.Reloaded = types.BoolValue(result.Reloaded)
	model.Aborted = types.BoolValue(result.Aborted)
	model.MaintenanceExited = types.BoolValue(result.MaintenanceExited)
	model.ZeroDowntime = types.BoolValue(result.ZeroDowntime)
	model.PreviousGeneration = types.Int64Value(int64(result.PreviousGeneration))
	model.NewGeneration = types.Int64Value(int64(result.NewGeneration))
	model.Message = types.StringValue(result.Message)
	model.RawJSON = types.StringValue(result.RawJSON)
}

func (r *PoolsReloadResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan PoolsReloadResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.runReload(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PoolsReloadResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state PoolsReloadResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *PoolsReloadResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan PoolsReloadResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.runReload(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PoolsReloadResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

func init() {
	registerResource(NewPoolsReloadResource)
}
