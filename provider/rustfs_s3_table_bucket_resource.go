// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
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
	_ resource.Resource                = &S3TableBucketResource{}
	_ resource.ResourceWithImportState = &S3TableBucketResource{}
)

// S3TableBucketResource manages one table bucket through the RustFS 1.1.0 S3
// Tables control plane (PUT/GET/DELETE /buckets). It is unrelated to
// TableBucketResource, which toggles the Iceberg REST catalog on an ordinary S3
// bucket.
type S3TableBucketResource struct {
	client *AllClient
}

type S3TableBucketResourceModel struct {
	Name           types.String `tfsdk:"name"`
	ARN            types.String `tfsdk:"arn"`
	CreatedAt      types.String `tfsdk:"created_at"`
	OwnerAccountID types.String `tfsdk:"owner_account_id"`
}

func NewS3TableBucketResource() resource.Resource {
	return &S3TableBucketResource{}
}

func (r *S3TableBucketResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_s3_table_bucket"
}

func (r *S3TableBucketResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage an S3 Tables table bucket through the RustFS S3 Tables control plane",
		MarkdownDescription: "Manage one S3 Tables table bucket through the RustFS 1.1.0 S3 Tables " +
			"control plane (`PUT`/`GET`/`DELETE /buckets/{arn}`), signed with the `s3tables` service.\n\n" +
			"### Distinct from `rustfs_table_bucket`\n\n" +
			"This resource creates and deletes a **table bucket** in the S3 Tables control plane. " +
			"It is not an alias of `rustfs_table_bucket`: that resource toggles the built-in Iceberg " +
			"REST catalog switch on an existing ordinary S3 bucket through " +
			"`/iceberg/v1/buckets/{bucket}`. The two resources are independent; neither creates the " +
			"other's object, and this resource does not create or delete an S3 bucket.\n\n" +
			"### Requirements\n\n" +
			"Requires RustFS 1.1.0 or later; older servers fail with a version-aware diagnostic before " +
			"any request. The gateway signs with service `s3tables` and the region selected from " +
			"`RUSTFS_REGION` (the first comma-separated entry, trimmed; default `us-east-1`; never the " +
			"admin API's `us-east-01`). RustFS rejects a credential scope region that differs from the " +
			"server's `RUSTFS_REGION`, and the table bucket ARN region must match: the provider checks " +
			"the ARN region before sending a request and reports a clear region-mismatch diagnostic.\n\n" +
			"`name` is create-only (`RequiresReplace`). RustFS 1.1.0 accepts only `name` when creating a " +
			"table bucket (no encryption configuration) and returns only the ARN, so the provider follows " +
			"the create with a read; if that read fails, the apply fails and reports the ARN left on the server.\n\n" +
			"### Addressing and import\n\n" +
			"The control plane addresses table buckets by percent-encoded ARN " +
			"(`arn:aws:s3tables:<region>:<account>:bucket/<name>`), so state stores `arn` and `Read`/`Delete` " +
			"use it. The account segment may be empty or numeric; the provider accepts both because the " +
			"server owns the ARN shape. Import takes the table bucket **ARN only**; bare bucket names are " +
			"rejected with a diagnostic because the route does not accept them. `Destroy` deletes the table " +
			"bucket; a missing bucket (`NotFoundException`) is treated as already gone.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required: true,
				Description: "Table bucket name: 3 to 63 lowercase letters, digits or hyphens, starting and " +
					"ending with a letter or digit. `rustfs` and names starting with `rustfs-v-` are reserved. " +
					"Changing the name creates a new table bucket.",
				Validators: []validator.String{
					s3TableBucketNameValidator{},
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"arn": schema.StringAttribute{
				Computed: true,
				Description: "Table bucket ARN assigned by the server " +
					"(`arn:aws:s3tables:<region>:<account>:bucket/<name>`). The ARN addresses the bucket on every request.",
			},
			"created_at": schema.StringAttribute{
				Computed:    true,
				Description: "Creation time the server reports for the table bucket (RFC3339).",
			},
			"owner_account_id": schema.StringAttribute{
				Computed:    true,
				Description: "Account id the server reports as the table bucket owner.",
			},
		},
	}
}

