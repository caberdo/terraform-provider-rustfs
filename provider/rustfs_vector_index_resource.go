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
	"github.com/hashicorp/terraform-plugin-framework/attr"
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
	VectorBucket   types.String `tfsdk:"vector_bucket"`
	Name           types.String `tfsdk:"name"`
	Id             types.String `tfsdk:"id"`
	Dimension      types.Int64  `tfsdk:"dimension"`
	DistanceMetric types.String `tfsdk:"distance_metric"`
	DataType       types.String `tfsdk:"data_type"`
	// The two Optional+Computed SingleNestedAttributes are held as
	// types.Object, not pointers to structs, because an omitted block plans
	// as an unknown object and the framework cannot decode an unknown value
	// into *struct. The view structs below are decoded only from known
	// objects.
	MetadataConfiguration   types.Object `tfsdk:"metadata_configuration"`
	EncryptionConfiguration types.Object `tfsdk:"encryption_configuration"`
	ARN                     types.String `tfsdk:"arn"`
	CreationTime            types.String `tfsdk:"creation_time"`
	IndexMode               types.String `tfsdk:"index_mode"`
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

var vectorTextSearchConfigAttrTypes = map[string]attr.Type{
	"metadata_key": types.StringType,
	"language":     types.StringType,
	"status":       types.StringType,
}

var vectorIndexMetadataAttrTypes = map[string]attr.Type{
	"non_filterable_metadata_keys": types.ListType{ElemType: types.StringType},
	"text_search_configurations": types.ListType{
		ElemType: types.ObjectType{AttrTypes: vectorTextSearchConfigAttrTypes},
	},
}

var vectorIndexEncryptionAttrTypes = map[string]attr.Type{
	"sse_type":    types.StringType,
	"kms_key_arn": types.StringType,
}

// vectorIndexMetadataFromObject decodes a known metadata_configuration object
// into its view struct. A null or unknown object is treated as absent, which
// is what an omitted Optional+Computed block looks like in a create plan.
func vectorIndexMetadataFromObject(ctx context.Context, object types.Object) (*vectorIndexMetadataModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	if object.IsNull() || object.IsUnknown() {
		return nil, diags
	}
	attrs := object.Attributes()
	keys, ok := attrs["non_filterable_metadata_keys"].(types.List)
	if !ok {
		diags.AddError(
			"Unexpected metadata_configuration type",
			fmt.Sprintf("non_filterable_metadata_keys is %T, want types.List", attrs["non_filterable_metadata_keys"]),
		)
		return nil, diags
	}
	fieldsAttr, ok := attrs["text_search_configurations"].(types.List)
	if !ok {
		diags.AddError(
			"Unexpected metadata_configuration type",
			fmt.Sprintf("text_search_configurations is %T, want types.List", attrs["text_search_configurations"]),
		)
		return nil, diags
	}
	metadata := &vectorIndexMetadataModel{NonFilterableMetadataKeys: keys}
	if !fieldsAttr.IsNull() && !fieldsAttr.IsUnknown() {
		var fields []vectorTextSearchConfigModel
		diags.Append(fieldsAttr.ElementsAs(ctx, &fields, false)...)
		if diags.HasError() {
			return nil, diags
		}
		metadata.TextSearchConfigurations = fields
	}
	return metadata, diags
}

