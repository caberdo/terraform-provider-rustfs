// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func replicationRepairPlan(operation, bucket, confirm string) *ReplicationMetadataRepairResourceModel {
	plan := &ReplicationMetadataRepairResourceModel{
		ID:           types.StringNull(),
		Operation:    types.StringValue(operation),
		Bucket:       types.StringNull(),
		Key:          types.StringNull(),
		ARN:          types.StringNull(),
		VersionID:    types.StringNull(),
		EvidenceJSON: types.StringNull(),
		Confirm:      types.StringValue(confirm),
		Triggers:     nullStringMap(),
		JobID:        types.StringNull(),
		Status:       types.StringNull(),
		Outcome:      types.StringNull(),
		RawJSON:      types.StringNull(),
	}
	if bucket != "" {
		plan.Bucket = types.StringValue(bucket)
	}
	return plan
}

func legacyRepairPlan(confirm string) *ReplicationMetadataRepairResourceModel {
	plan := replicationRepairPlan("legacy_metadata", "photos", confirm)
	plan.Key = types.StringValue("uploads/image.jpg")
	plan.ARN = types.StringValue("arn:rustfs:replication:us-east-1:peer:photos")
	plan.VersionID = types.StringValue("4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b")
	return plan
}

func TestReplicationMetadataRepairResourceSchema(t *testing.T) {
	sch := resourceSchemaOf(t, NewReplicationMetadataRepairResource())
	attrs := sch.GetAttributes()
	if len(attrs) != 13 {
		t.Errorf("expected 13 attributes, got %d: %v", len(attrs), attrs)
	}
	for _, removed := range []string{"dry_run", "prefix"} {
		if _, ok := attrs[removed]; ok {
			t.Errorf("%s is not supported by RustFS 1.1.0 repair routes and must not be in the schema", removed)
		}
	}

	operation, ok := attrs["operation"].(schema.StringAttribute)
	if !ok || !operation.Required || operation.Optional || operation.Computed {
		t.Errorf("operation must be Required only: %+v", attrs["operation"])
	}
	if !hasRequiresReplace(operation.PlanModifiers) {
		t.Error("operation must carry RequiresReplace")
	}
	for _, name := range []string{"bucket", "confirm"} {
		attr, ok := attrs[name].(schema.StringAttribute)
		if !ok || !attr.Required || attr.Optional || attr.Computed {
			t.Errorf("%s must be Required only: %+v", name, attrs[name])
		}
		if !hasRequiresReplace(attr.PlanModifiers) {
			t.Errorf("%s must carry RequiresReplace", name)
		}
	}
	for _, name := range []string{"key", "arn", "evidence_json"} {
		attr, ok := attrs[name].(schema.StringAttribute)
		if !ok || !attr.Optional || attr.Required || attr.Computed {
			t.Errorf("%s must be Optional only: %+v", name, attrs[name])
		}
		if !hasRequiresReplace(attr.PlanModifiers) {
			t.Errorf("%s must carry RequiresReplace", name)
		}
	}
	versionID, ok := attrs["version_id"].(schema.StringAttribute)
	if !ok || !versionID.Optional || !versionID.Computed || versionID.Required {
		t.Errorf("version_id must be Optional+Computed: %+v", attrs["version_id"])
	}
	if !hasRequiresReplace(versionID.PlanModifiers) {
		t.Error("version_id must carry RequiresReplace")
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
	const validEvidence = `{"key":"uploads/image.jpg","version_id":"4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b"}`

	withEvidence := func(operation, bucket, confirm string) *ReplicationMetadataRepairResourceModel {
		plan := replicationRepairPlan(operation, bucket, confirm)
		plan.EvidenceJSON = types.StringValue(validEvidence)
		return plan
	}

	cases := []struct {
		name        string
		plan        *ReplicationMetadataRepairResourceModel
		wantSummary string
		wantDetail  string
	}{
		{
			name: "legacy metadata accepted without evidence",
			plan: legacyRepairPlan("legacy_metadata"),
		},
		{
			name: "legacy metadata accepted with evidence",
			plan: func() *ReplicationMetadataRepairResourceModel {
				plan := legacyRepairPlan("legacy_metadata")
				plan.EvidenceJSON = types.StringValue(validEvidence)
				return plan
			}(),
		},
		{
			name: "replica tags accepted",
			plan: withEvidence("replica_tags", "photos", "photos"),
		},
		{
			name: "replica metadata accepted",
			plan: withEvidence("replica_metadata", "photos", "photos"),
		},
		{
			name: "legacy requires bucket",
			plan: func() *ReplicationMetadataRepairResourceModel {
				plan := legacyRepairPlan("legacy_metadata")
				plan.Bucket = types.StringNull()
				return plan
			}(),
			wantSummary: "Invalid replication metadata repair configuration",
			wantDetail:  "bucket is required for legacy_metadata",
		},
		{
			name: "legacy requires key",
			plan: func() *ReplicationMetadataRepairResourceModel {
				plan := legacyRepairPlan("legacy_metadata")
				plan.Key = types.StringNull()
				return plan
			}(),
			wantSummary: "Invalid replication metadata repair configuration",
			wantDetail:  "key must be non-empty for legacy_metadata",
		},
		{
			name: "legacy requires arn",
			plan: func() *ReplicationMetadataRepairResourceModel {
				plan := legacyRepairPlan("legacy_metadata")
				plan.ARN = types.StringValue("")
				return plan
			}(),
			wantSummary: "Invalid replication metadata repair configuration",
			wantDetail:  "arn must be non-empty for legacy_metadata",
		},
		{
			name: "legacy requires version_id",
			plan: func() *ReplicationMetadataRepairResourceModel {
				plan := legacyRepairPlan("legacy_metadata")
				plan.VersionID = types.StringNull()
				return plan
			}(),
			wantSummary: "Invalid replication metadata repair configuration",
			wantDetail:  "version_id must be non-empty for legacy_metadata",
		},
		{
			name: "legacy rejects invalid evidence json",
			plan: func() *ReplicationMetadataRepairResourceModel {
				plan := legacyRepairPlan("legacy_metadata")
				plan.EvidenceJSON = types.StringValue(`{not json`)
				return plan
			}(),
			wantSummary: "Invalid replication metadata repair evidence",
			wantDetail:  "evidence_json must be a valid JSON object",
		},
		{
			name:        "replica tags requires evidence",
			plan:        replicationRepairPlan("replica_tags", "photos", "photos"),
			wantSummary: "Invalid replication metadata repair configuration",
			wantDetail:  "evidence_json is required for replica_tags and replica_metadata",
		},
		{
			name: "replica metadata rejects non-object evidence",
			plan: func() *ReplicationMetadataRepairResourceModel {
				plan := replicationRepairPlan("replica_metadata", "photos", "photos")
				plan.EvidenceJSON = types.StringValue(`[]`)
				return plan
			}(),
			wantSummary: "Invalid replication metadata repair evidence",
			wantDetail:  "evidence_json must be a valid JSON object",
		},
		{
			name: "replica tags rejects key field",
			plan: func() *ReplicationMetadataRepairResourceModel {
				plan := withEvidence("replica_tags", "photos", "photos")
				plan.Key = types.StringValue("unexpected")
				return plan
			}(),
			wantSummary: "Invalid replication metadata repair configuration",
			wantDetail:  "key must be omitted for replica_tags",
		},
		{
			name: "replica tags rejects configured version_id in config validation",
			plan: func() *ReplicationMetadataRepairResourceModel {
				plan := withEvidence("replica_tags", "photos", "photos")
				plan.VersionID = types.StringValue("unexpected")
				return plan
			}(),
			wantSummary: "Invalid replication metadata repair configuration",
			wantDetail:  "version_id must be omitted for replica_tags",
		},
		{
			name:        "confirm mismatch on replica tags",
			plan:        withEvidence("replica_tags", "photos", "other"),
			wantSummary: "Invalid replication metadata repair confirmation",
			wantDetail:  `confirm must repeat "photos" for operation "replica_tags"`,
		},
		{
			name:        "legacy confirm mismatch",
			plan:        legacyRepairPlan("photos"),
			wantSummary: "Invalid replication metadata repair confirmation",
			wantDetail:  `confirm must repeat "legacy_metadata" for operation "legacy_metadata"`,
		},
		{
			name: "unknown bucket deferred",
			plan: &ReplicationMetadataRepairResourceModel{
				Operation: types.StringValue("replica_tags"), Bucket: types.StringUnknown(),
				EvidenceJSON: types.StringValue(validEvidence), Confirm: types.StringValue("photos"), Triggers: nullStringMap(),
			},
		},
		{
			name: "unknown confirm deferred",
			plan: &ReplicationMetadataRepairResourceModel{
				Operation: types.StringValue("replica_tags"), Bucket: types.StringValue("photos"),
				EvidenceJSON: types.StringValue(validEvidence), Confirm: types.StringUnknown(), Triggers: nullStringMap(),
			},
		},
		{
			name: "unknown operation deferred",
			plan: &ReplicationMetadataRepairResourceModel{
				Operation: types.StringUnknown(), Bucket: types.StringNull(), Confirm: types.StringValue("x"), Triggers: nullStringMap(),
			},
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

// TestReplicationMetadataRepairConfirmCannotBeEmptyOrNull guards the safety
// interlock across every operation: null and empty confirm must fail
// validation, send zero requests and leave no partial state.
func TestReplicationMetadataRepairConfirmCannotBeEmptyOrNull(t *testing.T) {
	newPlan := func(operation string) *ReplicationMetadataRepairResourceModel {
		switch operation {
		case "legacy_metadata":
			return legacyRepairPlan("legacy_metadata")
		default:
			plan := replicationRepairPlan(operation, "photos", "photos")
			plan.EvidenceJSON = types.StringValue(`{"key":"k"}`)
			return plan
		}
	}
	for _, operation := range []string{"legacy_metadata", "replica_tags", "replica_metadata"} {
		for _, tc := range []struct {
			name  string
			value types.String
		}{
			{name: "empty", value: types.StringValue("")},
			{name: "null", value: types.StringNull()},
			{name: "whitespace", value: types.StringValue(" ")},
		} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				client, rec := routedClient(t)
				h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
				plan := newPlan(operation)
				plan.Confirm = tc.value

				validateResp := h.validateConfig(plan)
				assertErrorDiagnostic(t, validateResp.Diagnostics, "Invalid replication metadata repair confirmation", "confirm is required and must be non-empty")

				resp := h.create(plan)
				assertErrorDiagnostic(t, resp.Diagnostics, "Invalid replication metadata repair confirmation", "confirm is required and must be non-empty")
				if len(rec.snapshot()) != 0 {
					t.Errorf("requests = %v, want none", rec.snapshot())
				}
				h.assertNoPartialState(resp, plan)
			})
		}
	}
}

func TestReplicationMetadataRepairResourceCreate(t *testing.T) {
	const report = `{"source_version_id":"4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b","version_identity":"source_version","tags":"repair_candidate"}`
	const evidence = `{"key":"uploads/image.jpg","version_id":"4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b","etag":"\"abc\"","tagging_timestamp":"2026-10-19T06:31:51Z","tags":[{"key":"env","value":"prod"}]}`

	t.Run("legacy metadata dispatch", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v3/replication/legacy-metadata", status: http.StatusOK, body: report},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		resp := h.create(legacyRepairPlan("legacy_metadata"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/legacy-metadata")
		assertStateString(t, resp.State, path.Root("id"), "legacy_metadata/photos")
		assertStateString(t, resp.State, path.Root("version_id"), "4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b")
		assertStateString(t, resp.State, path.Root("raw_json"), report)
	})

	t.Run("replica tags fixture with version header", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v3/replication/replica-tags/photos", status: http.StatusOK, body: ""},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("replica_tags", "photos", "photos")
		plan.EvidenceJSON = types.StringValue(evidence)
		resp := h.create(plan)
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/replica-tags/photos")
		assertStateString(t, resp.State, path.Root("id"), "replica_tags/photos")
	})

	t.Run("replica metadata fixture", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v3/replication/replica-metadata/photos", status: http.StatusOK, body: ""},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("replica_metadata", "photos", "photos")
		plan.EvidenceJSON = types.StringValue(`{"key":"uploads/image.jpg","source":{"bucket":"photos"}}`)
		resp := h.create(plan)
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/replica-metadata/photos")
	})

	t.Run("confirmation mismatch writes no state", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("replica_tags", "photos", "wrong")
		plan.EvidenceJSON = types.StringValue(`{"key":"k"}`)
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid replication metadata repair confirmation", `confirm must repeat "photos"`)
		if len(rec.snapshot()) != 0 {
			t.Errorf("requests = %v, want none", rec.snapshot())
		}
		h.assertNoPartialState(resp, plan)
	})

	t.Run("invalid operation writes no state", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("unknown_op", "photos", "photos")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid replication metadata repair operation", "legacy_metadata, replica_tags or replica_metadata")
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
		plan := legacyRepairPlan("legacy_metadata")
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
		plan := legacyRepairPlan("legacy_metadata")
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
		plan.EvidenceJSON = types.StringValue(`{"key":"k"}`)
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Replication metadata repair is not available on this RustFS server", "POST /rustfs/admin/v3/replication/replica-tags/{bucket}")
		h.assertNoPartialState(resp, plan)
	})
}

