// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	testVectorBucketCreatedJSON = `{"vectorBucket":{"vectorBucketName":"vectors-a","vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a","creationTime":1700000000.0}}`
	vectorBucketName            = "vectors-a"
)

func vectorBucketStateModel() *vectorBucketModel {
	return &vectorBucketModel{
		Name:      types.StringValue(vectorBucketName),
		Id:        types.StringValue(vectorBucketName),
		ARN:       types.StringValue("arn:aws:s3vectors:us-east-1::bucket/vectors-a"),
		CreatedAt: types.StringValue("2023-11-14T22:13:20Z"),
	}
}

func vectorBucketCreatePlan() *vectorBucketModel {
	return &vectorBucketModel{
		Name:      types.StringValue(vectorBucketName),
		Id:        types.StringUnknown(),
		ARN:       types.StringUnknown(),
		CreatedAt: types.StringUnknown(),
	}
}

func TestVectorBucketResourceSchema(t *testing.T) {
	r := NewVectorBucketResource()
	resp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	attrs := resp.Schema.GetAttributes()
	for _, name := range []string{"name", "id", "arn", "created_at"} {
		if _, ok := attrs[name]; !ok {
			t.Errorf("missing schema attribute %q", name)
		}
		if attrs[name].GetDescription() == "" {
			t.Errorf("attribute %q has no description", name)
		}
	}
	name, ok := attrs["name"].(schema.StringAttribute)
	if !ok || !name.Required {
		t.Fatalf("name must be a required string attribute")
	}
	if !hasRequiresReplace(name.PlanModifiers) {
		t.Error("name must carry RequiresReplace")
	}
	if len(name.Validators) == 0 {
		t.Error("name must carry a name validator")
	}
	for _, computed := range []string{"id", "arn", "created_at"} {
		attr, ok := attrs[computed].(schema.StringAttribute)
		if !ok || !attr.Computed {
			t.Errorf("%s must be a computed string attribute", computed)
		}
	}
}

func TestVectorBucketResourceMetadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewVectorBucketResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_vector_bucket" {
		t.Errorf("expected rustfs_vector_bucket, got %s", resp.TypeName)
	}
}

func TestVectorBucketResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("create: creates then reads back the bucket", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodPost, "/CreateVectorBucket", http.StatusOK, `{"vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a"}`),
			vectorRoute(http.MethodPost, "/GetVectorBucket", http.StatusOK, testVectorBucketCreatedJSON),
		)...)
		h := newCRUDHarness(t, NewVectorBucketResource(), client)

		resp := h.create(vectorBucketCreatePlan())

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("name"), vectorBucketName)
		assertStateString(t, resp.State, path.Root("id"), vectorBucketName)
		assertStateString(t, resp.State, path.Root("arn"), "arn:aws:s3vectors:us-east-1::bucket/vectors-a")
		assertStateString(t, resp.State, path.Root("created_at"), "2023-11-14T22:13:20Z")
		lines := operationLines(recorder.snapshot())
		if len(lines) != 2 || !strings.Contains(lines[0], "POST /CreateVectorBucket") ||
			!strings.Contains(lines[1], "POST /GetVectorBucket") {
			t.Errorf("create requests = %v", lines)
		}
	})

	t.Run("create: server-reported name mismatch is a clear diagnostic", func(t *testing.T) {
		const differentNameJSON = `{"vectorBucket":{"vectorBucketName":"vectors-b","vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-b","creationTime":1700000000.0}}`
		client, _ := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodPost, "/CreateVectorBucket", http.StatusOK, `{"vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a"}`),
			vectorRoute(http.MethodPost, "/GetVectorBucket", http.StatusOK, differentNameJSON),
		)...)
		h := newCRUDHarness(t, NewVectorBucketResource(), client)
		plan := vectorBucketCreatePlan()

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected vector bucket name", "vectors-a")
		assertDiagnosticDetail(t, resp.Diagnostics, "vectors-b")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("create: old server is refused before any request", func(t *testing.T) {
		client, recorder := routedClient(t, vectorTestRoutes("refs/tags/1.0.7")...)
		h := newCRUDHarness(t, NewVectorBucketResource(), client)
		plan := vectorBucketCreatePlan()

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating vector bucket", "requires RustFS 1.1.0 or later")
		assertDiagnosticDetail(t, resp.Diagnostics, "1.0.7")
		assertDiagnosticDetail(t, resp.Diagnostics, "POST /CreateVectorBucket")
		if lines := operationLines(recorder.snapshot()); len(lines) != 0 {
			t.Errorf("version-gated create sent requests: %v", lines)
		}
		h.assertNoPartialState(resp, plan)
	})

	createFailureCases := []struct {
		name        string
		routes      []requestRoute
		wantSummary string
		wantDetail  []string
	}{
		{
			name: "conflict awaiting retirement is surfaced verbatim",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/CreateVectorBucket", http.StatusConflict,
				vectorErrorBody("ConflictException", "vector bucket is being retired"))),
			wantSummary: "Error creating vector bucket",
			wantDetail:  []string{"Could not create vector bucket vectors-a: ", "ConflictException", "being retired"},
		},
		{
			name: "kill switch 503 carries the RUSTFS_S3VECTORS_ENABLE hint",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/CreateVectorBucket", http.StatusServiceUnavailable,
				vectorErrorBody("ServiceUnavailableException", "Vector service is unavailable"))),
			wantSummary: "Error creating vector bucket",
			wantDetail:  []string{"ServiceUnavailableException", "RUSTFS_S3VECTORS_ENABLE"},
		},
		{
			name: "create succeeds but read-back fails writes no state",
			routes: vectorRoutes(
				vectorRoute(http.MethodPost, "/CreateVectorBucket", http.StatusOK, `{"vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a"}`),
				vectorRoute(http.MethodPost, "/GetVectorBucket", http.StatusForbidden, vectorErrorBody("AccessDeniedException", "not allowed")),
			),
			wantSummary: "Error creating vector bucket",
			wantDetail:  []string{"was created with ARN arn:aws:s3vectors:us-east-1::bucket/vectors-a", "reading it back failed", "AccessDeniedException"},
		},
	}
	for _, tc := range createFailureCases {
		t.Run("create: "+tc.name, func(t *testing.T) {
			client, _ := routedClient(t, tc.routes...)
			h := newCRUDHarness(t, NewVectorBucketResource(), client)
			plan := vectorBucketCreatePlan()

			resp := h.create(plan)

			assertErrorDiagnostic(t, resp.Diagnostics, tc.wantSummary, tc.wantDetail[0])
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
			name: "missing bucket is removed from state",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/GetVectorBucket", http.StatusNotFound,
				vectorErrorBody("NotFoundException", "Vector bucket does not exist"))),
			wantRemoved: true,
		},
		{
			name:   "existing bucket mirrors the server",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/GetVectorBucket", http.StatusOK, testVectorBucketCreatedJSON)),
		},
		{
			name: "server error keeps state and names the failing call",
			routes: vectorRoutes(vectorRoute(http.MethodPost, "/GetVectorBucket", http.StatusForbidden,
				vectorErrorBody("AccessDeniedException", "denied"))),
			wantSummary: "Error reading vector bucket",
			wantDetail:  "Could not read vector bucket vectors-a: ",
		},
	}
	for _, tc := range readCases {
		t.Run("read: "+tc.name, func(t *testing.T) {
			client, _ := routedClient(t, tc.routes...)
			h := newCRUDHarness(t, NewVectorBucketResource(), client)

			resp := h.read(vectorBucketStateModel())

			if tc.wantRemoved {
				requireNoDiagnostics(t, resp.Diagnostics)
				assertStateRemoved(t, resp.State)
				return
			}
			if tc.wantSummary == "" {
				requireNoDiagnostics(t, resp.Diagnostics)
				assertStatePresent(t, resp.State)
				assertStateString(t, resp.State, path.Root("arn"), "arn:aws:s3vectors:us-east-1::bucket/vectors-a")
				assertStateString(t, resp.State, path.Root("created_at"), "2023-11-14T22:13:20Z")
				return
			}
			assertErrorDiagnostic(t, resp.Diagnostics, tc.wantSummary, tc.wantDetail)
			assertStatePresent(t, resp.State)
		})
	}

	t.Run("read: unparseable version still lets the request classify not found", func(t *testing.T) {
		client, _ := routedClient(t, vectorTestRoutes("nightly",
			vectorRoute(http.MethodPost, "/GetVectorBucket", http.StatusNotFound,
				vectorErrorBody("NotFoundException", "Vector bucket does not exist")),
		)...)
		h := newCRUDHarness(t, NewVectorBucketResource(), client)

		resp := h.read(vectorBucketStateModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateRemoved(t, resp.State)
	})

	t.Run("read: ARN selector canonicalizes name and id from the server", func(t *testing.T) {
		const bucketARN = "arn:aws:s3vectors:us-east-1::bucket/vectors-a"
		client, _ := routedClient(t, vectorRoutes(vectorRoute(http.MethodPost, "/GetVectorBucket",
			http.StatusOK, testVectorBucketCreatedJSON))...)
		h := newCRUDHarness(t, NewVectorBucketResource(), client)
		state := vectorBucketStateModel()
		state.Name = types.StringValue(bucketARN)
		state.Id = types.StringValue(bucketARN)

		resp := h.read(state)

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("name"), vectorBucketName)
		assertStateString(t, resp.State, path.Root("id"), vectorBucketName)
		assertStateString(t, resp.State, path.Root("arn"), bucketARN)
	})

	t.Run("delete: deleted bucket is a no-op", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(vectorRoute(http.MethodPost, "/DeleteVectorBucket", http.StatusNotFound,
			vectorErrorBody("NotFoundException", "Vector bucket does not exist")))...)
		h := newCRUDHarness(t, NewVectorBucketResource(), client)

		resp := h.delete(vectorBucketStateModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		recorder.assertRequest(t, "POST /DeleteVectorBucket")
	})

	t.Run("delete: success", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(vectorRoute(http.MethodPost, "/DeleteVectorBucket", http.StatusOK, ""))...)
		h := newCRUDHarness(t, NewVectorBucketResource(), client)

		resp := h.delete(vectorBucketStateModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		recorder.assertRequest(t, "POST /DeleteVectorBucket")
	})

	t.Run("delete: conflict and 503 are reported", func(t *testing.T) {
		cases := []struct {
			name       string
			route      requestRoute
			wantDetail string
		}{
			{
				name: "conflict",
				route: vectorRoute(http.MethodPost, "/DeleteVectorBucket", http.StatusConflict,
					vectorErrorBody("ConflictException", "indexes await maintenance retirement")),
				wantDetail: "ConflictException",
			},
			{
				name: "kill switch",
				route: vectorRoute(http.MethodPost, "/DeleteVectorBucket", http.StatusServiceUnavailable,
					vectorErrorBody("ServiceUnavailableException", "Vector service is unavailable")),
				wantDetail: "RUSTFS_S3VECTORS_ENABLE",
			},
			{
				name: "access denied",
				route: vectorRoute(http.MethodPost, "/DeleteVectorBucket", http.StatusForbidden,
					vectorErrorBody("AccessDeniedException", "denied")),
				wantDetail: "AccessDeniedException",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				client, _ := routedClient(t, vectorRoutes(tc.route)...)
				h := newCRUDHarness(t, NewVectorBucketResource(), client)

				resp := h.delete(vectorBucketStateModel())

				assertErrorDiagnostic(t, resp.Diagnostics, "Error deleting vector bucket", "Could not delete vector bucket vectors-a: ")
				assertDiagnosticDetail(t, resp.Diagnostics, tc.wantDetail)
			})
		}
	})

	t.Run("update: writes the plan back without an API call", func(t *testing.T) {
		client, recorder := routedClient(t)
		h := newCRUDHarness(t, NewVectorBucketResource(), client)

		resp := h.update(vectorBucketStateModel(), vectorBucketStateModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("name"), vectorBucketName)
		if len(recorder.snapshot()) != 0 {
			t.Errorf("update must not call the API, saw %v", recorder.snapshot())
		}
	})

	t.Run("configure: rejects foreign provider data", func(t *testing.T) {
		h := newCRUDHarness(t, NewVectorBucketResource(), cannedClient(t, http.StatusOK, ""))

		resp := h.configure("not-a-client")

		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
	})
}

func TestVectorBucketResourceImportState(t *testing.T) {
	t.Parallel()

	r := NewVectorBucketResource()
	sch := resourceSchemaOf(t, r)
	resp := &resource.ImportStateResponse{State: resourceState(t, sch, vectorBucketModel{})}
	importer, ok := r.(resource.ResourceWithImportState)
	if !ok {
		t.Fatal("resource does not implement resource.ResourceWithImportState")
	}
	importer.ImportState(context.Background(), resource.ImportStateRequest{ID: "vectors-a"}, resp)

	requireNoDiagnostics(t, resp.Diagnostics)
	assertStateString(t, resp.State, path.Root("name"), "vectors-a")
}
