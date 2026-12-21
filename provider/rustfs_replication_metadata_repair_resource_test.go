// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func hasBoolRequiresReplace(modifiers []planmodifier.Bool) bool {
	want := fmt.Sprintf("%T", boolplanmodifier.RequiresReplace())
	for _, modifier := range modifiers {
		if fmt.Sprintf("%T", modifier) == want {
			return true
		}
	}
	return false
}

func replicationRepairPlan(operation, bucket, confirm string) *ReplicationMetadataRepairResourceModel {
	plan := &ReplicationMetadataRepairResourceModel{
		ID:        types.StringNull(),
		Operation: types.StringValue(operation),
		Bucket:    types.StringNull(),
		DryRun:    types.BoolNull(),
		Prefix:    types.StringNull(),
		Confirm:   types.StringValue(confirm),
		Triggers:  nullStringMap(),
		JobID:     types.StringNull(),
		Status:    types.StringNull(),
		Outcome:   types.StringNull(),
		RawJSON:   types.StringNull(),
	}
	if bucket != "" {
		plan.Bucket = types.StringValue(bucket)
	}
	return plan
}

func TestReplicationMetadataRepairResourceSchema(t *testing.T) {
	sch := resourceSchemaOf(t, NewReplicationMetadataRepairResource())
	attrs := sch.GetAttributes()
	if len(attrs) != 11 {
		t.Errorf("expected 11 attributes, got %d: %v", len(attrs), attrs)
	}

	operation, ok := attrs["operation"].(schema.StringAttribute)
	if !ok || !operation.Required || operation.Optional || operation.Computed {
		t.Errorf("operation must be Required only: %+v", attrs["operation"])
	}
	if !hasRequiresReplace(operation.PlanModifiers) {
		t.Error("operation must carry RequiresReplace")
	}
	bucket, ok := attrs["bucket"].(schema.StringAttribute)
	if !ok || !bucket.Optional || bucket.Required || bucket.Computed {
		t.Errorf("bucket must be Optional only: %+v", attrs["bucket"])
	}
	if !hasRequiresReplace(bucket.PlanModifiers) {
		t.Error("bucket must carry RequiresReplace")
	}
	prefix, ok := attrs["prefix"].(schema.StringAttribute)
	if !ok || !prefix.Optional || !hasRequiresReplace(prefix.PlanModifiers) {
		t.Errorf("prefix must be Optional with RequiresReplace: %+v", attrs["prefix"])
	}
	confirm, ok := attrs["confirm"].(schema.StringAttribute)
	if !ok || !confirm.Required || !hasRequiresReplace(confirm.PlanModifiers) {
		t.Errorf("confirm must be Required with RequiresReplace: %+v", attrs["confirm"])
	}
	dryRun, ok := attrs["dry_run"].(schema.BoolAttribute)
	if !ok || !dryRun.Optional || dryRun.Required || dryRun.Computed {
		t.Errorf("dry_run must be Optional only: %+v", attrs["dry_run"])
	}
	if !hasBoolRequiresReplace(dryRun.PlanModifiers) {
		t.Error("dry_run must carry RequiresReplace")
	}
	triggers, ok := attrs["triggers"].(schema.MapAttribute)
	if !ok || !triggers.Optional || !hasMapRequiresReplace(triggers.PlanModifiers) {
		t.Errorf("triggers must be Optional with RequiresReplace: %+v", attrs["triggers"])
	}
	for _, name := range []string{"id", "job_id", "status", "outcome", "raw_json"} {
		attr := attrs[name]
		if !attr.IsComputed() || attr.IsRequired() || attr.IsOptional() {
			t.Errorf("%s must be Computed only", name)
		}
	}
	for name, attr := range attrs {
		if attr.GetDescription() == "" {
			t.Errorf("%s has no description", name)
		}
	}
}

func TestReplicationMetadataRepairResourceMetadata(t *testing.T) {
	resp := &frameworkresource.MetadataResponse{}
	NewReplicationMetadataRepairResource().Metadata(context.Background(), frameworkresource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_replication_metadata_repair" {
		t.Errorf("TypeName = %q", resp.TypeName)
	}
}

