// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"os"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func tierMutationModel(tier string, mutationID types.String) TierMutationDataSourceModel {
	return TierMutationDataSourceModel{
		ID:          types.StringNull(),
		Tier:        types.StringValue(tier),
		MutationID:  mutationID,
		Kind:        types.StringNull(),
		State:       types.StringNull(),
		ProgressSeq: types.Int64Null(),
		IdleMillis:  types.Int64Null(),
		RawJSON:     types.StringNull(),
	}
}

func readTierMutation(t *testing.T, d *TierMutationDataSource, sch datasourceschema.Schema, model TierMutationDataSourceModel) *datasource.ReadResponse {
	t.Helper()
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sch}}
	d.Read(context.Background(), datasource.ReadRequest{Config: dataSourceConfig(t, sch, model)}, resp)
	return resp
}

func TestTierMutationDataSourceSchema(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewTierMutationDataSource())
	for _, name := range []string{"id", "tier", "mutation_id", "kind", "state", "progress_seq", "idle_millis", "raw_json"} {
		attr, ok := sch.Attributes[name]
		if !ok {
			t.Errorf("missing schema attribute %q", name)
			continue
		}
		if attr.GetDescription() == "" {
			t.Errorf("%s has no description", name)
		}
	}
	tier, ok := sch.Attributes["tier"].(datasourceschema.StringAttribute)
	if !ok || !tier.Required || tier.Optional || tier.Computed {
		t.Errorf("tier must be Required only: %+v", sch.Attributes["tier"])
	}
	mutationID, ok := sch.Attributes["mutation_id"].(datasourceschema.StringAttribute)
	if !ok || !mutationID.Optional || !mutationID.Computed || mutationID.Required {
		t.Errorf("mutation_id must be Optional+Computed: %+v", sch.Attributes["mutation_id"])
	}
	for _, name := range []string{"id", "kind", "state", "progress_seq", "idle_millis", "raw_json"} {
		attr := sch.Attributes[name]
		if !attr.IsComputed() || attr.IsRequired() || attr.IsOptional() {
			t.Errorf("%s must be Computed only", name)
		}
	}
}

func TestTierMutationDataSourceMetadata(t *testing.T) {
	resp := &datasource.MetadataResponse{}
	NewTierMutationDataSource().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_tier_mutation" {
		t.Errorf("TypeName = %q", resp.TypeName)
	}
}

func TestTierMutationDataSourceConfigure(t *testing.T) {
	t.Run("nil provider data", func(t *testing.T) {
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client != nil {
			t.Error("client must stay unset")
		}
	})
	t.Run("foreign provider data", func(t *testing.T) {
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: "not-a-client"}, resp)
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Data Source Configure Type", "Expected *AllClient, got: string.")
	})
	t.Run("all client", func(t *testing.T) {
		srv, _ := newRecorderServer(t, http.StatusOK, "")
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: newUnitAllClient(srv)}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client == nil {
			t.Error("client was not set")
		}
	})
}

