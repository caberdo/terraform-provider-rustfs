// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"unicode/utf8"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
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
	_ resource.Resource                   = &vectorBucketTagsResource{}
	_ resource.ResourceWithImportState    = &vectorBucketTagsResource{}
	_ resource.ResourceWithValidateConfig = &vectorBucketTagsResource{}
)

// vectorTagAllowedCharacters mirrors the AWS/RustFS tag character set:
// Unicode letters, separators and numbers, plus _ . : / = + - @.
var vectorTagAllowedCharacters = regexp.MustCompile(`^[\p{L}\p{Z}\p{N}_.:/=+\-@]*$`)

// NewVectorBucketTagsResource manages the full tag set of a RustFS S3 Vectors
// vector bucket.
func NewVectorBucketTagsResource() resource.Resource {
	return &vectorBucketTagsResource{}
}

type vectorBucketTagsResource struct {
	client *AllClient
}

type vectorBucketTagsModel struct {
	VectorBucket types.String `tfsdk:"vector_bucket"`
	Id           types.String `tfsdk:"id"`
	Tags         types.Map    `tfsdk:"tags"`
}

func (r *vectorBucketTagsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vector_bucket_tags"
}

func (r *vectorBucketTagsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage the tags on a RustFS S3 Vectors vector bucket",
		MarkdownDescription: "Manage the complete tag set of an S3 Vectors vector bucket in RustFS 1.1.0 " +
			"or later.\n\n" +
			"This resource owns the full tag set: refresh reads `ListTagsForResource` and apply sends only " +
			"the delta through `TagResource` (added or changed keys) and `UntagResource` (removed keys). " +
			"Tag updates are not atomic: removals (`UntagResource`) are sent before additions " +
			"(`TagResource`), so if a later call fails, earlier changes remain on the server and the next " +
			"apply reconciles from a fresh `ListTagsForResource`. RustFS allows at most 50 tags per " +
			"resource and requires 1 to 50 `tagKeys` per untag request; key and value characters follow " +
			"the AWS tag rules. The provider validates the 50-tag limit at plan time.\n\n" +
			"The resource addresses the bucket by its ARN `arn:aws:s3vectors:<region>::bucket/<name>` on " +
			"the `/tags/{resourceArn}` routes. Destroying the resource removes all tags from the vector " +
			"bucket; the bucket itself is never deleted.",
		Attributes: map[string]schema.Attribute{
			"vector_bucket": schema.StringAttribute{
				Required: true,
				Description: "Name of the vector bucket whose tags are managed. Changing it forces " +
					"a new tags resource.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Identifier of the tags resource, equal to the vector bucket name.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"tags": schema.MapAttribute{
				Required:    true,
				ElementType: types.StringType,
				Description: "Complete map of tag key/value pairs to apply to the vector bucket. At most " +
					"50 tags are allowed; keys are 1 to 128 characters and values 0 to 256 characters from " +
					"the AWS tag character set.",
				Validators: []validator.Map{
					mapvalidator.SizeAtMost(50),
				},
			},
		},
	}
}

func (r *vectorBucketTagsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *vectorBucketTagsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config vectorBucketTagsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Tags.IsNull() || config.Tags.IsUnknown() {
		return
	}

	elements := config.Tags.Elements()
	if len(elements) > 50 {
		resp.Diagnostics.AddError(
			"Invalid vector bucket tags",
			fmt.Sprintf("tags may contain at most 50 entries; got %d.", len(elements)),
		)
		return
	}
	keys := make([]string, 0, len(elements))
	for key := range elements {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := validateVectorTagKey(key); err != nil {
			resp.Diagnostics.AddError("Invalid vector bucket tags", err.Error())
			return
		}
		value, ok := elements[key].(types.String)
		if !ok || value.IsNull() || value.IsUnknown() {
			continue
		}
		if err := validateVectorTagValue(key, value.ValueString()); err != nil {
			resp.Diagnostics.AddError("Invalid vector bucket tags", err.Error())
			return
		}
	}
}

func validateVectorTagKey(key string) error {
	if count := utf8.RuneCountInString(key); count < 1 || count > 128 {
		return fmt.Errorf("tag key %q must be 1 to 128 characters; got %d", key, count)
	}
	if !vectorTagAllowedCharacters.MatchString(key) {
		return fmt.Errorf("tag key %q contains characters outside the allowed AWS tag character set "+
			"(letters, numbers, separators, _ . : / = + - @)", key)
	}
	return nil
}

func validateVectorTagValue(key, value string) error {
	if count := utf8.RuneCountInString(value); count > 256 {
		return fmt.Errorf("value for tag key %q must be 0 to 256 characters; got %d", key, count)
	}
	if !vectorTagAllowedCharacters.MatchString(value) {
		return fmt.Errorf("value for tag key %q contains characters outside the allowed AWS tag "+
			"character set (letters, numbers, separators, _ . : / = + - @)", key)
	}
	return nil
}

