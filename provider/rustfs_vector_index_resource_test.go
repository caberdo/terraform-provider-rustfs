// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	testVectorIndexARN  = "arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/idx-1"
	testVectorIndexJSON = `{"index":{"vectorBucketName":"vectors-a","indexName":"idx-1","indexArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/idx-1","creationTime":1700000000.0,"dataType":"float32","dimension":128,"distanceMetric":"cosine","metadataConfiguration":{"nonFilterableMetadataKeys":["private"],"textSearchConfigurations":[{"metadataKey":"body","language":"en","status":"ACTIVE"}]},"encryptionConfiguration":{"sseType":"aws:kms","kmsKeyArn":"arn:aws:kms:us-east-1:123456789012:key/abc"},"indexMode":"ENHANCED"}}`
	testVectorIndexName = "idx-1"
)

func vectorIndexStateModel() *vectorIndexModel {
	return &vectorIndexModel{
		VectorBucket:   types.StringValue(testVectorBucketName),
		Name:           types.StringValue(testVectorIndexName),
		Id:             types.StringValue(testVectorBucketName + "/" + testVectorIndexName),
		Dimension:      types.Int64Value(128),
		DistanceMetric: types.StringValue("cosine"),
		DataType:       types.StringValue("float32"),
		ARN:            types.StringValue(testVectorIndexARN),
		CreationTime:   types.StringValue("2023-11-14T22:13:20Z"),
		IndexMode:      types.StringValue("ENHANCED"),
	}
}

