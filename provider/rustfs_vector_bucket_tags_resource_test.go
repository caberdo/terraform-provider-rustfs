// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func vectorTagsState(t *testing.T, tags map[string]string) *vectorBucketTagsModel {
	return &vectorBucketTagsModel{
		VectorBucket: types.StringValue(testVectorBucketName),
		Id:           types.StringValue(testVectorBucketName),
		Tags:         testStringMapValue(t, tags),
	}
}

func vectorTagsCreatePlan(t *testing.T, tags map[string]string) *vectorBucketTagsModel {
	return &vectorBucketTagsModel{
		VectorBucket: types.StringValue(testVectorBucketName),
		Id:           types.StringUnknown(),
		Tags:         testStringMapValue(t, tags),
	}
}

func TestVectorBucketTagsResourceSchema(t *testing.T) {
	r := NewVectorBucketTagsResource()
	resp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	attrs := resp.Schema.GetAttributes()
	for _, name := range []string{"vector_bucket", "id", "tags"} {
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
	tags, ok := attrs["tags"].(schema.MapAttribute)
	if !ok || !tags.Required || tags.ElementType != types.StringType {
		t.Errorf("tags must be a required map of strings")
	}
	if !ok || len(tags.Validators) == 0 {
		t.Fatal("tags must carry a plan-time validator")
	}
	maxTags := map[string]string{}
	for i := 0; i < 50; i++ {
		maxTags[fmt.Sprintf("key-%d", i)] = "value"
	}
	tooManyTags := map[string]string{}
	for i := 0; i < 51; i++ {
		tooManyTags[fmt.Sprintf("key-%d", i)] = "value"
	}
	assertMapValidator(t, tags.Validators, testStringMapValue(t, maxTags), testStringMapValue(t, tooManyTags))
}

func assertMapValidator(t *testing.T, validators []validator.Map, valid, invalid types.Map) {
	t.Helper()
	rejected := func(value types.Map) bool {
		var resp validator.MapResponse
		for _, v := range validators {
			v.ValidateMap(context.Background(), validator.MapRequest{
				Path:        path.Root("tags"),
				ConfigValue: value,
			}, &resp)
		}
		return resp.Diagnostics.HasError()
	}
	if rejected(valid) {
		t.Error("map validator rejected a valid 50-entry tag map")
	}
	if !rejected(invalid) {
		t.Error("map validator accepted a 51-entry tag map")
	}
}

func TestVectorBucketTagsValidateConfig(t *testing.T) {
	t.Parallel()

	tooMany := map[string]string{}
	for i := 0; i < 51; i++ {
		tooMany[fmt.Sprintf("key-%d", i)] = "value"
	}
	cases := []struct {
		name        string
		tags        types.Map
		wantSummary string
		wantDetail  string
	}{
		{
			name: "valid tags pass",
			tags: testStringMapValue(t, map[string]string{
				"team name": "platform",
				"owner":     "a/b:c=d+e-f@g.h",
			}),
		},
		{
			name: "unknown map is not rejected",
			tags: types.MapUnknown(types.StringType),
		},
		{
			name:        "more than 50 tags is rejected",
			tags:        testStringMapValue(t, tooMany),
			wantSummary: "Invalid vector bucket tags",
			wantDetail:  "at most 50 entries",
		},
		{
			name:        "overlong tag key is rejected",
			tags:        testStringMapValue(t, map[string]string{strings.Repeat("k", 129): "value"}),
			wantSummary: "Invalid vector bucket tags",
			wantDetail:  "1 to 128 characters",
		},
		{
			name:        "empty tag key is rejected",
			tags:        testStringMapValue(t, map[string]string{"": "value"}),
			wantSummary: "Invalid vector bucket tags",
			wantDetail:  "1 to 128 characters",
		},
		{
			name:        "invalid tag key character is rejected",
			tags:        testStringMapValue(t, map[string]string{"bad?key": "value"}),
			wantSummary: "Invalid vector bucket tags",
			wantDetail:  "tag key",
		},
		{
			name:        "overlong tag value is rejected",
			tags:        testStringMapValue(t, map[string]string{"key": strings.Repeat("v", 257)}),
			wantSummary: "Invalid vector bucket tags",
			wantDetail:  "0 to 256 characters",
		},
		{
			name:        "invalid tag value character is rejected",
			tags:        testStringMapValue(t, map[string]string{"key": "bad?value"}),
			wantSummary: "Invalid vector bucket tags",
			wantDetail:  "value for tag key",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newCRUDHarness(t, NewVectorBucketTagsResource(), cannedClient(t, http.StatusOK, ""))
			resp := h.validateConfig(&vectorBucketTagsModel{
				VectorBucket: types.StringValue(testVectorBucketName),
				Id:           types.StringNull(),
				Tags:         tc.tags,
			})
			if tc.wantSummary == "" {
				requireNoDiagnostics(t, resp.Diagnostics)
				return
			}
			assertErrorDiagnostic(t, resp.Diagnostics, tc.wantSummary, tc.wantDetail)
		})
	}
}

func TestVectorBucketTagsResourceMetadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewVectorBucketTagsResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_vector_bucket_tags" {
		t.Errorf("expected rustfs_vector_bucket_tags, got %s", resp.TypeName)
	}
}

func TestVectorBucketTagsResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	desired := map[string]string{"same": "value", "new": "2"}

	t.Run("create: untags removed keys before tagging new ones", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{"tags":{"old":"1","same":"value"}}`),
			vectorRoute(http.MethodDelete, "/tags/", http.StatusOK, ""),
			vectorRoute(http.MethodPost, "/tags/", http.StatusOK, ""),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.create(vectorTagsCreatePlan(t, desired))

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("id"), testVectorBucketName)
		lines := operationLines(recorder.snapshot())
		if len(lines) != 3 {
			t.Fatalf("create requests = %v, want 3 (GET, DELETE, POST)", lines)
		}
		if !strings.Contains(lines[0], "GET /tags/") || !strings.Contains(lines[1], "DELETE /tags/") ||
			!strings.Contains(lines[2], "POST /tags/") {
			t.Errorf("create request order = %v, want GET, DELETE, POST", lines)
		}
	})

	t.Run("create: only tags when the bucket has no tags", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{}`),
			vectorRoute(http.MethodPost, "/tags/", http.StatusOK, ""),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.create(vectorTagsCreatePlan(t, desired))

		requireNoDiagnostics(t, resp.Diagnostics)
		lines := operationLines(recorder.snapshot())
		if len(lines) != 2 || !strings.Contains(lines[0], "GET /tags/") || !strings.Contains(lines[1], "POST /tags/") {
			t.Errorf("create requests = %v, want GET then POST", lines)
		}
	})

	t.Run("create: empty desired tags removes all existing tags", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{"tags":{"old":"1"}}`),
			vectorRoute(http.MethodDelete, "/tags/", http.StatusOK, ""),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.create(vectorTagsCreatePlan(t, map[string]string{}))

		requireNoDiagnostics(t, resp.Diagnostics)
		lines := operationLines(recorder.snapshot())
		if len(lines) != 2 || !strings.Contains(lines[1], "DELETE /tags/") {
			t.Errorf("create requests = %v, want GET then DELETE", lines)
		}
	})

	t.Run("create: old server refused before any request", func(t *testing.T) {
		client, recorder := routedClient(t, vectorTestRoutes("refs/tags/1.0.7")...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)
		plan := vectorTagsCreatePlan(t, desired)

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating vector bucket tags", "requires RustFS 1.1.0 or later")
		assertDiagnosticDetail(t, resp.Diagnostics, "1.0.7")
		if lines := operationLines(recorder.snapshot()); len(lines) != 0 {
			t.Errorf("version-gated create sent requests: %v", lines)
		}
		h.assertNoPartialState(resp, plan)
	})

	createFailures := []struct {
		name       string
		routes     []requestRoute
		wantDetail []string
	}{
		{
			name: "list tags missing bucket writes no state",
			routes: vectorRoutes(vectorRoute(http.MethodGet, "/tags/", http.StatusNotFound,
				vectorErrorBody("NotFoundException", "Vector bucket does not exist"))),
			wantDetail: []string{"Could not read tags for vector bucket vectors-a: ", "NotFoundException"},
		},
		{
			name: "untag failure writes no state",
			routes: vectorRoutes(
				vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{"tags":{"old":"1"}}`),
				vectorRoute(http.MethodDelete, "/tags/", http.StatusBadRequest, vectorErrorBody("ValidationException", "bad keys")),
			),
			wantDetail: []string{"Could not update tags for vector bucket vectors-a: ", "ValidationException"},
		},
		{
			name: "tag failure writes no state",
			routes: vectorRoutes(
				vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{}`),
				vectorRoute(http.MethodPost, "/tags/", http.StatusBadRequest, vectorErrorBody("ValidationException", "too many tags")),
			),
			wantDetail: []string{"Could not update tags for vector bucket vectors-a: ", "too many tags"},
		},
		{
			name: "kill switch 503 carries the hint",
			routes: vectorRoutes(vectorRoute(http.MethodGet, "/tags/", http.StatusServiceUnavailable,
				vectorErrorBody("ServiceUnavailableException", "Vector service is unavailable"))),
			wantDetail: []string{"ServiceUnavailableException", "RUSTFS_S3VECTORS_ENABLE"},
		},
	}
	for _, tc := range createFailures {
		t.Run("create: "+tc.name, func(t *testing.T) {
			client, _ := routedClient(t, tc.routes...)
			h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)
			plan := vectorTagsCreatePlan(t, desired)

			resp := h.create(plan)

			assertErrorDiagnostic(t, resp.Diagnostics, "Error creating vector bucket tags", tc.wantDetail[0])
			for _, want := range tc.wantDetail[1:] {
				assertDiagnosticDetail(t, resp.Diagnostics, want)
			}
			h.assertNoPartialState(resp, plan)
		})
	}

	t.Run("read: mirrors server tags", func(t *testing.T) {
		client, _ := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{"tags":{"team":"vector"}}`),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.read(vectorTagsState(t, map[string]string{"old": "value"}))

		requireNoDiagnostics(t, resp.Diagnostics)
		var got vectorBucketTagsModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		var tags map[string]string
		requireNoDiagnostics(t, got.Tags.ElementsAs(context.Background(), &tags, false))
		if len(tags) != 1 || tags["team"] != "vector" {
			t.Errorf("state tags = %v, want server tags", tags)
		}
		assertStateString(t, resp.State, path.Root("id"), testVectorBucketName)
	})

	t.Run("read: missing bucket removes state", func(t *testing.T) {
		client, _ := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusNotFound, vectorErrorBody("NotFoundException", "gone")),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.read(vectorTagsState(t, desired))

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateRemoved(t, resp.State)
	})

	t.Run("read: server error keeps state", func(t *testing.T) {
		client, _ := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusForbidden, vectorErrorBody("AccessDeniedException", "denied")),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.read(vectorTagsState(t, desired))

		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading vector bucket tags", "Could not read tags for vector bucket vectors-a: ")
		assertDiagnosticDetail(t, resp.Diagnostics, "AccessDeniedException")
		assertStatePresent(t, resp.State)
	})

	t.Run("update: applies the delta in place", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{"tags":{"old":"1","same":"value"}}`),
			vectorRoute(http.MethodDelete, "/tags/", http.StatusOK, ""),
			vectorRoute(http.MethodPost, "/tags/", http.StatusOK, ""),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.update(vectorTagsCreatePlan(t, desired), vectorTagsState(t, map[string]string{"old": "1", "same": "value"}))

		requireNoDiagnostics(t, resp.Diagnostics)
		lines := operationLines(recorder.snapshot())
		if len(lines) != 3 {
			t.Errorf("update requests = %v, want GET, DELETE, POST", lines)
		}
	})

	t.Run("update: list or write failure is reported", func(t *testing.T) {
		cases := []struct {
			name   string
			routes []requestRoute
			detail string
		}{
			{
				name: "list failure",
				routes: vectorRoutes(vectorRoute(http.MethodGet, "/tags/", http.StatusForbidden,
					vectorErrorBody("AccessDeniedException", "denied"))),
				detail: "Could not read tags for vector bucket vectors-a: ",
			},
			{
				name: "write failure",
				routes: vectorRoutes(
					vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{}`),
					vectorRoute(http.MethodPost, "/tags/", http.StatusForbidden, vectorErrorBody("AccessDeniedException", "denied")),
				),
				detail: "Could not update tags for vector bucket vectors-a: ",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				client, _ := routedClient(t, tc.routes...)
				h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

				resp := h.update(vectorTagsCreatePlan(t, desired), vectorTagsState(t, map[string]string{}))

				assertErrorDiagnostic(t, resp.Diagnostics, "Error updating vector bucket tags", tc.detail)
			})
		}
	})

	t.Run("delete: removes every current tag", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{"tags":{"a":"1","b":"2"}}`),
			vectorRoute(http.MethodDelete, "/tags/", http.StatusOK, ""),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.delete(vectorTagsState(t, desired))

		requireNoDiagnostics(t, resp.Diagnostics)
		lines := operationLines(recorder.snapshot())
		if len(lines) != 2 || !strings.Contains(lines[1], "DELETE /tags/") {
			t.Errorf("delete requests = %v, want GET then DELETE", lines)
		}
	})

	t.Run("delete: empty tags list is a no-op", func(t *testing.T) {
		client, recorder := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{}`),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.delete(vectorTagsState(t, desired))

		requireNoDiagnostics(t, resp.Diagnostics)
		lines := operationLines(recorder.snapshot())
		if len(lines) != 1 || !strings.Contains(lines[0], "GET /tags/") {
			t.Errorf("delete requests = %v, want only GET", lines)
		}
	})

	t.Run("delete: missing bucket is not an error", func(t *testing.T) {
		client, _ := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusNotFound, vectorErrorBody("NotFoundException", "gone")),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.delete(vectorTagsState(t, desired))

		requireNoDiagnostics(t, resp.Diagnostics)
	})

	t.Run("delete: untag NotFound is not an error", func(t *testing.T) {
		client, _ := routedClient(t, vectorRoutes(
			vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{"tags":{"a":"1"}}`),
			vectorRoute(http.MethodDelete, "/tags/", http.StatusNotFound, vectorErrorBody("NotFoundException", "gone")),
		)...)
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

		resp := h.delete(vectorTagsState(t, desired))

		requireNoDiagnostics(t, resp.Diagnostics)
	})

	t.Run("delete: failures are reported", func(t *testing.T) {
		cases := []struct {
			name   string
			routes []requestRoute
			detail string
		}{
			{
				name: "list failure",
				routes: vectorRoutes(vectorRoute(http.MethodGet, "/tags/", http.StatusForbidden,
					vectorErrorBody("AccessDeniedException", "denied"))),
				detail: "Could not read tags for vector bucket vectors-a: ",
			},
			{
				name: "untag failure",
				routes: vectorRoutes(
					vectorRoute(http.MethodGet, "/tags/", http.StatusOK, `{"tags":{"a":"1"}}`),
					vectorRoute(http.MethodDelete, "/tags/", http.StatusForbidden, vectorErrorBody("AccessDeniedException", "denied")),
				),
				detail: "Could not remove tags from vector bucket vectors-a: ",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				client, _ := routedClient(t, tc.routes...)
				h := newCRUDHarness(t, NewVectorBucketTagsResource(), client)

				resp := h.delete(vectorTagsState(t, desired))

				assertErrorDiagnostic(t, resp.Diagnostics, "Error deleting vector bucket tags", tc.detail)
			})
		}
	})

	t.Run("configure: rejects foreign provider data", func(t *testing.T) {
		h := newCRUDHarness(t, NewVectorBucketTagsResource(), cannedClient(t, http.StatusOK, ""))

		resp := h.configure("not-a-client")

		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
	})
}

func TestVectorBucketTagsResourceImportState(t *testing.T) {
	t.Parallel()

	r := NewVectorBucketTagsResource()
	sch := resourceSchemaOf(t, r)
	resp := &resource.ImportStateResponse{State: resourceState(t, sch, vectorBucketTagsModel{Tags: types.MapNull(types.StringType)})}
	importer, ok := r.(resource.ResourceWithImportState)
	if !ok {
		t.Fatal("resource does not implement resource.ResourceWithImportState")
	}
	importer.ImportState(context.Background(), resource.ImportStateRequest{ID: "vectors-a"}, resp)

	requireNoDiagnostics(t, resp.Diagnostics)
	assertStateString(t, resp.State, path.Root("vector_bucket"), "vectors-a")
}
