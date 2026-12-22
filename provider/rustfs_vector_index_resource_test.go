// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func hasObjectPlanModifier(modifiers []planmodifier.Object, want planmodifier.Object) bool {
	wantType := fmt.Sprintf("%T", want)
	for _, modifier := range modifiers {
		if fmt.Sprintf("%T", modifier) == wantType {
			return true
		}
	}
	return false
}

func hasInt64PlanModifier(modifiers []planmodifier.Int64, want planmodifier.Int64) bool {
	wantType := fmt.Sprintf("%T", want)
	for _, modifier := range modifiers {
		if fmt.Sprintf("%T", modifier) == wantType {
			return true
		}
	}
	return false
}

const (
	testVectorIndexARN  = "arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/idx-1"
	testVectorIndexJSON = `{"index":{"vectorBucketName":"vectors-a","indexName":"idx-1","indexArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/idx-1","creationTime":1700000000.0,"dataType":"float32","dimension":128,"distanceMetric":"cosine","metadataConfiguration":{"nonFilterableMetadataKeys":["private"],"textSearchConfigurations":[{"metadataKey":"body","language":"en","status":"ACTIVE"}]},"encryptionConfiguration":{"sseType":"aws:kms","kmsKeyArn":"arn:aws:kms:us-east-1:123456789012:key/abc"},"indexMode":"ENHANCED"}}`
	testVectorIndexName = "idx-1"
)

func vectorIndexStateModel() *vectorIndexModel {
	return &vectorIndexModel{
		VectorBucket:            types.StringValue(testVectorBucketName),
		Name:                    types.StringValue(testVectorIndexName),
		Id:                      types.StringValue(testVectorBucketName + "/" + testVectorIndexName),
		Dimension:               types.Int64Value(128),
		DistanceMetric:          types.StringValue("cosine"),
		DataType:                types.StringValue("float32"),
		MetadataConfiguration:   types.ObjectNull(vectorIndexMetadataAttrTypes),
		EncryptionConfiguration: types.ObjectNull(vectorIndexEncryptionAttrTypes),
		ARN:                     types.StringValue(testVectorIndexARN),
		CreationTime:            types.StringValue("2023-11-14T22:13:20Z"),
		IndexMode:               types.StringValue("ENHANCED"),
	}
}

func vectorIndexCreatePlan() *vectorIndexModel {
	return &vectorIndexModel{
		VectorBucket:            types.StringValue(testVectorBucketName),
		Name:                    types.StringValue(testVectorIndexName),
		Id:                      types.StringUnknown(),
		Dimension:               types.Int64Value(128),
		DistanceMetric:          types.StringValue("cosine"),
		DataType:                types.StringUnknown(),
		MetadataConfiguration:   types.ObjectUnknown(vectorIndexMetadataAttrTypes),
		EncryptionConfiguration: types.ObjectUnknown(vectorIndexEncryptionAttrTypes),
		ARN:                     types.StringUnknown(),
		CreationTime:            types.StringUnknown(),
		IndexMode:               types.StringUnknown(),
	}
}

func requireVectorIndexMetadataObject(t *testing.T, metadata *vectorIndexMetadataModel) types.Object {
	t.Helper()
	object, diags := vectorIndexMetadataObject(context.Background(), metadata)
	requireNoDiagnostics(t, diags)
	return object
}

func requireVectorIndexEncryptionObject(t *testing.T, encryption *vectorIndexEncryptionModel) types.Object {
	t.Helper()
	object, diags := vectorIndexEncryptionObject(encryption)
	requireNoDiagnostics(t, diags)
	return object
}

// rawVectorIndexMetadataObject builds an object while leaving unknown inner
// values as unknown, so tests can exercise plan-like objects that carry
// unknown Optional+Computed fields.
func rawVectorIndexMetadataObject(t *testing.T, metadata *vectorIndexMetadataModel) types.Object {
	t.Helper()
	keys := metadata.NonFilterableMetadataKeys
	if keys.IsNull() {
		keys = types.SetNull(types.StringType)
	}
	fields := metadata.TextSearchConfigurations
	if fields.IsNull() {
		fields = types.SetNull(vectorTextSearchConfigObjectType)
	}
	object, diags := types.ObjectValue(vectorIndexMetadataAttrTypes, map[string]attr.Value{
		"non_filterable_metadata_keys": keys,
		"text_search_configurations":   fields,
	})
	requireNoDiagnostics(t, diags)
	return object
}

func requireVectorTextSearchConfigSet(t *testing.T, fields []vectorTextSearchConfigModel) types.Set {
	t.Helper()
	set, diags := vectorTextSearchConfigSetFromSlice(context.Background(), fields)
	requireNoDiagnostics(t, diags)
	return set
}

func requireVectorTextSearchConfigFields(t *testing.T, set types.Set) []vectorTextSearchConfigModel {
	t.Helper()
	fields, diags := vectorTextSearchConfigsFromSet(context.Background(), set)
	requireNoDiagnostics(t, diags)
	return fields
}

func requireVectorTextSearchFieldByKey(t *testing.T, fields []vectorTextSearchConfigModel, key string) vectorTextSearchConfigModel {
	t.Helper()
	for _, field := range fields {
		if !field.MetadataKey.IsNull() && !field.MetadataKey.IsUnknown() && field.MetadataKey.ValueString() == key {
			return field
		}
	}
	t.Fatalf("metadata_key %q not found in %+v", key, fields)
	return vectorTextSearchConfigModel{}
}

func rawVectorIndexEncryptionObject(t *testing.T, encryption *vectorIndexEncryptionModel) types.Object {
	t.Helper()
	object, diags := types.ObjectValue(vectorIndexEncryptionAttrTypes, map[string]attr.Value{
		"sse_type":    encryption.SSEType,
		"kms_key_arn": encryption.KMSKeyARN,
	})
	requireNoDiagnostics(t, diags)
	return object
}

func requireVectorIndexMetadataView(t *testing.T, object types.Object) *vectorIndexMetadataModel {
	t.Helper()
	metadata, diags := vectorIndexMetadataFromObject(context.Background(), object)
	requireNoDiagnostics(t, diags)
	return metadata
}

func requireVectorIndexEncryptionView(t *testing.T, object types.Object) *vectorIndexEncryptionModel {
	t.Helper()
	encryption, diags := vectorIndexEncryptionFromObject(object)
	requireNoDiagnostics(t, diags)
	return encryption
}

func TestVectorIndexResourceSchema(t *testing.T) {
	r := NewVectorIndexResource()
	resp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	attrs := resp.Schema.GetAttributes()
	for _, name := range []string{
		"vector_bucket", "name", "id", "dimension", "distance_metric", "data_type",
		"metadata_configuration", "encryption_configuration", "arn", "creation_time", "index_mode",
	} {
		if _, ok := attrs[name]; !ok {
			t.Errorf("missing schema attribute %q", name)
		}
		if attrs[name].GetDescription() == "" {
			t.Errorf("attribute %q has no description", name)
		}
	}

	for _, name := range []string{"vector_bucket", "name", "distance_metric"} {
		attr, ok := attrs[name].(schema.StringAttribute)
		if !ok || !attr.Required || !hasRequiresReplace(attr.PlanModifiers) || len(attr.Validators) == 0 {
			t.Errorf("%s must be a required validated string with RequiresReplace", name)
		}
	}
	distance, _ := attrs["distance_metric"].(schema.StringAttribute)
	assertStringEnumValidator(t, distance.Validators, "cosine", "manhattan")

	dimension, ok := attrs["dimension"].(schema.Int64Attribute)
	if !ok || !dimension.Required || len(dimension.Validators) == 0 {
		t.Fatalf("dimension must be a required validated int64")
	}
	if !hasInt64PlanModifier(dimension.PlanModifiers, int64planmodifier.RequiresReplace()) {
		t.Error("dimension must carry RequiresReplace")
	}
	rejectedDimension := func(value int64) bool {
		var vresp validator.Int64Response
		for _, v := range dimension.Validators {
			v.ValidateInt64(context.Background(), validator.Int64Request{
				Path:        path.Root("dimension"),
				ConfigValue: types.Int64Value(value),
			}, &vresp)
		}
		return vresp.Diagnostics.HasError()
	}
	for _, valid := range []int64{1, 4096} {
		if rejectedDimension(valid) {
			t.Errorf("dimension validator rejected valid value %d", valid)
		}
	}
	for _, invalid := range []int64{0, 4097} {
		if !rejectedDimension(invalid) {
			t.Errorf("dimension validator accepted invalid value %d", invalid)
		}
	}

	dataType, ok := attrs["data_type"].(schema.StringAttribute)
	if !ok || !dataType.Optional || !dataType.Computed {
		t.Errorf("data_type must be Optional+Computed")
	}
	if !hasRequiresReplace(dataType.PlanModifiers) {
		t.Error("data_type must carry RequiresReplace")
	}
	assertStringEnumValidator(t, dataType.Validators, "float32", "int8")

	for _, name := range []string{"id", "arn", "creation_time", "index_mode"} {
		attr, ok := attrs[name].(schema.StringAttribute)
		if !ok || !attr.Computed {
			t.Errorf("%s must be a computed string attribute", name)
		}
	}

	metadata, ok := attrs["metadata_configuration"].(schema.SingleNestedAttribute)
	if !ok || !metadata.Optional || !metadata.Computed {
		t.Fatalf("metadata_configuration must be Optional+Computed")
	}
	if !hasObjectPlanModifier(metadata.PlanModifiers, vectorIndexMetadataPlanModifier{}) {
		t.Error("metadata_configuration must carry the keyed metadata plan modifier")
	}
	metadataKeys, ok := metadata.Attributes["non_filterable_metadata_keys"].(schema.SetAttribute)
	if !ok || !metadataKeys.Optional || len(metadataKeys.Validators) == 0 {
		t.Error("non_filterable_metadata_keys must be an optional validated set")
	}
	textConfigs, ok := metadata.Attributes["text_search_configurations"].(schema.SetNestedAttribute)
	if !ok || !textConfigs.Optional || len(textConfigs.Validators) == 0 {
		t.Fatal("text_search_configurations must be an optional validated SetNestedAttribute")
	}
	metadataKey, ok := textConfigs.NestedObject.Attributes["metadata_key"].(schema.StringAttribute)
	if !ok || !metadataKey.Required || len(metadataKey.Validators) == 0 {
		t.Error("metadata_key must be a required validated string")
	}
	language, ok := textConfigs.NestedObject.Attributes["language"].(schema.StringAttribute)
	if !ok || !language.Optional || !language.Computed {
		t.Error("language must be Optional+Computed")
	}
	if len(language.PlanModifiers) != 0 {
		t.Error("language must not carry a nested plan modifier inside a set")
	}
	assertStringEnumValidator(t, language.Validators, "en", "xx")
	status, ok := textConfigs.NestedObject.Attributes["status"].(schema.StringAttribute)
	if !ok || !status.Computed {
		t.Error("status must be computed")
	}
	if len(status.PlanModifiers) != 0 {
		t.Error("status must not carry a nested plan modifier inside a set")
	}

	encryption, ok := attrs["encryption_configuration"].(schema.SingleNestedAttribute)
	if !ok || !encryption.Optional || !encryption.Computed {
		t.Fatalf("encryption_configuration must be Optional+Computed")
	}
	if !hasObjectPlanModifier(encryption.PlanModifiers, objectplanmodifier.RequiresReplace()) {
		t.Error("encryption_configuration must carry RequiresReplace")
	}
	if !hasObjectPlanModifier(encryption.PlanModifiers, objectplanmodifier.UseStateForUnknown()) {
		t.Error("encryption_configuration must carry UseStateForUnknown")
	}
	sseType, ok := encryption.Attributes["sse_type"].(schema.StringAttribute)
	if !ok || !sseType.Optional || !sseType.Computed {
		t.Error("sse_type must be Optional+Computed")
	}
	assertStringEnumValidator(t, sseType.Validators, "AES256", "none")
	if _, ok := encryption.Attributes["kms_key_arn"].(schema.StringAttribute); !ok {
		t.Error("kms_key_arn must be a string attribute")
	}
}