// vectorTagsFromModel converts the configured map into a Go map.
func vectorTagsFromModel(ctx context.Context, tags types.Map) (map[string]string, error) {
	values := map[string]string{}
	diags := tags.ElementsAs(ctx, &values, false)
	if diags.HasError() {
		return nil, fmt.Errorf("read tags attribute: %v", diags)
	}
	return values, nil
}

// applyVectorTags turns current tags into desired using the minimal delta:
// removals are sent before additions so replacing tags at the 50-tag limit
// cannot exceed RustFS's cap while both sets are present. The two requests are
// not atomic: if UntagResource succeeds and TagResource fails, the removed
// keys stay removed until the next apply reconciles from ListTagsForResource.
func applyVectorTags(ctx context.Context, service rustfs.ServiceClient, arn string, current, desired map[string]string) error {
	set, remove := rustfs.VectorTagDelta(current, desired)
	if len(remove) > 0 {
		if err := service.UntagVectorResource(ctx, arn, remove); err != nil {
			return err
		}
	}
	if len(set) > 0 {
		if err := service.TagVectorResource(ctx, arn, set); err != nil {
			return err
		}
	}
	return nil
}

func (r *vectorBucketTagsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan vectorBucketTagsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := plan.VectorBucket.ValueString()
	desired, err := vectorTagsFromModel(ctx, plan.Tags)
	if err != nil {
		resp.Diagnostics.AddError("Invalid vector bucket tags", err.Error())
		return
	}
	service := vectorServiceClient(r.client)
	arn := rustfs.VectorBucketARN(service.SigningRegion(), bucket)
	current, err := service.ListVectorTags(ctx, arn)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating vector bucket tags",
			vectorErrorDetail("Could not read tags for vector bucket "+bucket+": ", err),
		)
		return
	}
	if err := applyVectorTags(ctx, service, arn, current, desired); err != nil {
		resp.Diagnostics.AddError(
			"Error creating vector bucket tags",
			vectorErrorDetail("Could not update tags for vector bucket "+bucket+": ", err),
		)
		return
	}

	tags, diags := types.MapValueFrom(ctx, types.StringType, desired)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Tags = tags
	plan.Id = types.StringValue(bucket)
	tflog.Trace(ctx, "created a vector bucket tags resource", map[string]any{"vector_bucket": bucket})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vectorBucketTagsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vectorBucketTagsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := state.VectorBucket.ValueString()
	service := vectorServiceClient(r.client)
	arn := rustfs.VectorBucketARN(service.SigningRegion(), bucket)
	current, err := service.ListVectorTags(ctx, arn)
	if err != nil {
		if rustfs.IsVectorNotFound(err) {
			tflog.Trace(ctx, "vector bucket tags resource is gone", map[string]any{"vector_bucket": bucket})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading vector bucket tags",
			vectorErrorDetail("Could not read tags for vector bucket "+bucket+": ", err),
		)
		return
	}

	tags, diags := types.MapValueFrom(ctx, types.StringType, current)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.Tags = tags
	state.Id = types.StringValue(bucket)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *vectorBucketTagsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan vectorBucketTagsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := plan.VectorBucket.ValueString()
	desired, err := vectorTagsFromModel(ctx, plan.Tags)
	if err != nil {
		resp.Diagnostics.AddError("Invalid vector bucket tags", err.Error())
		return
	}
	service := vectorServiceClient(r.client)
	arn := rustfs.VectorBucketARN(service.SigningRegion(), bucket)
	current, err := service.ListVectorTags(ctx, arn)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating vector bucket tags",
			vectorErrorDetail("Could not read tags for vector bucket "+bucket+": ", err),
		)
		return
	}
	if err := applyVectorTags(ctx, service, arn, current, desired); err != nil {
		resp.Diagnostics.AddError(
			"Error updating vector bucket tags",
			vectorErrorDetail("Could not update tags for vector bucket "+bucket+": ", err),
		)
		return
	}

	tags, diags := types.MapValueFrom(ctx, types.StringType, desired)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Tags = tags
	plan.Id = types.StringValue(bucket)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vectorBucketTagsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vectorBucketTagsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := state.VectorBucket.ValueString()
	service := vectorServiceClient(r.client)
	arn := rustfs.VectorBucketARN(service.SigningRegion(), bucket)
	current, err := service.ListVectorTags(ctx, arn)
	if err != nil {
		if rustfs.IsVectorNotFound(err) {
			return
		}
		resp.Diagnostics.AddError(
			"Error deleting vector bucket tags",
			vectorErrorDetail("Could not read tags for vector bucket "+bucket+": ", err),
		)
		return
	}
	if len(current) == 0 {
		return
	}
	keys := make([]string, 0, len(current))
	for key := range current {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if err := service.UntagVectorResource(ctx, arn, keys); err != nil {
		if rustfs.IsVectorNotFound(err) {
			return
		}
		resp.Diagnostics.AddError(
			"Error deleting vector bucket tags",
			vectorErrorDetail("Could not remove tags from vector bucket "+bucket+": ", err),
		)
	}
}

func (r *vectorBucketTagsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("vector_bucket"), req, resp)
}

func init() {
	registerResource(NewVectorBucketTagsResource)
}