// TestReplicationMetadataRepairSignedTriggerChangeRecordsNewVersionID covers
// the replacement plan Terraform produces after a signed repair: the prior
// computed version_id is carried in the plan alongside the new trigger, and a
// replacement must still send one POST and record the new response version id.
func TestReplicationMetadataRepairSignedTriggerChangeRecordsNewVersionID(t *testing.T) {
	const evidence = `{"key":"uploads/image.jpg","version_id":"4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b","tags":[{"key":"env","value":"prod"}]}`
	const oldVersion = "11111111-1111-4111-8111-111111111111"
	const newVersion = "22222222-2222-4222-8222-222222222222"

	for _, operation := range []string{"replica_tags", "replica_metadata"} {
		t.Run(operation, func(t *testing.T) {
			route := "replica-tags"
			if operation == "replica_metadata" {
				route = "replica-metadata"
			}
			var postCount int
			client := httptestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/replication/"+route+"/photos" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				postCount++
				_, _ = io.ReadAll(r.Body)
				w.Header().Set("X-Amz-Version-Id", newVersion)
				w.WriteHeader(http.StatusOK)
			}))
			h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)

			state := replicationRepairPlan(operation, "photos", "photos")
			state.ID = types.StringValue(operation + "/photos")
			state.EvidenceJSON = types.StringValue(evidence)
			state.VersionID = types.StringValue(oldVersion)
			state.RawJSON = types.StringValue("")

			plan := replicationRepairPlan(operation, "photos", "photos")
			plan.EvidenceJSON = types.StringValue(evidence)
			plan.Triggers = triggersMap(t, "run", "2")
			// Plan modifiers carry the prior computed response version_id into
			// the replacement plan.
			plan.VersionID = types.StringValue(oldVersion)

			resp := h.update(plan, state)

			requireNoDiagnostics(t, resp.Diagnostics)
			if postCount != 1 {
				t.Errorf("POST count = %d, want exactly 1", postCount)
			}
			assertStateString(t, resp.State, path.Root("version_id"), newVersion)
			assertStateString(t, resp.State, path.Root("id"), operation+"/photos")
		})
	}
}