func TestVectorIndexMetadataValidators(t *testing.T) {
	t.Parallel()

	r := NewVectorIndexResource()
	schemaResp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", schemaResp.Diagnostics)
	}
	metadata, ok := schemaResp.Schema.GetAttributes()["metadata_configuration"].(schema.SingleNestedAttribute)
	if !ok {
		t.Fatal("metadata_configuration must be a SingleNestedAttribute")
	}
	keysAttr, ok := metadata.Attributes["non_filterable_metadata_keys"].(schema.SetAttribute)
	if !ok {
		t.Fatal("non_filterable_metadata_keys must be a SetAttribute")
	}
	textAttr, ok := metadata.Attributes["text_search_configurations"].(schema.SetNestedAttribute)
	if !ok {
		t.Fatal("text_search_configurations must be a SetNestedAttribute")
	}
	metadataKeyAttr, ok := textAttr.NestedObject.Attributes["metadata_key"].(schema.StringAttribute)
	if !ok {
		t.Fatal("metadata_key must be a StringAttribute")
	}

	validateSet := func(validators []validator.Set, value types.Set) diag.Diagnostics {
		var diags diag.Diagnostics
		for _, v := range validators {
			resp := &validator.SetResponse{}
			v.ValidateSet(context.Background(), validator.SetRequest{
				Path:        path.Root("metadata_configuration"),
				ConfigValue: value,
			}, resp)
			diags.Append(resp.Diagnostics...)
		}
		return diags
	}
	validateString := func(validators []validator.String, value types.String) diag.Diagnostics {
		var diags diag.Diagnostics
		for _, v := range validators {
			resp := &validator.StringResponse{}
			v.ValidateString(context.Background(), validator.StringRequest{
				Path:        path.Root("metadata_key"),
				ConfigValue: value,
			}, resp)
			diags.Append(resp.Diagnostics...)
		}
		return diags
	}
	setOfKeys := func(keys ...string) types.Set {
		elements := make([]attr.Value, len(keys))
		for i, key := range keys {
			elements[i] = types.StringValue(key)
		}
		return types.SetValueMust(types.StringType, elements)
	}
	textConfig := func(key string, language types.String) attr.Value {
		return types.ObjectValueMust(vectorTextSearchConfigAttrTypes, map[string]attr.Value{
			"metadata_key": types.StringValue(key),
			"language":     language,
			"status":       types.StringNull(),
		})
	}

	nonFilterableCases := []struct {
		name    string
		value   types.Set
		wantErr bool
	}{
		{name: "one key", value: setOfKeys("a")},
		{name: "63 character key", value: setOfKeys(strings.Repeat("k", 63))},
		{name: "10 keys", value: setOfKeys("a", "b", "c", "d", "e", "f", "g", "h", "i", "j")},
		{name: "empty key", value: setOfKeys(""), wantErr: true},
		{name: "key over 63 characters", value: setOfKeys(strings.Repeat("k", 64)), wantErr: true},
		{
			name:    "more than 10 keys",
			value:   setOfKeys("a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"),
			wantErr: true,
		},
		{name: "null set", value: types.SetNull(types.StringType)},
		{name: "unknown set", value: types.SetUnknown(types.StringType)},
	}
	for _, tc := range nonFilterableCases {
		t.Run("non_filterable_metadata_keys/"+tc.name, func(t *testing.T) {
			diags := validateSet(keysAttr.Validators, tc.value)
			if got := diags.HasError(); got != tc.wantErr {
				t.Errorf("HasError() = %v, want %v; diags = %v", got, tc.wantErr, diags)
			}
		})
	}

	eleven := make([]attr.Value, 11)
	for i := range eleven {
		eleven[i] = textConfig(fmt.Sprintf("key-%d", i), types.StringNull())
	}
	textCases := []struct {
		name        string
		value       types.Set
		wantErr     bool
		wantSummary string
	}{
		{
			name: "unique keys with different languages",
			value: types.SetValueMust(vectorTextSearchConfigObjectType, []attr.Value{
				textConfig("body", types.StringValue("en")),
				textConfig("title", types.StringValue("fr")),
			}),
		},
		{
			name:    "more than 10 configurations",
			value:   types.SetValueMust(vectorTextSearchConfigObjectType, eleven),
			wantErr: true,
		},
		{
			name: "duplicate metadata_key across entries",
			value: types.SetValueMust(vectorTextSearchConfigObjectType, []attr.Value{
				textConfig("body", types.StringValue("en")),
				textConfig("body", types.StringValue("fr")),
			}),
			wantErr:     true,
			wantSummary: "Duplicate text search metadata_key",
		},
		{name: "null set", value: types.SetNull(vectorTextSearchConfigObjectType)},
		{name: "unknown set", value: types.SetUnknown(vectorTextSearchConfigObjectType)},
		{
			name: "null element is skipped",
			value: types.SetValueMust(vectorTextSearchConfigObjectType, []attr.Value{
				types.ObjectNull(vectorTextSearchConfigAttrTypes),
			}),
		},
	}
	for _, tc := range textCases {
		t.Run("text_search_configurations/"+tc.name, func(t *testing.T) {
			diags := validateSet(textAttr.Validators, tc.value)
			if got := diags.HasError(); got != tc.wantErr {
				t.Fatalf("HasError() = %v, want %v; diags = %v", got, tc.wantErr, diags)
			}
			if tc.wantSummary != "" && diags[0].Summary() != tc.wantSummary {
				t.Errorf("summary = %q, want %q", diags[0].Summary(), tc.wantSummary)
			}
		})
	}

	stringCases := []struct {
		name    string
		value   types.String
		wantErr bool
	}{
		{name: "one character", value: types.StringValue("a")},
		{name: "63 characters", value: types.StringValue(strings.Repeat("k", 63))},
		{name: "empty", value: types.StringValue(""), wantErr: true},
		{name: "64 characters", value: types.StringValue(strings.Repeat("k", 64)), wantErr: true},
	}
	for _, tc := range stringCases {
		t.Run("metadata_key/"+tc.name, func(t *testing.T) {
			diags := validateString(metadataKeyAttr.Validators, tc.value)
			if got := diags.HasError(); got != tc.wantErr {
				t.Errorf("HasError() = %v, want %v; diags = %v", got, tc.wantErr, diags)
			}
		})
	}
}

func TestVectorIndexResourceMetadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewVectorIndexResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_vector_index" {
		t.Errorf("expected rustfs_vector_index, got %s", resp.TypeName)
	}
}

