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
	_ resource.Resource                = &BucketETagAlgorithmResource{}
	_ resource.ResourceWithImportState = &BucketETagAlgorithmResource{}
)

func NewBucketETagAlgorithmResource() resource.Resource {
	return &BucketETagAlgorithmResource{}
}

type BucketETagAlgorithmResource struct {
	client *AllClient
}

type BucketETagAlgorithmResourceModel struct {
	Bucket    types.String `tfsdk:"bucket"`
	Algorithm types.String `tfsdk:"algorithm"`
	Id        types.String `tfsdk:"id"`
}

func (r *BucketETagAlgorithmResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bucket_etag_algorithm"
}

func (r *BucketETagAlgorithmResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Manage the per-bucket ETag algorithm override in RustFS 1.1.0 or later " +
		"(GET/PUT/DELETE /rustfs/admin/v3/bucket-etag/{bucket}). `md5` is the server default; `xxh3` " +
		"makes objects written without Content-MD5 derive XXH3-128 ETags. Destroying this resource clears " +
		"the override and leaves the bucket itself untouched. Requires `admin:ConfigUpdate`."
	resp.Schema = schema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"bucket": schema.StringAttribute{
				Required:    true,
				Description: "Name of the bucket whose ETag algorithm is managed. Changing it forces replacement.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"algorithm": schema.StringAttribute{
				Required:    true,
				Description: "ETag algorithm for the bucket: `md5` (the server default) or `xxh3`. Can be updated in place.",
				Validators: []validator.String{
					stringvalidator.OneOf("md5", "xxh3"),
				},
			},
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The bucket name.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *BucketETagAlgorithmResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func bucketETagMissing(err error) bool {
	if err == nil || rustfs.IsUnsupportedFeature(err) {
		return false
	}
	var apiErr *rustfs.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Code {
	case "NoSuchBucket", "NotFound":
		return apiErr.StatusCode == 404 || apiErr.StatusCode == 410
	case "InternalError":
		// RustFS answers some bucket-scoped delete routes with 500
		// InternalError "failed to capture bucket incarnation: Bucket not found".
		return apiErr.StatusCode == 500 && strings.Contains(apiErr.Message, "Bucket not found")
	default:
		return false
	}
}

func (r *BucketETagAlgorithmResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan BucketETagAlgorithmResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := plan.Bucket.ValueString()
	if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeatureBucketETagAlgorithm); err != nil {
		resp.Diagnostics.AddError(
			"Bucket ETag algorithm is not available on this RustFS server",
			err.Error(),
		)
		return
	}
	set, err := r.client.RustClient.SetBucketETagAlgorithm(ctx, bucket, plan.Algorithm.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating bucket ETag algorithm",
			"Could not set the bucket ETag algorithm: "+err.Error(),
		)
		return
	}
	if set.Algorithm != "" {
		plan.Algorithm = types.StringValue(set.Algorithm)
	}
	plan.Id = types.StringValue(bucket)
	tflog.Trace(ctx, "created a bucket ETag algorithm resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *BucketETagAlgorithmResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state BucketETagAlgorithmResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	setting, err := r.client.RustClient.GetBucketETagAlgorithm(ctx, state.Bucket.ValueString())
	if err != nil {
		if bucketETagMissing(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading bucket ETag algorithm",
			"Could not read the bucket ETag algorithm: "+err.Error(),
		)
		return
	}
	if setting.Algorithm == "" {
		// RustFS reports {"algorithm":null} for a bucket without an override.
		resp.State.RemoveResource(ctx)
		return
	}
	state.Algorithm = types.StringValue(setting.Algorithm)
	state.Id = types.StringValue(state.Bucket.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *BucketETagAlgorithmResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan BucketETagAlgorithmResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := plan.Bucket.ValueString()
	if err := r.client.RustClient.CheckFeature(ctx, rustfs.FeatureBucketETagAlgorithm); err != nil {
		resp.Diagnostics.AddError(
			"Bucket ETag algorithm is not available on this RustFS server",
			err.Error(),
		)
		return
	}
	set, err := r.client.RustClient.SetBucketETagAlgorithm(ctx, bucket, plan.Algorithm.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating bucket ETag algorithm",
			"Could not update the bucket ETag algorithm: "+err.Error(),
		)
		return
	}
	if set.Algorithm != "" {
		plan.Algorithm = types.StringValue(set.Algorithm)
	}
	plan.Id = types.StringValue(bucket)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *BucketETagAlgorithmResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state BucketETagAlgorithmResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.RustClient.DeleteBucketETagAlgorithm(ctx, state.Bucket.ValueString()); err != nil {
		if bucketETagMissing(err) {
			return
		}
		resp.Diagnostics.AddError(
			"Error deleting bucket ETag algorithm",
			"Could not clear the bucket ETag algorithm: "+err.Error(),
		)
	}
}

func (r *BucketETagAlgorithmResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("bucket"), req, resp)
}

func init() {
	registerResource(NewBucketETagAlgorithmResource)
}