func TestReplicationMetadataRepairResourceValidateConfig(t *testing.T) {
	h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), cannedClient(t, http.StatusOK, ""))

	cases := []struct {
		name        string
		plan        *ReplicationMetadataRepairResourceModel
		wantSummary string
		wantDetail  string
	}{
		{
			name: "legacy metadata accepted",
			plan: replicationRepairPlan("legacy_metadata", "", "legacy_metadata"),
		},
		{
			name:        "legacy metadata rejects bucket",
			plan:        replicationRepairPlan("legacy_metadata", "photos", "legacy_metadata"),
			wantSummary: "Invalid replication metadata repair configuration",
			wantDetail:  "bucket must be omitted for legacy_metadata",
		},
		{
			name: "replica tags accepted",
			plan: replicationRepairPlan("replica_tags", "photos", "photos"),
		},
		{
			name: "replica metadata accepted",
			plan: replicationRepairPlan("replica_metadata", "photos", "photos"),
		},
		{
			name:        "replica tags requires bucket",
			plan:        replicationRepairPlan("replica_tags", "", "photos"),
			wantSummary: "Invalid replication metadata repair configuration",
			wantDetail:  "bucket is required for replica_tags",
		},
		{
			name:        "replica metadata rejects empty bucket",
			plan:        &ReplicationMetadataRepairResourceModel{Operation: types.StringValue("replica_metadata"), Bucket: types.StringValue(""), Confirm: types.StringValue("photos"), Triggers: nullStringMap()},
			wantSummary: "Invalid replication metadata repair configuration",
			wantDetail:  "bucket must be non-empty for replica_metadata",
		},
		{
			name:        "confirm mismatch",
			plan:        replicationRepairPlan("replica_tags", "photos", "other"),
			wantSummary: "Invalid replication metadata repair confirmation",
			wantDetail:  `confirm must repeat "photos" for operation "replica_tags"`,
		},
		{
			name:        "legacy confirm mismatch",
			plan:        replicationRepairPlan("legacy_metadata", "", "photos"),
			wantSummary: "Invalid replication metadata repair confirmation",
			wantDetail:  `confirm must repeat "legacy_metadata" for operation "legacy_metadata"`,
		},
		{
			name: "unknown bucket deferred",
			plan: &ReplicationMetadataRepairResourceModel{Operation: types.StringValue("replica_tags"), Bucket: types.StringUnknown(), Confirm: types.StringValue("photos"), Triggers: nullStringMap()},
		},
		{
			name: "unknown confirm deferred",
			plan: &ReplicationMetadataRepairResourceModel{Operation: types.StringValue("replica_tags"), Bucket: types.StringValue("photos"), Confirm: types.StringUnknown(), Triggers: nullStringMap()},
		},
		{
			name: "unknown operation deferred",
			plan: &ReplicationMetadataRepairResourceModel{Operation: types.StringUnknown(), Bucket: types.StringNull(), Confirm: types.StringValue("x"), Triggers: nullStringMap()},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := h.validateConfig(tc.plan)
			if tc.wantSummary == "" {
				requireNoDiagnostics(t, resp.Diagnostics)
				return
			}
			assertErrorDiagnostic(t, resp.Diagnostics, tc.wantSummary, tc.wantDetail)
		})
	}
}