func TestBuildCreateVectorIndexInput(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("minimal defaults data_type and omits optional blocks", func(t *testing.T) {
		input, err := buildCreateVectorIndexInput(ctx, *vectorIndexCreatePlan())
		if err != nil {
			t.Fatalf("buildCreateVectorIndexInput: %v", err)
		}
		if input.DataType != "float32" || input.Dimension != 128 || input.DistanceMetric != "cosine" {
			t.Errorf("input = %+v", input)
		}
		if input.MetadataConfiguration != nil || input.EncryptionConfiguration != nil {
			t.Errorf("optional blocks should be nil: %+v", input)
		}
	})

	t.Run("metadata and encryption are translated", func(t *testing.T) {
		keys := stringSetFromSlice([]string{"private"})
		model := vectorIndexCreatePlan()
		model.DataType = types.StringValue("float32")
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: keys,
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{{
				MetadataKey: types.StringValue("body"),
				Language:    types.StringValue("en"),
				Status:      types.StringValue("ACTIVE"), // server-assigned, must be dropped
			}}),
		})
		model.EncryptionConfiguration = requireVectorIndexEncryptionObject(t, &vectorIndexEncryptionModel{
			SSEType:   types.StringValue("aws:kms"),
			KMSKeyARN: types.StringValue("arn:aws:kms:us-east-1:123456789012:key/abc"),
		})
		input, err := buildCreateVectorIndexInput(ctx, *model)
		if err != nil {
			t.Fatalf("buildCreateVectorIndexInput: %v", err)
		}
		if input.MetadataConfiguration == nil || len(input.MetadataConfiguration.NonFilterableMetadataKeys) != 1 ||
			len(input.MetadataConfiguration.TextSearchConfigurations) != 1 {
			t.Fatalf("metadata = %+v", input.MetadataConfiguration)
		}
		if input.MetadataConfiguration.TextSearchConfigurations[0].Status != "" {
			t.Errorf("status must not be sent: %+v", input.MetadataConfiguration.TextSearchConfigurations[0])
		}
		if input.MetadataConfiguration.TextSearchConfigurations[0].Language != "en" {
			t.Errorf("language = %q", input.MetadataConfiguration.TextSearchConfigurations[0].Language)
		}
		if input.EncryptionConfiguration == nil || input.EncryptionConfiguration.SSEType != "aws:kms" ||
			input.EncryptionConfiguration.KMSKeyARN == "" {
			t.Errorf("encryption = %+v", input.EncryptionConfiguration)
		}
	})

	t.Run("metadata keys are sorted for deterministic request payloads", func(t *testing.T) {
		model := vectorIndexCreatePlan()
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: stringSetFromSlice([]string{"zebra", "alpha"}),
			TextSearchConfigurations:  types.SetNull(vectorTextSearchConfigObjectType),
		})
		input, err := buildCreateVectorIndexInput(ctx, *model)
		if err != nil {
			t.Fatalf("buildCreateVectorIndexInput: %v", err)
		}
		if got := input.MetadataConfiguration.NonFilterableMetadataKeys; len(got) != 2 || got[0] != "alpha" || got[1] != "zebra" {
			t.Errorf("non_filterable_metadata_keys = %v, want sorted [alpha zebra]", got)
		}
	})

	t.Run("text search configurations are sorted for deterministic request payloads", func(t *testing.T) {
		model := vectorIndexCreatePlan()
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetNull(types.StringType),
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{
				{MetadataKey: types.StringValue("zebra"), Language: types.StringValue("en")},
				{MetadataKey: types.StringValue("alpha"), Language: types.StringValue("fr")},
				{MetadataKey: types.StringValue("alpha"), Language: types.StringValue("de")},
			}),
		})
		input, err := buildCreateVectorIndexInput(ctx, *model)
		if err != nil {
			t.Fatalf("buildCreateVectorIndexInput: %v", err)
		}
		got := input.MetadataConfiguration.TextSearchConfigurations
		want := []rustfs.VectorTextSearchConfiguration{
			{MetadataKey: "alpha", Language: "de"},
			{MetadataKey: "alpha", Language: "fr"},
			{MetadataKey: "zebra", Language: "en"},
		}
		if len(got) != len(want) {
			t.Fatalf("text_search_configurations = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("entry %d = %+v, want %+v (full: %+v)", i, got[i], want[i], got)
			}
		}
	})

	t.Run("null optional fields are skipped", func(t *testing.T) {
		model := vectorIndexCreatePlan()
		model.DataType = types.StringNull()
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetNull(types.StringType),
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{{
				MetadataKey: types.StringValue("body"),
				Language:    types.StringNull(),
			}}),
		})
		model.EncryptionConfiguration = requireVectorIndexEncryptionObject(t, &vectorIndexEncryptionModel{
			SSEType:   types.StringNull(),
			KMSKeyARN: types.StringNull(),
		})
		input, err := buildCreateVectorIndexInput(ctx, *model)
		if err != nil {
			t.Fatalf("buildCreateVectorIndexInput: %v", err)
		}
		if input.MetadataConfiguration == nil || input.MetadataConfiguration.NonFilterableMetadataKeys != nil {
			t.Errorf("metadata keys should be omitted, got %+v", input.MetadataConfiguration)
		}
		if input.MetadataConfiguration.TextSearchConfigurations[0].Language != "" {
			t.Errorf("null language must be empty, got %q", input.MetadataConfiguration.TextSearchConfigurations[0].Language)
		}
		if input.EncryptionConfiguration == nil || input.EncryptionConfiguration.SSEType != "" || input.EncryptionConfiguration.KMSKeyARN != "" {
			t.Errorf("encryption with null fields = %+v", input.EncryptionConfiguration)
		}
	})

	t.Run("unknown metadata_key is rejected", func(t *testing.T) {
		model := vectorIndexCreatePlan()
		model.MetadataConfiguration = rawVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetNull(types.StringType),
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{{
				MetadataKey: types.StringUnknown(),
			}}),
		})
		if _, err := buildCreateVectorIndexInput(ctx, *model); err == nil ||
			!strings.Contains(err.Error(), "known metadata_key") {
			t.Errorf("expected unknown metadata_key error, got %v", err)
		}
	})

	t.Run("known empty collections are accepted and omitted from the request lists", func(t *testing.T) {
		model := vectorIndexCreatePlan()
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetValueMust(types.StringType, []attr.Value{}),
			TextSearchConfigurations:  types.SetValueMust(vectorTextSearchConfigObjectType, []attr.Value{}),
		})
		input, err := buildCreateVectorIndexInput(ctx, *model)
		if err != nil {
			t.Fatalf("buildCreateVectorIndexInput: %v", err)
		}
		if input.MetadataConfiguration == nil || input.MetadataConfiguration.NonFilterableMetadataKeys != nil ||
			input.MetadataConfiguration.TextSearchConfigurations != nil {
			t.Errorf("empty collections should produce nil request slices, got %+v", input.MetadataConfiguration)
		}
	})
}

