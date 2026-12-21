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
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	s3TableTestARN     = "arn:aws:s3tables:us-east-1:123456789012:bucket/my-table"
	s3TableTestSummary = `{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/my-table",` +
		`"name":"my-table","ownerAccountId":"123456789012","createdAt":"2026-11-02T10:15:30Z"}`
	s3TableHealthBody = `{"version":"1.1.0"}`
)

func s3TableHealthRoute() requestRoute {
	return requestRoute{
		method:       http.MethodGet,
		pathContains: "/healthinfo",
		status:       http.StatusOK,
		body:         s3TableHealthBody,
	}
}

func TestS3TableBucketResourceSchema(t *testing.T) {
	sch := resourceSchemaOf(t, NewS3TableBucketResource())

	for _, want := range []string{"name", "arn", "created_at", "owner_account_id"} {
		attr, ok := sch.Attributes[want]
		if !ok {
			t.Errorf("missing attribute %q", want)
			continue
		}
		if attr.GetDescription() == "" {
			t.Errorf("attribute %q has no description", want)
		}
	}
	name, ok := sch.Attributes["name"].(schema.StringAttribute)
	if !ok || !name.Required {
		t.Fatalf("name must be a required string: %#v", sch.Attributes["name"])
	}
	if !hasRequiresReplace(name.PlanModifiers) {
		t.Error("name must carry RequiresReplace")
	}
	if len(name.Validators) == 0 {
		t.Fatal("name must carry the plan-time table bucket name validator")
	}
	rejected := func(value string) bool {
		var resp validator.StringResponse
		for _, v := range name.Validators {
			v.ValidateString(context.Background(), validator.StringRequest{
				Path:        path.Root("name"),
				ConfigValue: types.StringValue(value),
			}, &resp)
		}
		return resp.Diagnostics.HasError()
	}
	for _, invalid := range []string{
		"rustfs",
		"rustfs-v-reserved",
		"ab",
		strings.Repeat("a", 64),
		"Bad_Name",
		"my-table-",
		"-my-table",
	} {
		if !rejected(invalid) {
			t.Errorf("name validator accepted invalid name %q", invalid)
		}
	}
	if rejected("my-table") {
		t.Error("name validator rejected valid name my-table")
	}
	for _, computed := range []string{"arn", "created_at", "owner_account_id"} {
		attr, ok := sch.Attributes[computed].(schema.StringAttribute)
		if !ok || !attr.Computed {
			t.Errorf("%s must be a computed string: %#v", computed, sch.Attributes[computed])
		}
	}
}

func TestS3TableBucketResourceMetadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewS3TableBucketResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_s3_table_bucket" {
		t.Errorf("TypeName = %q, want rustfs_s3_table_bucket", resp.TypeName)
	}
}

func s3TableLifecycleModel() *S3TableBucketResourceModel {
	return &S3TableBucketResourceModel{
		Name:           types.StringValue("my-table"),
		ARN:            types.StringValue(s3TableTestARN),
		CreatedAt:      types.StringValue("2026-11-02T10:15:30Z"),
		OwnerAccountID: types.StringValue("123456789012"),
	}
}

func s3TableCreatePlan() *S3TableBucketResourceModel {
	return &S3TableBucketResourceModel{
		Name:           types.StringValue("my-table"),
		ARN:            types.StringNull(),
		CreatedAt:      types.StringNull(),
		OwnerAccountID: types.StringNull(),
	}
}