func vectorIndexCreatePlan() *vectorIndexModel {
	return &vectorIndexModel{
		VectorBucket:   types.StringValue(testVectorBucketName),
		Name:           types.StringValue(testVectorIndexName),
		Id:             types.StringUnknown(),
		Dimension:      types.Int64Value(128),
		DistanceMetric: types.StringValue("cosine"),
		DataType:       types.StringUnknown(),
		ARN:            types.StringUnknown(),
		CreationTime:   types.StringUnknown(),
		IndexMode:      types.StringUnknown(),
	}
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
		if !ok || !attr.Required || !hasRequiresReplace(attr.PlanModifiers) {
			t.Errorf("%s must be a required string with RequiresReplace", name)
		}
	}
	distance, _ := attrs["distance_metric"].(schema.StringAttribute)
	assertStringEnumValidator(t, distance.Validators, "cosine", "manhattan")

	dimension, ok := attrs["dimension"].(schema.Int64Attribute)
	if !ok || !dimension.Required || len(dimension.PlanModifiers) == 0 || len(dimension.Validators) == 0 {
		t.Errorf("dimension must be a required validated int64 with RequiresReplace")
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
	if !ok || !metadata.Optional {
		t.Fatalf("metadata_configuration must be an optional SingleNestedAttribute")
	}
	metadataKeys, ok := metadata.Attributes["non_filterable_metadata_keys"].(schema.ListAttribute)
	if !ok || !metadataKeys.Optional || len(metadataKeys.Validators) == 0 {
		t.Error("non_filterable_metadata_keys must be an optional validated list")
	}
	textConfigs, ok := metadata.Attributes["text_search_configurations"].(schema.ListNestedAttribute)
	if !ok || !textConfigs.Optional {
		t.Fatal("text_search_configurations must be an optional ListNestedAttribute")
	}
	language, ok := textConfigs.NestedObject.Attributes["language"].(schema.StringAttribute)
	if !ok || !language.Optional {
		t.Error("language must be optional")
	}
	assertStringEnumValidator(t, language.Validators, "en", "xx")
	status, ok := textConfigs.NestedObject.Attributes["status"].(schema.StringAttribute)
	if !ok || !status.Computed {
		t.Error("status must be computed")
	}

	encryption, ok := attrs["encryption_configuration"].(schema.SingleNestedAttribute)
	if !ok || !encryption.Optional || !encryption.Computed {
		t.Fatalf("encryption_configuration must be Optional+Computed")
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
		keys, diags := types.ListValueFrom(ctx, types.StringType, []string{"private"})
		requireNoDiagnostics(t, diags)
		model := vectorIndexCreatePlan()
		model.DataType = types.StringValue("float32")
		model.MetadataConfiguration = &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: keys,
			TextSearchConfigurations: []vectorTextSearchConfigModel{{
				MetadataKey: types.StringValue("body"),
				Language:    types.StringValue("en"),
				Status:      types.StringValue("ACTIVE"), // server-assigned, must be dropped
			}},
		}
		model.EncryptionConfiguration = &vectorIndexEncryptionModel{
			SSEType:   types.StringValue("aws:kms"),
			KMSKeyARN: types.StringValue("arn:aws:kms:us-east-1:123456789012:key/abc"),
		}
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

	t.Run("null optional fields are skipped", func(t *testing.T) {
		model := vectorIndexCreatePlan()
		model.DataType = types.StringNull()
		model.MetadataConfiguration = &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.ListNull(types.StringType),
			TextSearchConfigurations: []vectorTextSearchConfigModel{{
				MetadataKey: types.StringValue("body"),
				Language:    types.StringNull(),
			}},
		}
		model.EncryptionConfiguration = &vectorIndexEncryptionModel{
			SSEType:   types.StringNull(),
			KMSKeyARN: types.StringNull(),
		}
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
		model.MetadataConfiguration = &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.ListNull(types.StringType),
			TextSearchConfigurations: []vectorTextSearchConfigModel{{
				MetadataKey: types.StringUnknown(),
			}},
		}
		if _, err := buildCreateVectorIndexInput(ctx, *model); err == nil ||
			!strings.Contains(err.Error(), "known metadata_key") {
			t.Errorf("expected unknown metadata_key error, got %v", err)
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
		if model.MetadataConfiguration == nil || model.MetadataConfiguration.TextSearchConfigurations[0].Status.ValueString() != "BUILDING" {
			t.Errorf("metadata = %+v", model.MetadataConfiguration)
		}
		if !model.MetadataConfiguration.TextSearchConfigurations[1].Language.IsNull() ||
			!model.MetadataConfiguration.TextSearchConfigurations[1].Status.IsNull() {
			t.Errorf("unset language/status should be null: %+v", model.MetadataConfiguration.TextSearchConfigurations[1])
		}
		if model.EncryptionConfiguration == nil || model.EncryptionConfiguration.KMSKeyARN.ValueString() == "" {
			t.Errorf("encryption = %+v", model.EncryptionConfiguration)
		}
	})

	t.Run("omitted server blocks become null and missing mode/data_type stay null", func(t *testing.T) {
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
		if model.MetadataConfiguration != nil || model.EncryptionConfiguration != nil {
			t.Errorf("omitted blocks should be nil: %+v / %+v", model.MetadataConfiguration, model.EncryptionConfiguration)
		}
		if !model.IndexMode.IsNull() {
			t.Errorf("index_mode should be null when server omits it, got %v", model.IndexMode)
		}
		if !model.DataType.IsNull() {
			t.Errorf("data_type should remain null when server omits it, got %v", model.DataType)
		}
	})

	t.Run("metadata without non-filterable keys leaves list null", func(t *testing.T) {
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
		if model.MetadataConfiguration == nil || !model.MetadataConfiguration.NonFilterableMetadataKeys.IsNull() {
			t.Errorf("non_filterable_metadata_keys = %+v, want null", model.MetadataConfiguration)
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
		keys, diags := types.ListValueFrom(context.Background(), types.StringType, []string{"private"})
		requireNoDiagnostics(t, diags)
		plan.MetadataConfiguration = &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: keys,
			TextSearchConfigurations: []vectorTextSearchConfigModel{{
				MetadataKey: types.StringValue("body"),
				Language:    types.StringValue("en"),
			}},
		}
		plan.EncryptionConfiguration = &vectorIndexEncryptionModel{
			SSEType:   types.StringValue("AES256"),
			KMSKeyARN: types.StringNull(),
		}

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
		plan.MetadataConfiguration = &vectorIndexMetadataModel{
			NonFilterableMetadataKeys: types.ListNull(types.StringType),
			TextSearchConfigurations: []vectorTextSearchConfigModel{{
				MetadataKey: types.StringUnknown(),
			}},
		}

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
			resp := &resource.ImportStateResponse{State: resourceState(t, sch, vectorIndexModel{})}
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