func TestApplyVectorIndex(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("populates metadata encryption and mode", func(t *testing.T) {
		model := vectorIndexStateModel()
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			CreationTime:     1700000000,
			DataType:         "float32",
			Dimension:        64,
			DistanceMetric:   "euclidean",
			IndexMode:        "ENHANCED",
			MetadataConfiguration: &rustfs.VectorIndexMetadataConfiguration{
				NonFilterableMetadataKeys: []string{"private"},
				TextSearchConfigurations: []rustfs.VectorTextSearchConfiguration{
					{MetadataKey: "body", Language: "fr", Status: "BUILDING"},
					{MetadataKey: "title"},
				},
			},
			EncryptionConfiguration: &rustfs.VectorIndexEncryptionConfiguration{
				SSEType:   "aws:kms",
				KMSKeyARN: "arn:aws:kms:us-east-1:123456789012:key/abc",
			},
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		if model.Dimension.ValueInt64() != 64 || model.DistanceMetric.ValueString() != "euclidean" {
			t.Errorf("model = %+v", model)
		}
		if model.CreationTime.ValueString() != "2023-11-14T22:13:20Z" || model.Id.ValueString() != "vectors-a/idx-1" {
			t.Errorf("model created/id = %q / %q", model.CreationTime.ValueString(), model.Id.ValueString())
		}
		metadata := requireVectorIndexMetadataView(t, model.MetadataConfiguration)
		if metadata == nil {
			t.Fatal("metadata = nil")
		}
		fields := requireVectorTextSearchConfigFields(t, metadata.TextSearchConfigurations)
		body := requireVectorTextSearchFieldByKey(t, fields, "body")
		title := requireVectorTextSearchFieldByKey(t, fields, "title")
		if body.Status.ValueString() != "BUILDING" || body.Language.ValueString() != "fr" {
			t.Errorf("body = %+v, want server language/status", body)
		}
		if !title.Language.IsNull() || !title.Status.IsNull() {
			t.Errorf("unset language/status should be null: %+v", title)
		}
		encryption := requireVectorIndexEncryptionView(t, model.EncryptionConfiguration)
		if encryption == nil || encryption.KMSKeyARN.ValueString() == "" {
			t.Errorf("encryption = %+v", encryption)
		}
	})

	t.Run("omitted server fields preserve existing state values", func(t *testing.T) {
		model := vectorIndexStateModel()
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		if !model.MetadataConfiguration.IsNull() || !model.EncryptionConfiguration.IsNull() {
			t.Errorf("omitted blocks should stay null: %+v / %+v", model.MetadataConfiguration, model.EncryptionConfiguration)
		}
		if model.IndexMode.ValueString() != "ENHANCED" {
			t.Errorf("index_mode should be preserved when server omits it, got %v", model.IndexMode)
		}
		if model.DataType.ValueString() != "float32" {
			t.Errorf("data_type should be preserved when server omits it, got %v", model.DataType)
		}
	})

	t.Run("unknown create plan resolves data_type default and index_mode null", func(t *testing.T) {
		model := vectorIndexCreatePlan()
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		if model.DataType.ValueString() != "float32" {
			t.Errorf("unknown data_type should resolve to float32, got %v", model.DataType)
		}
		if !model.IndexMode.IsNull() {
			t.Errorf("unknown index_mode should resolve to null when server omits it, got %v", model.IndexMode)
		}
		if !model.MetadataConfiguration.IsNull() || !model.EncryptionConfiguration.IsNull() {
			t.Errorf("unknown optional blocks should resolve to null when server omits them, got %v / %v",
				model.MetadataConfiguration, model.EncryptionConfiguration)
		}
	})

	t.Run("preserves configured metadata when server omits the block", func(t *testing.T) {
		keys := stringSetFromSlice([]string{"private"})
		model := vectorIndexStateModel()
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: keys,
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{{
				MetadataKey: types.StringValue("body"),
				Language:    types.StringValue("en"),
				Status:      types.StringNull(),
			}}),
		})
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		metadata := requireVectorIndexMetadataView(t, model.MetadataConfiguration)
		if metadata == nil {
			t.Fatal("configured metadata_configuration must be preserved when server omits it")
		}
		field := requireVectorTextSearchFieldByKey(t, requireVectorTextSearchConfigFields(t, metadata.TextSearchConfigurations), "body")
		if field.Language.ValueString() != "en" {
			t.Errorf("configured language lost: %+v", field)
		}
	})

	t.Run("omitted language is preserved for matching keys while server key set surfaces drift", func(t *testing.T) {
		keys := stringSetFromSlice([]string{"first", "second"})
		model := vectorIndexStateModel()
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: keys,
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{
				{MetadataKey: types.StringValue("body"), Language: types.StringValue("en"), Status: types.StringValue("ACTIVE")},
				{MetadataKey: types.StringValue("title"), Language: types.StringValue("fr"), Status: types.StringNull()},
			}),
		})
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
			MetadataConfiguration: &rustfs.VectorIndexMetadataConfiguration{
				NonFilterableMetadataKeys: []string{"second", "first"}, // normalization of the same set
				TextSearchConfigurations: []rustfs.VectorTextSearchConfiguration{
					{MetadataKey: "body", Status: "BUILDING"}, // language omitted by server
					{MetadataKey: "summary", Language: "de", Status: "ACTIVE"},
				},
			},
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		metadata := requireVectorIndexMetadataView(t, model.MetadataConfiguration)
		if metadata == nil {
			t.Fatal("metadata_configuration unexpectedly dropped")
		}
		var gotKeys []string
		requireNoDiagnostics(t, metadata.NonFilterableMetadataKeys.ElementsAs(ctx, &gotKeys, false))
		if len(gotKeys) != 2 || !metadata.NonFilterableMetadataKeys.Equal(stringSetFromSlice([]string{"first", "second"})) {
			t.Errorf("non_filterable_metadata_keys = %v, want configured set [first second]", gotKeys)
		}
		fields := requireVectorTextSearchConfigFields(t, metadata.TextSearchConfigurations)
		if len(fields) != 2 {
			t.Fatalf("text_search_configurations = %+v, want server keys body and summary", fields)
		}
		body := requireVectorTextSearchFieldByKey(t, fields, "body")
		if body.Language.ValueString() != "en" || body.Status.ValueString() != "BUILDING" {
			t.Errorf("body field = %+v, want preserved language en and server status BUILDING", body)
		}
		summary := requireVectorTextSearchFieldByKey(t, fields, "summary")
		if summary.Language.ValueString() != "de" || summary.Status.ValueString() != "ACTIVE" {
			t.Errorf("summary field = %+v, want server values", summary)
		}
		for _, field := range fields {
			if field.MetadataKey.ValueString() == "title" {
				t.Errorf("server-omitted title entry must not be preserved: %+v", field)
			}
		}
	})

	t.Run("server-added non-filterable key is adopted and surfaces drift", func(t *testing.T) {
		model := vectorIndexStateModel()
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: stringSetFromSlice([]string{"private"}),
			TextSearchConfigurations:  types.SetNull(vectorTextSearchConfigObjectType),
		})
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
			MetadataConfiguration: &rustfs.VectorIndexMetadataConfiguration{
				NonFilterableMetadataKeys: []string{"private", "extra"},
			},
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		metadata := requireVectorIndexMetadataView(t, model.MetadataConfiguration)
		if metadata == nil {
			t.Fatal("metadata_configuration unexpectedly dropped")
		}
		if want := stringSetFromSlice([]string{"private", "extra"}); !metadata.NonFilterableMetadataKeys.Equal(want) {
			t.Errorf("non_filterable_metadata_keys = %v, want server set %v", metadata.NonFilterableMetadataKeys, want)
		}
	})

	t.Run("server-replaced text-search entry is adopted and surfaces drift", func(t *testing.T) {
		model := vectorIndexStateModel()
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetNull(types.StringType),
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{{
				MetadataKey: types.StringValue("body"),
				Language:    types.StringValue("en"),
				Status:      types.StringValue("ACTIVE"),
			}}),
		})
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
			MetadataConfiguration: &rustfs.VectorIndexMetadataConfiguration{
				TextSearchConfigurations: []rustfs.VectorTextSearchConfiguration{
					{MetadataKey: "body", Language: "fr", Status: "BUILDING"},
				},
			},
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		metadata := requireVectorIndexMetadataView(t, model.MetadataConfiguration)
		if metadata == nil {
			t.Fatal("metadata_configuration unexpectedly dropped")
		}
		field := requireVectorTextSearchFieldByKey(t, requireVectorTextSearchConfigFields(t, metadata.TextSearchConfigurations), "body")
		if field.Language.ValueString() != "fr" || field.Status.ValueString() != "BUILDING" {
			t.Errorf("body field = %+v, want server replacement fr/BUILDING", field)
		}
	})

	t.Run("server entries replace known empty collections", func(t *testing.T) {
		model := vectorIndexStateModel()
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetValueMust(types.StringType, []attr.Value{}),
			TextSearchConfigurations:  types.SetValueMust(vectorTextSearchConfigObjectType, []attr.Value{}),
		})
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
			MetadataConfiguration: &rustfs.VectorIndexMetadataConfiguration{
				NonFilterableMetadataKeys: []string{"extra"},
				TextSearchConfigurations: []rustfs.VectorTextSearchConfiguration{
					{MetadataKey: "body", Language: "en", Status: "ACTIVE"},
				},
			},
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		metadata := requireVectorIndexMetadataView(t, model.MetadataConfiguration)
		if metadata == nil {
			t.Fatal("metadata_configuration unexpectedly dropped")
		}
		if want := stringSetFromSlice([]string{"extra"}); !metadata.NonFilterableMetadataKeys.Equal(want) {
			t.Errorf("non_filterable_metadata_keys = %v, want server set %v", metadata.NonFilterableMetadataKeys, want)
		}
		field := requireVectorTextSearchFieldByKey(t, requireVectorTextSearchConfigFields(t, metadata.TextSearchConfigurations), "body")
		if field.Language.ValueString() != "en" || field.Status.ValueString() != "ACTIVE" {
			t.Errorf("body field = %+v, want server values", field)
		}
	})

	t.Run("preserves configured non-filterable keys when server normalizes or deduplicates them", func(t *testing.T) {
		model := vectorIndexStateModel()
		model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: stringSetFromSlice([]string{"internal", "private"}),
			TextSearchConfigurations:  types.SetNull(vectorTextSearchConfigObjectType),
		})
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
			MetadataConfiguration: &rustfs.VectorIndexMetadataConfiguration{
				// Server returned a non-empty subset and duplicate, normalized order.
				NonFilterableMetadataKeys: []string{"private", "private"},
			},
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		metadata := requireVectorIndexMetadataView(t, model.MetadataConfiguration)
		if metadata == nil {
			t.Fatal("metadata_configuration unexpectedly dropped")
		}
		if !metadata.NonFilterableMetadataKeys.Equal(stringSetFromSlice([]string{"internal", "private"})) {
			t.Errorf("non_filterable_metadata_keys = %v, want configured set", metadata.NonFilterableMetadataKeys)
		}
	})

	t.Run("empty configured collections round-trip when server omits or empties metadata", func(t *testing.T) {
		for _, incoming := range []*rustfs.VectorIndexMetadataConfiguration{
			nil,
			{},
		} {
			model := vectorIndexStateModel()
			model.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
				NonFilterableMetadataKeys: types.SetValueMust(types.StringType, []attr.Value{}),
				TextSearchConfigurations:  types.SetValueMust(vectorTextSearchConfigObjectType, []attr.Value{}),
			})
			index := rustfs.VectorIndex{
				VectorBucketName:      "vectors-a",
				Name:                  "idx-1",
				ARN:                   testVectorIndexARN,
				Dimension:             3,
				DistanceMetric:        "cosine",
				MetadataConfiguration: incoming,
			}
			diags := applyVectorIndex(ctx, model, index)
			requireNoDiagnostics(t, diags)
			metadata := requireVectorIndexMetadataView(t, model.MetadataConfiguration)
			if metadata == nil {
				t.Fatal("known empty metadata_configuration must round-trip, got null")
			}
			if metadata.NonFilterableMetadataKeys.IsNull() || metadata.NonFilterableMetadataKeys.IsUnknown() ||
				len(metadata.NonFilterableMetadataKeys.Elements()) != 0 {
				t.Errorf("non_filterable_metadata_keys = %v, want known empty set", metadata.NonFilterableMetadataKeys)
			}
			if metadata.TextSearchConfigurations.IsNull() || metadata.TextSearchConfigurations.IsUnknown() ||
				len(metadata.TextSearchConfigurations.Elements()) != 0 {
				t.Errorf("text_search_configurations = %v, want known empty set", metadata.TextSearchConfigurations)
			}
		}
	})

	t.Run("preserves configured encryption when server omits block or fields", func(t *testing.T) {
		model := vectorIndexStateModel()
		model.EncryptionConfiguration = requireVectorIndexEncryptionObject(t, &vectorIndexEncryptionModel{
			SSEType:   types.StringValue("AES256"),
			KMSKeyARN: types.StringNull(),
		})
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		encryption := requireVectorIndexEncryptionView(t, model.EncryptionConfiguration)
		if encryption == nil || encryption.SSEType.ValueString() != "AES256" {
			t.Errorf("configured encryption lost when server omits block: %+v", encryption)
		}

		model.EncryptionConfiguration = requireVectorIndexEncryptionObject(t, &vectorIndexEncryptionModel{
			SSEType:   types.StringValue("aws:kms"),
			KMSKeyARN: types.StringValue("arn:aws:kms:us-east-1:123456789012:key/abc"),
		})
		index.EncryptionConfiguration = &rustfs.VectorIndexEncryptionConfiguration{SSEType: "aws:kms"}
		diags = applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		encryption = requireVectorIndexEncryptionView(t, model.EncryptionConfiguration)
		if encryption == nil || encryption.KMSKeyARN.ValueString() != "arn:aws:kms:us-east-1:123456789012:key/abc" {
			t.Errorf("configured kms_key_arn lost when server omits it: %+v", encryption)
		}
	})

	t.Run("sanitizes unknown fields in preserved configured blocks", func(t *testing.T) {
		model := vectorIndexCreatePlan()
		model.MetadataConfiguration = rawVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetUnknown(types.StringType),
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{{
				MetadataKey: types.StringValue("body"),
				Language:    types.StringUnknown(),
				Status:      types.StringUnknown(),
			}}),
		})
		model.EncryptionConfiguration = rawVectorIndexEncryptionObject(t, &vectorIndexEncryptionModel{
			SSEType:   types.StringUnknown(),
			KMSKeyARN: types.StringValue("arn:aws:kms:us-east-1:123456789012:key/abc"),
		})
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		metadata := requireVectorIndexMetadataView(t, model.MetadataConfiguration)
		if metadata == nil || !metadata.NonFilterableMetadataKeys.IsNull() {
			t.Errorf("unknown metadata keys should resolve to null: %+v", metadata)
		}
		field := requireVectorTextSearchFieldByKey(t, requireVectorTextSearchConfigFields(t, metadata.TextSearchConfigurations), "body")
		if !field.Language.IsNull() || !field.Status.IsNull() {
			t.Errorf("unknown language/status should resolve to null: %+v", field)
		}
		encryption := requireVectorIndexEncryptionView(t, model.EncryptionConfiguration)
		if encryption == nil || !encryption.SSEType.IsNull() ||
			encryption.KMSKeyARN.ValueString() != "arn:aws:kms:us-east-1:123456789012:key/abc" {
			t.Errorf("encryption unknown sse_type should resolve to null and keep known kms key: %+v", encryption)
		}
	})

	t.Run("drops all-unknown optional blocks when server omits them", func(t *testing.T) {
		model := vectorIndexCreatePlan()
		model.MetadataConfiguration = rawVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetUnknown(types.StringType),
		})
		model.EncryptionConfiguration = rawVectorIndexEncryptionObject(t, &vectorIndexEncryptionModel{
			SSEType:   types.StringUnknown(),
			KMSKeyARN: types.StringUnknown(),
		})
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		if !model.MetadataConfiguration.IsNull() || !model.EncryptionConfiguration.IsNull() {
			t.Errorf("unknown optional blocks should resolve to null, got %+v / %+v",
				model.MetadataConfiguration, model.EncryptionConfiguration)
		}
	})

	t.Run("metadata without non-filterable keys leaves set null", func(t *testing.T) {
		model := vectorIndexStateModel()
		index := rustfs.VectorIndex{
			VectorBucketName: "vectors-a",
			Name:             "idx-1",
			ARN:              testVectorIndexARN,
			Dimension:        3,
			DistanceMetric:   "cosine",
			MetadataConfiguration: &rustfs.VectorIndexMetadataConfiguration{
				TextSearchConfigurations: []rustfs.VectorTextSearchConfiguration{{MetadataKey: "body"}},
			},
		}
		diags := applyVectorIndex(ctx, model, index)
		requireNoDiagnostics(t, diags)
		metadata := requireVectorIndexMetadataView(t, model.MetadataConfiguration)
		if metadata == nil || !metadata.NonFilterableMetadataKeys.IsNull() {
			t.Errorf("non_filterable_metadata_keys = %+v, want null", metadata)
		}
	})
}