// TestReplicationMetadataRepairLegacyConfiguredVersionIDIsNotOverwritten
// guards the legacy route's version_id, which is a required query parameter:
// an x-amz-version-id response header must not replace the configured source
// version and create drift.
func TestReplicationMetadataRepairLegacyConfiguredVersionIDIsNotOverwritten(t *testing.T) {
	const configuredVersion = "4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b"
	const responseVersion = "99999999-9999-4999-8999-999999999999"
	var postCount int
	client := httptestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
			return
		}
		postCount++
		if r.URL.RawQuery != "arn=arn%3Arustfs%3Areplication%3Aus-east-1%3Apeer%3Aphotos&bucket=photos&key=uploads%2Fimage.jpg&versionId="+configuredVersion {
			t.Errorf("unexpected query %q", r.URL.RawQuery)
		}
		w.Header().Set("X-Amz-Version-Id", responseVersion)
		_, _ = w.Write([]byte(`{"version_identity":"source_version"}`))
	}))
	h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
	plan := legacyRepairPlan("legacy_metadata")
	plan.VersionID = types.StringValue(configuredVersion)

	resp := h.create(plan)

	requireNoDiagnostics(t, resp.Diagnostics)
	if postCount != 1 {
		t.Errorf("POST count = %d, want 1", postCount)
	}
	assertStateString(t, resp.State, path.Root("version_id"), configuredVersion)
}