func TestReplicationMetadataRepairResourceCreate(t *testing.T) {
	const payload = `{"job_id":"job-1","status":"completed","outcome":"repaired"}`

	t.Run("legacy metadata dispatch", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v3/replication/legacy-metadata", status: http.StatusOK, body: payload},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("legacy_metadata", "", "legacy_metadata")
		plan.DryRun = types.BoolValue(true)
		resp := h.create(plan)
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/legacy-metadata")
		assertStateString(t, resp.State, path.Root("id"), "legacy_metadata")
		assertStateString(t, resp.State, path.Root("job_id"), "job-1")
		assertStateString(t, resp.State, path.Root("status"), "completed")
		assertStateString(t, resp.State, path.Root("outcome"), "repaired")
		assertStateString(t, resp.State, path.Root("raw_json"), payload)
	})

	t.Run("replica tags dispatch with empty response", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v3/replication/replica-tags/photos", status: http.StatusOK, body: ""},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		resp := h.create(replicationRepairPlan("replica_tags", "photos", "photos"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/replica-tags/photos")
		assertStateString(t, resp.State, path.Root("id"), "replica_tags/photos")
		var got ReplicationMetadataRepairResourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if !got.JobID.IsNull() || !got.Status.IsNull() || !got.Outcome.IsNull() {
			t.Errorf("empty response must leave result fields null: %+v", got)
		}
	})

	t.Run("replica metadata dispatch", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v3/replication/replica-metadata/photos", status: http.StatusOK, body: `{"status":"accepted"}`},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		resp := h.create(replicationRepairPlan("replica_metadata", "photos", "photos"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/replica-metadata/photos")
		assertStateString(t, resp.State, path.Root("status"), "accepted")
	})

	t.Run("confirmation mismatch sends no request and writes no state", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("replica_tags", "photos", "wrong")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid replication metadata repair confirmation", `confirm must repeat "photos"`)
		if len(rec.snapshot()) != 0 {
			t.Errorf("requests = %v, want none", rec.snapshot())
		}
		h.assertNoPartialState(resp, plan)
	})

	t.Run("missing bucket sends no request", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("replica_metadata", "", "photos")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid replication metadata repair configuration", "bucket is required for replica_metadata")
		if len(rec.snapshot()) != 0 {
			t.Errorf("requests = %v, want none", rec.snapshot())
		}
		h.assertNoPartialState(resp, plan)
	})

	t.Run("old server version diagnostic and no state", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.0.5"}`},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("legacy_metadata", "", "legacy_metadata")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Replication metadata repair is not available on this RustFS server", "RustFS 1.1.0 or later")
		assertDiagnosticDetail(t, resp.Diagnostics, "admin:RepairReplicationMetadata")
		rec.assertNoRequest(t, "/replication/legacy-metadata")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("structured failure writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/replication/legacy-metadata", status: http.StatusBadRequest, body: s3ErrorXML("InvalidRequest", "evidence required")},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("legacy_metadata", "", "legacy_metadata")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error repairing replication metadata", "evidence required")
		assertDiagnosticDetail(t, resp.Diagnostics, "POST /rustfs/admin/v3/replication/legacy-metadata")
		assertDiagnosticDetail(t, resp.Diagnostics, "admin:RepairReplicationMetadata")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("501 unsupported route", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/replication/replica-tags/photos", status: http.StatusNotImplemented, body: s3ErrorXML("NotImplemented", "not implemented")},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("replica_tags", "photos", "photos")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Replication metadata repair is not available on this RustFS server", "POST /rustfs/admin/v3/replication/replica-tags/{bucket}")
		h.assertNoPartialState(resp, plan)
	})
}

func TestReplicationMetadataRepairResourceReadDeleteUpdate(t *testing.T) {
	client, rec := routedClient(t)
	h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
	state := replicationRepairPlan("legacy_metadata", "", "legacy_metadata")
	state.ID = types.StringValue("legacy_metadata")
	state.JobID = types.StringValue("job-1")
	state.Status = types.StringValue("completed")
	state.RawJSON = types.StringValue(`{"job_id":"job-1"}`)

	t.Run("read echoes without server call", func(t *testing.T) {
		resp := h.read(state)
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("job_id"), "job-1")
		if len(rec.snapshot()) != 0 {
			t.Errorf("Read made requests: %v", rec.snapshot())
		}
	})

	t.Run("delete is a no-op", func(t *testing.T) {
		resp := h.delete(state)
		requireNoDiagnostics(t, resp.Diagnostics)
		if len(rec.snapshot()) != 0 {
			t.Errorf("Delete made requests: %v", rec.snapshot())
		}
	})

	t.Run("update re-runs once when reached", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/replication/replica-tags/photos", status: http.StatusOK, body: `{"status":"rerun"}`},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("replica_tags", "photos", "photos")
		plan.Triggers = triggersMap(t, "run", "2")
		state := replicationRepairPlan("replica_tags", "photos", "photos")
		state.ID = types.StringValue("replica_tags/photos")
		resp := h.update(plan, state)
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/replica-tags/photos")
		assertStateString(t, resp.State, path.Root("status"), "rerun")
	})
}

