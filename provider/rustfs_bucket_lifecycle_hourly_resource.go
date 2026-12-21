// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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
	_ resource.Resource                   = &BucketLifecycleHourlyResource{}
	_ resource.ResourceWithImportState    = &BucketLifecycleHourlyResource{}
	_ resource.ResourceWithValidateConfig = &BucketLifecycleHourlyResource{}
)

const emptyHourlyLifecycleDocument = `{"version":1,"rules":[]}`

func NewBucketLifecycleHourlyResource() resource.Resource {
	return &BucketLifecycleHourlyResource{}
}

type BucketLifecycleHourlyResource struct {
	client *AllClient
}

type BucketLifecycleHourlyResourceModel struct {
	Bucket   types.String `tfsdk:"bucket"`
	Id       types.String `tfsdk:"id"`
	Document types.String `tfsdk:"document"`
	Revision types.String `tfsdk:"revision"`
}

func (r *BucketLifecycleHourlyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bucket_lifecycle_hourly"
}

func (r *BucketLifecycleHourlyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Manage the hourly lifecycle configuration of a bucket through the RustFS 1.1.0 v4 admin API " +
		"(GET/PUT /rustfs/admin/v4/buckets/{bucket}/lifecycle/hourly). The full hourly configuration " +
		"document is managed with optimistic concurrency: `document` is the configured `{version, rules}` " +
		"JSON document and `revision` is the server-managed revision (also returned as the ETag). Updates " +
		"send the prior revision as If-Match with a payload SHA-256 header; a stale revision returns " +
		"`412 PreconditionFailed` and the provider asks you to refresh instead of overwriting another " +
		"writer's change. The configured document is stored verbatim in state while normalization " +
		"(stripping the server-managed revision and canonicalizing JSON for transport) is applied to " +
		"requests; reads compare documents semantically and only replace state when the server document " +
		"actually changed. RustFS has no DELETE route for hourly lifecycle rules: destroying this resource " +
		"writes an empty `rules` array with the current revision and emits a warning. Requires " +
		"`s3:GetLifecycleConfiguration` for reads and `s3:PutLifecycleConfiguration` for writes."
	resp.Schema = schema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"bucket": schema.StringAttribute{
				Required:    true,
				Description: "Name of the bucket whose hourly lifecycle configuration is managed. Changing it forces replacement.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The bucket name.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"document": schema.StringAttribute{
				Required: true,
				Description: "Hourly lifecycle configuration as a JSON object with `version` and `rules`: " +
					"`{\"version\":1,\"rules\":[{\"id\":\"runner-cache\",\"status\":\"Enabled\",\"hours\":6," +
					"\"filter\":{\"prefix\":\"cache/\"}}]}`. Pretty-printed, reordered and revision-bearing " +
					"documents are accepted; the configured document is stored as written while normalization " +
					"(including stripping `revision`) is used for the request, and reads only replace state when " +
					"the server document is semantically different.",
			},
			"revision": schema.StringAttribute{
				Computed:    true,
				Description: "Server-managed optimistic concurrency revision of the current document, used as If-Match on updates.",
			},
		},
	}
}

func (r *BucketLifecycleHourlyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *BucketLifecycleHourlyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config BucketLifecycleHourlyResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Document.IsNull() || config.Document.IsUnknown() {
		return
	}
	raw := strings.TrimSpace(config.Document.ValueString())
	if !strings.HasPrefix(raw, "{") || !json.Valid([]byte(raw)) {
		resp.Diagnostics.AddAttributeError(
			path.Root("document"),
			"Invalid hourly lifecycle document",
			"document must be a valid JSON object such as {\"version\":1,\"rules\":[]}.",
		)
	}
}

func bucketLifecycleHourlyMissing(err error) bool {
	if err == nil || rustfs.IsUnsupportedFeature(err) {
		return false
	}
	var apiErr *rustfs.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Code {
	case "NoSuchBucket", "NoSuchKey", "NotFound":
	default:
		return false
	}
	return apiErr.StatusCode == 404 || apiErr.StatusCode == 410
}

func bucketLifecycleHourlyConflict(err error) bool {
	if err == nil || rustfs.IsUnsupportedFeature(err) {
		return false
	}
	var apiErr *rustfs.APIError
	if errors.As(err, &apiErr) {
		if apiErr.Code == "HourlyLifecycleUnavailable" {
			return false
		}
		if apiErr.StatusCode == 412 || apiErr.StatusCode == 409 {
			return true
		}
		if apiErr.Code == "PreconditionFailed" || apiErr.Code == "Conflict" {
			return true
		}
	}
	return strings.Contains(err.Error(), "PreconditionFailed") || strings.Contains(err.Error(), "409 Precondition")
}

func addHourlyConflictDiagnostic(resp *resource.UpdateResponse, err error) {
	resp.Diagnostics.AddAttributeError(
		path.Root("document"),
		"Hourly lifecycle configuration conflict",
		"Another writer changed the bucket's hourly lifecycle configuration, so the update was rejected: "+
			err.Error()+". Run `terraform refresh` (or `terraform apply`) to read the latest revision and "+
			"document, reconcile the change, and apply again. The provider does not overwrite another "+
			"writer's configuration.",
	)
}