func TestS3TableBucketResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("configure accepts absent provider data and rejects unexpected data", func(t *testing.T) {
		client, _ := routedClient(t)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		resp := h.configure(nil)
		requireNoDiagnostics(t, resp.Diagnostics)
		resp = h.configure("not-a-client")
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient")
	})

	t.Run("create creates the bucket and reads the summary", func(t *testing.T) {
		client, rec := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodPut, pathContains: "/buckets", status: http.StatusOK,
				body: `{"arn":"` + s3TableTestARN + `"}`},
			requestRoute{method: http.MethodGet, pathContains: "/buckets/arn", status: http.StatusOK,
				body: s3TableTestSummary},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)

		resp := h.create(s3TableCreatePlan())

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("name"), "my-table")
		assertStateString(t, resp.State, path.Root("arn"), s3TableTestARN)
		assertStateString(t, resp.State, path.Root("created_at"), "2026-11-02T10:15:30Z")
		assertStateString(t, resp.State, path.Root("owner_account_id"), "123456789012")
		rec.assertRequest(t, "PUT /buckets")
		rec.assertRequest(t, "GET /buckets/arn:aws:s3tables:us-east-1:123456789012:bucket/my-table")
	})

	t.Run("create rejects an invalid name before any request", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		plan := s3TableCreatePlan()
		plan.Name = types.StringValue("rustfs")

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating S3 table bucket", "reserved")
		h.assertNoPartialState(resp, plan)
		if got := rec.snapshot(); len(got) != 0 {
			t.Errorf("invalid name sent requests: %v", got)
		}
	})

	t.Run("create reports a version-gated server", func(t *testing.T) {
		client, rec := routedClient(t, requestRoute{
			method: http.MethodGet, pathContains: "/healthinfo", status: http.StatusOK,
			body: `{"version":"1.0.5"}`,
		})
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		plan := s3TableCreatePlan()

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating S3 table bucket", "RustFS 1.1.0")
		assertDiagnosticDetail(t, resp.Diagnostics, "RustFS 1.0.5")
		assertDiagnosticDetail(t, resp.Diagnostics, "PUT/GET/DELETE /buckets")
		h.assertNoPartialState(resp, plan)
		rec.assertNoRequest(t, "PUT /buckets")
	})

	t.Run("create reports a server refusal", func(t *testing.T) {
		client, rec := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodPut, pathContains: "/buckets", status: http.StatusConflict,
				body: `{"__type":"ConflictException","message":"table bucket already exists"}`},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		plan := s3TableCreatePlan()

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating S3 table bucket", "table bucket already exists")
		h.assertNoPartialState(resp, plan)
		rec.assertNoRequest(t, "GET /buckets/arn")
	})

	t.Run("create fails the apply when the follow-up read misses", func(t *testing.T) {
		client, rec := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodPut, pathContains: "/buckets", status: http.StatusOK,
				body: `{"arn":"` + s3TableTestARN + `"}`},
			requestRoute{method: http.MethodGet, pathContains: "/buckets/arn", status: http.StatusNotFound,
				body: `{"__type":"NotFoundException","message":"table bucket not found"}`},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		plan := s3TableCreatePlan()

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating S3 table bucket", "reading it back failed")
		assertDiagnosticDetail(t, resp.Diagnostics, s3TableTestARN)
		assertDiagnosticDetail(t, resp.Diagnostics, "may still exist")
		h.assertNoPartialState(resp, plan)
		rec.assertRequest(t, "PUT /buckets")
	})

	t.Run("create reports a follow-up read failure other than missing", func(t *testing.T) {
		client, _ := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodPut, pathContains: "/buckets", status: http.StatusOK,
				body: `{"arn":"` + s3TableTestARN + `"}`},
			requestRoute{method: http.MethodGet, pathContains: "/buckets/arn", status: http.StatusForbidden,
				body: `{"__type":"AccessDeniedException","message":"not authorized"}`},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		plan := s3TableCreatePlan()

		resp := h.create(plan)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error creating S3 table bucket", "not authorized")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("read mirrors the server summary", func(t *testing.T) {
		client, rec := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodGet, pathContains: "/buckets/arn", status: http.StatusOK,
				body: `{"arn":"` + s3TableTestARN + `","name":"my-table",` +
					`"ownerAccountId":"999999999999","createdAt":"2026-11-03T08:00:00Z"}`},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)

		resp := h.read(s3TableLifecycleModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("owner_account_id"), "999999999999")
		assertStateString(t, resp.State, path.Root("created_at"), "2026-11-03T08:00:00Z")
		rec.assertRequest(t, "GET /buckets/arn:aws:s3tables:us-east-1:123456789012:bucket/my-table")
	})

	t.Run("read maps an omitted owner account to null", func(t *testing.T) {
		client, _ := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodGet, pathContains: "/buckets/arn", status: http.StatusOK,
				body: `{"arn":"` + s3TableTestARN + `","name":"my-table"}`},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)

		resp := h.read(s3TableLifecycleModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		var owner types.String
		if diags := resp.State.GetAttribute(context.Background(), path.Root("owner_account_id"), &owner); diags.HasError() {
			t.Fatalf("reading owner_account_id: %v", diags)
		}
		if !owner.IsNull() {
			t.Errorf("owner_account_id = %v, want null when the server omits it", owner)
		}
	})

	t.Run("read with a missing ARN reports a diagnostic", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		state := s3TableLifecycleModel()
		state.ARN = types.StringNull()

		resp := h.read(state)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading S3 table bucket", "carries no ARN")
		if got := rec.snapshot(); len(got) != 0 {
			t.Errorf("empty ARN sent requests: %v", got)
		}
	})

	t.Run("read region mismatch is rejected before the request", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		state := s3TableLifecycleModel()
		state.ARN = types.StringValue("arn:aws:s3tables:eu-west-1:123456789012:bucket/my-table")

		resp := h.read(state)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading S3 table bucket", "signing region")
		assertDiagnosticDetail(t, resp.Diagnostics, "eu-west-1")
		assertDiagnosticDetail(t, resp.Diagnostics, "us-east-1")
		assertStatePresent(t, resp.State)
		if got := rec.snapshot(); len(got) != 0 {
			t.Errorf("mismatched ARN region sent requests: %v", got)
		}
	})

	t.Run("read removes the resource when the server reports NotFoundException", func(t *testing.T) {
		client, _ := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodGet, pathContains: "/buckets/arn", status: http.StatusNotFound,
				body: `{"__type":"NotFoundException","message":"table bucket not found"}`},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)

		resp := h.read(s3TableLifecycleModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateRemoved(t, resp.State)
	})

	t.Run("read keeps state on an unimplemented route", func(t *testing.T) {
		client, _ := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodGet, pathContains: "/buckets/arn", status: http.StatusNotFound, body: ""},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)

		resp := h.read(s3TableLifecycleModel())

		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading S3 table bucket", "PUT/GET/DELETE /buckets")
		assertStatePresent(t, resp.State)
	})

	t.Run("read reports other errors", func(t *testing.T) {
		client, _ := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodGet, pathContains: "/buckets/arn", status: http.StatusForbidden,
				body: `{"__type":"AccessDeniedException","message":"not authorized"}`},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)

		resp := h.read(s3TableLifecycleModel())

		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading S3 table bucket", "not authorized")
		assertStatePresent(t, resp.State)
	})

	t.Run("update defensively writes the plan", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		plan := s3TableLifecycleModel()
		plan.OwnerAccountID = types.StringValue("444444444444")

		resp := h.update(plan, s3TableLifecycleModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("owner_account_id"), "444444444444")
		if got := rec.snapshot(); len(got) != 0 {
			t.Errorf("update sent requests: %v", got)
		}
	})

	t.Run("delete deletes the bucket", func(t *testing.T) {
		client, rec := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodDelete, pathContains: "/buckets/arn", status: http.StatusNoContent},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)

		resp := h.delete(s3TableLifecycleModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "DELETE /buckets/arn:aws:s3tables:us-east-1:123456789012:bucket/my-table")
	})

	t.Run("delete treats NotFoundException as success", func(t *testing.T) {
		client, rec := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodDelete, pathContains: "/buckets/arn", status: http.StatusNotFound,
				body: `{"__type":"NotFoundException","message":"table bucket not found"}`},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)

		resp := h.delete(s3TableLifecycleModel())

		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "DELETE /buckets/arn")
	})

	t.Run("delete reports other errors", func(t *testing.T) {
		client, _ := routedClient(t,
			s3TableHealthRoute(),
			requestRoute{method: http.MethodDelete, pathContains: "/buckets/arn", status: http.StatusConflict,
				body: `{"__type":"ConflictException","message":"table bucket is not empty"}`},
		)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)

		resp := h.delete(s3TableLifecycleModel())

		assertErrorDiagnostic(t, resp.Diagnostics, "Error deleting S3 table bucket", "table bucket is not empty")
	})

	t.Run("delete with an empty ARN is a no-op", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		state := s3TableLifecycleModel()
		state.ARN = types.StringNull()

		resp := h.delete(state)

		requireNoDiagnostics(t, resp.Diagnostics)
		if got := rec.snapshot(); len(got) != 0 {
			t.Errorf("empty ARN delete sent requests: %v", got)
		}
	})
}

