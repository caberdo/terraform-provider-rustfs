// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"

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

const storageUnitsResourceID = "storage-units"

var (
	_ resource.Resource                = &StorageUnitsResource{}
	_ resource.ResourceWithImportState = &StorageUnitsResource{}
)

func NewStorageUnitsResource() resource.Resource {
	return &StorageUnitsResource{}
}

type StorageUnitsResource struct {
	client *AllClient
}

type StorageUnitsResourceModel struct {
	ID    types.String `tfsdk:"id"`
	Units types.String `tfsdk:"units"`
}

func (r *StorageUnitsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_units"
}

func (r *StorageUnitsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Manage the deployment-wide storage-unit display preference in RustFS 1.1.0 or later " +
		"(GET/PUT /rustfs/admin/v3/storage-units): `binary` (the documented default) or `decimal`. " +
		"This is a singleton typed interface over the `console_storage_units` config subsystem, which " +
		"`rustfs_config` can also reach. Requires `admin:ConfigUpdate`; a read-only caller still sees " +
		"the current value. There is no DELETE route: destroying this resource writes `binary` back " +
		"and emits a warning."
	resp.Schema = schema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Fixed singleton identifier, `storage-units`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"units": schema.StringAttribute{
				Required:    true,
				Description: "Storage units shown in the RustFS Console: `binary` (KiB/MiB, the default) or `decimal` (KB/MB).",
				Validators: []validator.String{
					stringvalidator.OneOf("binary", "decimal"),
				},
			},
		},
	}
}

func (r *StorageUnitsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *StorageUnitsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan StorageUnitsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	units := plan.Units.ValueString()
	if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeatureStorageUnits); err != nil {
		resp.Diagnostics.AddError(
			"Storage units are not available on this RustFS server",
			err.Error(),
		)
		return
	}
	set, err := r.client.RustClient.SetStorageUnits(ctx, units)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error setting storage units",
			"Could not set the storage units: "+err.Error(),
		)
		return
	}
	if set.Units != "" {
		plan.Units = types.StringValue(set.Units)
	}
	plan.ID = types.StringValue(storageUnitsResourceID)
	tflog.Trace(ctx, "set storage units")
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *StorageUnitsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state StorageUnitsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	current, err := r.client.RustClient.GetStorageUnits(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading storage units",
			"Could not read the storage units: "+err.Error(),
		)
		return
	}
	switch current.Units {
	case "binary", "decimal":
		state.Units = types.StringValue(current.Units)
	case "":
		// RustFS reports binary when no preference was stored; keep an existing
		// state value and otherwise fall back to the documented default so an
		// import resolves.
		if state.Units.IsNull() || state.Units.IsUnknown() || state.Units.ValueString() == "" {
			state.Units = types.StringValue("binary")
		}
	default:
		state.Units = types.StringValue(current.Units)
	}
	state.ID = types.StringValue(storageUnitsResourceID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *StorageUnitsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan StorageUnitsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	units := plan.Units.ValueString()
	if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeatureStorageUnits); err != nil {
		resp.Diagnostics.AddError(
			"Storage units are not available on this RustFS server",
			err.Error(),
		)
		return
	}
	set, err := r.client.RustClient.SetStorageUnits(ctx, units)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating storage units",
			"Could not update the storage units: "+err.Error(),
		)
		return
	}
	if set.Units != "" {
		plan.Units = types.StringValue(set.Units)
	}
	plan.ID = types.StringValue(storageUnitsResourceID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *StorageUnitsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state StorageUnitsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeatureStorageUnits); err != nil {
		resp.Diagnostics.AddError(
			"Storage units are not available on this RustFS server",
			err.Error(),
		)
		return
	}
	if _, err := r.client.RustClient.SetStorageUnits(ctx, "binary"); err != nil {
		resp.Diagnostics.AddError(
			"Error resetting storage units",
			"Could not restore the storage units to the default `binary`: "+err.Error(),
		)
		return
	}
	resp.Diagnostics.AddWarning(
		"Storage units reset to binary",
		"RustFS has no DELETE route for the storage-unit preference. Destroying this resource wrote the "+
			"documented default `binary` back instead of removing the preference.",
	)
}

func (r *StorageUnitsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "" && req.ID != storageUnitsResourceID {
		resp.Diagnostics.AddError(
			"Invalid storage units import ID",
			fmt.Sprintf("rustfs_storage_units is a singleton imported with id %q; got %q.", storageUnitsResourceID, req.ID),
		)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), storageUnitsResourceID)...)
}

func init() {
	registerResource(NewStorageUnitsResource)
}
