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
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = &TierMutationCancelResource{}
	_ resource.ResourceWithConfigure      = &TierMutationCancelResource{}
	_ resource.ResourceWithValidateConfig = &TierMutationCancelResource{}
)

// TierMutationCancelResource requests cancellation of one tier mutation
// (DELETE /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}). It is a
// one-shot action resource: Read echoes the recorded result and never calls
// DELETE again, Delete is a no-op because a cancellation cannot be undone, and
// every configurable attribute forces replacement so a change cancels once.
type TierMutationCancelResource struct {
	client *AllClient
}

type TierMutationCancelResourceModel struct {
	ID          types.String `tfsdk:"id"`
	Tier        types.String `tfsdk:"tier"`
	MutationID  types.String `tfsdk:"mutation_id"`
	Triggers    types.Map    `tfsdk:"triggers"`
	Kind        types.String `tfsdk:"kind"`
	State       types.String `tfsdk:"state"`
	ProgressSeq types.Int64  `tfsdk:"progress_seq"`
	IdleMillis  types.Int64  `tfsdk:"idle_millis"`
	RawJSON     types.String `tfsdk:"raw_json"`
}

func NewTierMutationCancelResource() resource.Resource {
	return &TierMutationCancelResource{}
}

func (r *TierMutationCancelResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_tier_mutation_cancel"
}

func (r *TierMutationCancelResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Request cancellation of a RustFS tier mutation " +
		"(DELETE /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}).\n\n" +
		"RustFS 1.1.0 or later is required and the caller needs `admin:SetTierAction`. Cancellation cannot " +
		"be undone and may interrupt data relocation: the server accepts the request (202 while it is " +
		"still being processed, 200 once terminal) and data already relocated is not moved back.\n\n" +
		"The resource is a one-shot action, not managed state. Create sends the DELETE once and records " +
		"the server's answer. Read only echoes what was recorded and never requests cancellation again. " +
		"Delete does nothing on the server; it only forgets the record. Every configurable attribute " +
		"forces replacement, and changing `triggers` cancels the same mutation once more only when " +
		"deliberately changed. The request is not retried automatically. Monitor the mutation with " +
		"`rustfs_tier_mutation`."
	resp.Schema = schema.Schema{
		Description:         "Request cancellation of a RustFS tier mutation",
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Resource identifier, `<tier>/<mutation_id>`.",
			},
			"tier": schema.StringAttribute{
				Required:    true,
				Description: "Name of the tier whose mutation is cancelled.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"mutation_id": schema.StringAttribute{
				Required:    true,
				Description: "Identifier of the tier mutation to cancel. Read it from `rustfs_tier_mutation`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"triggers": schema.MapAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Description: "Arbitrary values that are not sent to the server. Change one to request " +
					"cancellation again for the same mutation; without a change Terraform does not repeat it.",
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.RequiresReplace(),
				},
			},
			"kind": schema.StringAttribute{
				Computed:    true,
				Description: "Kind of tier mutation the server reported in its answer. Null when the server returned no document.",
			},
			"state": schema.StringAttribute{
				Computed: true,
				Description: "State of the tier mutation the server reported after accepting cancellation, for " +
					"example `cancelling`, `cancelled` or another state when cancellation was already terminal.",
			},
			"progress_seq": schema.Int64Attribute{
				Computed:    true,
				Description: "Progress sequence the server reported for the mutation. Null when no document was returned.",
			},
			"idle_millis": schema.Int64Attribute{
				Computed:    true,
				Description: "Idle time in milliseconds the server reported for the mutation. Null when no document was returned.",
			},
			"raw_json": schema.StringAttribute{
				Computed:    true,
				Description: "Raw JSON response the cancellation route returned. Empty when the server answered with no body.",
			},
		},
	}
}