func TestS3TableBucketResourceImportState(t *testing.T) {
	t.Parallel()

	empty := func() *S3TableBucketResourceModel {
		return &S3TableBucketResourceModel{
			Name:           types.StringNull(),
			ARN:            types.StringNull(),
			CreatedAt:      types.StringNull(),
			OwnerAccountID: types.StringNull(),
		}
	}

	t.Run("imports an ARN and extracts the name", func(t *testing.T) {
		client, _ := routedClient(t)
		res := NewS3TableBucketResource()
		h := newCRUDHarness(t, res, client)
		resp := &resource.ImportStateResponse{State: h.state(empty())}

		res.(resource.ResourceWithImportState).ImportState(context.Background(),
			resource.ImportStateRequest{ID: s3TableTestARN}, resp)

		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("arn"), s3TableTestARN)
		assertStateString(t, resp.State, path.Root("name"), "my-table")
	})

	t.Run("rejects a bare name", func(t *testing.T) {
		client, _ := routedClient(t)
		res := NewS3TableBucketResource()
		h := newCRUDHarness(t, res, client)
		resp := &resource.ImportStateResponse{State: h.state(empty())}

		res.(resource.ResourceWithImportState).ImportState(context.Background(),
			resource.ImportStateRequest{ID: "my-table"}, resp)

		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid S3 table bucket import ID", "bare bucket names are not accepted")
		if !strings.Contains(resp.Diagnostics[0].Detail(), "arn:aws:s3tables:<region>:<account>:bucket/<name>") {
			t.Errorf("import diagnostic lacks the ARN shape: %q", resp.Diagnostics[0].Detail())
		}
	})

	t.Run("rejects an ARN from another region", func(t *testing.T) {
		client, _ := routedClient(t)
		res := NewS3TableBucketResource()
		h := newCRUDHarness(t, res, client)
		resp := &resource.ImportStateResponse{State: h.state(empty())}

		res.(resource.ResourceWithImportState).ImportState(context.Background(),
			resource.ImportStateRequest{ID: "arn:aws:s3tables:eu-west-1:123456789012:bucket/my-table"}, resp)

		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid S3 table bucket import ID", "signing region")
	})
}
