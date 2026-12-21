// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                = &vectorIndexResource{}
	_ resource.ResourceWithImportState = &vectorIndexResource{}
)

// NewVectorIndexResource manages a RustFS S3 Vectors index.
func NewVectorIndexResource() resource.Resource {
	return &vectorIndexResource{}
}

type vectorIndexResource struct {
	client *AllClient
}

type vectorIndexModel struct {
	VectorBucket            types.String                `tfsdk:"vector_bucket"`
	Name                    types.String                `tfsdk:"name"`
	Id                      types.String                `tfsdk:"id"`
	Dimension               types.Int64                 `tfsdk:"dimension"`
	DistanceMetric          types.String                `tfsdk:"distance_metric"`
	DataType                types.String                `tfsdk:"data_type"`
	MetadataConfiguration   *vectorIndexMetadataModel   `tfsdk:"metadata_configuration"`
	EncryptionConfiguration *vectorIndexEncryptionModel `tfsdk:"encryption_configuration"`
	ARN                     types.String                `tfsdk:"arn"`
	CreationTime            types.String                `tfsdk:"creation_time"`
	IndexMode               types.String                `tfsdk:"index_mode"`
}

type vectorIndexMetadataModel struct {
	NonFilterableMetadataKeys types.List                    `tfsdk:"non_filterable_metadata_keys"`
	TextSearchConfigurations  []vectorTextSearchConfigModel `tfsdk:"text_search_configurations"`
}

type vectorTextSearchConfigModel struct {
	MetadataKey types.String `tfsdk:"metadata_key"`
	Language    types.String `tfsdk:"language"`
	Status      types.String `tfsdk:"status"`
}

type vectorIndexEncryptionModel struct {
	SSEType   types.String `tfsdk:"sse_type"`
	KMSKeyARN types.String `tfsdk:"kms_key_arn"`
}

// vectorTextSearchLanguages are the analyzer languages RustFS 1.1.0 validates
// on textSearchConfigurations.
var vectorTextSearchLanguages = []string{"en", "fr", "es", "pt", "it", "de", "nl", "zh", "ja", "ko"}

func (r *vectorIndexResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vector_index"
}

