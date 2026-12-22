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

var (
	_ resource.Resource                = &vectorBucketResource{}
	_ resource.ResourceWithImportState = &vectorBucketResource{}
)

// NewVectorBucketResource manages a RustFS S3 Vectors vector bucket.
func NewVectorBucketResource() resource.Resource {
	return &vectorBucketResource{}
}

type vectorBucketResource struct {
	client *AllClient
}

type vectorBucketModel struct {
	Name      types.String `tfsdk:"name"`
	Id        types.String `tfsdk:"id"`
	ARN       types.String `tfsdk:"arn"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func (r *vectorBucketResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vector_bucket"
}

func (r *vectorBucketResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage a RustFS S3 Vectors vector bucket",
		MarkdownDescription: "Manage an S3 Vectors vector bucket in RustFS 1.1.0 or later.\n\n" +
			vectorRegionDocumentation + "\n\n" +
			"Creating or reading a vector bucket needs RustFS 1.1.0 or later; " +
			"an older server fails with a version-aware diagnostic before any request is sent.\n\n" +
			"Destroying this resource deletes the vector bucket. RustFS refuses the delete with " +
			"`409 ConflictException` while indexes or vectors are still awaiting maintenance " +
			"retirement; the provider surfaces that response and does not retry it.\n\n" +
			"Import accepts the vector bucket name or its ARN (`arn:aws:s3vectors:<region>::bucket/<name>`). " +
			"The server-reported bucket name becomes both `name` and `id`.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required: true,
				Description: "Name of the vector bucket: 3 to 63 lowercase letters, digits or hyphens, " +
					"starting and ending with a letter or digit. Changing it forces a new bucket.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(vectorBucketNamePattern,
						"must be 3 to 63 lowercase letters, digits or hyphens, starting and ending with a letter or digit"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Identifier of the vector bucket, equal to its name.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"arn": schema.StringAttribute{
				Computed: true,
				Description: "ARN of the vector bucket as returned by RustFS, in the form " +
					"`arn:aws:s3vectors:<region>::bucket/<name>` (empty account segment).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"created_at": schema.StringAttribute{
				Computed: true,
				Description: "Creation time the server reports for the vector bucket, in UTC RFC3339 " +
					"format.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *vectorBucketResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *vectorBucketResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan vectorBucketModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := plan.Name.ValueString()
	service := vectorServiceClient(r.client)
	created, err := service.CreateVectorBucket(ctx, name)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating vector bucket",
			vectorErrorDetail("Could not create vector bucket "+name+": ", err),
		)
		return
	}
	// CreateVectorBucket returns only the ARN; read the bucket back to record
	// the server's creation time and canonical ARN.
	bucket, err := service.GetVectorBucket(ctx, name)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating vector bucket",
			vectorErrorDetail("Vector bucket "+name+" was created with ARN "+created.ARN+
				", but reading it back failed: ", err),
		)
		return
	}

	if bucket.Name != name {
		resp.Diagnostics.AddError(
			"Unexpected vector bucket name",
			fmt.Sprintf("Vector bucket %q was created, but the server reported bucket name %q. "+
				"A create must return the configured name; import canonicalizes ARN selectors separately.",
				name, bucket.Name),
		)
		return
	}

	plan.Name = types.StringValue(bucket.Name)
	plan.Id = types.StringValue(bucket.Name)
	plan.ARN = types.StringValue(bucket.ARN)
	plan.CreatedAt = types.StringValue(bucket.CreatedAt())
	tflog.Trace(ctx, "created a vector bucket resource", map[string]any{"name": name})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vectorBucketResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vectorBucketModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Name.ValueString()
	bucket, err := vectorServiceClient(r.client).GetVectorBucket(ctx, name)
	if err != nil {
		if rustfs.IsVectorNotFound(err) {
			tflog.Trace(ctx, "vector bucket no longer exists", map[string]any{"name": name})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading vector bucket",
			vectorErrorDetail("Could not read vector bucket "+name+": ", err),
		)
		return
	}

	// GetVectorBucket accepts a name or an ARN; the server-reported name is
	// authoritative, so an ARN import canonicalizes name and id to it.
	state.Name = types.StringValue(bucket.Name)
	state.Id = types.StringValue(bucket.Name)
	state.ARN = types.StringValue(bucket.ARN)
	state.CreatedAt = types.StringValue(bucket.CreatedAt())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *vectorBucketResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan vectorBucketModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// name is the only configurable attribute and carries RequiresReplace, so
	// Terraform plans a replacement instead. Writing the plan back keeps state
	// consistent if the framework invokes Update anyway.
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vectorBucketResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vectorBucketModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Name.ValueString()
	if err := vectorServiceClient(r.client).DeleteVectorBucket(ctx, name); err != nil {
		if rustfs.IsVectorNotFound(err) {
			return
		}
		// 409 ConflictException (indexes or vectors awaiting maintenance
		// retirement) is surfaced verbatim and never retried.
		resp.Diagnostics.AddError(
			"Error deleting vector bucket",
			vectorErrorDetail("Could not delete vector bucket "+name+": ", err),
		)
		return
	}
	tflog.Trace(ctx, "deleted a vector bucket resource", map[string]any{"name": name})
}

func (r *vectorBucketResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("name"), req, resp)
}

func init() {
	registerResource(NewVectorBucketResource)
}
