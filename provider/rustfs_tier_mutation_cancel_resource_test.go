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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func hasMapRequiresReplace(modifiers []planmodifier.Map) bool {
	want := fmt.Sprintf("%T", mapplanmodifier.RequiresReplace())
	for _, modifier := range modifiers {
		if fmt.Sprintf("%T", modifier) == want {
			return true
		}
	}
	return false
}

func tierMutationCancelPlan(tier, mutationID string) *TierMutationCancelResourceModel {
	return &TierMutationCancelResourceModel{
		ID:          types.StringNull(),
		Tier:        types.StringValue(tier),
		MutationID:  types.StringValue(mutationID),
		Triggers:    nullStringMap(),
		Kind:        types.StringNull(),
		State:       types.StringNull(),
		ProgressSeq: types.Int64Null(),
		IdleMillis:  types.Int64Null(),
		RawJSON:     types.StringNull(),
	}
}

func TestTierMutationCancelResourceSchema(t *testing.T) {
	sch := resourceSchemaOf(t, NewTierMutationCancelResource())
	attrs := sch.GetAttributes()
	if len(attrs) != 9 {
		t.Errorf("expected 9 attributes, got %d: %v", len(attrs), attrs)
	}
	for _, name := range []string{"tier", "mutation_id"} {
		attr, ok := attrs[name].(schema.StringAttribute)
		if !ok || !attr.Required || attr.Optional || attr.Computed {
			t.Errorf("%s must be Required only: %+v", name, attrs[name])
		}
		if !hasRequiresReplace(attr.PlanModifiers) {
			t.Errorf("%s must carry RequiresReplace", name)
		}
	}
	triggers, ok := attrs["triggers"].(schema.MapAttribute)
	if !ok || !triggers.Optional || triggers.Required || triggers.Computed {
		t.Errorf("triggers must be Optional only: %+v", attrs["triggers"])
	}
	if !hasMapRequiresReplace(triggers.PlanModifiers) {
		t.Error("triggers must carry RequiresReplace")
	}
	for _, name := range []string{"id", "kind", "state", "progress_seq", "idle_millis", "raw_json"} {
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

func TestTierMutationCancelResourceMetadata(t *testing.T) {
	resp := &frameworkresource.MetadataResponse{}
	NewTierMutationCancelResource().Metadata(context.Background(), frameworkresource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_tier_mutation_cancel" {
		t.Errorf("TypeName = %q", resp.TypeName)
	}
}

func TestTierMutationCancelResourceValidateConfig(t *testing.T) {
	h := newCRUDHarness(t, NewTierMutationCancelResource(), cannedClient(t, http.StatusOK, ""))

	t.Run("empty tier rejected", func(t *testing.T) {
		resp := h.validateConfig(tierMutationCancelPlan("", "m-1"))
		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid tier mutation cancellation", "tier must be a non-empty tier name")
	})
	t.Run("empty mutation id rejected", func(t *testing.T) {
		resp := h.validateConfig(tierMutationCancelPlan("COLD", ""))
		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid tier mutation cancellation", "mutation_id must be a non-empty mutation identifier")
	})
	t.Run("unknown values tolerated", func(t *testing.T) {
		plan := &TierMutationCancelResourceModel{Tier: types.StringUnknown(), MutationID: types.StringUnknown(), Triggers: nullStringMap()}
		resp := h.validateConfig(plan)
		requireNoDiagnostics(t, resp.Diagnostics)
	})
	t.Run("valid accepted", func(t *testing.T) {
		resp := h.validateConfig(tierMutationCancelPlan("COLD", "m-1"))
		requireNoDiagnostics(t, resp.Diagnostics)
	})
}

func TestTierMutationCancelResourceCreate(t *testing.T) {
	const payload = `{"mutationId":"m-1","tier":"COLD","kind":"edit","state":"cancelling","progressSeq":2,"idleMillis":0}`

	t.Run("sends one DELETE and records the result", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodDelete, pathContains: "/rustfs/admin/v3/tier/COLD/mutations/m-1", status: http.StatusAccepted, body: payload},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		resp := h.create(tierMutationCancelPlan("COLD", "m-1"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "DELETE /rustfs/admin/v3/tier/COLD/mutations/m-1")
		assertStateString(t, resp.State, path.Root("id"), "COLD/m-1")
		assertStateString(t, resp.State, path.Root("kind"), "edit")
		assertStateString(t, resp.State, path.Root("state"), "cancelling")
		assertStateString(t, resp.State, path.Root("raw_json"), payload)
	})

	t.Run("old server fails with version diagnostic and no state", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.0.5"}`},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		plan := tierMutationCancelPlan("COLD", "m-1")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Tier mutation cancellation is not available on this RustFS server", "DELETE /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}")
		assertDiagnosticDetail(t, resp.Diagnostics, "RustFS 1.1.0")
		assertDiagnosticDetail(t, resp.Diagnostics, "admin:SetTierAction")
		rec.assertNoRequest(t, "DELETE")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("missing mutation diagnostic names route and permission", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodDelete, pathContains: "/mutations/missing", status: http.StatusNotFound, body: s3ErrorXML("TierMutationNotFound", "No matching tier mutation")},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		plan := tierMutationCancelPlan("COLD", "missing")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Tier mutation not found", "TierMutationNotFound")
		assertDiagnosticDetail(t, resp.Diagnostics, "DELETE /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}")
		assertDiagnosticDetail(t, resp.Diagnostics, "admin:SetTierAction")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("permission error writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodDelete, pathContains: "/mutations/m-1", status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		plan := tierMutationCancelPlan("COLD", "m-1")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error cancelling tier mutation", "AccessDenied")
		assertDiagnosticDetail(t, resp.Diagnostics, "admin:SetTierAction")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("empty identifiers rejected without request", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		plan := tierMutationCancelPlan("", "m-1")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid tier mutation cancellation", "non-empty")
		assertNoRequest := rec.snapshot()
		if len(assertNoRequest) != 0 {
			t.Errorf("requests = %v, want none", assertNoRequest)
		}
		h.assertNoPartialState(resp, plan)
	})

	t.Run("bare 404 is missing not unsupported", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodDelete, pathContains: "/mutations/gone", status: http.StatusNotFound, body: `not found`},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		plan := tierMutationCancelPlan("COLD", "gone")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Tier mutation not found", "RustFS reported no matching mutation")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("mutation id only response leaves progress null", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodDelete, pathContains: "/mutations/m-1", status: http.StatusOK, body: `{"mutationId":"m-1"}`},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		resp := h.create(tierMutationCancelPlan("COLD", "m-1"))
		requireNoDiagnostics(t, resp.Diagnostics)
		var got TierMutationCancelResourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if !got.ProgressSeq.IsNull() || !got.IdleMillis.IsNull() {
			t.Errorf("absent progress/idle must stay null: %+v", got)
		}
	})

	t.Run("empty response records null result fields", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodDelete, pathContains: "/mutations/m-1", status: http.StatusOK, body: ""},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		resp := h.create(tierMutationCancelPlan("COLD", "m-1"))
		requireNoDiagnostics(t, resp.Diagnostics)
		var got TierMutationCancelResourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if !got.State.IsNull() || !got.ProgressSeq.IsNull() || !got.IdleMillis.IsNull() {
			t.Errorf("empty response must not fabricate fields: %+v", got)
		}
	})
}