func (r *TierMutationCancelResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// ValidateConfig rejects empty identifiers at plan time without consulting
// the server, so a configuration for an older server is still validated
// locally and only the apply reports the version gap.
func (r *TierMutationCancelResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config TierMutationCancelResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateTierMutationCancelPlan(&config, &resp.Diagnostics)
}

func validateTierMutationCancelPlan(plan *TierMutationCancelResourceModel, diagnostics *diag.Diagnostics) {
	if !plan.Tier.IsUnknown() && !plan.Tier.IsNull() && plan.Tier.ValueString() == "" {
		diagnostics.AddAttributeError(
			path.Root("tier"),
			"Invalid tier mutation cancellation",
			"tier must be a non-empty tier name.",
		)
	}
	if !plan.MutationID.IsUnknown() && !plan.MutationID.IsNull() && plan.MutationID.ValueString() == "" {
		diagnostics.AddAttributeError(
			path.Root("mutation_id"),
			"Invalid tier mutation cancellation",
			"mutation_id must be a non-empty mutation identifier.",
		)
	}
}

func (r *TierMutationCancelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan TierMutationCancelResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !r.runCancel(ctx, &plan, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *TierMutationCancelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state TierMutationCancelResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The server has no route that reports when Terraform applied a cancel,
	// and a later refresh must never send DELETE again.
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *TierMutationCancelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan TierMutationCancelResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !r.runCancel(ctx, &plan, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *TierMutationCancelResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
	// Cancellation cannot be undone and there is nothing to remove on the
	// server. Destroy only forgets the record.
}

func (r *TierMutationCancelResource) runCancel(ctx context.Context, plan *TierMutationCancelResourceModel, diagnostics *diag.Diagnostics) bool {
	validateTierMutationCancelPlan(plan, diagnostics)
	if diagnostics.HasError() {
		return false
	}
	if strings.TrimSpace(plan.Tier.ValueString()) == "" || strings.TrimSpace(plan.MutationID.ValueString()) == "" {
		diagnostics.AddError(
			"Invalid tier mutation cancellation",
			"tier and mutation_id must be non-empty identifiers.",
		)
		return false
	}

	result, err := r.client.RustClient.CancelTierMutation(ctx, plan.Tier.ValueString(), plan.MutationID.ValueString())
	if err != nil {
		var unsupported *rustfs.UnsupportedFeatureError
		if errors.As(err, &unsupported) {
			diagnostics.AddError(
				"Tier mutation cancellation is not available on this RustFS server",
				unsupported.Error()+". Upgrade RustFS to 1.1.0 or later; cancellation also requires "+
					"admin:SetTierAction. Cancellation cannot be undone and may interrupt data relocation.",
			)
			return false
		}
		if isTierMutationNotFound(err) {
			diagnostics.AddError(
				"Tier mutation not found",
				fmt.Sprintf("Could not cancel tier mutation %q for tier %q: RustFS reported no matching mutation "+
					"(DELETE /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}; requires "+
					"admin:SetTierAction): %s", plan.MutationID.ValueString(), plan.Tier.ValueString(), err),
			)
			return false
		}
		diagnostics.AddError(
			"Error cancelling tier mutation",
			fmt.Sprintf("Could not cancel tier mutation %q for tier %q (DELETE "+
				"/rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}; requires admin:SetTierAction): %s",
				plan.MutationID.ValueString(), plan.Tier.ValueString(), err),
		)
		return false
	}

	plan.ID = types.StringValue(plan.Tier.ValueString() + "/" + plan.MutationID.ValueString())
	plan.Kind = optionalNonEmptyString(result.Kind)
	plan.State = optionalNonEmptyString(result.State)
	if tierMutationHasDocument(result) {
		plan.ProgressSeq = types.Int64Value(result.ProgressSeq)
		plan.IdleMillis = types.Int64Value(result.IdleMillis)
	} else {
		plan.ProgressSeq = types.Int64Null()
		plan.IdleMillis = types.Int64Null()
	}
	plan.RawJSON = types.StringValue(result.RawJSON)
	return true
}

func init() {
	registerResource(NewTierMutationCancelResource)
}
