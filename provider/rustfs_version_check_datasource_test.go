// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func readVersionCheck(t *testing.T, d *VersionCheckDataSource, sch datasourceschema.Schema) *datasource.ReadResponse {
	t.Helper()
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sch}}
	d.Read(context.Background(), datasource.ReadRequest{
		Config: dataSourceConfig(t, sch, VersionCheckDataSourceModel{
			ID:              types.StringNull(),
			CurrentVersion:  types.StringNull(),
			LatestVersion:   types.StringNull(),
			UpdateAvailable: types.BoolNull(),
			RawJSON:         types.StringNull(),
		}),
	}, resp)
	return resp
}

func TestVersionCheckDataSourceSchema(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewVersionCheckDataSource())
	for _, name := range []string{"id", "current_version", "latest_version", "update_available", "raw_json"} {
		attr, ok := sch.Attributes[name]
		if !ok {
			t.Errorf("missing schema attribute %q", name)
			continue
		}
		if !attr.IsComputed() || attr.IsRequired() || attr.IsOptional() {
			t.Errorf("%s must be Computed only", name)
		}
		if attr.GetDescription() == "" {
			t.Errorf("%s has no description", name)
		}
	}
	if _, ok := sch.Attributes["update_available"].(datasourceschema.BoolAttribute); !ok {
		t.Error("update_available must be a BoolAttribute")
	}
}

func TestVersionCheckDataSourceMetadata(t *testing.T) {
	resp := &datasource.MetadataResponse{}
	NewVersionCheckDataSource().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_version_check" {
		t.Errorf("TypeName = %q", resp.TypeName)
	}
}

func TestVersionCheckDataSourceConfigure(t *testing.T) {
	t.Run("nil provider data", func(t *testing.T) {
		d := NewVersionCheckDataSource().(*VersionCheckDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client != nil {
			t.Error("client must stay unset")
		}
	})
	t.Run("foreign provider data", func(t *testing.T) {
		d := NewVersionCheckDataSource().(*VersionCheckDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: "not-a-client"}, resp)
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Data Source Configure Type", "Expected *AllClient, got: string.")
	})
	t.Run("all client", func(t *testing.T) {
		srv, _ := newRecorderServer(t, http.StatusOK, "")
		d := NewVersionCheckDataSource().(*VersionCheckDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: newUnitAllClient(srv)}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client == nil {
			t.Error("client was not set")
		}
	})
}

func TestVersionCheckDataSourceRead(t *testing.T) {
	const payload = `{"current_version":"1.1.0","latest_version":"1.2.0","update_available":true}`
	t.Run("surfaces the version check", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "version-check", status: http.StatusOK, body: payload},
		)
		d := NewVersionCheckDataSource().(*VersionCheckDataSource)
		d.client = client
		resp := readVersionCheck(t, d, dataSourceSchemaOf(t, d))
		requireNoDiagnostics(t, resp.Diagnostics)
		rec.assertRequest(t, "GET /rustfs/admin/v3/version-check")

		var got VersionCheckDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if got.ID.ValueString() != "version-check" || got.CurrentVersion.ValueString() != "1.1.0" ||
			got.LatestVersion.ValueString() != "1.2.0" || !got.UpdateAvailable.ValueBool() ||
			got.RawJSON.ValueString() != payload {
			t.Errorf("state = %+v", got)
		}
	})

	t.Run("nullable latest release", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "version-check", status: http.StatusOK, body: `{"current_version":"1.1.0","update_available":false}`},
		)
		d := NewVersionCheckDataSource().(*VersionCheckDataSource)
		d.client = client
		resp := readVersionCheck(t, d, dataSourceSchemaOf(t, d))
		requireNoDiagnostics(t, resp.Diagnostics)
		var got VersionCheckDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if !got.LatestVersion.IsNull() {
			t.Errorf("latest_version = %v, want null", got.LatestVersion)
		}
		if got.UpdateAvailable.ValueBool() {
			t.Error("update_available = true, want false")
		}
	})

	t.Run("omitted fields stay null", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "version-check", status: http.StatusOK, body: `{}`},
		)
		d := NewVersionCheckDataSource().(*VersionCheckDataSource)
		d.client = client
		resp := readVersionCheck(t, d, dataSourceSchemaOf(t, d))
		requireNoDiagnostics(t, resp.Diagnostics)
		var got VersionCheckDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		if !got.CurrentVersion.IsNull() || !got.LatestVersion.IsNull() || !got.UpdateAvailable.IsNull() {
			t.Errorf("omitted fields must be null, got %+v", got)
		}
		if got.RawJSON.ValueString() != `{}` {
			t.Errorf("raw_json = %q", got.RawJSON.ValueString())
		}
	})

	t.Run("unsupported route on 1.1.0", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "version-check", status: http.StatusNotImplemented, body: s3ErrorXML("NotImplemented", "not implemented")},
		)
		d := NewVersionCheckDataSource().(*VersionCheckDataSource)
		d.client = client
		resp := readVersionCheck(t, d, dataSourceSchemaOf(t, d))
		assertErrorDiagnostic(t, resp.Diagnostics, "Version check is not available on this RustFS server", "GET /rustfs/admin/v3/version-check")
		rec.assertRequest(t, "version-check")
	})

	t.Run("older server is gated without sending the route", func(t *testing.T) {
		client, rec := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.0.5"}`},
		)
		d := NewVersionCheckDataSource().(*VersionCheckDataSource)
		d.client = client
		resp := readVersionCheck(t, d, dataSourceSchemaOf(t, d))
		assertErrorDiagnostic(t, resp.Diagnostics, "Version check is not available on this RustFS server", "requires RustFS 1.1.0 or later")
		rec.assertNoRequest(t, "version-check")
	})

	t.Run("server error", func(t *testing.T) {
		client, _ := routedClient(t,
			requestRoute{method: http.MethodGet, pathContains: "healthinfo", status: http.StatusOK, body: `{"version":"refs/tags/1.1.0"}`},
			requestRoute{method: http.MethodGet, pathContains: "version-check", status: http.StatusForbidden, body: s3ErrorXML("AccessDenied", "nope")},
		)
		d := NewVersionCheckDataSource().(*VersionCheckDataSource)
		d.client = client
		resp := readVersionCheck(t, d, dataSourceSchemaOf(t, d))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading version check", "AccessDenied")
	})
}

func TestAccVersionCheckDataSource(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig() + `
data "rustfs_version_check" "test" {}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.rustfs_version_check.test", "id", "version-check"),
					resource.TestCheckResourceAttrSet("data.rustfs_version_check.test", "current_version"),
					resource.TestCheckResourceAttrSet("data.rustfs_version_check.test", "update_available"),
					resource.TestCheckResourceAttrSet("data.rustfs_version_check.test", "raw_json"),
				),
			},
		},
	})
}
