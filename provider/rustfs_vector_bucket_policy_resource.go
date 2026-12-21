// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                   = &vectorBucketPolicyResource{}
	_ resource.ResourceWithImportState    = &vectorBucketPolicyResource{}
	_ resource.ResourceWithValidateConfig = &vectorBucketPolicyResource{}
)

// NewVectorBucketPolicyResource manages the raw policy document of a RustFS
// S3 Vectors vector bucket.
func NewVectorBucketPolicyResource() resource.Resource {
	return &vectorBucketPolicyResource{}
}

type vectorBucketPolicyResource struct {
	client *AllClient
}

type vectorBucketPolicyModel struct {
	VectorBucket types.String `tfsdk:"vector_bucket"`
	Id           types.String `tfsdk:"id"`
	Policy       types.String `tfsdk:"policy"`
}

func (r *vectorBucketPolicyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vector_bucket_policy"
}

func (r *vectorBucketPolicyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage the policy document of a RustFS S3 Vectors vector bucket",
		MarkdownDescription: "Manage the raw policy document of an S3 Vectors vector bucket in RustFS " +
			"1.1.0 or later.\n\n" +
			"The policy must be valid JSON (`jsonencode(...)` is recommended); the provider rejects " +
			"malformed JSON at plan time. RustFS enforces a 20 KiB (`20,480` byte) document limit and " +
			"rejects wildcard or public principals with `403 AccessDeniedException`; those server " +
			"errors are surfaced verbatim. The server-returned document is stored in state unchanged.\n\n" +
			"A detached policy is removed from Terraform state on refresh (`404 NotFoundException` " +
			"from `GetVectorBucketPolicy`), and destroying the resource removes the policy while " +
			"leaving the vector bucket in place.",
		Attributes: map[string]schema.Attribute{
			"vector_bucket": schema.StringAttribute{
				Required: true,
				Description: "Name of the vector bucket the policy belongs to. Changing it forces " +
					"a new policy resource.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Identifier of the policy resource, equal to the vector bucket name.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"policy": schema.StringAttribute{
				Required: true,
				Description: "Vector bucket policy document as JSON. Must be valid JSON, at most 20 KiB, " +
					"and must not grant access to a wildcard principal; RustFS enforces those limits.",
			},
		},
	}
}

func (r *vectorBucketPolicyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *vectorBucketPolicyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config vectorBucketPolicyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Policy.IsUnknown() || config.Policy.IsNull() {
		return
	}
	if !json.Valid([]byte(config.Policy.ValueString())) {
		resp.Diagnostics.AddError(
			"Invalid vector bucket policy",
			"policy must be valid JSON; fix the document before applying (jsonencode(...) avoids "+
				"quoting mistakes).",
		)
	}
}

// putVectorBucketPolicyAndRead writes the policy and reads it back so Create
// and Update store the server-returned document exactly, even when the server
// formats or normalizes the JSON differently from the configuration.
func putVectorBucketPolicyAndRead(ctx context.Context, client *AllClient, bucket, policy string) (string, error) {
	service := vectorServiceClient(client)
	if err := service.PutVectorBucketPolicy(ctx, bucket, policy); err != nil {
		return "", err
	}
	stored, err := service.GetVectorBucketPolicy(ctx, bucket)
	if err != nil {
		return "", fmt.Errorf("reading the policy back failed: %w", err)
	}
	if stored == "" {
		return "", fmt.Errorf("reading the policy back returned no policy")
	}
	return stored, nil
}

func (r *vectorBucketPolicyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan vectorBucketPolicyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := plan.VectorBucket.ValueString()
	stored, err := putVectorBucketPolicyAndRead(ctx, r.client, bucket, plan.Policy.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating vector bucket policy",
			vectorErrorDetail("Could not set vector bucket policy on "+bucket+": ", err),
		)
		return
	}

	plan.Policy = types.StringValue(stored)
	plan.Id = types.StringValue(bucket)
	tflog.Trace(ctx, "created a vector bucket policy resource", map[string]any{"vector_bucket": bucket})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vectorBucketPolicyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vectorBucketPolicyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := state.VectorBucket.ValueString()
	policy, err := vectorServiceClient(r.client).GetVectorBucketPolicy(ctx, bucket)
	if err != nil {
		if rustfs.IsVectorNotFound(err) {
			tflog.Trace(ctx, "vector bucket policy no longer exists", map[string]any{"vector_bucket": bucket})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading vector bucket policy",
			vectorErrorDetail("Could not read vector bucket policy on "+bucket+": ", err),
		)
		return
	}
	if policy == "" {
		resp.State.RemoveResource(ctx)
		return
	}

	// Preserve the server-returned document exactly.
	state.Policy = types.StringValue(policy)
	state.Id = types.StringValue(bucket)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *vectorBucketPolicyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan vectorBucketPolicyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := plan.VectorBucket.ValueString()
	stored, err := putVectorBucketPolicyAndRead(ctx, r.client, bucket, plan.Policy.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating vector bucket policy",
			vectorErrorDetail("Could not set vector bucket policy on "+bucket+": ", err),
		)
		return
	}

	plan.Policy = types.StringValue(stored)
	plan.Id = types.StringValue(bucket)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vectorBucketPolicyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vectorBucketPolicyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := state.VectorBucket.ValueString()
	if err := vectorServiceClient(r.client).DeleteVectorBucketPolicy(ctx, bucket); err != nil {
		if rustfs.IsVectorNotFound(err) {
			return
		}
		resp.Diagnostics.AddError(
			"Error deleting vector bucket policy",
			vectorErrorDetail("Could not remove vector bucket policy on "+bucket+": ", err),
		)
	}
}

func (r *vectorBucketPolicyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("vector_bucket"), req, resp)
}

func init() {
	registerResource(NewVectorBucketPolicyResource)
}