// vectorIndexMetadataObject encodes a metadata view into its Terraform object.
// A nil view becomes a null object; unknown fields are resolved to null so no
// unknown value reaches state.
func vectorIndexMetadataObject(ctx context.Context, metadata *vectorIndexMetadataModel) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics
	if metadata == nil {
		return types.ObjectNull(vectorIndexMetadataAttrTypes), diags
	}
	keys := metadata.NonFilterableMetadataKeys
	if keys.IsUnknown() {
		keys = types.ListNull(types.StringType)
	}
	fieldsList := types.ListNull(types.ObjectType{AttrTypes: vectorTextSearchConfigAttrTypes})
	if len(metadata.TextSearchConfigurations) > 0 {
		var listDiags diag.Diagnostics
		fieldsList, listDiags = types.ListValueFrom(
			ctx,
			types.ObjectType{AttrTypes: vectorTextSearchConfigAttrTypes},
			metadata.TextSearchConfigurations,
		)
		diags.Append(listDiags...)
		if diags.HasError() {
			return types.ObjectNull(vectorIndexMetadataAttrTypes), diags
		}
	}
	object, objectDiags := types.ObjectValue(vectorIndexMetadataAttrTypes, map[string]attr.Value{
		"non_filterable_metadata_keys": keys,
		"text_search_configurations":   fieldsList,
	})
	diags.Append(objectDiags...)
	return object, diags
}

// vectorIndexEncryptionFromObject decodes a known encryption_configuration
// object into its view struct; null or unknown means the block was omitted.
func vectorIndexEncryptionFromObject(object types.Object) (*vectorIndexEncryptionModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	if object.IsNull() || object.IsUnknown() {
		return nil, diags
	}
	attrs := object.Attributes()
	sseType, ok := attrs["sse_type"].(types.String)
	if !ok {
		diags.AddError(
			"Unexpected encryption_configuration type",
			fmt.Sprintf("sse_type is %T, want types.String", attrs["sse_type"]),
		)
		return nil, diags
	}
	kmsKeyARN, ok := attrs["kms_key_arn"].(types.String)
	if !ok {
		diags.AddError(
			"Unexpected encryption_configuration type",
			fmt.Sprintf("kms_key_arn is %T, want types.String", attrs["kms_key_arn"]),
		)
		return nil, diags
	}
	return &vectorIndexEncryptionModel{SSEType: sseType, KMSKeyARN: kmsKeyARN}, diags
}