func TestTierMutationCancelResourceRead(t *testing.T) {
	client, rec := routedClient(t)
	h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
	state := &TierMutationCancelResourceModel{
		ID:          types.StringValue("COLD/m-1"),
		Tier:        types.StringValue("COLD"),
		MutationID:  types.StringValue("m-1"),
		Triggers:    nullStringMap(),
		Kind:        types.StringValue("edit"),
		State:       types.StringValue("cancelling"),
		ProgressSeq: types.Int64Value(2),
		IdleMillis:  types.Int64Value(0),
		RawJSON:     types.StringValue(`{"state":"cancelling"}`),
	}
	resp := h.read(state)
	requireNoDiagnostics(t, resp.Diagnostics)
	assertStatePresent(t, resp.State)
	assertStateString(t, resp.State, path.Root("state"), "cancelling")
	if len(rec.snapshot()) != 0 {
		t.Errorf("Read must not call the server, got %v", rec.snapshot())
	}
}

func TestTierMutationCancelResourceUpdate(t *testing.T) {
	client, rec := routedClient(t,
		requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
		requestRoute{method: http.MethodDelete, pathContains: "/mutations/m-1", status: http.StatusOK, body: `{"mutationId":"m-1","kind":"edit","state":"cancelled","progressSeq":3,"idleMillis":0}`},
	)
	h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
	plan := tierMutationCancelPlan("COLD", "m-1")
	plan.Triggers = triggersMap(t, "run", "2")
	state := tierMutationCancelPlan("COLD", "m-1")
	state.ID = types.StringValue("COLD/m-1")
	state.State = types.StringValue("cancelling")
	resp := h.update(plan, state)
	requireNoDiagnostics(t, resp.Diagnostics)
	rec.assertRequest(t, "DELETE /rustfs/admin/v3/tier/COLD/mutations/m-1")
	assertStateString(t, resp.State, path.Root("state"), "cancelled")
}

