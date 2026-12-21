// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func accountPermissionsModel(checks types.List) AccountPermissionsDataSourceModel {
	return AccountPermissionsDataSourceModel{
		ID:      types.StringNull(),
		Checks:  checks,
		Results: types.ListNull(accountPermissionResultObjectType),
		RawJSON: types.StringNull(),
	}
}

func checksList(t *testing.T, checks []string) types.List {
	t.Helper()
	list, diags := types.ListValueFrom(context.Background(), types.StringType, checks)
	if diags.HasError() {
		t.Fatalf("building checks list: %v", diags)
	}
	return list
}

func readAccountPermissions(t *testing.T, d *AccountPermissionsDataSource, sch datasourceschema.Schema, model AccountPermissionsDataSourceModel) *datasource.ReadResponse {
	t.Helper()
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sch}}
	d.Read(context.Background(), datasource.ReadRequest{Config: dataSourceConfig(t, sch, model)}, resp)
	return resp
}

func TestPermissionsDataSourceSchema(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewAccountPermissionsDataSource())
	for _, name := range []string{"id", "checks", "results", "raw_json"} {
		attr, ok := sch.Attributes[name]
		if !ok {
			t.Errorf("missing schema attribute %q", name)
			continue
		}
		if attr.GetDescription() == "" {
			t.Errorf("%s has no description", name)
		}
	}
	checks, ok := sch.Attributes["checks"].(datasourceschema.ListAttribute)
	if !ok || !checks.Required || checks.Computed || checks.Optional {
		t.Fatalf("checks must be Required only: %+v", sch.Attributes["checks"])
	}
	if checks.ElementType != types.StringType {
		t.Errorf("checks element type = %v, want string", checks.ElementType)
	}
	results, ok := sch.Attributes["results"].(datasourceschema.ListNestedAttribute)
	if !ok || !results.Computed {
		t.Fatalf("results must be a computed nested list: %+v", sch.Attributes["results"])
	}
	for _, name := range []string{"check", "decision", "potential", "potential_json"} {
		attr, ok := results.NestedObject.Attributes[name]
		if !ok || !attr.IsComputed() || attr.GetDescription() == "" {
			t.Errorf("results.%s must be computed with a description: %+v", name, attr)
		}
	}
	for _, name := range []string{"id", "raw_json"} {
		attr, ok := sch.Attributes[name].(datasourceschema.StringAttribute)
		if !ok || !attr.Computed || attr.Required || attr.Optional {
			t.Errorf("%s must be Computed only", name)
		}
	}
}

func TestPermissionsDataSourceMetadata(t *testing.T) {
	resp := &datasource.MetadataResponse{}
	NewAccountPermissionsDataSource().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_account_permissions" {
		t.Errorf("TypeName = %q", resp.TypeName)
	}
}

func TestPermissionsDataSourceConfigure(t *testing.T) {
	t.Run("nil provider data", func(t *testing.T) {
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client != nil {
			t.Error("client must stay unset")
		}
	})
	t.Run("foreign provider data", func(t *testing.T) {
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: "not-a-client"}, resp)
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Data Source Configure Type", "Expected *AllClient, got: string.")
	})
	t.Run("all client", func(t *testing.T) {
		srv, _ := newRecorderServer(t, http.StatusOK, "")
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: newUnitAllClient(srv)}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client == nil {
			t.Error("client was not set")
		}
	})
}