func TestVectorIndexMetadataPlanModifier(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sch := resourceSchemaOf(t, NewVectorIndexResource())
	modifier := vectorIndexMetadataPlanModifier{}

	rawTextSet := func(t *testing.T, fields ...vectorTextSearchConfigModel) types.Set {
		t.Helper()
		elements := make([]attr.Value, len(fields))
		for i, field := range fields {
			object, diags := types.ObjectValue(vectorTextSearchConfigAttrTypes, map[string]attr.Value{
				"metadata_key": field.MetadataKey,
				"language":     field.Language,
				"status":       field.Status,
			})
			requireNoDiagnostics(t, diags)
			elements[i] = object
		}
		set, diags := types.SetValue(vectorTextSearchConfigObjectType, elements)
		requireNoDiagnostics(t, diags)
		return set
	}
	planMetadata := func(fields ...vectorTextSearchConfigModel) types.Object {
		return rawVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: stringSetFromSlice([]string{"private"}),
			TextSearchConfigurations:  rawTextSet(t, fields...),
		})
	}
	runModifier := func(t *testing.T, state *tfsdk.State, plan tfsdk.Plan) (types.Object, bool, diag.Diagnostics) {
		t.Helper()
		var planModel vectorIndexModel
		requireNoDiagnostics(t, plan.Get(ctx, &planModel))
		req := planmodifier.ObjectRequest{
			Path:       path.Root("metadata_configuration"),
			Plan:       plan,
			PlanValue:  planModel.MetadataConfiguration,
			State:      *state,
			StateValue: planModel.MetadataConfiguration,
		}
		if !state.Raw.IsNull() {
			var stateModel vectorIndexModel
			requireNoDiagnostics(t, state.Get(ctx, &stateModel))
			req.StateValue = stateModel.MetadataConfiguration
		}
		resp := &planmodifier.ObjectResponse{PlanValue: req.PlanValue}
		modifier.PlanModifyObject(ctx, req, resp)
		return resp.PlanValue, resp.RequiresReplace, resp.Diagnostics
	}

	t.Run("unknown nested fields resolve by metadata_key when set order differs", func(t *testing.T) {
		stateModel := vectorIndexStateModel()
		stateModel.MetadataConfiguration = planMetadata(
			vectorTextSearchConfigModel{MetadataKey: types.StringValue("title"), Language: types.StringValue("en"), Status: types.StringValue("ACTIVE")},
			vectorTextSearchConfigModel{MetadataKey: types.StringValue("body"), Language: types.StringValue("fr"), Status: types.StringValue("ACTIVE")},
		)
		planModel := vectorIndexStateModel()
		planModel.MetadataConfiguration = planMetadata(
			vectorTextSearchConfigModel{MetadataKey: types.StringValue("body"), Language: types.StringUnknown(), Status: types.StringUnknown()},
			vectorTextSearchConfigModel{MetadataKey: types.StringValue("title"), Language: types.StringUnknown(), Status: types.StringUnknown()},
		)
		state := resourceState(t, sch, stateModel)
		plan := resourcePlan(t, sch, planModel)

		got, replace, diags := runModifier(t, &state, plan)

		requireNoDiagnostics(t, diags)
		if replace {
			t.Error("matching by metadata_key should not require replacement")
		}
		if !got.Equal(stateModel.MetadataConfiguration) {
			t.Fatalf("resolved metadata = %v, want state %v", got, stateModel.MetadataConfiguration)
		}
		metadata := requireVectorIndexMetadataView(t, got)
		fields := requireVectorTextSearchConfigFields(t, metadata.TextSearchConfigurations)
		body := requireVectorTextSearchFieldByKey(t, fields, "body")
		if body.Language.ValueString() != "fr" || body.Status.ValueString() != "ACTIVE" {
			t.Errorf("body = %+v, want fr/ACTIVE from the matching state element", body)
		}
		title := requireVectorTextSearchFieldByKey(t, fields, "title")
		if title.Language.ValueString() != "en" || title.Status.ValueString() != "ACTIVE" {
			t.Errorf("title = %+v, want en/ACTIVE from the matching state element", title)
		}
	})

	t.Run("omitted metadata block copies prior state", func(t *testing.T) {
		stateModel := vectorIndexStateModel()
		stateModel.MetadataConfiguration = planMetadata(
			vectorTextSearchConfigModel{MetadataKey: types.StringValue("body"), Language: types.StringValue("en"), Status: types.StringValue("ACTIVE")},
		)
		planModel := vectorIndexStateModel()
		planModel.MetadataConfiguration = types.ObjectUnknown(vectorIndexMetadataAttrTypes)
		state := resourceState(t, sch, stateModel)
		plan := resourcePlan(t, sch, planModel)

		got, replace, diags := runModifier(t, &state, plan)

		requireNoDiagnostics(t, diags)
		if replace {
			t.Error("omitting metadata_configuration must not require replacement")
		}
		if !got.Equal(stateModel.MetadataConfiguration) {
			t.Errorf("resolved metadata = %v, want prior state %v", got, stateModel.MetadataConfiguration)
		}
	})

	t.Run("configured field change requires replacement after resolution", func(t *testing.T) {
		stateModel := vectorIndexStateModel()
		stateModel.MetadataConfiguration = planMetadata(
			vectorTextSearchConfigModel{MetadataKey: types.StringValue("body"), Language: types.StringValue("en"), Status: types.StringValue("ACTIVE")},
		)
		planModel := vectorIndexStateModel()
		planModel.MetadataConfiguration = planMetadata(
			vectorTextSearchConfigModel{MetadataKey: types.StringValue("body"), Language: types.StringValue("fr"), Status: types.StringUnknown()},
		)
		state := resourceState(t, sch, stateModel)
		plan := resourcePlan(t, sch, planModel)

		got, replace, diags := runModifier(t, &state, plan)

		requireNoDiagnostics(t, diags)
		if !replace {
			t.Error("a changed configured language must require replacement")
		}
		field := requireVectorTextSearchFieldByKey(t, requireVectorTextSearchConfigFields(t,
			requireVectorIndexMetadataView(t, got).TextSearchConfigurations), "body")
		if field.Language.ValueString() != "fr" || field.Status.ValueString() != "ACTIVE" {
			t.Errorf("body = %+v, want configured fr with prior status ACTIVE", field)
		}
	})

	t.Run("create keeps unknown plan values and never requires replacement", func(t *testing.T) {
		planModel := vectorIndexCreatePlan()
		planModel.MetadataConfiguration = planMetadata(
			vectorTextSearchConfigModel{MetadataKey: types.StringValue("body"), Language: types.StringUnknown(), Status: types.StringUnknown()},
		)
		plan := resourcePlan(t, sch, planModel)
		state := tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)}

		got, replace, diags := runModifier(t, &state, plan)

		requireNoDiagnostics(t, diags)
		if replace {
			t.Error("create must not require replacement")
		}
		if !got.Equal(planModel.MetadataConfiguration) {
			t.Errorf("create metadata = %v, want unchanged plan %v", got, planModel.MetadataConfiguration)
		}
	})
}