// TestReplicationMetadataRepairProviderFixtureRequests pins the provider's
// exact query, body, digest header and signed-header coverage for each of the
// three RustFS 1.1.0 repair routes.
func TestReplicationMetadataRepairProviderFixtureRequests(t *testing.T) {
	const tagBody = `{"key":"uploads/image.jpg","version_id":"4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b","etag":"\"abc\"","tagging_timestamp":"2026-10-19T06:31:51Z","tags":[{"key":"env","value":"prod"}]}`
	const evidenceBody = `{"key":"uploads/image.jpg","source":{"bucket":"photos"},"target":{"bucket":"dest"}}`

	capture := func(t *testing.T, create func(h *crudHarness)) (string, string, string, string, http.Header) {
		t.Helper()
		var method, path, rawQuery, body string
		var headers http.Header
		client := httptestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
				return
			}
			payload, _ := io.ReadAll(r.Body)
			method, path, rawQuery, body = r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(payload)
			headers = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			if r.URL.Path != "/rustfs/admin/v3/replication/legacy-metadata" {
				return
			}
			_, _ = w.Write([]byte(`{"version_identity":"source_version"}`))
		}))
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		create(h)
		return method, path, rawQuery, body, headers
	}

	assertBodySignature := func(t *testing.T, headers http.Header, body string) {
		t.Helper()
		sum := sha256.Sum256([]byte(body))
		digest := hex.EncodeToString(sum[:])
		if got := headers.Get(rustfs.ReplicationEvidenceSHA256Header); got != digest {
			t.Errorf("digest header = %q, want %q", got, digest)
		}
		authorization := headers.Get("Authorization")
		if !strings.Contains(strings.ToLower(authorization), rustfs.ReplicationEvidenceSHA256Header) {
			t.Errorf("Authorization SignedHeaders do not cover evidence digest: %s", authorization)
		}
	}

	t.Run("legacy metadata exact query and optional evidence body", func(t *testing.T) {
		method, path, rawQuery, body, headers := capture(t, func(h *crudHarness) {
			plan := legacyRepairPlan("legacy_metadata")
			plan.EvidenceJSON = types.StringValue(evidenceBody)
			resp := h.create(plan)
			requireNoDiagnostics(t, resp.Diagnostics)
			var got ReplicationMetadataRepairResourceModel
			if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
				t.Fatalf("state: %v", diags)
			}
			if got.RawJSON.ValueString() != `{"version_identity":"source_version"}` {
				t.Errorf("raw_json = %q", got.RawJSON.ValueString())
			}
		})
		if method != http.MethodPost || path != "/rustfs/admin/v3/replication/legacy-metadata" {
			t.Errorf("request = %s %s", method, path)
		}
		const wantQuery = "arn=arn%3Arustfs%3Areplication%3Aus-east-1%3Apeer%3Aphotos&bucket=photos&key=uploads%2Fimage.jpg&versionId=4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b"
		if rawQuery != wantQuery {
			t.Errorf("query = %q, want %q", rawQuery, wantQuery)
		}
		if body != evidenceBody {
			t.Errorf("sent body = %q, want verbatim evidence", body)
		}
		assertBodySignature(t, headers, evidenceBody)
	})

	t.Run("replica tags exact path body digest and version header", func(t *testing.T) {
		client := httptestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
				return
			}
			payload, _ := io.ReadAll(r.Body)
			if r.URL.Path != "/rustfs/admin/v3/replication/replica-tags/photos" {
				t.Errorf("path = %s", r.URL.Path)
			}
			if string(payload) != tagBody {
				t.Errorf("body = %s", payload)
			}
			assertBodySignature(t, r.Header.Clone(), tagBody)
			w.Header().Set("X-Amz-Version-Id", "66666666-6666-4666-8666-666666666666")
			w.WriteHeader(http.StatusOK)
		}))
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("replica_tags", "photos", "photos")
		plan.EvidenceJSON = types.StringValue(tagBody)
		resp := h.create(plan)
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("version_id"), "66666666-6666-4666-8666-666666666666")
		assertStateString(t, resp.State, path.Root("id"), "replica_tags/photos")
	})

	t.Run("replica metadata exact path body digest and version header", func(t *testing.T) {
		client := httptestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
				return
			}
			payload, _ := io.ReadAll(r.Body)
			if r.URL.Path != "/rustfs/admin/v3/replication/replica-metadata/photos" {
				t.Errorf("path = %s", r.URL.Path)
			}
			if string(payload) != evidenceBody {
				t.Errorf("body = %s", payload)
			}
			assertBodySignature(t, r.Header.Clone(), evidenceBody)
			w.Header().Set("X-Amz-Version-Id", "77777777-7777-4777-8777-777777777777")
			w.WriteHeader(http.StatusOK)
		}))
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := replicationRepairPlan("replica_metadata", "photos", "photos")
		plan.EvidenceJSON = types.StringValue(evidenceBody)
		resp := h.create(plan)
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("version_id"), "77777777-7777-4777-8777-777777777777")
	})
}

