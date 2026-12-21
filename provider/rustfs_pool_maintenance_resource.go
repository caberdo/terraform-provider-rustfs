// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                = &PoolMaintenanceResource{}
	_ resource.ResourceWithImportState = &PoolMaintenanceResource{}
)

func NewPoolMaintenanceResource() resource.Resource {
	return &PoolMaintenanceResource{}
}

type PoolMaintenanceResource struct {
	client *AllClient
}

type PoolMaintenanceResourceModel struct {
	Pool  types.String `tfsdk:"pool"`
	State types.String `tfsdk:"state"`
	Mode  types.String `tfsdk:"mode"`
	Id    types.String `tfsdk:"id"`
}

func (r *PoolMaintenanceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pool_maintenance"
}

func (r *PoolMaintenanceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Manage pool maintenance mode in RustFS 1.1.0 or later " +
		"(POST /rustfs/admin/v3/pools/maintenance/enter and /exit). RustFS 1.1.0 models maintenance " +
		"mode deployment-wide: entering locks the startup configuration for an intended `expand` or " +
		"`decommission` operation and locks the listed volumes, so applying this resource changes " +
		"cluster write behaviour. Destroying it exits maintenance by applying the staged configuration; " +
		"if the cluster is already out of maintenance the exit is a no-op. Entering maintenance does not " +
		"drain or delete data by itself. Requires `admin:Decommission`."
	resp.Schema = schema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"pool": schema.StringAttribute{
				Required: true,
				Description: "Storage pool (command line) this resource tracks. RustFS 1.1.0 maintenance " +
					"mode is deployment-wide; changing the pool forces replacement.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"state": schema.StringAttribute{
				Required:    true,
				Description: "Desired maintenance state: `maintenance` enters maintenance mode, `normal` exits it.",
				Validators: []validator.String{
					stringvalidator.OneOf("normal", "maintenance"),
				},
			},
			"mode": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Intended reload mode for entering maintenance: `expand` (the default sent when omitted) " +
					"or `decommission`. Read back from the server status when maintenance is active.",
				Validators: []validator.String{
					stringvalidator.OneOf("expand", "decommission"),
				},
			},
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The tracked pool name.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *PoolMaintenanceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func poolMaintenanceAlreadyNormal(err error) bool {
	if err == nil {
		return false
	}
	if rustfs.IsUnsupportedFeature(err) {
		return false
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "not currently in pool maintenance mode") {
		return false
	}
	var apiErr *rustfs.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code == "OperationAborted" || apiErr.Code == "Conflict" || apiErr.StatusCode == 409
	}
	return true
}

func (r *PoolMaintenanceResource) enter(ctx context.Context, pool, mode string) (rustfs.PoolMaintenanceStatus, error) {
	status, err := r.client.RustClient.EnterPoolMaintenance(ctx, rustfs.PoolMaintenanceEnterRequest{
		Pool: pool,
		Mode: mode,
	})
	return status, err
}

func (r *PoolMaintenanceResource) applyState(ctx context.Context, model *PoolMaintenanceResourceModel) error {
	pool := model.Pool.ValueString()
	switch model.State.ValueString() {
	case "maintenance":
		mode := model.Mode.ValueString()
		if model.Mode.IsNull() || model.Mode.IsUnknown() || mode == "" {
			mode = "expand"
		}
		status, err := r.enter(ctx, pool, mode)
		if err != nil {
			return err
		}
		model.Id = types.StringValue(pool)
		if status.Mode != "" {
			model.Mode = types.StringValue(status.Mode)
		} else {
			model.Mode = types.StringValue(mode)
		}
	case "normal":
		_, err := r.client.RustClient.ExitPoolMaintenance(ctx, rustfs.PoolMaintenanceExitRequest{Pool: pool})
		if err != nil && !poolMaintenanceAlreadyNormal(err) {
			return err
		}
		model.Id = types.StringValue(pool)
		if model.Mode.IsUnknown() {
			model.Mode = types.StringNull()
		}
	default:
		return fmt.Errorf("unsupported pool maintenance state %q", model.State.ValueString())
	}
	return nil
}

func (r *PoolMaintenanceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan PoolMaintenanceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if status := plan.State.ValueString(); status == "maintenance" {
		if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeaturePoolMaintenanceEnter); err != nil {
			resp.Diagnostics.AddError("Pool maintenance is not available on this RustFS server", err.Error())
			return
		}
	} else {
		if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeaturePoolMaintenanceExit); err != nil {
			resp.Diagnostics.AddError("Pool maintenance is not available on this RustFS server", err.Error())
			return
		}
	}
	if err := r.applyState(ctx, &plan); err != nil {
		resp.Diagnostics.AddError(
			"Error setting pool maintenance state",
			"Could not change pool maintenance state: "+err.Error(),
		)
		return
	}
	tflog.Trace(ctx, "set pool maintenance state")
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PoolMaintenanceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state PoolMaintenanceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	status, err := r.client.RustClient.GetPoolMaintenanceStatus(ctx)
	if err != nil {
		if rustfs.IsAPIErrorCode(err, "NoSuchBucket") {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading pool maintenance status",
			"Could not read the pool maintenance status: "+err.Error(),
		)
		return
	}
	// The status route's pool list (activePools geometry on RustFS 1.1.0) is
	// not a confirmed full inventory of pool resources. Absence of the tracked
	// pool therefore does not prove it was retired, so keep state and converge
	// on the deployment-wide active flag instead of dropping the resource.
	if status.Active {
		state.State = types.StringValue("maintenance")
		if status.Mode != "" {
			state.Mode = types.StringValue(status.Mode)
		}
	} else {
		state.State = types.StringValue("normal")
		state.Mode = types.StringNull()
	}
	state.Id = types.StringValue(state.Pool.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *PoolMaintenanceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan PoolMaintenanceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if status := plan.State.ValueString(); status == "maintenance" {
		if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeaturePoolMaintenanceEnter); err != nil {
			resp.Diagnostics.AddError("Pool maintenance is not available on this RustFS server", err.Error())
			return
		}
	} else {
		if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeaturePoolMaintenanceExit); err != nil {
			resp.Diagnostics.AddError("Pool maintenance is not available on this RustFS server", err.Error())
			return
		}
	}
	if err := r.applyState(ctx, &plan); err != nil {
		resp.Diagnostics.AddError(
			"Error updating pool maintenance state",
			"Could not change pool maintenance state: "+err.Error(),
		)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PoolMaintenanceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state PoolMaintenanceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeaturePoolMaintenanceExit); err != nil {
		if rustfs.IsUnsupportedFeature(err) {
			resp.Diagnostics.AddError("Pool maintenance is not available on this RustFS server", err.Error())
			return
		}
		resp.Diagnostics.AddError(
			"Error exiting pool maintenance",
			"Could not check the server capability before exiting pool maintenance: "+err.Error(),
		)
		return
	}
	if _, err := r.client.RustClient.ExitPoolMaintenance(ctx, rustfs.PoolMaintenanceExitRequest{Pool: state.Pool.ValueString()}); err != nil {
		if poolMaintenanceAlreadyNormal(err) {
			return
		}
		resp.Diagnostics.AddError(
			"Error exiting pool maintenance",
			"Could not exit pool maintenance: "+err.Error(),
		)
	}
}

func (r *PoolMaintenanceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if strings.TrimSpace(req.ID) == "" {
		resp.Diagnostics.AddError("Invalid pool maintenance import ID", "The import ID must be the storage pool name.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("pool"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

func init() {
	registerResource(NewPoolMaintenanceResource)
}