func TestPermissionsDataSourceValidateConfig(t *testing.T) {
	d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
	sch := dataSourceSchemaOf(t, d)
	validate := func(t *testing.T, model AccountPermissionsDataSourceModel) *datasource.ValidateConfigResponse {
		t.Helper()
		resp := &datasource.ValidateConfigResponse{}
		d.ValidateConfig(context.Background(), datasource.ValidateConfigRequest{
			Config: dataSourceConfig(t, sch, model),
		}, resp)
		return resp
	}

	t.Run("128 checks accepted", func(t *testing.T) {
		checks := make([]string, 128)
		for i := range checks {
			checks[i] = "a"
		}
		resp := validate(t, accountPermissionsModel(checksList(t, checks)))
		requireNoDiagnostics(t, resp.Diagnostics)
	})

	t.Run("129 checks rejected", func(t *testing.T) {
		checks := make([]string, 129)
		for i := range checks {
			checks[i] = "a"
		}
		resp := validate(t, accountPermissionsModel(checksList(t, checks)))
		assertErrorDiagnostic(t, resp.Diagnostics, "Too many account permission checks", "at most 128")
	})

	t.Run("64 KiB body boundary", func(t *testing.T) {
		checks := make([]string, 64)
		for i := range checks {
			checks[i] = strings.Repeat("a", 1000)
		}
		bodyLen := func(list []string) int {
			body, err := json.Marshal(struct {
				Checks []string `json:"checks"`
			}{Checks: list})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			return len(body)
		}
		extra := accountPermissionsMaxBodyBytes - bodyLen(checks)
		if extra < 0 {
			t.Fatalf("base test body already too large")
		}
		checks[0] += strings.Repeat("a", extra)
		if got := bodyLen(checks); got != accountPermissionsMaxBodyBytes {
			t.Fatalf("boundary body = %d, want %d", got, accountPermissionsMaxBodyBytes)
		}
		resp := validate(t, accountPermissionsModel(checksList(t, checks)))
		requireNoDiagnostics(t, resp.Diagnostics)

		checks[0] += "a"
		resp = validate(t, accountPermissionsModel(checksList(t, checks)))
		assertErrorDiagnostic(t, resp.Diagnostics, "Account permission request body is too large", "64 KiB")
	})

	t.Run("unknown list deferred", func(t *testing.T) {
		resp := validate(t, accountPermissionsModel(types.ListUnknown(types.StringType)))
		requireNoDiagnostics(t, resp.Diagnostics)
	})

	t.Run("unknown element deferred", func(t *testing.T) {
		list := types.ListValueMust(types.StringType, []attr.Value{types.StringUnknown()})
		resp := validate(t, accountPermissionsModel(list))
		requireNoDiagnostics(t, resp.Diagnostics)
	})
}