// vectorIndexEncryptionObject encodes an encryption view into its Terraform
// object. A nil view becomes a null object; unknown fields become null.
func vectorIndexEncryptionObject(encryption *vectorIndexEncryptionModel) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics
	if encryption == nil {
		return types.ObjectNull(vectorIndexEncryptionAttrTypes), diags
	}
	sseType := encryption.SSEType
	if sseType.IsUnknown() {
		sseType = types.StringNull()
	}
	kmsKeyARN := encryption.KMSKeyARN
	if kmsKeyARN.IsUnknown() {
		kmsKeyARN = types.StringNull()
	}
	object, objectDiags := types.ObjectValue(vectorIndexEncryptionAttrTypes, map[string]attr.Value{
		"sse_type":    sseType,
		"kms_key_arn": kmsKeyARN,
	})
	diags.Append(objectDiags...)
	return object, diags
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
			vectorRegionDocumentation + "\n\n" +
			"Indices require RustFS 1.1.0 or later; an older server fails with a version-aware " +
			"diagnostic before any request is sent.\n\n" +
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
				Computed: true,
				Description: "Metadata configuration fixed at index creation. RustFS returns this block " +
					"only when at least one metadata key or text-search field is configured; configured " +
					"fields are preserved in state if the server omits or normalizes them. This attribute " +
					"is Optional+Computed: omitting the block from configuration preserves the prior state " +
					"(or the server-reported block) instead of clearing it, so removal does not plan a " +
					"replacement. Changing a configured field forces a new index.",
				PlanModifiers: []planmodifier.Object{
					objectplanmodifier.UseStateForUnknown(),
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
									Optional: true,
									Computed: true,
									Description: "Optional analyzer language: en, fr, es, pt, it, de, nl, zh, ja or ko. " +
										"This attribute is Optional+Computed: omitting language preserves the prior " +
										"state or server-reported language rather than clearing it; changing a " +
										"configured language forces a new index.",
									Validators: []validator.String{
										stringvalidator.OneOf(vectorTextSearchLanguages...),
									},
									PlanModifiers: []planmodifier.String{
										stringplanmodifier.UseStateForUnknown(),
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
				Description: "Server-side encryption of the index. When omitted at creation the index " +
					"inherits the vector bucket encryption and the server reports the effective " +
					"configuration; unencrypted indexes omit it. Configured values are preserved in state " +
					"if the server omits the block or fields. This attribute is Optional+Computed: removing " +
					"the block from configuration preserves the prior state (or the server-reported " +
					"effective configuration) instead of clearing it; changing a configured value forces " +
					"a new index.",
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

	metadata, metadataDiags := vectorIndexMetadataFromObject(ctx, plan.MetadataConfiguration)
	if metadataDiags.HasError() {
		return rustfs.CreateVectorIndexInput{}, fmt.Errorf("read metadata_configuration: %v", metadataDiags)
	}
	if metadata != nil {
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

	encryption, encryptionDiags := vectorIndexEncryptionFromObject(plan.EncryptionConfiguration)
	if encryptionDiags.HasError() {
		return rustfs.CreateVectorIndexInput{}, fmt.Errorf("read encryption_configuration: %v", encryptionDiags)
	}
	if encryption != nil {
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

// sameVectorStringSet reports whether left and right contain the same
// elements regardless of order (including duplicates, as multisets).
func sameVectorStringSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	counts := make(map[string]int, len(left))
	for _, value := range left {
		counts[value]++
	}
	for _, value := range right {
		counts[value]--
		if counts[value] < 0 {
			return false
		}
	}
	return true
}

// mergeVectorTextSearchConfig keeps configured/prior values for fields the
// server omits (for example language on a server that does not echo it) while
// preferring server-reported values where present and resolving any unknown
// plan values so they never reach state.
func mergeVectorTextSearchConfig(prior vectorTextSearchConfigModel, incoming rustfs.VectorTextSearchConfiguration) vectorTextSearchConfigModel {
	item := vectorTextSearchConfigModel{
		MetadataKey: types.StringValue(incoming.MetadataKey),
		Language:    prior.Language,
		Status:      prior.Status,
	}
	if item.Language.IsUnknown() {
		item.Language = types.StringNull()
	}
	if incoming.Language != "" {
		item.Language = types.StringValue(incoming.Language)
	} else if !item.Language.IsNull() && item.Language.ValueString() == "" {
		item.Language = types.StringNull()
	}
	if item.Status.IsUnknown() {
		item.Status = types.StringNull()
	}
	if incoming.Status != "" {
		item.Status = types.StringValue(incoming.Status)
	}
	return item
}

// vectorIndexMetadataConfigured reports whether metadata carries a known plan
// value. An Optional+Computed block that was omitted in configuration can
// decode as a pointer whose fields are all unknown; preserving that would put
// unknown values into state when the server omits the block.
func vectorIndexMetadataConfigured(metadata *vectorIndexMetadataModel) bool {
	if metadata == nil {
		return false
	}
	if !metadata.NonFilterableMetadataKeys.IsUnknown() {
		return true
	}
	for _, field := range metadata.TextSearchConfigurations {
		if !field.MetadataKey.IsUnknown() {
			return true
		}
	}
	return false
}

// vectorIndexEncryptionConfigured reports whether the encryption block carries
// a known plan value, using the same unknown-plan guard as metadata.
func vectorIndexEncryptionConfigured(encryption *vectorIndexEncryptionModel) bool {
	if encryption == nil {
		return false
	}
	return !encryption.SSEType.IsUnknown() || !encryption.KMSKeyARN.IsUnknown()
}

func applyVectorIndexMetadata(ctx context.Context, model *vectorIndexModel, incoming *rustfs.VectorIndexMetadataConfiguration) diag.Diagnostics {
	var diags diag.Diagnostics
	existing, decodeDiags := vectorIndexMetadataFromObject(ctx, model.MetadataConfiguration)
	diags.Append(decodeDiags...)
	if diags.HasError() {
		return diags
	}

	var result *vectorIndexMetadataModel
	if incoming == nil {
		// A configured metadata block is immutable and the server may omit it
		// (for example when normalizing an empty configuration). Keep the
		// configured block rather than reporting a diff, but drop an unknown
		// plan placeholder and resolve any unknown field so no unknown value
		// reaches state.
		if existing != nil && vectorIndexMetadataConfigured(existing) {
			result = sanitizeVectorIndexMetadata(existing)
		}
	} else {
		metadata := &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.ListNull(types.StringType),
		}
		if existing != nil && !existing.NonFilterableMetadataKeys.IsNull() && !existing.NonFilterableMetadataKeys.IsUnknown() {
			metadata.NonFilterableMetadataKeys = existing.NonFilterableMetadataKeys
		}
		if len(incoming.NonFilterableMetadataKeys) > 0 {
			var existingKeys []string
			if existing != nil && !existing.NonFilterableMetadataKeys.IsNull() && !existing.NonFilterableMetadataKeys.IsUnknown() {
				diags.Append(existing.NonFilterableMetadataKeys.ElementsAs(ctx, &existingKeys, false)...)
				if diags.HasError() {
					return diags
				}
			}
			if existing == nil || !sameVectorStringSet(existingKeys, incoming.NonFilterableMetadataKeys) {
				list, listDiags := types.ListValueFrom(ctx, types.StringType, incoming.NonFilterableMetadataKeys)
				diags.Append(listDiags...)
				if listDiags.HasError() {
					return diags
				}
				metadata.NonFilterableMetadataKeys = list
			}
		}

		incomingByKey := make(map[string]rustfs.VectorTextSearchConfiguration, len(incoming.TextSearchConfigurations))
		for _, field := range incoming.TextSearchConfigurations {
			incomingByKey[field.MetadataKey] = field
		}
		seen := make(map[string]struct{}, len(incoming.TextSearchConfigurations))
		if existing != nil {
			for _, prior := range existing.TextSearchConfigurations {
				if prior.MetadataKey.IsNull() || prior.MetadataKey.IsUnknown() {
					continue
				}
				key := prior.MetadataKey.ValueString()
				if field, ok := incomingByKey[key]; ok {
					metadata.TextSearchConfigurations = append(metadata.TextSearchConfigurations, mergeVectorTextSearchConfig(prior, field))
					seen[key] = struct{}{}
					continue
				}
				// Preserve a configured field the server omitted.
				preserved := prior
				if preserved.Language.IsUnknown() {
					preserved.Language = types.StringNull()
				}
				if preserved.Status.IsUnknown() {
					preserved.Status = types.StringNull()
				}
				metadata.TextSearchConfigurations = append(metadata.TextSearchConfigurations, preserved)
			}
		}
		for _, field := range incoming.TextSearchConfigurations {
			if _, ok := seen[field.MetadataKey]; ok {
				continue
			}
			metadata.TextSearchConfigurations = append(
				metadata.TextSearchConfigurations,
				mergeVectorTextSearchConfig(vectorTextSearchConfigModel{}, field),
			)
		}
		result = metadata
	}

	object, encodeDiags := vectorIndexMetadataObject(ctx, result)
	diags.Append(encodeDiags...)
	if diags.HasError() {
		return diags
	}
	model.MetadataConfiguration = object
	return diags
}

// sanitizeVectorIndexMetadata resolves unknown Optional+Computed values to
// null while leaving known configured fields intact.
func sanitizeVectorIndexMetadata(metadata *vectorIndexMetadataModel) *vectorIndexMetadataModel {
	if metadata == nil {
		return nil
	}
	cleaned := &vectorIndexMetadataModel{
		NonFilterableMetadataKeys: metadata.NonFilterableMetadataKeys,
	}
	if cleaned.NonFilterableMetadataKeys.IsUnknown() || cleaned.NonFilterableMetadataKeys.IsNull() {
		cleaned.NonFilterableMetadataKeys = types.ListNull(types.StringType)
	}
	for _, field := range metadata.TextSearchConfigurations {
		if field.MetadataKey.IsNull() || field.MetadataKey.IsUnknown() {
			continue
		}
		if field.Language.IsUnknown() {
			field.Language = types.StringNull()
		}
		if field.Status.IsUnknown() {
			field.Status = types.StringNull()
		}
		cleaned.TextSearchConfigurations = append(cleaned.TextSearchConfigurations, field)
	}
	if len(cleaned.TextSearchConfigurations) == 0 {
		cleaned.TextSearchConfigurations = nil
	}
	return cleaned
}

func applyVectorIndexEncryption(model *vectorIndexModel, incoming *rustfs.VectorIndexEncryptionConfiguration) diag.Diagnostics {
	var diags diag.Diagnostics
	existing, decodeDiags := vectorIndexEncryptionFromObject(model.EncryptionConfiguration)
	diags.Append(decodeDiags...)
	if diags.HasError() {
		return diags
	}

	var result *vectorIndexEncryptionModel
	if incoming == nil {
		// Preserve configured encryption when the server omits the block, but
		// drop an all-unknown Optional+Computed plan placeholder and resolve
		// any unknown field so no unknown value reaches state.
		if existing != nil && vectorIndexEncryptionConfigured(existing) {
			result = &vectorIndexEncryptionModel{
				SSEType:   existing.SSEType,
				KMSKeyARN: existing.KMSKeyARN,
			}
			if result.SSEType.IsUnknown() {
				result.SSEType = types.StringNull()
			}
			if result.KMSKeyARN.IsUnknown() {
				result.KMSKeyARN = types.StringNull()
			}
		}
	} else {
		encryption := &vectorIndexEncryptionModel{
			SSEType:   types.StringNull(),
			KMSKeyARN: types.StringNull(),
		}
		if existing != nil {
			encryption.SSEType = existing.SSEType
			encryption.KMSKeyARN = existing.KMSKeyARN
		}
		if encryption.SSEType.IsUnknown() {
			encryption.SSEType = types.StringNull()
		}
		if encryption.KMSKeyARN.IsUnknown() {
			encryption.KMSKeyARN = types.StringNull()
		}
		if incoming.SSEType != "" {
			encryption.SSEType = types.StringValue(incoming.SSEType)
		}
		if incoming.KMSKeyARN != "" {
			encryption.KMSKeyARN = types.StringValue(incoming.KMSKeyARN)
		}
		result = encryption
	}

	object, encodeDiags := vectorIndexEncryptionObject(result)
	diags.Append(encodeDiags...)
	if diags.HasError() {
		return diags
	}
	model.EncryptionConfiguration = object
	return diags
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

	// data_type is Optional+Computed defaulting to float32. Prefer the server
	// value, preserve a configured/known value when the server omits it, and
	// resolve an unknown create plan to the default.
	switch {
	case index.DataType != "":
		model.DataType = types.StringValue(index.DataType)
	case model.DataType.IsNull() || model.DataType.IsUnknown():
		model.DataType = types.StringValue("float32")
	}
	// index_mode is server-reported; preserve a known state value if the
	// server omits it, and resolve an unknown create plan to null.
	if index.IndexMode != "" {
		model.IndexMode = types.StringValue(index.IndexMode)
	} else if model.IndexMode.IsNull() || model.IndexMode.IsUnknown() {
		model.IndexMode = types.StringNull()
	}

	diags.Append(applyVectorIndexMetadata(ctx, model, index.MetadataConfiguration)...)
	if diags.HasError() {
		return diags
	}
	diags.Append(applyVectorIndexEncryption(model, index.EncryptionConfiguration)...)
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