func (r *vectorIndexResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage a RustFS S3 Vectors index",
		MarkdownDescription: "Manage an S3 Vectors index in a RustFS 1.1.0 or later vector bucket.\n\n" +
			"Index calls are signed with the `s3vectors` service and the deployment region (default " +
			"`us-east-1`, overridable with `RUSTFS_REGION`). Indices require RustFS 1.1.0 or later; an " +
			"older server fails with a version-aware diagnostic before any request is sent.\n\n" +
			"Every configurable attribute carries `RequiresReplace`: RustFS's `CreateIndex` takes the " +
			"whole configuration and this provider does not manage the deferred update operations " +
			"(`UpdateIndexMode`, `UpdateMetadataConfiguration`), so changing any of them creates a new " +
			"index. Supported distance metrics are `cosine` and `euclidean`; the only vector data type " +
			"is `float32` and dimensions must be between 1 and 4096.\n\n" +
			"RustFS 1.1.0 reports `index_mode` (normally `ENHANCED`) and has no index status field. " +
			"`CreateIndex` only accepts `ENHANCED` indexes.\n\n" +
			"Import uses `<vector_bucket>/<index_name>`.",
		Attributes: map[string]schema.Attribute{
			"vector_bucket": schema.StringAttribute{
				Required: true,
				Description: "Name of the vector bucket that holds the index. Changing it forces a " +
					"new index.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"name": schema.StringAttribute{
				Required: true,
				Description: "Name of the index: 3 to 63 lowercase letters, digits, hyphens or periods, " +
					"starting and ending with a letter or digit. Changing it forces a new index.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Identifier of the index in the form `<vector_bucket>/<index_name>`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"dimension": schema.Int64Attribute{
				Required:    true,
				Description: "Number of dimensions in each vector, between 1 and 4096. Changing it forces a new index.",
				Validators: []validator.Int64{
					int64validator.Between(1, 4096),
				},
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.RequiresReplace(),
				},
			},
			"distance_metric": schema.StringAttribute{
				Required:    true,
				Description: "Distance metric used for similarity queries: `cosine` or `euclidean`. Changing it forces a new index.",
				Validators: []validator.String{
					stringvalidator.OneOf("cosine", "euclidean"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"data_type": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Vector data type. RustFS 1.1.0 models only `float32`, which is the default " +
					"and is reported back by the server. Changing it forces a new index.",
				Validators: []validator.String{
					stringvalidator.OneOf("float32"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplace(),
				},
			},
			"metadata_configuration": schema.SingleNestedAttribute{
				Optional: true,
				Description: "Metadata configuration fixed at index creation. RustFS returns this block " +
					"only when at least one metadata key or text-search field is configured. Changing it " +
					"forces a new index.",
				PlanModifiers: []planmodifier.Object{
					objectplanmodifier.RequiresReplace(),
				},
				Attributes: map[string]schema.Attribute{
					"non_filterable_metadata_keys": schema.ListAttribute{
						Optional:    true,
						ElementType: types.StringType,
						Description: "Metadata keys that are stored but not filterable (up to 10 unique keys, " +
							"each 1 to 63 characters).",
						Validators: []validator.List{
							listvalidator.SizeAtMost(10),
						},
					},
					"text_search_configurations": schema.ListNestedAttribute{
						Optional:    true,
						Description: "Searchable metadata keys for full-text search (up to 10 fields, unique metadata keys).",
						Validators: []validator.List{
							listvalidator.SizeAtMost(10),
						},
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"metadata_key": schema.StringAttribute{
									Required:    true,
									Description: "Metadata key made searchable (1 to 63 characters).",
								},
								"language": schema.StringAttribute{
									Optional:    true,
									Description: "Optional analyzer language: en, fr, es, pt, it, de, nl, zh, ja or ko.",
									Validators: []validator.String{
										stringvalidator.OneOf(vectorTextSearchLanguages...),
									},
								},
								"status": schema.StringAttribute{
									Computed: true,
									Description: "Analyzer status assigned by the server, for example `ACTIVE` or " +
										"`BUILDING`. The server rejects a client-supplied status.",
									PlanModifiers: []planmodifier.String{
										stringplanmodifier.UseStateForUnknown(),
									},
								},
							},
						},
					},
				},
			},
			"encryption_configuration": schema.SingleNestedAttribute{
				Optional: true,
				Computed: true,
				Description: "Server-side encryption of the index. When omitted the index inherits the " +
					"vector bucket encryption and the server reports the effective configuration; " +
					"unencrypted indexes omit it. Changing it forces a new index.",
				PlanModifiers: []planmodifier.Object{
					objectplanmodifier.UseStateForUnknown(),
					objectplanmodifier.RequiresReplace(),
				},
				Attributes: map[string]schema.Attribute{
					"sse_type": schema.StringAttribute{
						Optional:    true,
						Computed:    true,
						Description: "Server-side encryption type: `AES256` or `aws:kms`. Defaults to `AES256` when the block is configured without sse_type.",
						Validators: []validator.String{
							stringvalidator.OneOf("AES256", "aws:kms"),
						},
						PlanModifiers: []planmodifier.String{
							stringplanmodifier.UseStateForUnknown(),
						},
					},
					"kms_key_arn": schema.StringAttribute{
						Optional:    true,
						Description: "KMS key ARN required when sse_type is `aws:kms`; aws:kms requires a key and AES256 must not specify one.",
					},
				},
			},
			"arn": schema.StringAttribute{
				Computed:    true,
				Description: "ARN of the index as returned by RustFS, in the form `arn:aws:s3vectors:<region>::bucket/<vector_bucket>/index/<name>`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"creation_time": schema.StringAttribute{
				Computed:    true,
				Description: "Creation time the server reports for the index, in UTC RFC3339 format.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"index_mode": schema.StringAttribute{
				Computed: true,
				Description: "Index mode reported by RustFS: `ENHANCED` or `CLASSIC`. RustFS 1.1.0 " +
					"creates `ENHANCED` indexes only; changing mode is a deferred update operation not " +
					"managed by this resource.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *vectorIndexResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// buildCreateVectorIndexInput translates the Terraform model into the API
// request, applying the float32 default and omitting unset optional blocks.
func buildCreateVectorIndexInput(ctx context.Context, plan vectorIndexModel) (rustfs.CreateVectorIndexInput, error) {
	dataType := "float32"
	if !plan.DataType.IsNull() && !plan.DataType.IsUnknown() {
		dataType = plan.DataType.ValueString()
	}
	input := rustfs.CreateVectorIndexInput{
		VectorBucketName: plan.VectorBucket.ValueString(),
		Name:             plan.Name.ValueString(),
		DataType:         dataType,
		Dimension:        plan.Dimension.ValueInt64(),
		DistanceMetric:   plan.DistanceMetric.ValueString(),
	}

	if metadata := plan.MetadataConfiguration; metadata != nil {
		config := &rustfs.VectorIndexMetadataConfiguration{}
		if !metadata.NonFilterableMetadataKeys.IsNull() && !metadata.NonFilterableMetadataKeys.IsUnknown() {
			var keys []string
			if diags := metadata.NonFilterableMetadataKeys.ElementsAs(ctx, &keys, false); diags.HasError() {
				return rustfs.CreateVectorIndexInput{}, fmt.Errorf("read non_filterable_metadata_keys: %v", diags)
			}
			if len(keys) > 0 {
				config.NonFilterableMetadataKeys = keys
			}
		}
		for _, field := range metadata.TextSearchConfigurations {
			if field.MetadataKey.IsNull() || field.MetadataKey.IsUnknown() {
				return rustfs.CreateVectorIndexInput{}, fmt.Errorf("text_search_configurations requires a known metadata_key")
			}
			item := rustfs.VectorTextSearchConfiguration{MetadataKey: field.MetadataKey.ValueString()}
			if !field.Language.IsNull() && !field.Language.IsUnknown() {
				item.Language = field.Language.ValueString()
			}
			config.TextSearchConfigurations = append(config.TextSearchConfigurations, item)
		}
		input.MetadataConfiguration = config
	}

	if encryption := plan.EncryptionConfiguration; encryption != nil {
		config := &rustfs.VectorIndexEncryptionConfiguration{}
		if !encryption.SSEType.IsNull() && !encryption.SSEType.IsUnknown() {
			config.SSEType = encryption.SSEType.ValueString()
		}
		if !encryption.KMSKeyARN.IsNull() && !encryption.KMSKeyARN.IsUnknown() {
			config.KMSKeyARN = encryption.KMSKeyARN.ValueString()
		}
		input.EncryptionConfiguration = config
	}
	return input, nil
}

func applyVectorIndex(ctx context.Context, model *vectorIndexModel, index rustfs.VectorIndex) diag.Diagnostics {
	var diags diag.Diagnostics

	model.VectorBucket = types.StringValue(index.VectorBucketName)
	model.Name = types.StringValue(index.Name)
	model.Id = types.StringValue(index.VectorBucketName + "/" + index.Name)
	model.ARN = types.StringValue(index.ARN)
	model.CreationTime = types.StringValue(index.CreatedAt())
	model.Dimension = types.Int64Value(index.Dimension)
	model.DistanceMetric = types.StringValue(index.DistanceMetric)
	if index.DataType != "" {
		model.DataType = types.StringValue(index.DataType)
	} else {
		model.DataType = types.StringNull()
	}
	if index.IndexMode != "" {
		model.IndexMode = types.StringValue(index.IndexMode)
	} else {
		model.IndexMode = types.StringNull()
	}

	if index.MetadataConfiguration == nil {
		model.MetadataConfiguration = nil
	} else {
		metadata := &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.ListNull(types.StringType),
		}
		if len(index.MetadataConfiguration.NonFilterableMetadataKeys) > 0 {
			list, listDiags := types.ListValueFrom(ctx, types.StringType, index.MetadataConfiguration.NonFilterableMetadataKeys)
			diags.Append(listDiags...)
			metadata.NonFilterableMetadataKeys = list
		}
		for _, field := range index.MetadataConfiguration.TextSearchConfigurations {
			item := vectorTextSearchConfigModel{
				MetadataKey: types.StringValue(field.MetadataKey),
				Language:    types.StringNull(),
				Status:      types.StringNull(),
			}
			if field.Language != "" {
				item.Language = types.StringValue(field.Language)
			}
			if field.Status != "" {
				item.Status = types.StringValue(field.Status)
			}
			metadata.TextSearchConfigurations = append(metadata.TextSearchConfigurations, item)
		}
		model.MetadataConfiguration = metadata
	}

	if index.EncryptionConfiguration == nil {
		model.EncryptionConfiguration = nil
	} else {
		encryption := &vectorIndexEncryptionModel{
			SSEType:   types.StringNull(),
			KMSKeyARN: types.StringNull(),
		}
		if index.EncryptionConfiguration.SSEType != "" {
			encryption.SSEType = types.StringValue(index.EncryptionConfiguration.SSEType)
		}
		if index.EncryptionConfiguration.KMSKeyARN != "" {
			encryption.KMSKeyARN = types.StringValue(index.EncryptionConfiguration.KMSKeyARN)
		}
		model.EncryptionConfiguration = encryption
	}

	return diags
}

func (r *vectorIndexResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan vectorIndexModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	input, err := buildCreateVectorIndexInput(ctx, plan)
	if err != nil {
		resp.Diagnostics.AddError(
			"Invalid vector index configuration",
			"Could not build the CreateIndex request for vector bucket "+plan.VectorBucket.ValueString()+
				" index "+plan.Name.ValueString()+": "+err.Error(),
		)
		return
	}

	service := vectorServiceClient(r.client)
	created, err := service.CreateVectorIndex(ctx, input)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating vector index",
			vectorErrorDetail("Could not create vector index "+input.Name+" in vector bucket "+
				input.VectorBucketName+": ", err),
		)
		return
	}

	// CreateIndex returns only indexArn; read the index back to populate the
	// server-reported fields (creation time, index_mode, effective encryption).
	index, err := service.GetVectorIndex(ctx, input.VectorBucketName, input.Name)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating vector index",
			vectorErrorDetail("Vector index "+input.Name+" in vector bucket "+input.VectorBucketName+
				" was created with ARN "+created.ARN+", but reading it back failed: ", err),
		)
		return
	}

	resp.Diagnostics.Append(applyVectorIndex(ctx, &plan, index)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tflog.Trace(ctx, "created a vector index resource", map[string]any{
		"vector_bucket": input.VectorBucketName, "index": input.Name,
	})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vectorIndexResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vectorIndexModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := state.VectorBucket.ValueString()
	name := state.Name.ValueString()
	index, err := vectorServiceClient(r.client).GetVectorIndex(ctx, bucket, name)
	if err != nil {
		if rustfs.IsVectorNotFound(err) {
			tflog.Trace(ctx, "vector index no longer exists", map[string]any{
				"vector_bucket": bucket, "index": name,
			})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading vector index",
			vectorErrorDetail("Could not read vector index "+name+" in vector bucket "+bucket+": ", err),
		)
		return
	}

	resp.Diagnostics.Append(applyVectorIndex(ctx, &state, index)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *vectorIndexResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan vectorIndexModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Every configurable attribute carries RequiresReplace, so Terraform plans
	// a replacement instead. Writing the plan back keeps state consistent if
	// the framework invokes Update anyway.
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vectorIndexResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vectorIndexModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := state.VectorBucket.ValueString()
	name := state.Name.ValueString()
	if err := vectorServiceClient(r.client).DeleteVectorIndex(ctx, bucket, name); err != nil {
		if rustfs.IsVectorNotFound(err) {
			return
		}
		resp.Diagnostics.AddError(
			"Error deleting vector index",
			vectorErrorDetail("Could not delete vector index "+name+" in vector bucket "+bucket+": ", err),
		)
		return
	}
	tflog.Trace(ctx, "deleted a vector index resource", map[string]any{
		"vector_bucket": bucket, "index": name,
	})
}

func (r *vectorIndexResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	bucket, name, found := strings.Cut(req.ID, "/")
	if !found || bucket == "" || name == "" || strings.Contains(name, "/") {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			"Import ID must be <vector_bucket>/<index_name>; got "+req.ID,
		)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("vector_bucket"), bucket)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), name)...)
}

func init() {
	registerResource(NewVectorIndexResource)
}