func TestVectorTextSearchConfigSetFromSliceEmptyAndNil(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	nullSet, diags := vectorTextSearchConfigSetFromSlice(ctx, nil)
	requireNoDiagnostics(t, diags)
	if !nullSet.IsNull() {
		t.Errorf("nil slice must encode as null, got %v", nullSet)
	}

	emptySet, diags := vectorTextSearchConfigSetFromSlice(ctx, []vectorTextSearchConfigModel{})
	requireNoDiagnostics(t, diags)
	if emptySet.IsNull() || emptySet.IsUnknown() || len(emptySet.Elements()) != 0 {
		t.Errorf("empty slice must encode as a known empty set, got %v", emptySet)
	}
}

func TestSanitizeVectorIndexStringSet(t *testing.T) {
	t.Parallel()

	unknownSet, diags := sanitizeVectorIndexStringSet(types.SetUnknown(types.StringType))
	requireNoDiagnostics(t, diags)
	if !unknownSet.IsNull() {
		t.Errorf("unknown set must resolve to null, got %v", unknownSet)
	}

	nullSet, diags := sanitizeVectorIndexStringSet(types.SetNull(types.StringType))
	requireNoDiagnostics(t, diags)
	if !nullSet.IsNull() {
		t.Errorf("null set must stay null, got %v", nullSet)
	}

	known := stringSetFromSlice([]string{"private"})
	sanitized, diags := sanitizeVectorIndexStringSet(known)
	requireNoDiagnostics(t, diags)
	if !sanitized.Equal(known) {
		t.Errorf("known set changed: %v", sanitized)
	}

	empty := types.SetValueMust(types.StringType, []attr.Value{})
	sanitized, diags = sanitizeVectorIndexStringSet(empty)
	requireNoDiagnostics(t, diags)
	if sanitized.IsNull() || sanitized.IsUnknown() || len(sanitized.Elements()) != 0 {
		t.Errorf("known empty set must stay known empty, got %v", sanitized)
	}

	withUnknown := types.SetValueMust(types.StringType, []attr.Value{
		types.StringValue("private"),
		types.StringUnknown(),
	})
	sanitized, diags = sanitizeVectorIndexStringSet(withUnknown)
	requireNoDiagnostics(t, diags)
	if !sanitized.Equal(known) {
		t.Errorf("unknown member should be dropped, got %v", sanitized)
	}

	wrongElements := types.SetValueMust(types.Int64Type, []attr.Value{types.Int64Value(7)})
	sanitized, diags = sanitizeVectorIndexStringSet(wrongElements)
	requireNoDiagnostics(t, diags)
	if sanitized.IsNull() || sanitized.IsUnknown() || len(sanitized.Elements()) != 0 {
		t.Errorf("non-string members should be dropped, got %v", sanitized)
	}
}

func TestUniqueVectorTextSearchKeysValidatorDescriptionAndSkips(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	v := uniqueVectorTextSearchKeysValidator{}
	if v.Description(ctx) == "" {
		t.Error("Description must not be empty")
	}
	if v.MarkdownDescription(ctx) != v.Description(ctx) {
		t.Errorf("MarkdownDescription = %q, want %q", v.MarkdownDescription(ctx), v.Description(ctx))
	}
	validate := func(value types.Set) diag.Diagnostics {
		resp := &validator.SetResponse{}
		v.ValidateSet(ctx, validator.SetRequest{
			Path:        path.Root("text_search_configurations"),
			ConfigValue: value,
		}, resp)
		return resp.Diagnostics
	}
	for _, value := range []types.Set{
		types.SetNull(vectorTextSearchConfigObjectType),
		types.SetUnknown(vectorTextSearchConfigObjectType),
		types.SetValueMust(types.StringType, []attr.Value{types.StringValue("not-an-object")}),
		types.SetValueMust(vectorTextSearchConfigObjectType, []attr.Value{
			types.ObjectNull(vectorTextSearchConfigAttrTypes),
		}),
		types.SetValueMust(vectorTextSearchConfigObjectType, []attr.Value{
			types.ObjectValueMust(vectorTextSearchConfigAttrTypes, map[string]attr.Value{
				"metadata_key": types.StringNull(),
				"language":     types.StringNull(),
				"status":       types.StringNull(),
			}),
			types.ObjectValueMust(vectorTextSearchConfigAttrTypes, map[string]attr.Value{
				"metadata_key": types.StringUnknown(),
				"language":     types.StringNull(),
				"status":       types.StringNull(),
			}),
		}),
		types.SetValueMust(types.ObjectType{AttrTypes: map[string]attr.Type{"metadata_key": types.BoolType}}, []attr.Value{
			types.ObjectValueMust(map[string]attr.Type{"metadata_key": types.BoolType}, map[string]attr.Value{
				"metadata_key": types.BoolValue(true),
			}),
		}),
	} {
		requireNoDiagnostics(t, validate(value))
	}
}

func TestVectorIndexObjectConversion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("metadata object rejects non-set fields", func(t *testing.T) {
		object := types.ObjectValueMust(map[string]attr.Type{
			"non_filterable_metadata_keys": types.StringType,
			"text_search_configurations":   vectorTextSearchConfigSetType,
		}, map[string]attr.Value{
			"non_filterable_metadata_keys": types.StringValue("not-a-set"),
			"text_search_configurations":   types.SetNull(vectorTextSearchConfigObjectType),
		})
		_, diags := vectorIndexMetadataFromObject(ctx, object)
		assertErrorDiagnostic(t, diags, "Unexpected metadata_configuration type", "non_filterable_metadata_keys")
	})

	t.Run("metadata object rejects non-set text configurations", func(t *testing.T) {
		object := types.ObjectValueMust(map[string]attr.Type{
			"non_filterable_metadata_keys": types.SetType{ElemType: types.StringType},
			"text_search_configurations":   types.StringType,
		}, map[string]attr.Value{
			"non_filterable_metadata_keys": types.SetNull(types.StringType),
			"text_search_configurations":   types.StringValue("not-a-set"),
		})
		_, diags := vectorIndexMetadataFromObject(ctx, object)
		assertErrorDiagnostic(t, diags, "Unexpected metadata_configuration type", "text_search_configurations")
	})

	t.Run("encryption object rejects wrong sse_type and kms_key_arn types", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			attrTypes  map[string]attr.Type
			values     map[string]attr.Value
			wantDetail string
		}{
			{
				name: "sse_type",
				attrTypes: map[string]attr.Type{
					"sse_type":    types.BoolType,
					"kms_key_arn": types.StringType,
				},
				values: map[string]attr.Value{
					"sse_type":    types.BoolValue(true),
					"kms_key_arn": types.StringNull(),
				},
				wantDetail: "sse_type",
			},
			{
				name: "kms_key_arn",
				attrTypes: map[string]attr.Type{
					"sse_type":    types.StringType,
					"kms_key_arn": types.BoolType,
				},
				values: map[string]attr.Value{
					"sse_type":    types.StringNull(),
					"kms_key_arn": types.BoolValue(true),
				},
				wantDetail: "kms_key_arn",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				object := types.ObjectValueMust(tc.attrTypes, tc.values)
				_, diags := vectorIndexEncryptionFromObject(object)
				assertErrorDiagnostic(t, diags, "Unexpected encryption_configuration type", tc.wantDetail)
			})
		}
	})

	t.Run("encoding resolves unknown fields to null", func(t *testing.T) {
		metadata := requireVectorIndexMetadataView(t, requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetUnknown(types.StringType),
		}))
		if metadata == nil || !metadata.NonFilterableMetadataKeys.IsNull() {
			t.Errorf("unknown metadata keys should encode as null: %+v", metadata)
		}
		encryption := requireVectorIndexEncryptionView(t, requireVectorIndexEncryptionObject(t, &vectorIndexEncryptionModel{
			SSEType:   types.StringUnknown(),
			KMSKeyARN: types.StringUnknown(),
		}))
		if encryption == nil || !encryption.SSEType.IsNull() || !encryption.KMSKeyARN.IsNull() {
			t.Errorf("unknown encryption fields should encode as null: %+v", encryption)
		}
	})

	t.Run("encoding sanitizes unknown nested text-search fields and non-filterable set members", func(t *testing.T) {
		keysWithUnknown := types.SetValueMust(types.StringType, []attr.Value{
			types.StringValue("private"),
			types.StringUnknown(),
		})
		object := requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: keysWithUnknown,
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{
				{MetadataKey: types.StringValue("kept"), Language: types.StringUnknown(), Status: types.StringUnknown()},
				{MetadataKey: types.StringUnknown(), Language: types.StringValue("en")},
			}),
		})
		metadata := requireVectorIndexMetadataView(t, object)
		if metadata == nil {
			t.Fatal("metadata unexpectedly nil")
		}
		keys := stringSliceFromSet(ctx, metadata.NonFilterableMetadataKeys)
		if len(keys) != 1 || keys[0] != "private" {
			t.Errorf("non_filterable_metadata_keys = %v, want [private]", keys)
		}
		fields := requireVectorTextSearchConfigFields(t, metadata.TextSearchConfigurations)
		if len(fields) != 1 || fields[0].MetadataKey.ValueString() != "kept" {
			t.Fatalf("fields = %+v, want only kept entry", fields)
		}
		if !fields[0].Language.IsNull() || !fields[0].Status.IsNull() {
			t.Errorf("unknown language/status should resolve to null: %+v", fields[0])
		}
	})

	t.Run("known empty sets encode as known empty sets", func(t *testing.T) {
		object := requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetValueMust(types.StringType, []attr.Value{}),
			TextSearchConfigurations:  types.SetValueMust(vectorTextSearchConfigObjectType, []attr.Value{}),
		})
		metadata := requireVectorIndexMetadataView(t, object)
		if metadata == nil {
			t.Fatal("metadata unexpectedly nil")
		}
		if metadata.NonFilterableMetadataKeys.IsNull() || metadata.NonFilterableMetadataKeys.IsUnknown() ||
			len(metadata.NonFilterableMetadataKeys.Elements()) != 0 {
			t.Errorf("non_filterable_metadata_keys = %v, want known empty set", metadata.NonFilterableMetadataKeys)
		}
		if metadata.TextSearchConfigurations.IsNull() || metadata.TextSearchConfigurations.IsUnknown() ||
			len(metadata.TextSearchConfigurations.Elements()) != 0 {
			t.Errorf("text_search_configurations = %v, want known empty set", metadata.TextSearchConfigurations)
		}
	})

	t.Run("reordered sets encode as equal objects", func(t *testing.T) {
		fields := []vectorTextSearchConfigModel{
			{MetadataKey: types.StringValue("body"), Language: types.StringValue("en"), Status: types.StringNull()},
			{MetadataKey: types.StringValue("title"), Language: types.StringNull(), Status: types.StringValue("ACTIVE")},
		}
		reordered := []vectorTextSearchConfigModel{fields[1], fields[0]}
		objectOne := requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: stringSetFromSlice([]string{"alpha", "beta"}),
			TextSearchConfigurations:  requireVectorTextSearchConfigSet(t, fields),
		})
		objectTwo := requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: stringSetFromSlice([]string{"beta", "alpha"}),
			TextSearchConfigurations:  requireVectorTextSearchConfigSet(t, reordered),
		})
		if !objectOne.Equal(objectTwo) {
			t.Errorf("reordered sets produced unequal objects:\none:  %v\ntwo: %v", objectOne, objectTwo)
		}
	})
}

func TestVectorIndexResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("create: creates then reads back the index", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodPost, "/CreateIndex", http.StatusOK, `{"indexArn":"`+testVectorIndexARN+`"}`),
			vectorRoute(http.MethodPost, "/GetIndex", http.StatusOK, testVectorIndexJSON),
		)...)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)

		resp := h.create(vectorIndexCreatePlan())

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("id"), "vectors-a/idx-1")
		assertStateString(t, resp.State, path.Root("arn"), testVectorIndexARN)
		assertStateString(t, resp.State, path.Root("creation_time"), "2023-11-14T22:13:20Z")
		assertStateString(t, resp.State, path.Root("index_mode"), "ENHANCED")
		assertStateString(t, resp.State, path.Root("data_type"), "float32")
		lines := operationLines(recorder.snapshot())
		if len(lines) != 2 || !strings.Contains(lines[0], "POST /CreateIndex") ||
			!strings.Contains(lines[1], "POST /GetIndex") {
			t.Errorf("create requests = %v", lines)
		}
	})

	t.Run("create: unknown optional objects in the plan decode and resolve to null", func(t *testing.T) {
		serverIndex := `{"index":{"vectorBucketName":"vectors-a","indexName":"idx-1","indexArn":"` +
			testVectorIndexARN + `","creationTime":1700000000.0,"dataType":"float32","dimension":128,` +
			`"distanceMetric":"cosine","indexMode":"ENHANCED"}}`
		server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"version":"refs/tags/1.1.0"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/CreateIndex" {
				_, _ = io.WriteString(w, `{"indexArn":"`+testVectorIndexARN+`"}`)
				return
			}
			_, _ = io.WriteString(w, serverIndex)
		})
		client := httptestClient(t, server)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)
		plan := vectorIndexCreatePlan()
		if !plan.MetadataConfiguration.IsUnknown() || !plan.EncryptionConfiguration.IsUnknown() {
			t.Fatal("test plan must carry unknown optional objects like an omitted Optional+Computed block")
		}

		resp := h.create(plan)

		requireNoDiagnostics(t, resp.Diagnostics)
		var got vectorIndexModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		if !got.MetadataConfiguration.IsNull() || !got.EncryptionConfiguration.IsNull() {
			t.Errorf("unknown optional objects should resolve to null, got %+v / %+v",
				got.MetadataConfiguration, got.EncryptionConfiguration)
		}
		if got.DataType.ValueString() != "float32" || got.IndexMode.ValueString() != "ENHANCED" {
			t.Errorf("data_type/index_mode = %v / %v", got.DataType, got.IndexMode)
		}
	})

	t.Run("create: request body carries metadata, encryption and float32 default", func(t *testing.T) {
		var bodies [][]byte
		server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"version":"refs/tags/1.1.0"}`)
				return
			}
			body, _ := io.ReadAll(r.Body)
			bodies = append(bodies, body)
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/CreateIndex" {
				_, _ = io.WriteString(w, `{"indexArn":"`+testVectorIndexARN+`"}`)
				return
			}
			_, _ = io.WriteString(w, testVectorIndexJSON)
		})
		client := httptestClient(t, server)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)
		plan := vectorIndexCreatePlan()
		plan.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: stringSetFromSlice([]string{"private"}),
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{{
				MetadataKey: types.StringValue("body"),
				Language:    types.StringValue("en"),
			}}),
		})
		plan.EncryptionConfiguration = requireVectorIndexEncryptionObject(t, &vectorIndexEncryptionModel{
			SSEType:   types.StringValue("AES256"),
			KMSKeyARN: types.StringNull(),
		})

		resp := h.create(plan)

		requireNoDiagnostics(t, resp.Diagnostics)
		if len(bodies) != 2 {
			t.Fatalf("expected CreateIndex and GetIndex bodies, got %d", len(bodies))
		}
		var create map[string]any
		if err := json.Unmarshal(bodies[0], &create); err != nil {
			t.Fatalf("decode CreateIndex body: %v", err)
		}
		if create["dataType"] != "float32" {
			t.Errorf("dataType = %v, want float32 default", create["dataType"])
		}
		if create["metadataConfiguration"] == nil || create["encryptionConfiguration"] == nil {
			t.Errorf("optional blocks missing from CreateIndex body: %s", bodies[0])
		}
	})

	t.Run("create: explicit empty metadata sets round-trip in state", func(t *testing.T) {
		serverIndex := `{"index":{"vectorBucketName":"vectors-a","indexName":"idx-1","indexArn":"` +
			testVectorIndexARN + `","creationTime":1700000000.0,"dataType":"float32","dimension":128,` +
			`"distanceMetric":"cosine","indexMode":"ENHANCED"}}`
		server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"version":"refs/tags/1.1.0"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/CreateIndex" {
				_, _ = io.WriteString(w, `{"indexArn":"`+testVectorIndexARN+`"}`)
				return
			}
			_, _ = io.WriteString(w, serverIndex)
		})
		client := httptestClient(t, server)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)
		plan := vectorIndexCreatePlan()
		plan.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetValueMust(types.StringType, []attr.Value{}),
			TextSearchConfigurations:  types.SetValueMust(vectorTextSearchConfigObjectType, []attr.Value{}),
		})

		resp := h.create(plan)

		requireNoDiagnostics(t, resp.Diagnostics)
		var got vectorIndexModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		metadata := requireVectorIndexMetadataView(t, got.MetadataConfiguration)
		if metadata == nil {
			t.Fatal("explicit empty metadata_configuration was dropped from state")
		}
		if metadata.NonFilterableMetadataKeys.IsNull() || metadata.NonFilterableMetadataKeys.IsUnknown() ||
			len(metadata.NonFilterableMetadataKeys.Elements()) != 0 {
			t.Errorf("non_filterable_metadata_keys = %v, want known empty set", metadata.NonFilterableMetadataKeys)
		}
		if metadata.TextSearchConfigurations.IsNull() || metadata.TextSearchConfigurations.IsUnknown() ||
			len(metadata.TextSearchConfigurations.Elements()) != 0 {
			t.Errorf("text_search_configurations = %v, want known empty set", metadata.TextSearchConfigurations)
		}
	})

	t.Run("create: preserves omitted language, metadata and encryption round-trip", func(t *testing.T) {
		serverIndex := `{"index":{"vectorBucketName":"vectors-a","indexName":"idx-1","indexArn":"` +
			testVectorIndexARN + `","creationTime":1700000000.0,"dataType":"float32","dimension":128,` +
			`"distanceMetric":"cosine","metadataConfiguration":{"nonFilterableMetadataKeys":["private"],` +
			`"textSearchConfigurations":[{"metadataKey":"body","status":"ACTIVE"}]},"indexMode":"ENHANCED"}}`
		server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"version":"refs/tags/1.1.0"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/CreateIndex" {
				_, _ = io.WriteString(w, `{"indexArn":"`+testVectorIndexARN+`"}`)
				return
			}
			_, _ = io.WriteString(w, serverIndex)
		})
		client := httptestClient(t, server)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)
		plan := vectorIndexCreatePlan()
		plan.MetadataConfiguration = requireVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: stringSetFromSlice([]string{"private"}),
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{{
				MetadataKey: types.StringValue("body"),
				Language:    types.StringValue("en"),
				Status:      types.StringUnknown(),
			}}),
		})
		plan.EncryptionConfiguration = requireVectorIndexEncryptionObject(t, &vectorIndexEncryptionModel{
			SSEType:   types.StringValue("AES256"),
			KMSKeyARN: types.StringNull(),
		})

		resp := h.create(plan)

		requireNoDiagnostics(t, resp.Diagnostics)
		var got vectorIndexModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		metadata := requireVectorIndexMetadataView(t, got.MetadataConfiguration)
		if metadata == nil {
			t.Fatal("metadata_configuration loss after apply")
		}
		field := requireVectorTextSearchFieldByKey(t, requireVectorTextSearchConfigFields(t, metadata.TextSearchConfigurations), "body")
		if field.Language.ValueString() != "en" {
			t.Errorf("configured language en was not preserved: %+v", field)
		}
		if field.Status.ValueString() != "ACTIVE" {
			t.Errorf("server status was not stored: %+v", field)
		}
		encryption := requireVectorIndexEncryptionView(t, got.EncryptionConfiguration)
		if encryption == nil || encryption.SSEType.ValueString() != "AES256" {
			t.Errorf("configured encryption block was not preserved: %+v", encryption)
		}
		if got.DataType.ValueString() != "float32" || got.IndexMode.ValueString() != "ENHANCED" {
			t.Errorf("data_type/index_mode = %v / %v", got.DataType, got.IndexMode)
		}
	})

	t.Run("create: old server refused before any request", func(t *testing.T) {
		client, recorder := routedClient(t, vectorTestRoutes("refs/tags/1.0.7")...)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)
		plan := vectorIndexCreatePlan()

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating vector index", "requires RustFS 1.1.0 or later")
		assertDiagnosticDetail(t, resp.Diagnostics, "1.0.7")
		assertDiagnosticDetail(t, resp.Diagnostics, "POST /CreateIndex")
		if lines := operationLines(recorder.snapshot()); len(lines) != 0 {
			t.Errorf("version-gated create sent requests: %v", lines)
		}
		h.assertNoPartialState(resp, plan)
	})

	t.Run("create: invalid input writes no state and sends no request", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes()...)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)
		plan := vectorIndexCreatePlan()
		plan.MetadataConfiguration = rawVectorIndexMetadataObject(t, &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.SetNull(types.StringType),
			TextSearchConfigurations: requireVectorTextSearchConfigSet(t, []vectorTextSearchConfigModel{{
				MetadataKey: types.StringUnknown(),
			}}),
		})

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid vector index configuration", "known metadata_key")
		if lines := operationLines(recorder.snapshot()); len(lines) != 0 {
			t.Errorf("invalid config sent requests: %v", lines)
		}
	})

	createFailureCases := []struct {
		name       string
		routes     []requestRoute
		wantDetail []string
	}{
		{
			name: "validation field list is surfaced",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/CreateIndex", http.StatusBadRequest,
				vectorErrorBody("ValidationException", "Value must be between 1 and 4096",
					map[string]string{"path": "dimension", "message": "Value must be between 1 and 4096"}))),
			wantDetail: []string{"Could not create vector index idx-1 in vector bucket vectors-a: ", "ValidationException", `"path":"dimension"`},
		},
		{
			name: "conflict is surfaced",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/CreateIndex", http.StatusConflict,
				vectorErrorBody("ConflictException", "Vector Index changed"))),
			wantDetail: []string{"ConflictException", "Vector Index changed"},
		},
		{
			name: "kill switch 503 carries the hint",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/CreateIndex", http.StatusServiceUnavailable,
				vectorErrorBody("ServiceUnavailableException", "Vector service is unavailable"))),
			wantDetail: []string{"ServiceUnavailableException", "RUSTFS_S3VECTORS_ENABLE"},
		},
		{
			name: "create succeeds but read-back fails writes no state",
			routes: vectorRoutes(
				vectorRoute(http.MethodPost, "/CreateIndex", http.StatusOK, `{"indexArn":"`+testVectorIndexARN+`"}`),
				vectorRoute(http.MethodPost, "/GetIndex", http.StatusForbidden, vectorErrorBody("AccessDeniedException", "denied")),
			),
			wantDetail: []string{"was created with ARN " + testVectorIndexARN, "reading it back failed", "AccessDeniedException"},
		},
	}
	for _, tc := range createFailureCases {
		t.Run("create: "+tc.name, func(t *testing.T) {
			client, _ := routedClient(t, tc.routes...)
			h := newCRUDHarness(t, NewVectorIndexResource(), client)
			plan := vectorIndexCreatePlan()

			resp := h.create(plan)

			assertErrorDiagnostic(t, resp.Diagnostics, "Error creating vector index", tc.wantDetail[0])
			for _, want := range tc.wantDetail[1:] {
				assertDiagnosticDetail(t, resp.Diagnostics, want)
			}
			h.assertNoPartialState(resp, plan)
		})
	}

	readCases := []struct {
		name        string
		routes      []requestRoute
		wantRemoved bool
		wantSummary string
		wantDetail  string
	}{
		{
			name: "missing index is removed from state",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/GetIndex", http.StatusNotFound,
				vectorErrorBody("NotFoundException", "Vector index does not exist"))),
			wantRemoved: true,
		},
		{
			name:   "existing index mirrors the server",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/GetIndex", http.StatusOK, testVectorIndexJSON)),
		},
		{
			name: "server error keeps state",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/GetIndex", http.StatusForbidden,
				vectorErrorBody("AccessDeniedException", "denied"))),
			wantSummary: "Error reading vector index",
			wantDetail:  "Could not read vector index idx-1 in vector bucket vectors-a: ",
		},
	}
	for _, tc := range readCases {
		t.Run("read: "+tc.name, func(t *testing.T) {
			client, _ := routedClient(t, tc.routes...)
			h := newCRUDHarness(t, NewVectorIndexResource(), client)

			resp := h.read(vectorIndexStateModel())

			if tc.wantRemoved {
				requireNoDiagnostics(t, resp.Diagnostics)
				assertStateRemoved(t, resp.State)
				return
			}
			if tc.wantSummary == "" {
				requireNoDiagnostics(t, resp.Diagnostics)
				assertStateString(t, resp.State, path.Root("arn"), testVectorIndexARN)
				assertStateString(t, resp.State, path.Root("index_mode"), "ENHANCED")
				return
			}
			assertErrorDiagnostic(t, resp.Diagnostics, tc.wantSummary, tc.wantDetail)
			assertStatePresent(t, resp.State)
		})
	}

	t.Run("delete: missing index is not an error", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(vectorRoute(http.MethodPost, "/DeleteIndex", http.StatusNotFound,
			vectorErrorBody("NotFoundException", "Vector index does not exist")))...)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)

		resp := h.delete(vectorIndexStateModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		recorder.assertRequest(t, "POST /DeleteIndex")
	})

	t.Run("delete: success", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(vectorRoute(http.MethodPost, "/DeleteIndex", http.StatusOK, ""))...)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)

		resp := h.delete(vectorIndexStateModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		recorder.assertRequest(t, "POST /DeleteIndex")
	})

	t.Run("delete: server error is reported", func(t *testing.T) {
		client, _ := routedClient(t, vectorRoutes(vectorRoute(http.MethodPost, "/DeleteIndex", http.StatusConflict,
			vectorErrorBody("ConflictException", "Vector Index changed")))...)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)

		resp := h.delete(vectorIndexStateModel())

		assertErrorDiagnostic(t, resp.Diagnostics, "Error deleting vector index",
			"Could not delete vector index idx-1 in vector bucket vectors-a: ")
		assertDiagnosticDetail(t, resp.Diagnostics, "ConflictException")
	})

	t.Run("update: writes the plan back without an API call", func(t *testing.T) {
		client, recorder := routedClient(t)
		h := newCRUDHarness(t, NewVectorIndexResource(), client)

		plan := vectorIndexStateModel()
		state := vectorIndexStateModel()
		state.Dimension = types.Int64Value(64)

		resp := h.update(plan, state)

		requireNoDiagnostics(t, resp.Diagnostics)
		var got vectorIndexModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		if got.Dimension.ValueInt64() != 128 {
			t.Errorf("update should write the plan's dimension 128, got %d", got.Dimension.ValueInt64())
		}
		if len(recorder.snapshot()) != 0 {
			t.Errorf("update must not call the API, saw %v", recorder.snapshot())
		}
	})

	t.Run("configure: rejects foreign provider data", func(t *testing.T) {
		h := newCRUDHarness(t, NewVectorIndexResource(), cannedClient(t, http.StatusOK, ""))

		resp := h.configure("not-a-client")

		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
	})
}