func TestReplicationMetadataRepairResourceConfigure(t *testing.T) {
	h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), cannedClient(t, http.StatusOK, ""))
	resp := h.configure("not-a-client")
	assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
}

func TestReplicationMetadataRepairResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("validation mismatch sends no request", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("legacy_metadata", "", "wrong")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid replication metadata repair confirmation", `confirm must repeat "legacy_metadata"`)
		if len(rec.snapshot()) != 0 {
			t.Errorf("requests = %v", rec.snapshot())
		}
		h.assertNoPartialState(resp, plan)
	})

	t.Run("legacy metadata route dispatch", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/replication/legacy-metadata", status: http.StatusOK, body: `{"job_id":"j"}`},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		resp := h.create(replicationRepairPlan("legacy_metadata", "", "legacy_metadata"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/legacy-metadata")
	})

	t.Run("bucket route dispatch", func(t *testing.T) {
		for _, operation := range []string{"replica_tags", "replica_metadata"} {
			route := "replica-tags"
			if operation == "replica_metadata" {
				route = "replica-metadata"
			}
			client, rec := routedClient(t,
				requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
				requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v3/replication/" + route + "/photos", status: http.StatusOK, body: `{}`},
			)
			h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
			resp := h.create(replicationRepairPlan(operation, "photos", "photos"))
			requireNoDiagnostics(t, resp.Diagnostics)
			rec.assertRequest(t, "POST /rustfs/admin/v3/replication/"+route+"/photos")
		}
	})

	t.Run("read and delete never call server", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		state := replicationRepairPlan("legacy_metadata", "", "legacy_metadata")
		state.ID = types.StringValue("legacy_metadata")
		requireNoDiagnostics(t, h.read(state).Diagnostics)
		requireNoDiagnostics(t, h.delete(state).Diagnostics)
		if len(rec.snapshot()) != 0 {
			t.Errorf("read/delete made requests: %v", rec.snapshot())
		}
	})

	t.Run("trigger change re-runs once", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/replication/legacy-metadata", status: http.StatusOK, body: `{}`},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("legacy_metadata", "", "legacy_metadata")
		plan.Triggers = triggersMap(t, "run", "2")
		state := replicationRepairPlan("legacy_metadata", "", "legacy_metadata")
		state.ID = types.StringValue("legacy_metadata")
		requireNoDiagnostics(t, h.update(plan, state).Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/legacy-metadata")
	})

	t.Run("old server writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.0.5"}`},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("legacy_metadata", "", "legacy_metadata")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Replication metadata repair is not available on this RustFS server", "requires RustFS 1.1.0")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("permission error writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/replication/legacy-metadata", status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "denied")},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("legacy_metadata", "", "legacy_metadata")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error repairing replication metadata", "AccessDenied")
		h.assertNoPartialState(resp, plan)
	})
}

func TestAccReplicationMetadataRepairResource(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	if os.Getenv("RUSTFS_REPLICATION_REPAIR_ACCEPTANCE") != "1" {
		t.Skip("replication metadata repair is destructive and evidence-signed; set RUSTFS_REPLICATION_REPAIR_ACCEPTANCE=1 with a disposable replication fixture to run it")
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig() + `
resource "rustfs_replication_metadata_repair" "test" {
  operation = "legacy_metadata"
  confirm   = "legacy_metadata"
  dry_run   = true

  triggers = {
    run = "acceptance"
  }
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("rustfs_replication_metadata_repair.test", "id", "legacy_metadata"),
					resource.TestCheckResourceAttrSet("rustfs_replication_metadata_repair.test", "raw_json"),
				),
			},
		},
	})
}