func (r *BucketLifecycleHourlyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan BucketLifecycleHourlyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	normalized, err := rustfs.NormalizeBucketLifecycleHourlyDocument(plan.Document.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(
			path.Root("document"),
			"Invalid hourly lifecycle document",
			err.Error(),
		)
		return
	}
	bucket := plan.Bucket.ValueString()

	// RustFS 1.1.0 always requires If-Match with the current revision, and a GET
	// returns the bucket-incarnation revision even when no hourly rules exist.
	current, err := r.client.RustClient.GetBucketLifecycleHourly(ctx, bucket)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating bucket hourly lifecycle configuration",
			"Could not read the current hourly lifecycle revision: "+err.Error(),
		)
		return
	}
	written, err := r.client.RustClient.PutBucketLifecycleHourly(ctx, bucket, current.Revision, normalized)
	if err != nil {
		if bucketLifecycleHourlyConflict(err) {
			resp.Diagnostics.AddError(
				"Hourly lifecycle configuration conflict",
				"The initial write was rejected because another writer changed the configuration: "+err.Error()+
					". Run `terraform refresh` or `terraform apply` again after reconciling the configuration.",
			)
			return
		}
		resp.Diagnostics.AddError(
			"Error creating bucket hourly lifecycle configuration",
			"Could not write the hourly lifecycle configuration: "+err.Error(),
		)
		return
	}

	plan.Id = types.StringValue(bucket)
	// State keeps the configured document verbatim so pretty-printed,
	// reordered or revision-bearing configuration never produces an
	// inconsistent-result error after apply.
	if written.Revision != "" {
		plan.Revision = types.StringValue(written.Revision)
	} else {
		plan.Revision = types.StringValue(current.Revision)
	}
	tflog.Trace(ctx, "created a bucket hourly lifecycle configuration resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *BucketLifecycleHourlyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state BucketLifecycleHourlyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	current, err := r.client.RustClient.GetBucketLifecycleHourly(ctx, state.Bucket.ValueString())
	if err != nil {
		if bucketLifecycleHourlyMissing(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading bucket hourly lifecycle configuration",
			"Could not read the hourly lifecycle configuration: "+err.Error(),
		)
		return
	}
	if current.Document != "" {
		if !rustfs.BucketLifecycleHourlyDocumentsEqual(state.Document.ValueString(), current.Document) {
			state.Document = types.StringValue(current.Document)
		}
	}
	state.Revision = types.StringValue(current.Revision)
	state.Id = types.StringValue(state.Bucket.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *BucketLifecycleHourlyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan BucketLifecycleHourlyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var state BucketLifecycleHourlyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	normalized, err := rustfs.NormalizeBucketLifecycleHourlyDocument(plan.Document.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(
			path.Root("document"),
			"Invalid hourly lifecycle document",
			err.Error(),
		)
		return
	}
	bucket := plan.Bucket.ValueString()
	revision := state.Revision.ValueString()
	if revision == "" {
		current, getErr := r.client.RustClient.GetBucketLifecycleHourly(ctx, bucket)
		if getErr != nil {
			resp.Diagnostics.AddError(
				"Error updating bucket hourly lifecycle configuration",
				"Could not read the current hourly lifecycle revision: "+getErr.Error(),
			)
			return
		}
		revision = current.Revision
	}

	written, err := r.client.RustClient.PutBucketLifecycleHourly(ctx, bucket, revision, normalized)
	if err != nil {
		if bucketLifecycleHourlyConflict(err) {
			addHourlyConflictDiagnostic(resp, err)
			return
		}
		resp.Diagnostics.AddError(
			"Error updating bucket hourly lifecycle configuration",
			"Could not update the hourly lifecycle configuration: "+err.Error(),
		)
		return
	}

	plan.Id = types.StringValue(bucket)
	// Keep the configured document verbatim; normalized is only for transport.
	if written.Revision != "" {
		plan.Revision = types.StringValue(written.Revision)
	} else {
		plan.Revision = types.StringValue(revision)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *BucketLifecycleHourlyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state BucketLifecycleHourlyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	bucket := state.Bucket.ValueString()
	revision := state.Revision.ValueString()
	if bucket == "" {
		return
	}
	if revision == "" {
		current, err := r.client.RustClient.GetBucketLifecycleHourly(ctx, bucket)
		if err != nil {
			if bucketLifecycleHourlyMissing(err) {
				return
			}
			resp.Diagnostics.AddError(
				"Error clearing bucket hourly lifecycle configuration",
				"Could not read the current hourly lifecycle revision: "+err.Error(),
			)
			return
		}
		revision = current.Revision
	}

	_, err := r.client.RustClient.PutBucketLifecycleHourly(ctx, bucket, revision, emptyHourlyLifecycleDocument)
	if err != nil {
		if bucketLifecycleHourlyMissing(err) {
			return
		}
		if bucketLifecycleHourlyConflict(err) {
			resp.Diagnostics.AddError(
				"Hourly lifecycle configuration conflict",
				"Another writer changed the bucket's hourly lifecycle configuration, so the clear was rejected: "+
					err.Error()+". Run `terraform refresh` or `terraform apply` and retry the destroy.",
			)
			return
		}
		resp.Diagnostics.AddError(
			"Error clearing bucket hourly lifecycle configuration",
			"Could not clear the hourly lifecycle configuration with an empty PUT: "+err.Error(),
		)
		return
	}
	resp.Diagnostics.AddWarning(
		"Hourly lifecycle cleared with PUT",
		"RustFS has no DELETE route for the hourly lifecycle configuration. Destroying this resource wrote "+
			"an empty `rules` array with the current revision instead; the bucket still holds an empty "+
			"hourly configuration and the bucket itself is never deleted.",
	)
}

func (r *BucketLifecycleHourlyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("bucket"), req, resp)
}

func init() {
	registerResource(NewBucketLifecycleHourlyResource)
}