func TestVectorIndexImportState(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		importID    string
		wantBucket  string
		wantName    string
		wantSummary string
		wantDetail  string
	}{
		{
			name:       "valid composite ID",
			importID:   "vectors-a/idx-1",
			wantBucket: "vectors-a",
			wantName:   "idx-1",
		},
		{
			name:        "missing separator is rejected",
			importID:    "vectors-a",
			wantSummary: "Invalid import ID",
			wantDetail:  "<vector_bucket>/<index_name>",
		},
		{
			name:        "empty bucket is rejected",
			importID:    "/idx-1",
			wantSummary: "Invalid import ID",
			wantDetail:  "<vector_bucket>/<index_name>",
		},
		{
			name:        "empty index is rejected",
			importID:    "vectors-a/",
			wantSummary: "Invalid import ID",
			wantDetail:  "<vector_bucket>/<index_name>",
		},
		{
			name:        "extra separator is rejected",
			importID:    "vectors-a/idx-1/extra",
			wantSummary: "Invalid import ID",
			wantDetail:  "<vector_bucket>/<index_name>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := NewVectorIndexResource()
			sch := resourceSchemaOf(t, r)
			resp := &resource.ImportStateResponse{State: resourceState(t, sch, vectorIndexStateModel())}
			importer, ok := r.(resource.ResourceWithImportState)
			if !ok {
				t.Fatal("resource does not implement resource.ResourceWithImportState")
			}
			importer.ImportState(context.Background(), resource.ImportStateRequest{ID: tc.importID}, resp)

			if tc.wantSummary != "" {
				assertErrorDiagnostic(t, resp.Diagnostics, tc.wantSummary, tc.wantDetail)
				return
			}
			requireNoDiagnostics(t, resp.Diagnostics)
			assertStateString(t, resp.State, path.Root("vector_bucket"), tc.wantBucket)
			assertStateString(t, resp.State, path.Root("name"), tc.wantName)
		})
	}
}
