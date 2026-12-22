// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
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
	NonFilterableMetadataKeys types.Set `tfsdk:"non_filterable_metadata_keys"`
	TextSearchConfigurations  types.Set `tfsdk:"text_search_configurations"`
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

var vectorTextSearchConfigObjectType = types.ObjectType{AttrTypes: vectorTextSearchConfigAttrTypes}

var vectorTextSearchConfigSetType = types.SetType{ElemType: vectorTextSearchConfigObjectType}

var vectorIndexMetadataAttrTypes = map[string]attr.Type{
	"non_filterable_metadata_keys": types.SetType{ElemType: types.StringType},
	"text_search_configurations":   vectorTextSearchConfigSetType,
}

var vectorIndexEncryptionAttrTypes = map[string]attr.Type{
	"sse_type":    types.StringType,
	"kms_key_arn": types.StringType,
}

// vectorTextSearchConfigsFromSet decodes a known text_search_configurations
// set into its view structs. Null or unknown sets decode to nil.
func vectorTextSearchConfigsFromSet(ctx context.Context, set types.Set) ([]vectorTextSearchConfigModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	if set.IsNull() || set.IsUnknown() {
		return nil, diags
	}
	var fields []vectorTextSearchConfigModel
	diags.Append(set.ElementsAs(ctx, &fields, false)...)
	if diags.HasError() {
		return nil, diags
	}
	return fields, diags
}

// vectorTextSearchConfigSetFromSlice encodes view structs as a set. A nil slice
// becomes null (attribute omitted); a non-nil empty slice becomes a known
// empty set so an explicit [] round-trips through state.
func vectorTextSearchConfigSetFromSlice(ctx context.Context, fields []vectorTextSearchConfigModel) (types.Set, diag.Diagnostics) {
	if fields == nil {
		return types.SetNull(vectorTextSearchConfigObjectType), nil
	}
	if len(fields) == 0 {
		return types.SetValue(vectorTextSearchConfigObjectType, []attr.Value{})
	}
	return types.SetValueFrom(ctx, vectorTextSearchConfigObjectType, fields)
}

// sanitizeVectorTextSearchConfig resolves unknown nested values so they never
// reach state: a null or unknown required metadata_key drops the element, and
// unknown Optional+Computed language/status values become null.
func sanitizeVectorTextSearchConfig(field vectorTextSearchConfigModel) (vectorTextSearchConfigModel, bool) {
	if field.MetadataKey.IsNull() || field.MetadataKey.IsUnknown() {
		return field, false
	}
	if field.Language.IsUnknown() {
		field.Language = types.StringNull()
	}
	if field.Status.IsUnknown() {
		field.Status = types.StringNull()
	}
	return field, true
}

func sanitizeVectorTextSearchConfigs(fields []vectorTextSearchConfigModel) []vectorTextSearchConfigModel {
	cleaned := make([]vectorTextSearchConfigModel, 0, len(fields))
	for _, field := range fields {
		if sanitized, ok := sanitizeVectorTextSearchConfig(field); ok {
			cleaned = append(cleaned, sanitized)
		}
	}
	return cleaned
}

func uniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	unique := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		unique = append(unique, value)
	}
	return unique
}

// sanitizeVectorIndexStringSet resolves an unknown or null string set to null
// and drops unknown/null elements from a known set while preserving a known
// empty set.
func sanitizeVectorIndexStringSet(set types.Set) (types.Set, diag.Diagnostics) {
	var diags diag.Diagnostics
	if set.IsUnknown() || set.IsNull() {
		return types.SetNull(types.StringType), diags
	}
	elements := set.Elements()
	cleaned := make([]attr.Value, 0, len(elements))
	changed := false
	for _, element := range elements {
		value, ok := element.(types.String)
		if !ok || value.IsUnknown() || value.IsNull() {
			changed = true
			continue
		}
		cleaned = append(cleaned, element)
	}
	if !changed {
		return set, diags
	}
	cleanedSet, setDiags := types.SetValue(types.StringType, cleaned)
	diags.Append(setDiags...)
	return cleanedSet, diags
}