func TestTierMutationDataSourceRead(t *testing.T) {
	const payload = `{"mutationId":"4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b","tier":"COLD","kind":"edit","state":"scanning","progressSeq":7,"idleMillis":12}`

	t.Run("latest mutation", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "/rustfs/admin/v3/tier/COLD/mutation", status: http.StatusOK, body: payload},
		)
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		d.client = client
		resp := readTierMutation(t, d, dataSourceSchemaOf(t, d), tierMutationModel("COLD", types.StringNull()))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "GET /rustfs/admin/v3/tier/COLD/mutation")

		var got TierMutationDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if got.ID.ValueString() != "COLD/4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b" ||
			got.MutationID.ValueString() != "4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b" ||
			got.Kind.ValueString() != "edit" || got.State.ValueString() != "scanning" ||
			got.ProgressSeq.ValueInt64() != 7 || got.IdleMillis.ValueInt64() != 12 ||
			got.RawJSON.ValueString() != payload {
			t.Errorf("state = %+v", got)
		}
	})

	t.Run("by id", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "/rustfs/admin/v3/tier/COLD/mutations/m-1", status: http.StatusOK, body: `{"mutationId":"m-1","kind":"remove","state":"committed","progressSeq":0,"idleMillis":0}`},
		)
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		d.client = client
		resp := readTierMutation(t, d, dataSourceSchemaOf(t, d), tierMutationModel("COLD", types.StringValue("m-1")))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "/rustfs/admin/v3/tier/COLD/mutations/m-1")
		var got TierMutationDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if got.ProgressSeq.IsNull() || got.ProgressSeq.ValueInt64() != 0 ||
			got.IdleMillis.IsNull() || got.IdleMillis.ValueInt64() != 0 {
			t.Errorf("explicit zero progress/idle must stay present as zero: %+v", got)
		}
	})

	t.Run("mutation id only leaves progress and idle null", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "/mutation", status: http.StatusOK, body: `{"mutationId":"m-only"}`},
		)
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		d.client = client
		resp := readTierMutation(t, d, dataSourceSchemaOf(t, d), tierMutationModel("COLD", types.StringNull()))
		requireNoDiagnostics(t, resp.Diagnostics)
		var got TierMutationDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if got.ID.ValueString() != "COLD/m-only" || got.MutationID.ValueString() != "m-only" ||
			!got.ProgressSeq.IsNull() || !got.IdleMillis.IsNull() || !got.Kind.IsNull() || !got.State.IsNull() {
			t.Errorf("absent fields must be null, never fabricated zeros: %+v", got)
		}
	})

	t.Run("empty document for latest exposes nulls", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "/mutation", status: http.StatusOK, body: `{}`},
		)
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		d.client = client
		resp := readTierMutation(t, d, dataSourceSchemaOf(t, d), tierMutationModel("COLD", types.StringNull()))
		requireNoDiagnostics(t, resp.Diagnostics)
		var got TierMutationDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if got.ID.ValueString() != "COLD/latest" || !got.MutationID.IsNull() || !got.Kind.IsNull() ||
			!got.State.IsNull() || !got.ProgressSeq.IsNull() || !got.IdleMillis.IsNull() {
			t.Errorf("state = %+v, want explicit nulls", got)
		}
		if got.RawJSON.ValueString() != `{}` {
			t.Errorf("raw_json = %q", got.RawJSON.ValueString())
		}
	})

	t.Run("empty document for requested id is not found", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "/mutations/missing", status: http.StatusOK, body: `{}`},
		)
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		d.client = client
		resp := readTierMutation(t, d, dataSourceSchemaOf(t, d), tierMutationModel("COLD", types.StringValue("missing")))
		assertErrorDiagnostic(t, resp.Diagnostics, "Tier mutation not found", "missing")
	})

	t.Run("missing mutation is not unsupported", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "/mutations/missing", status: http.StatusNotFound, body: s3ErrorXML("TierMutationNotFound", "No matching tier mutation")},
		)
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		d.client = client
		resp := readTierMutation(t, d, dataSourceSchemaOf(t, d), tierMutationModel("COLD", types.StringValue("missing")))
		assertErrorDiagnostic(t, resp.Diagnostics, "Tier mutation not found", "TierMutationNotFound")
		assertDiagnosticDetail(t, resp.Diagnostics, "admin:ListTierAction")
	})

	t.Run("bare 404 by id is missing not unsupported", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "/mutations/missing", status: http.StatusNotFound, body: `not found`},
		)
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		d.client = client
		resp := readTierMutation(t, d, dataSourceSchemaOf(t, d), tierMutationModel("COLD", types.StringValue("missing")))
		assertErrorDiagnostic(t, resp.Diagnostics, "Tier mutation not found", "tier \"COLD\" and mutation id \"missing\"")
	})

	t.Run("unsupported route", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "/mutation", status: http.StatusNotImplemented, body: s3ErrorXML("NotImplemented", "not implemented")},
		)
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		d.client = client
		resp := readTierMutation(t, d, dataSourceSchemaOf(t, d), tierMutationModel("COLD", types.StringNull()))
		assertErrorDiagnostic(t, resp.Diagnostics, "Tier mutation status is not available on this RustFS server", "GET /rustfs/admin/v3/tier/{tier}/mutation")
	})

	t.Run("older server gated", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.0.5"}`},
		)
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		d.client = client
		resp := readTierMutation(t, d, dataSourceSchemaOf(t, d), tierMutationModel("COLD", types.StringNull()))
		assertErrorDiagnostic(t, resp.Diagnostics, "Tier mutation status is not available on this RustFS server", "requires RustFS 1.1.0 or later")
		rec.assertNoRequest(t, "/mutation")
	})

	t.Run("structured error", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "/mutation", status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		d := NewTierMutationDataSource().(*TierMutationDataSource)
		d.client = client
		resp := readTierMutation(t, d, dataSourceSchemaOf(t, d), tierMutationModel("COLD", types.StringNull()))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading tier mutation", "AccessDenied")
		assertDiagnosticDetail(t, resp.Diagnostics, "admin:ListTierAction")
	})
}

func TestAccTierMutationDataSource(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	client := testAccRustClient()
	if _, err := client.GetTierMutation(context.Background(), "COLD"); err != nil {
		if rustfs.IsUnsupportedFeature(err) || rustfs.IsAPIErrorCode(err, "TierMutationNotFound", "NoSuchTierMutation", "NoSuchKey") {
			t.Skipf("no active COLD tier mutation to read, skipping: %v", err)
		}
		t.Fatalf("probing tier mutation route failed: %v", err)
	}
	if os.Getenv("RUSTFS_TIER_MUTATION_ACCEPTANCE") == "1" {
		t.Log("tier mutation acceptance fixture opt-in detected")
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig() + `
data "rustfs_tier_mutation" "test" {
  tier = "COLD"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.rustfs_tier_mutation.test", "id"),
					resource.TestCheckResourceAttrSet("data.rustfs_tier_mutation.test", "mutation_id"),
					resource.TestCheckResourceAttrSet("data.rustfs_tier_mutation.test", "state"),
					resource.TestCheckResourceAttrSet("data.rustfs_tier_mutation.test", "raw_json"),
				),
			},
		},
	})
}