func (r *S3TableBucketResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *S3TableBucketResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan S3TableBucketResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := plan.Name.ValueString()
	tables, err := newS3TablesClient(r.client)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating S3 table bucket",
			"Could not select the s3tables signing region: "+err.Error(),
		)
		return
	}
	arn, err := tables.CreateTableBucket(ctx, name)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating S3 table bucket",
			"Could not create S3 table bucket "+name+": "+err.Error(),
		)
		return
	}

	summary, err := tables.GetTableBucket(ctx, arn)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating S3 table bucket",
			"RustFS created S3 table bucket "+name+" with ARN "+arn+", but reading it back failed: "+
				err.Error()+". The table bucket may still exist on the server; delete it before retrying.",
		)
		return
	}

	applyS3TableBucket(&plan, summary)
	tflog.Trace(ctx, "created an S3 table bucket", map[string]any{"name": name, "arn": plan.ARN.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *S3TableBucketResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state S3TableBucketResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	arn := state.ARN.ValueString()
	if arn == "" {
		resp.Diagnostics.AddError(
			"Error reading S3 table bucket",
			"The S3 table bucket state carries no ARN, so the table bucket cannot be addressed. "+
				"Import the table bucket by ARN or recreate it.",
		)
		return
	}

	tables, err := newS3TablesClient(r.client)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading S3 table bucket",
			"Could not select the s3tables signing region: "+err.Error(),
		)
		return
	}
	summary, err := tables.GetTableBucket(ctx, arn)
	if err != nil {
		if rustfs.IsS3TableBucketNotFound(err) {
			tflog.Trace(ctx, "S3 table bucket no longer exists", map[string]any{"arn": arn})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading S3 table bucket",
			"Could not read S3 table bucket "+arn+": "+err.Error(),
		)
		return
	}

	applyS3TableBucket(&state, summary)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *S3TableBucketResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan S3TableBucketResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// name is RequiresReplace, so Terraform plans a replacement instead of
	// calling this method. Writing the plan back keeps state consistent if the
	// framework invokes it defensively.
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *S3TableBucketResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state S3TableBucketResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	arn := state.ARN.ValueString()
	if arn == "" {
		return
	}
	tables, err := newS3TablesClient(r.client)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error deleting S3 table bucket",
			"Could not select the s3tables signing region: "+err.Error(),
		)
		return
	}
	if err := tables.DeleteTableBucket(ctx, arn); err != nil {
		if rustfs.IsS3TableBucketNotFound(err) {
			tflog.Trace(ctx, "S3 table bucket already gone", map[string]any{"arn": arn})
			return
		}
		resp.Diagnostics.AddError(
			"Error deleting S3 table bucket",
			"Could not delete S3 table bucket "+arn+": "+err.Error(),
		)
		return
	}

	tflog.Trace(ctx, "deleted an S3 table bucket", map[string]any{"arn": arn})
}

func (r *S3TableBucketResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	tables, err := newS3TablesClient(r.client)
	if err != nil {
		resp.Diagnostics.AddError(
			"Invalid RUSTFS_REGION",
			"Could not select the s3tables signing region: "+err.Error(),
		)
		return
	}
	parsed, err := rustfs.ParseTableBucketARNForRegion(req.ID, tables.SigningRegion())
	if err != nil {
		resp.Diagnostics.AddError(
			"Invalid S3 table bucket import ID",
			"Import requires a table bucket ARN of the form "+
				"arn:aws:s3tables:<region>:<account>:bucket/<name>; bare bucket names are not accepted. Got "+
				fmt.Sprintf("%q", req.ID)+". ("+err.Error()+")",
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("arn"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), parsed.Name)...)
}

// s3TableBucketNameValidator delegates the name rules to the client package so
// planning rejects the same invalid and reserved names the server enforces:
// 3 to 63 lowercase letters, digits or hyphens, alphanumeric start/end, and
// neither "rustfs" nor a "rustfs-v-" name.
type s3TableBucketNameValidator struct{}

func (s3TableBucketNameValidator) Description(context.Context) string {
	return "must be a valid S3 table bucket name"
}

func (s3TableBucketNameValidator) MarkdownDescription(ctx context.Context) string {
	return s3TableBucketNameValidator{}.Description(ctx)
}

func (s3TableBucketNameValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := rustfs.ValidateTableBucketName(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid S3 table bucket name", err.Error())
	}
}

// applyS3TableBucket copies the server summary into the model. Empty optional
// fields become null instead of blank strings, and an omitted summary name
// leaves the configured/state name untouched.
func applyS3TableBucket(model *S3TableBucketResourceModel, summary rustfs.TableBucketSummary) {
	if summary.ARN != "" {
		model.ARN = types.StringValue(summary.ARN)
	}
	if summary.Name != "" {
		model.Name = types.StringValue(summary.Name)
	}
	model.CreatedAt = nullableRFC3339(summary.CreatedAt)
	model.OwnerAccountID = s3TableOptionalString(summary.OwnerAccountID)
}

func s3TableOptionalString(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

func init() {
	registerResource(NewS3TableBucketResource)
}