// vectorIndexMetadataFromObject decodes a known metadata_configuration object
// into its view struct. A null or unknown object is treated as absent, which
// is what an omitted Optional+Computed block looks like in a create plan.
func vectorIndexMetadataFromObject(_ context.Context, object types.Object) (*vectorIndexMetadataModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	if object.IsNull() || object.IsUnknown() {
		return nil, diags
	}
	attrs := object.Attributes()
	keys, ok := attrs["non_filterable_metadata_keys"].(types.Set)
	if !ok {
		diags.AddError(
			"Unexpected metadata_configuration type",
			fmt.Sprintf("non_filterable_metadata_keys is %T, want types.Set", attrs["non_filterable_metadata_keys"]),
		)
		return nil, diags
	}
	fields, ok := attrs["text_search_configurations"].(types.Set)
	if !ok {
		diags.AddError(
			"Unexpected metadata_configuration type",
			fmt.Sprintf("text_search_configurations is %T, want types.Set", attrs["text_search_configurations"]),
		)
		return nil, diags
	}
	return &vectorIndexMetadataModel{
		NonFilterableMetadataKeys: keys,
		TextSearchConfigurations:  fields,
	}, diags
}

// vectorIndexMetadataObject encodes a metadata view into its Terraform object.
// A nil view becomes a null object. Unknown collection values become null;
// unknown nested fields are sanitized so no unknown value reaches state, while
// a known empty set is preserved as a known empty set.
func vectorIndexMetadataObject(ctx context.Context, metadata *vectorIndexMetadataModel) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics
	if metadata == nil {
		return types.ObjectNull(vectorIndexMetadataAttrTypes), diags
	}
	keys, keyDiags := sanitizeVectorIndexStringSet(metadata.NonFilterableMetadataKeys)
	diags.Append(keyDiags...)
	if diags.HasError() {
		return types.ObjectNull(vectorIndexMetadataAttrTypes), diags
	}
	fields := metadata.TextSearchConfigurations
	if fields.IsUnknown() {
		fields = types.SetNull(vectorTextSearchConfigObjectType)
	} else if fields.IsNull() {
		fields = types.SetNull(vectorTextSearchConfigObjectType)
	} else if len(fields.Elements()) > 0 {
		raw, decodeDiags := vectorTextSearchConfigsFromSet(ctx, fields)
		diags.Append(decodeDiags...)
		if diags.HasError() {
			return types.ObjectNull(vectorIndexMetadataAttrTypes), diags
		}
		encoded, encodeDiags := vectorTextSearchConfigSetFromSlice(ctx, sanitizeVectorTextSearchConfigs(raw))
		diags.Append(encodeDiags...)
		if diags.HasError() {
			return types.ObjectNull(vectorIndexMetadataAttrTypes), diags
		}
		fields = encoded
	}
	object, objectDiags := types.ObjectValue(vectorIndexMetadataAttrTypes, map[string]attr.Value{
		"non_filterable_metadata_keys": keys,
		"text_search_configurations":   fields,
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

// uniqueVectorTextSearchKeysValidator enforces that no two entries of the
// text_search_configurations set share a metadata_key. Set membership alone
// only deduplicates whole entries, so entries differing by language or status
// can still repeat the same key.
type uniqueVectorTextSearchKeysValidator struct{}

var _ validator.Set = uniqueVectorTextSearchKeysValidator{}

func (uniqueVectorTextSearchKeysValidator) Description(_ context.Context) string {
	return "all metadata_key values must be unique"
}

func (v uniqueVectorTextSearchKeysValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (uniqueVectorTextSearchKeysValidator) ValidateSet(_ context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	seen := make(map[string]struct{}, len(req.ConfigValue.Elements()))
	for _, element := range req.ConfigValue.Elements() {
		if element.IsNull() || element.IsUnknown() {
			continue
		}
		object, ok := element.(types.Object)
		if !ok {
			continue
		}
		key, ok := object.Attributes()["metadata_key"].(types.String)
		if !ok || key.IsNull() || key.IsUnknown() {
			continue
		}
		value := key.ValueString()
		if _, duplicate := seen[value]; duplicate {
			resp.Diagnostics.AddAttributeError(
				req.Path,
				"Duplicate text search metadata_key",
				fmt.Sprintf("metadata_key %q must be unique across text_search_configurations", value),
			)
			return
		}
		seen[value] = struct{}{}
	}
}

// vectorIndexMetadataPlanModifier handles the Optional+Computed fields of
// metadata_configuration without nested attribute plan modifiers inside the
// text_search_configurations set. The framework pairs nested set elements to
// state by index, which can mis-pair when elements carry unknown values; this
// modifier resolves unknown language/status fields by matching each planned
// entry's metadata_key against the prior state instead, then decides
// RequiresReplace from the resolved object.
type vectorIndexMetadataPlanModifier struct{}

var _ planmodifier.Object = vectorIndexMetadataPlanModifier{}

func (vectorIndexMetadataPlanModifier) Description(_ context.Context) string {
	return "Copies prior metadata values by metadata_key, then requires replacement when the resolved metadata configuration changes."
}

func (m vectorIndexMetadataPlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (vectorIndexMetadataPlanModifier) PlanModifyObject(ctx context.Context, req planmodifier.ObjectRequest, resp *planmodifier.ObjectResponse) {
	// Nothing to preserve on create (no prior state) or destroy (null plan).
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	plan := req.PlanValue
	state := req.StateValue
	if plan.IsUnknown() {
		// The block was omitted: preserve the prior state or server-reported
		// block, mirroring UseStateForUnknown on the object itself.
		resp.PlanValue = state
		return
	}
	if plan.IsNull() {
		if !plan.Equal(state) {
			resp.RequiresReplace = true
		}
		return
	}
	if state.IsNull() || state.IsUnknown() {
		if !plan.Equal(state) {
			resp.RequiresReplace = true
		}
		return
	}

	resolved, diags := resolveVectorIndexMetadataPlan(ctx, plan, state)
	resp.Diagnostics.Append(diags...)
	if diags.HasError() {
		return
	}
	resp.PlanValue = resolved
	if !resolved.Equal(state) {
		resp.RequiresReplace = true
	}
}

func textSearchConfigStateByKey(ctx context.Context, object types.Object) (map[string]types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics
	byKey := map[string]types.Object{}
	attrs, setDiags := vectorIndexMetadataFromObject(ctx, object)
	diags.Append(setDiags...)
	if diags.HasError() || attrs == nil {
		return byKey, diags
	}
	if attrs.TextSearchConfigurations.IsNull() || attrs.TextSearchConfigurations.IsUnknown() {
		return byKey, diags
	}
	for _, element := range attrs.TextSearchConfigurations.Elements() {
		entry, ok := element.(types.Object)
		if !ok || entry.IsNull() || entry.IsUnknown() {
			continue
		}
		key, ok := entry.Attributes()["metadata_key"].(types.String)
		if !ok || key.IsNull() || key.IsUnknown() {
			continue
		}
		byKey[key.ValueString()] = entry
	}
	return byKey, diags
}

// resolveVectorIndexMetadataPlan copies known prior language/status values into
// planned text_search_configuration entries with unknown values, matching on
// metadata_key rather than set element index.
func resolveVectorIndexMetadataPlan(ctx context.Context, plan, state types.Object) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics
	planAttrs := plan.Attributes()
	stateEntries, stateDiags := textSearchConfigStateByKey(ctx, state)
	diags.Append(stateDiags...)
	if diags.HasError() {
		return plan, diags
	}

	planText, ok := planAttrs["text_search_configurations"].(types.Set)
	if !ok || planText.IsNull() || planText.IsUnknown() {
		return plan, diags
	}
	elements := make([]attr.Value, 0, len(planText.Elements()))
	for _, element := range planText.Elements() {
		entry, ok := element.(types.Object)
		if !ok || entry.IsNull() || entry.IsUnknown() {
			elements = append(elements, element)
			continue
		}
		attrs := entry.Attributes()
		key, ok := attrs["metadata_key"].(types.String)
		if !ok || key.IsNull() || key.IsUnknown() {
			elements = append(elements, element)
			continue
		}
		prior, found := stateEntries[key.ValueString()]
		if !found {
			elements = append(elements, element)
			continue
		}
		priorAttrs := prior.Attributes()
		if language, ok := attrs["language"].(types.String); ok && language.IsUnknown() {
			if priorLanguage, ok := priorAttrs["language"].(types.String); ok && !priorLanguage.IsUnknown() {
				attrs["language"] = priorLanguage
			}
		}
		if status, ok := attrs["status"].(types.String); ok && status.IsUnknown() {
			if priorStatus, ok := priorAttrs["status"].(types.String); ok && !priorStatus.IsUnknown() {
				attrs["status"] = priorStatus
			}
		}
		resolved, entryDiags := types.ObjectValue(vectorTextSearchConfigAttrTypes, attrs)
		diags.Append(entryDiags...)
		if diags.HasError() {
			return plan, diags
		}
		elements = append(elements, resolved)
	}
	resolvedSet, setDiags := types.SetValue(vectorTextSearchConfigObjectType, elements)
	diags.Append(setDiags...)
	if diags.HasError() {
		return plan, diags
	}
	object, objectDiags := types.ObjectValue(vectorIndexMetadataAttrTypes, map[string]attr.Value{
		"non_filterable_metadata_keys": planAttrs["non_filterable_metadata_keys"],
		"text_search_configurations":   resolvedSet,
	})
	diags.Append(objectDiags...)
	return object, diags
}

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
				Validators: []validator.String{
					stringvalidator.RegexMatches(vectorBucketNamePattern,
						"must be 3 to 63 lowercase letters, digits or hyphens, starting and ending with a letter or digit"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"name": schema.StringAttribute{
				Required: true,
				Description: "Name of the index: 3 to 63 lowercase letters, digits, hyphens or periods, " +
					"starting and ending with a letter or digit. Changing it forces a new index.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(vectorIndexNamePattern,
						"must be 3 to 63 lowercase letters, digits, hyphens or periods, starting and ending with a letter or digit"),
				},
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
					"fields are preserved in state if the server omits or normalizes them. Both nested " +
					"collections use set semantics, so reordering does not force a replacement. This attribute " +
					"is Optional+Computed: omitting the block from configuration preserves the prior state " +
					"(or the server-reported block) instead of clearing it, so removal does not plan a " +
					"replacement. Changing a configured field forces a new index.",
				PlanModifiers: []planmodifier.Object{
					vectorIndexMetadataPlanModifier{},
				},
				Attributes: map[string]schema.Attribute{
					"non_filterable_metadata_keys": schema.SetAttribute{
						Optional:    true,
						ElementType: types.StringType,
						Description: "Metadata keys that are stored but not filterable (up to 10 unique keys, " +
							"each 1 to 63 characters). Order is not significant; configured values are " +
							"preserved in state when the server normalizes or omits them.",
						Validators: []validator.Set{
							setvalidator.SizeAtMost(10),
							setvalidator.ValueStringsAre(stringvalidator.LengthBetween(1, 63)),
						},
					},
					"text_search_configurations": schema.SetNestedAttribute{
						Optional: true,
						Description: "Searchable metadata keys for full-text search (up to 10 fields, unique " +
							"metadata keys, each 1 to 63 characters). Order is not significant, and an " +
							"explicitly empty collection is preserved.",
						Validators: []validator.Set{
							setvalidator.SizeAtMost(10),
							uniqueVectorTextSearchKeysValidator{},
						},
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"metadata_key": schema.StringAttribute{
									Required:    true,
									Description: "Metadata key made searchable (1 to 63 characters).",
									Validators: []validator.String{
										stringvalidator.LengthBetween(1, 63),
									},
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
								},
								"status": schema.StringAttribute{
									Computed: true,
									Description: "Analyzer status assigned by the server, for example `ACTIVE` or " +
										"`BUILDING`. The server rejects a client-supplied status.",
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
				sort.Strings(keys)
				config.NonFilterableMetadataKeys = keys
			}
		}
		if !metadata.TextSearchConfigurations.IsNull() && !metadata.TextSearchConfigurations.IsUnknown() {
			fields, fieldsDiags := vectorTextSearchConfigsFromSet(ctx, metadata.TextSearchConfigurations)
			if fieldsDiags.HasError() {
				return rustfs.CreateVectorIndexInput{}, fmt.Errorf("read text_search_configurations: %v", fieldsDiags)
			}
			for _, field := range fields {
				if field.MetadataKey.IsNull() || field.MetadataKey.IsUnknown() {
					return rustfs.CreateVectorIndexInput{}, fmt.Errorf("text_search_configurations requires a known metadata_key")
				}
				item := rustfs.VectorTextSearchConfiguration{MetadataKey: field.MetadataKey.ValueString()}
				if !field.Language.IsNull() && !field.Language.IsUnknown() {
					item.Language = field.Language.ValueString()
				}
				config.TextSearchConfigurations = append(config.TextSearchConfigurations, item)
			}
			sort.Slice(config.TextSearchConfigurations, func(i, j int) bool {
				left, right := config.TextSearchConfigurations[i], config.TextSearchConfigurations[j]
				if left.MetadataKey != right.MetadataKey {
					return left.MetadataKey < right.MetadataKey
				}
				if left.Language != right.Language {
					return left.Language < right.Language
				}
				return left.Status < right.Status
			})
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
	return !metadata.TextSearchConfigurations.IsUnknown() && !metadata.TextSearchConfigurations.IsNull()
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
		// configured block rather than reporting a diff; vectorIndexMetadataObject
		// resolves unknown fields and preserves known empty collections.
		if existing != nil && vectorIndexMetadataConfigured(existing) {
			result = existing
		}
	} else {
		metadata := &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetNull(types.StringType),
			TextSearchConfigurations:  types.SetNull(vectorTextSearchConfigObjectType),
		}
		if existing != nil && !existing.NonFilterableMetadataKeys.IsNull() && !existing.NonFilterableMetadataKeys.IsUnknown() {
			existingKeys := stringSliceFromSet(ctx, existing.NonFilterableMetadataKeys)
			incomingKeys := uniqueStrings(incoming.NonFilterableMetadataKeys)
			normalized := len(incomingKeys) == 0
			if !normalized {
				existingKeySet := make(map[string]struct{}, len(existingKeys))
				for _, key := range existingKeys {
					existingKeySet[key] = struct{}{}
				}
				normalized = true
				for _, key := range incomingKeys {
					if _, ok := existingKeySet[key]; !ok {
						normalized = false
						break
					}
				}
			}
			if normalized {
				// Preserve configured keys (including a known empty set) when the
				// server normalizes, deduplicates, subsets or reorders them.
				metadata.NonFilterableMetadataKeys = existing.NonFilterableMetadataKeys
			} else {
				// The server reported a key that was not configured: adopt the
				// server set so out-of-band drift is visible to the next plan.
				keys, keyDiags := types.SetValueFrom(ctx, types.StringType, incomingKeys)
				diags.Append(keyDiags...)
				if diags.HasError() {
					return diags
				}
				metadata.NonFilterableMetadataKeys = keys
			}
		} else if len(incoming.NonFilterableMetadataKeys) > 0 {
			keys, keyDiags := types.SetValueFrom(ctx, types.StringType, uniqueStrings(incoming.NonFilterableMetadataKeys))
			diags.Append(keyDiags...)
			if diags.HasError() {
				return diags
			}
			metadata.NonFilterableMetadataKeys = keys
		}

		existingFieldsKnown := false
		existingByKey := map[string]vectorTextSearchConfigModel{}
		if existing != nil && !existing.TextSearchConfigurations.IsNull() && !existing.TextSearchConfigurations.IsUnknown() {
			existingFieldsKnown = true
			existingFields, fieldsDiags := vectorTextSearchConfigsFromSet(ctx, existing.TextSearchConfigurations)
			diags.Append(fieldsDiags...)
			if diags.HasError() {
				return diags
			}
			for _, prior := range existingFields {
				if prior.MetadataKey.IsNull() || prior.MetadataKey.IsUnknown() {
					continue
				}
				existingByKey[prior.MetadataKey.ValueString()] = prior
			}
		}
		if len(incoming.TextSearchConfigurations) > 0 {
			// Adopt the server-reported key set so added, replaced or removed
			// entries surface as drift, while preserving known language/status
			// values for keys the server still reports.
			seen := make(map[string]struct{}, len(incoming.TextSearchConfigurations))
			merged := make([]vectorTextSearchConfigModel, 0, len(incoming.TextSearchConfigurations))
			for _, field := range incoming.TextSearchConfigurations {
				if _, ok := seen[field.MetadataKey]; ok {
					continue
				}
				seen[field.MetadataKey] = struct{}{}
				prior, ok := existingByKey[field.MetadataKey]
				if !ok {
					prior = vectorTextSearchConfigModel{}
				}
				merged = append(merged, mergeVectorTextSearchConfig(prior, field))
			}
			fieldsSet, mergeDiags := vectorTextSearchConfigSetFromSlice(ctx, merged)
			diags.Append(mergeDiags...)
			if diags.HasError() {
				return diags
			}
			metadata.TextSearchConfigurations = fieldsSet
		} else if existingFieldsKnown {
			// Keep a configured set, including an explicitly empty one, when the
			// server returns no text-search fields.
			metadata.TextSearchConfigurations = existing.TextSearchConfigurations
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
