// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &VersionCheckDataSource{}

// VersionCheckDataSource reads the server's own version check
// (GET /rustfs/admin/v3/version-check). The route is read-only and requires
// RustFS 1.1.0 or later and the admin:ServerInfo permission; older servers
// produce a version-aware diagnostic instead of failing with a raw 501.
type VersionCheckDataSource struct {
	client *AllClient
}

type VersionCheckDataSourceModel struct {
	ID              types.String `tfsdk:"id"`
	CurrentVersion  types.String `tfsdk:"current_version"`
	LatestVersion   types.String `tfsdk:"latest_version"`
	UpdateAvailable types.Bool   `tfsdk:"update_available"`
	RawJSON         types.String `tfsdk:"raw_json"`
}

func NewVersionCheckDataSource() datasource.DataSource {
	return &VersionCheckDataSource{}
}

func (d *VersionCheckDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_version_check"
}

func (d *VersionCheckDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	description := "Read the RustFS server's version check " +
		"(GET /rustfs/admin/v3/version-check): the version the server runs, the latest release it knows " +
		"about, whether an update is available and the raw JSON response.\n\n" +
		"RustFS 1.1.0 or later is required; older servers fail with a version-aware diagnostic. The route " +
		"requires the `admin:ServerInfo` admin permission. It is read-only and credential-scoped: the " +
		"answer depends on the credentials that sign the request, and the latest release can be absent " +
		"(null) when the server cannot determine it. `raw_json` keeps the full response so release metadata " +
		"a newer server adds stays available."
	resp.Schema = schema.Schema{
		Description:         "Read the RustFS server's version check",
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Data source identifier, always `version-check`.",
			},
			"current_version": schema.StringAttribute{
				Computed:    true,
				Description: "Version the RustFS server reports it is running, as reported by the server. Null when the server omits it.",
			},
			"latest_version": schema.StringAttribute{
				Computed:    true,
				Description: "Latest RustFS release the server knows about. Null when the server did not report one.",
			},
			"update_available": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the server considers a newer RustFS release available. Null when the server omits it.",
			},
			"raw_json": schema.StringAttribute{
				Computed: true,
				Description: "Raw JSON response as returned by the version-check route, including any " +
					"release metadata a newer server adds.",
			},
		},
	}
}

func (d *VersionCheckDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*AllClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *AllClient, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}
	d.client = client
}

func (d *VersionCheckDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	check, err := d.client.RustClient.GetVersionCheck(ctx)
	if err != nil {
		var unsupported *rustfs.UnsupportedFeatureError
		if errors.As(err, &unsupported) {
			resp.Diagnostics.AddError(
				"Version check is not available on this RustFS server",
				unsupported.Error()+". Upgrade RustFS to a release that implements the route, or remove the "+
					"rustfs_version_check data source from the configuration.",
			)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading version check",
			"Could not read the RustFS version check: "+err.Error(),
		)
		return
	}

	state := VersionCheckDataSourceModel{
		ID:              types.StringValue("version-check"),
		CurrentVersion:  types.StringPointerValue(check.CurrentVersion),
		LatestVersion:   types.StringPointerValue(check.LatestVersion),
		UpdateAvailable: boolPointerValue(check.UpdateAvailable),
		RawJSON:         types.StringValue(check.RawJSON),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func boolPointerValue(value *bool) types.Bool {
	if value == nil {
		return types.BoolNull()
	}
	return types.BoolValue(*value)
}

func init() {
	registerDataSource(NewVersionCheckDataSource)
}
