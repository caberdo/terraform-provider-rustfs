// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	testVectorPolicyJSON = "{\n  \"Version\": \"2012-10-17\",\n  \"Statement\": []\n}"
	testVectorBucketName = "vectors-a"
)

func vectorPolicyState() *vectorBucketPolicyModel {
	return &vectorBucketPolicyModel{
		VectorBucket: types.StringValue(testVectorBucketName),
		Id:           types.StringValue(testVectorBucketName),
		Policy:       types.StringValue(testVectorPolicyJSON),
	}
}

func vectorPolicyCreatePlan(policy string) *vectorBucketPolicyModel {
	return &vectorBucketPolicyModel{
		VectorBucket: types.StringValue(testVectorBucketName),
		Id:           types.StringUnknown(),
		Policy:       types.StringValue(policy),
	}
}

func TestVectorBucketPolicyResourceSchema(t *testing.T) {
	r := NewVectorBucketPolicyResource()
	resp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	attrs := resp.Schema.GetAttributes()
	for _, name := range []string{"vector_bucket", "id", "policy"} {
		if _, ok := attrs[name]; !ok {
			t.Errorf("missing schema attribute %q", name)
		}
		if attrs[name].GetDescription() == "" {
			t.Errorf("attribute %q has no description", name)
		}
	}
	bucket, ok := attrs["vector_bucket"].(schema.StringAttribute)
	if !ok || !bucket.Required || !hasRequiresReplace(bucket.PlanModifiers) {
		t.Errorf("vector_bucket must be required with RequiresReplace")
	}
	policy, ok := attrs["policy"].(schema.StringAttribute)
	if !ok || !policy.Required {
		t.Errorf("policy must be a required string attribute")
	}
}

func TestVectorBucketPolicyResourceMetadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewVectorBucketPolicyResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_vector_bucket_policy" {
		t.Errorf("expected rustfs_vector_bucket_policy, got %s", resp.TypeName)
	}
}

func TestVectorBucketPolicyValidateConfig(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		policy      types.String
		wantSummary string
		wantDetail  string
	}{
		{name: "valid JSON passes", policy: types.StringValue(`{"Version":"2012-10-17","Statement":[]}`)},
		{name: "unknown value is not rejected", policy: types.StringUnknown()},
		{
			name:        "malformed JSON is rejected at plan time",
			policy:      types.StringValue(`{"Version":`),
			wantSummary: "Invalid vector bucket policy",
			wantDetail:  "policy must be valid JSON",
		},
		{
			name:        "empty document is rejected",
			policy:      types.StringValue(""),
			wantSummary: "Invalid vector bucket policy",
			wantDetail:  "policy must be valid JSON",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newCRUDHarness(t, NewVectorBucketPolicyResource(), cannedClient(t, http.StatusOK, ""))
			resp := h.validateConfig(&vectorBucketPolicyModel{
				VectorBucket: types.StringValue(testVectorBucketName),
				Policy:       tc.policy,
			})
			if tc.wantSummary == "" {
				requireNoDiagnostics(t, resp.Diagnostics)
				return
			}
			assertErrorDiagnostic(t, resp.Diagnostics, tc.wantSummary, tc.wantDetail)
		})
	}
}

func TestVectorBucketPolicyResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("create: stores the server-returned policy document and sets id", func(t *testing.T) {
		serverPolicy := `{"Statement":[],"Version":"2012-10-17"}`
		client, recorder := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodPost, "/PutVectorBucketPolicy", http.StatusOK, ""),
			vectorRoute(http.MethodPost, "/GetVectorBucketPolicy", http.StatusOK, vectorPolicyResponse(serverPolicy)),
		)...)
		h := newCRUDHarness(t, NewVectorBucketPolicyResource(), client)

		resp := h.create(vectorPolicyCreatePlan(testVectorPolicyJSON))

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("vector_bucket"), testVectorBucketName)
		assertStateString(t, resp.State, path.Root("id"), testVectorBucketName)
		// The server reformatted the document; state must carry the server's
		// exact bytes rather than the configured spelling.
		assertStateString(t, resp.State, path.Root("policy"), serverPolicy)
		lines := operationLines(recorder.snapshot())
		if len(lines) != 2 || lines[0] != "POST /PutVectorBucketPolicy" || lines[1] != "POST /GetVectorBucketPolicy" {
			t.Errorf("create requests = %v, want PUT then GET", lines)
		}
	})

	t.Run("create: old server is refused before any request", func(t *testing.T) {
		client, recorder := routedClient(t, vectorTestRoutes("refs/tags/1.0.7")...)
		h := newCRUDHarness(t, NewVectorBucketPolicyResource(), client)
		plan := vectorPolicyCreatePlan(testVectorPolicyJSON)

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating vector bucket policy", "requires RustFS 1.1.0 or later")
		assertDiagnosticDetail(t, resp.Diagnostics, "1.0.7")
		if lines := operationLines(recorder.snapshot()); len(lines) != 0 {
			t.Errorf("version-gated create sent requests: %v", lines)
		}
		h.assertNoPartialState(resp, plan)
	})

	createFailureCases := []struct {
		name       string
		routes     []requestRoute
		wantDetail []string
	}{
		{
			name: "wildcard principal access denied",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/PutVectorBucketPolicy", http.StatusForbidden,
				vectorErrorBody("AccessDeniedException", "Wildcard principals are not allowed"))),
			wantDetail: []string{"AccessDeniedException", "Wildcard principals are not allowed"},
		},
		{
			name: "20 KiB validation field list is surfaced verbatim",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/PutVectorBucketPolicy", http.StatusBadRequest,
				vectorErrorBody("ValidationException", "Length must be between 1 and 20480",
					map[string]string{"path": "policy", "message": "Length must be between 1 and 20480"}))),
			wantDetail: []string{"ValidationException", `"path":"policy"`, "20480"},
		},
		{
			name: "kill switch 503 carries the hint",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/PutVectorBucketPolicy", http.StatusServiceUnavailable,
				vectorErrorBody("ServiceUnavailableException", "Vector service is unavailable"))),
			wantDetail: []string{"ServiceUnavailableException", "RUSTFS_S3VECTORS_ENABLE"},
		},
		{
			name: "read-back failure writes no state",
			routes: vectorRoutes(
				vectorRoute(http.MethodPost, "/PutVectorBucketPolicy", http.StatusOK, ""),
				vectorRoute(http.MethodPost, "/GetVectorBucketPolicy", http.StatusForbidden,
					vectorErrorBody("AccessDeniedException", "denied")),
			),
			wantDetail: []string{"reading the policy back failed", "AccessDeniedException"},
		},
		{
			name: "empty read-back writes no state",
			routes: vectorRoutes(
				vectorRoute(http.MethodPost, "/PutVectorBucketPolicy", http.StatusOK, ""),
				vectorRoute(http.MethodPost, "/GetVectorBucketPolicy", http.StatusOK, `{}`),
			),
			wantDetail: []string{"reading the policy back returned no policy"},
		},
	}
	for _, tc := range createFailureCases {
		t.Run("create: "+tc.name, func(t *testing.T) {
			client, _ := routedClient(t, tc.routes...)
			h := newCRUDHarness(t, NewVectorBucketPolicyResource(), client)
			plan := vectorPolicyCreatePlan(testVectorPolicyJSON)

			resp := h.create(plan)

			assertErrorDiagnostic(t, resp.Diagnostics, "Error creating vector bucket policy",
				"Could not set vector bucket policy on vectors-a: ")
			for _, want := range tc.wantDetail {
				assertDiagnosticDetail(t, resp.Diagnostics, want)
			}
			h.assertNoPartialState(resp, plan)
		})
	}

	readCases := []struct {
		name        string
		routes      []requestRoute
		wantRemoved bool
		wantPolicy  string
		wantSummary string
		wantDetail  string
	}{
		{
			name: "returns the exact server document",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/GetVectorBucketPolicy", http.StatusOK,
				`{"policy":"{\n  \"Version\": \"2012-10-17\",\n  \"Statement\": []\n}"}`)),
			wantPolicy: testVectorPolicyJSON,
		},
		{
			name: "absent policy is removed from state",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/GetVectorBucketPolicy", http.StatusNotFound,
				vectorErrorBody("NotFoundException", "The vector bucket policy does not exist"))),
			wantRemoved: true,
		},
		{
			name:        "empty policy document is removed from state",
			routes:      vectorRoutes(vectorRoute(http.MethodPost, "/GetVectorBucketPolicy", http.StatusOK, `{}`)),
			wantRemoved: true,
		},
		{
			name: "server error keeps state",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/GetVectorBucketPolicy", http.StatusForbidden,
				vectorErrorBody("AccessDeniedException", "denied"))),
			wantSummary: "Error reading vector bucket policy",
			wantDetail:  "Could not read vector bucket policy on vectors-a: ",
		},
	}
	for _, tc := range readCases {
		t.Run("read: "+tc.name, func(t *testing.T) {
			client, _ := routedClient(t, tc.routes...)
			h := newCRUDHarness(t, NewVectorBucketPolicyResource(), client)

			resp := h.read(vectorPolicyState())

			if tc.wantRemoved {
				requireNoDiagnostics(t, resp.Diagnostics)
				assertStateRemoved(t, resp.State)
				return
			}
			if tc.wantSummary == "" {
				requireNoDiagnostics(t, resp.Diagnostics)
				assertStateString(t, resp.State, path.Root("policy"), tc.wantPolicy)
				return
			}
			assertErrorDiagnostic(t, resp.Diagnostics, tc.wantSummary, tc.wantDetail)
			assertStatePresent(t, resp.State)
		})
	}

	t.Run("update: stores the server-returned replacement document", func(t *testing.T) {
		serverPolicy := `{"Statement":[{"Effect":"Allow"}],"Version":"2012-10-17"}`
		client, recorder := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodPost, "/PutVectorBucketPolicy", http.StatusOK, ""),
			vectorRoute(http.MethodPost, "/GetVectorBucketPolicy", http.StatusOK, vectorPolicyResponse(serverPolicy)),
		)...)
		h := newCRUDHarness(t, NewVectorBucketPolicyResource(), client)
		plan := vectorPolicyCreatePlan("{\n  \"Effect\": \"Allow\"\n}")

		resp := h.update(plan, vectorPolicyState())

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("policy"), serverPolicy)
		lines := operationLines(recorder.snapshot())
		if len(lines) != 2 || lines[0] != "POST /PutVectorBucketPolicy" || lines[1] != "POST /GetVectorBucketPolicy" {
			t.Errorf("update requests = %v, want PUT then GET", lines)
		}
	})

	t.Run("update: server rejection is reported", func(t *testing.T) {
		client, _ := routedClient(t, vectorRoutes(vectorRoute(http.MethodPost, "/PutVectorBucketPolicy", http.StatusBadRequest,
			vectorErrorBody("ValidationException", "invalid policy")))...)
		h := newCRUDHarness(t, NewVectorBucketPolicyResource(), client)
		plan := vectorPolicyCreatePlan(`{"invalid":true}`)

		resp := h.update(plan, vectorPolicyState())

		assertErrorDiagnostic(t, resp.Diagnostics, "Error updating vector bucket policy",
			"Could not set vector bucket policy on vectors-a: ")
		assertDiagnosticDetail(t, resp.Diagnostics, "ValidationException")
	})

	t.Run("update: read-back failure keeps the prior state", func(t *testing.T) {
		client, _ := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodPost, "/PutVectorBucketPolicy", http.StatusOK, ""),
			vectorRoute(http.MethodPost, "/GetVectorBucketPolicy", http.StatusForbidden,
				vectorErrorBody("AccessDeniedException", "denied")),
		)...)
		h := newCRUDHarness(t, NewVectorBucketPolicyResource(), client)
		plan := vectorPolicyCreatePlan(`{"Statement":[]}`)

		resp := h.update(plan, vectorPolicyState())

		assertErrorDiagnostic(t, resp.Diagnostics, "Error updating vector bucket policy",
			"Could not set vector bucket policy on vectors-a: reading the policy back failed")
		assertDiagnosticDetail(t, resp.Diagnostics, "AccessDeniedException")
		assertStateString(t, resp.State, path.Root("policy"), testVectorPolicyJSON)
	})

	deleteCases := []struct {
		name        string
		routes      []requestRoute
		wantSummary string
		wantDetail  string
	}{
		{
			name:   "deletes the policy",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/DeleteVectorBucketPolicy", http.StatusOK, "")),
		},
		{
			name: "already deleted policy is not an error",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/DeleteVectorBucketPolicy", http.StatusNotFound,
				vectorErrorBody("NotFoundException", "The vector bucket policy does not exist"))),
		},
		{
			name: "real server error is reported",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/DeleteVectorBucketPolicy", http.StatusForbidden,
				vectorErrorBody("AccessDeniedException", "denied"))),
			wantSummary: "Error deleting vector bucket policy",
			wantDetail:  "Could not remove vector bucket policy on vectors-a: ",
		},
	}
	for _, tc := range deleteCases {
		t.Run("delete: "+tc.name, func(t *testing.T) {
			client, _ := routedClient(t, tc.routes...)
			h := newCRUDHarness(t, NewVectorBucketPolicyResource(), client)

			resp := h.delete(vectorPolicyState())

			if tc.wantSummary == "" {
				requireNoDiagnostics(t, resp.Diagnostics)
				return
			}
			assertErrorDiagnostic(t, resp.Diagnostics, tc.wantSummary, tc.wantDetail)
			assertDiagnosticDetail(t, resp.Diagnostics, "AccessDeniedException")
		})
	}

	t.Run("configure: rejects foreign provider data", func(t *testing.T) {
		h := newCRUDHarness(t, NewVectorBucketPolicyResource(), cannedClient(t, http.StatusOK, ""))

		resp := h.configure("not-a-client")

		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
	})
}

func TestVectorBucketPolicyResourceImportState(t *testing.T) {
	t.Parallel()

	r := NewVectorBucketPolicyResource()
	sch := resourceSchemaOf(t, r)
	resp := &resource.ImportStateResponse{State: resourceState(t, sch, vectorBucketPolicyModel{})}
	importer, ok := r.(resource.ResourceWithImportState)
	if !ok {
		t.Fatal("resource does not implement resource.ResourceWithImportState")
	}
	importer.ImportState(context.Background(), resource.ImportStateRequest{ID: "vectors-a"}, resp)

	requireNoDiagnostics(t, resp.Diagnostics)
	assertStateString(t, resp.State, path.Root("vector_bucket"), "vectors-a")
}