func TestReplicationMetadataRepairResourceReadDeleteUpdate(t *testing.T) {
	client, rec := routedClient(t)
	h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
	state := legacyRepairPlan("legacy_metadata")
	state.ID = types.StringValue("legacy_metadata/photos")
	state.JobID = types.StringValue("job-1")
	state.Status = types.StringValue("completed")
	state.RawJSON = types.StringValue(`{"version_identity":"source_version"}`)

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
			requestRoute{method: http.MethodPost, pathContains: "/replication/legacy-metadata", status: http.StatusOK, body: `{"status":"rerun"}`},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := legacyRepairPlan("legacy_metadata")
		plan.Triggers = triggersMap(t, "run", "2")
		state := legacyRepairPlan("legacy_metadata")
		state.ID = types.StringValue("legacy_metadata/photos")
		resp := h.update(plan, state)
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/legacy-metadata")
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
		plan := legacyRepairPlan("wrong")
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
			requestRoute{method: http.MethodPost, pathContains: "/replication/legacy-metadata", status: http.StatusOK, body: `{"version_identity":"source_version"}`},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		resp := h.create(legacyRepairPlan("legacy_metadata"))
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
			plan := replicationRepairPlan(operation, "photos", "photos")
			plan.EvidenceJSON = types.StringValue(`{"key":"k"}`)
			resp := h.create(plan)
			requireNoDiagnostics(t, resp.Diagnostics)
			rec.assertRequest(t, "POST /rustfs/admin/v3/replication/"+route+"/photos")
		}
	})

	t.Run("read and delete never call server", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		state := legacyRepairPlan("legacy_metadata")
		state.ID = types.StringValue("legacy_metadata/photos")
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
		plan := legacyRepairPlan("legacy_metadata")
		plan.Triggers = triggersMap(t, "run", "2")
		state := legacyRepairPlan("legacy_metadata")
		state.ID = types.StringValue("legacy_metadata/photos")
		requireNoDiagnostics(t, h.update(plan, state).Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v3/replication/legacy-metadata")
	})

	t.Run("old server writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.0.5"}`},
		)
		h := newCRUDHarness(t, NewReplicationMetadataRepairResource(), client)
		plan := legacyRepairPlan("legacy_metadata")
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
		plan := legacyRepairPlan("legacy_metadata")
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
	bucket := os.Getenv("RUSTFS_REPLICATION_REPAIR_BUCKET")
	key := os.Getenv("RUSTFS_REPLICATION_REPAIR_KEY")
	arn := os.Getenv("RUSTFS_REPLICATION_REPAIR_ARN")
	versionID := os.Getenv("RUSTFS_REPLICATION_REPAIR_VERSION_ID")
	if bucket == "" || key == "" || arn == "" || versionID == "" {
		t.Skip("set RUSTFS_REPLICATION_REPAIR_BUCKET, _KEY, _ARN and _VERSION_ID to a disposable replication fixture")
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_replication_metadata_repair" "test" {
  operation  = "legacy_metadata"
  bucket     = %q
  key        = %q
  arn        = %q
  version_id = %q
  confirm    = "legacy_metadata"

  triggers = {
    run = "acceptance"
  }
}
`, bucket, key, arn, versionID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("rustfs_replication_metadata_repair.test", "id", "legacy_metadata/"+bucket),
					resource.TestCheckResourceAttrSet("rustfs_replication_metadata_repair.test", "raw_json"),
				),
			},
		},
	})
}