func TestTierMutationCancelResourceDelete(t *testing.T) {
	client, rec := routedClient(t)
	h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
	resp := h.delete(tierMutationCancelPlan("COLD", "m-1"))
	requireNoDiagnostics(t, resp.Diagnostics)
	if len(rec.snapshot()) != 0 {
		t.Errorf("Delete must be a no-op, got %v", rec.snapshot())
	}
}

func TestTierMutationCancelResourceConfigure(t *testing.T) {
	h := newCRUDHarness(t, NewTierMutationCancelResource(), cannedClient(t, http.StatusOK, ""))
	resp := h.configure("not-a-client")
	assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Resource Configure Type", "Expected *AllClient, got: string.")
}

func TestTierMutationCancelResourceLifecyclePaths(t *testing.T) {
	t.Parallel()

	t.Run("read echoes recorded state with no server call", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		resp := h.read(&TierMutationCancelResourceModel{
			ID: types.StringValue("COLD/m-1"), Tier: types.StringValue("COLD"), MutationID: types.StringValue("m-1"),
			Triggers: nullStringMap(), State: types.StringValue("cancelling"),
		})
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("state"), "cancelling")
		if len(rec.snapshot()) != 0 {
			t.Errorf("Read made requests: %v", rec.snapshot())
		}
	})

	t.Run("delete is a no-op", func(t *testing.T) {
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		resp := h.delete(tierMutationCancelPlan("COLD", "m-1"))
		requireNoDiagnostics(t, resp.Diagnostics)
		if len(rec.snapshot()) != 0 {
			t.Errorf("Delete made requests: %v", rec.snapshot())
		}
	})

	t.Run("create accepted cancels once", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodDelete, pathContains: "/mutations/m-1", status: http.StatusAccepted, body: `{"mutationId":"m-1","kind":"edit","state":"cancelling","progressSeq":1,"idleMillis":0}`},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		resp := h.create(tierMutationCancelPlan("COLD", "m-1"))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "DELETE /rustfs/admin/v3/tier/COLD/mutations/m-1")
	})

	t.Run("failed create writes no state", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodDelete, pathContains: "/mutations/m-1", status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		plan := tierMutationCancelPlan("COLD", "m-1")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error cancelling tier mutation", "AccessDenied")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("missing mutation reports not found", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodDelete, pathContains: "/mutations/gone", status: http.StatusNotFound, body: s3ErrorXML("TierMutationNotFound", "No matching tier mutation")},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		plan := tierMutationCancelPlan("COLD", "gone")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Tier mutation not found", "No matching tier mutation")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("old server diagnostic", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.0.5"}`},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		plan := tierMutationCancelPlan("COLD", "m-1")
		resp := h.create(plan)
		assertErrorDiagnostic(t, resp.Diagnostics, "Tier mutation cancellation is not available on this RustFS server", "RustFS 1.1.0 or later")
		h.assertNoPartialState(resp, plan)
	})

	t.Run("trigger update re-runs once", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodDelete, pathContains: "/mutations/m-1", status: http.StatusOK, body: `{"mutationId":"m-1","kind":"edit","state":"cancelled","progressSeq":2,"idleMillis":0}`},
		)
		h := newCRUDHarness(t, NewTierMutationCancelResource(), client)
		plan := tierMutationCancelPlan("COLD", "m-1")
		plan.Triggers = triggersMap(t, "run", "3")
		state := tierMutationCancelPlan("COLD", "m-1")
		state.ID = types.StringValue("COLD/m-1")
		resp := h.update(plan, state)
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "DELETE /rustfs/admin/v3/tier/COLD/mutations/m-1")
	})
}

func TestAccTierMutationCancelResource(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	tier := os.Getenv("RUSTFS_TIER_MUTATION_TIER")
	mutationID := os.Getenv("RUSTFS_TIER_MUTATION_ID")
	if tier == "" || mutationID == "" {
		t.Skip("set RUSTFS_TIER_MUTATION_TIER and RUSTFS_TIER_MUTATION_ID to an active disposable tier mutation; cancellation is destructive and never starts a mutation")
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_tier_mutation_cancel" "test" {
  tier        = %q
  mutation_id = %q
  triggers = {
    run = "acceptance"
  }
}
`, tier, mutationID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("rustfs_tier_mutation_cancel.test", "id", tier+"/"+mutationID),
					resource.TestCheckResourceAttrSet("rustfs_tier_mutation_cancel.test", "state"),
					resource.TestCheckResourceAttrSet("rustfs_tier_mutation_cancel.test", "raw_json"),
				),
			},
		},
	})
}