func TestPermissionsDataSourceRead(t *testing.T) {
	const payload = `{"results":[` +
		`{"id":"s3:ListBucket","decision":"allowed"},` +
		`{"id":"s3:GetObject","decision":"denied"},` +
		`{"id":"s3:PutObject","decision":"unknown","potential":true},` +
		`{"id":"s3:GetObjectAcl","decision":"unknown","potential":{"would":"allow"}}` +
		`]}`

	t.Run("surfaces per-check verdicts", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v4/account/permissions", status: http.StatusOK, body: payload},
		)
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		d.client = client
		model := accountPermissionsModel(checksList(t, []string{"s3:ListBucket", "s3:GetObject", "s3:PutObject", "s3:GetObjectAcl"}))
		resp := readAccountPermissions(t, d, dataSourceSchemaOf(t, d), model)
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "POST /rustfs/admin/v4/account/permissions")

		var got AccountPermissionsDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if got.ID.ValueString() != "account-permissions" || got.RawJSON.ValueString() != payload {
			t.Errorf("state id/raw = %q/%q", got.ID.ValueString(), got.RawJSON.ValueString())
		}
		var results []accountPermissionResultModel
		if diags := got.Results.ElementsAs(context.Background(), &results, false); diags.HasError() {
			t.Fatalf("results: %v", diags)
		}
		if len(results) != 4 {
			t.Fatalf("results = %+v", results)
		}
		if results[0].Check.ValueString() != "s3:ListBucket" || results[0].Decision.ValueString() != "allowed" ||
			!results[0].Potential.IsNull() || !results[0].PotentialJSON.IsNull() {
			t.Errorf("result[0] = %+v", results[0])
		}
		if results[1].Check.ValueString() != "s3:GetObject" || results[1].Decision.ValueString() != "denied" ||
			!results[1].Potential.IsNull() || !results[1].PotentialJSON.IsNull() {
			t.Errorf("result[1] = %+v", results[1])
		}
		if results[2].Decision.ValueString() != "unknown" || results[2].Potential.IsNull() ||
			!results[2].Potential.ValueBool() || results[2].PotentialJSON.ValueString() != "true" {
			t.Errorf("result[2] = %+v", results[2])
		}
		// Non-boolean potential must be surfaced in potential_json instead of
		// silently dropped.
		if !results[3].Potential.IsNull() ||
			results[3].PotentialJSON.ValueString() != `{"would":"allow"}` {
			t.Errorf("result[3] = %+v", results[3])
		}
	})

	t.Run("missing results key is an error", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v4/account/permissions", status: http.StatusOK, body: `{}`},
		)
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		d.client = client
		resp := readAccountPermissions(t, d, dataSourceSchemaOf(t, d), accountPermissionsModel(checksList(t, []string{"s3:ListBucket"})))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error checking account permissions", "missing the results array")
	})

	t.Run("read enforces 128 check limit", func(t *testing.T) {
		client, rec := routedClient(t)
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		d.client = client
		checks := make([]string, 129)
		for i := range checks {
			checks[i] = "a"
		}
		resp := readAccountPermissions(t, d, dataSourceSchemaOf(t, d), accountPermissionsModel(checksList(t, checks)))
		assertErrorDiagnostic(t, resp.Diagnostics, "Too many account permission checks", "at most 128")
		if len(rec.snapshot()) != 0 {
			t.Errorf("read called the server despite exceeding the check limit: %v", rec.snapshot())
		}
	})

	t.Run("read enforces 64 KiB body limit", func(t *testing.T) {
		client, rec := routedClient(t)
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		d.client = client
		checks := []string{strings.Repeat("a", accountPermissionsMaxBodyBytes+1)}
		resp := readAccountPermissions(t, d, dataSourceSchemaOf(t, d), accountPermissionsModel(checksList(t, checks)))
		assertErrorDiagnostic(t, resp.Diagnostics, "Account permission request body is too large", "64 KiB")
		if len(rec.snapshot()) != 0 {
			t.Errorf("read called the server despite exceeding the body limit: %v", rec.snapshot())
		}
	})

	t.Run("empty results", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v4/account/permissions", status: http.StatusOK, body: `{"results":[]}`},
		)
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		d.client = client
		resp := readAccountPermissions(t, d, dataSourceSchemaOf(t, d), accountPermissionsModel(checksList(t, []string{"s3:ListBucket"})))
		requireNoDiagnostics(t, resp.Diagnostics)
		var got AccountPermissionsDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		var results []accountPermissionResultModel
		if diags := got.Results.ElementsAs(context.Background(), &results, false); diags.HasError() {
			t.Fatalf("results: %v", diags)
		}
		if len(results) != 0 {
			t.Errorf("results = %+v, want empty", results)
		}
	})

	t.Run("511 names v4 and 1.1.0", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v4/account/permissions", status: http.StatusUpgradeRequired, body: ""},
		)
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		d.client = client
		resp := readAccountPermissions(t, d, dataSourceSchemaOf(t, d), accountPermissionsModel(checksList(t, []string{"s3:ListBucket"})))
		assertErrorDiagnostic(t, resp.Diagnostics, "Account permissions check is not available on this RustFS server", "v4")
		assertDiagnosticDetail(t, resp.Diagnostics, "RustFS 1.1.0")
	})

	t.Run("501 unsupported", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v4/account/permissions", status: http.StatusNotImplemented, body: s3ErrorXML("NotImplemented", "not implemented")},
		)
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		d.client = client
		resp := readAccountPermissions(t, d, dataSourceSchemaOf(t, d), accountPermissionsModel(checksList(t, []string{"s3:ListBucket"})))
		assertErrorDiagnostic(t, resp.Diagnostics, "Account permissions check is not available on this RustFS server", "POST /rustfs/admin/v4/account/permissions")
	})

	t.Run("older server gated before route", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.0.3"}`},
		)
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		d.client = client
		resp := readAccountPermissions(t, d, dataSourceSchemaOf(t, d), accountPermissionsModel(checksList(t, []string{"s3:ListBucket"})))
		assertErrorDiagnostic(t, resp.Diagnostics, "Account permissions check is not available on this RustFS server", "requires RustFS 1.1.0")
		rec.assertNoRequest(t, "account/permissions")
	})

	t.Run("structured server error", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodPost, pathContains: "/rustfs/admin/v4/account/permissions", status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		d := NewAccountPermissionsDataSource().(*AccountPermissionsDataSource)
		d.client = client
		resp := readAccountPermissions(t, d, dataSourceSchemaOf(t, d), accountPermissionsModel(checksList(t, []string{"s3:ListBucket"})))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error checking account permissions", "AccessDenied")
	})
}

func TestAccAccountPermissionsDataSource(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig() + `
data "rustfs_account_permissions" "test" {
  checks = ["s3:ListBucket"]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.rustfs_account_permissions.test", "id", "account-permissions"),
					resource.TestCheckResourceAttrSet("data.rustfs_account_permissions.test", "raw_json"),
					resource.TestCheckResourceAttr("data.rustfs_account_permissions.test", "results.#", "1"),
					resource.TestCheckResourceAttrSet("data.rustfs_account_permissions.test", "results.0.decision"),
				),
			},
		},
	})
}
