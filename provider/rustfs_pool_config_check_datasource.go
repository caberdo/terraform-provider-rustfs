// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &PoolConfigCheckDataSource{}

func NewPoolConfigCheckDataSource() datasource.DataSource {
	return &PoolConfigCheckDataSource{}
}

type PoolConfigCheckDataSource struct {
	client *AllClient
}

type poolCandidateConfigModel struct {
	Mode           types.String `tfsdk:"mode"`
	Volumes        types.List   `tfsdk:"volumes"`
	VolumesSpec    types.String `tfsdk:"volumes_spec"`
	ConfigFilePath types.String `tfsdk:"config_file_path"`
}

type PoolConfigCheckDataSourceModel struct {
	poolCandidateConfigModel

	ID                 types.String `tfsdk:"id"`
	Verdict            types.String `tfsdk:"verdict"`
	Valid              types.Bool   `tfsdk:"valid"`
	Summary            types.String `tfsdk:"summary"`
	Messages           types.List   `tfsdk:"messages"`
	Errors             types.List   `tfsdk:"errors"`
	Warnings           types.List   `tfsdk:"warnings"`
	TransitionKind     types.String `tfsdk:"transition_kind"`
	CanExitMaintenance types.Bool   `tfsdk:"can_exit_maintenance"`
	CheckedAt          types.String `tfsdk:"checked_at"`
	Source             types.String `tfsdk:"source"`
	ConfigSha256       types.String `tfsdk:"config_sha256"`
	CandidateVolumes   types.List   `tfsdk:"candidate_volumes"`
	RawJSON            types.String `tfsdk:"raw_json"`
}

func (d *PoolConfigCheckDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pool_config_check"
}

func (d *PoolConfigCheckDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	description := "Check a candidate pool configuration without changing the deployment in RustFS 1.1.0 " +
		"or later (POST /rustfs/admin/v3/pools/config/check). The server reports whether the topology " +
		"transition is valid, whether maintenance could exit, and structured errors and warnings. " +
		"The call is side-effect free. Requires `admin:Decommission`."
	resp.Schema = schema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Data source identifier.",
			},
			"mode": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Intended transition mode: `expand` or `decommission`. Omit to let the server infer it.",
				Validators: []validator.String{
					stringvalidator.OneOf("expand", "decommission"),
				},
			},
			"volumes": schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
				Description: "Candidate volume endpoints (a full replacement pool list).",
			},
			"volumes_spec": schema.StringAttribute{
				Optional:    true,
				Description: "Candidate volume specification string, as accepted by RUSTFS_VOLUMES.",
			},
			"config_file_path": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Startup configuration file path to evaluate. Omit to use the server's configured path.",
			},
			"verdict": schema.StringAttribute{
				Computed:    true,
				Description: "Overall verdict: `valid` or `invalid`.",
			},
			"valid": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the candidate configuration passed every check.",
			},
			"summary": schema.StringAttribute{
				Computed:    true,
				Description: "Human-readable summary the server returned.",
			},
			"messages": schema.ListAttribute{
				Computed:    true,
				ElementType: types.StringType,
				Description: "Combined server errors followed by warnings.",
			},
			"errors": schema.ListAttribute{
				Computed:    true,
				ElementType: types.StringType,
				Description: "Validation errors the server reported.",
			},
			"warnings": schema.ListAttribute{
				Computed:    true,
				ElementType: types.StringType,
				Description: "Validation warnings the server reported.",
			},
			"transition_kind": schema.StringAttribute{
				Computed:    true,
				Description: "Classified transition: `expand`, `decommission`, `noop` or `invalid`.",
			},
			"can_exit_maintenance": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the candidate configuration is valid enough to exit maintenance mode.",
			},
			"checked_at": schema.StringAttribute{
				Computed:    true,
				Description: "When the server evaluated the configuration (RFC3339).",
			},
			"source": schema.StringAttribute{
				Computed:    true,
				Description: "Where the candidate configuration came from (for example `request` or `config_file`).",
			},
			"config_sha256": schema.StringAttribute{
				Computed:    true,
				Description: "SHA-256 of the evaluated configuration file, when one was read.",
			},
			"candidate_volumes": schema.ListAttribute{
				Computed:    true,
				ElementType: types.StringType,
				Description: "Candidate volume endpoints the server evaluated.",
			},
			"raw_json": schema.StringAttribute{
				Computed:    true,
				Description: "Raw JSON report as returned by the server.",
			},
		},
	}
}

func (d *PoolConfigCheckDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func poolCandidateRequest(ctx context.Context, config poolCandidateConfigModel) (rustfs.PoolConfigCheckRequest, diag.Diagnostics) {
	var diags diag.Diagnostics
	request := rustfs.PoolConfigCheckRequest{}
	if !config.Mode.IsNull() && !config.Mode.IsUnknown() {
		request.Mode = config.Mode.ValueString()
	}
	if !config.VolumesSpec.IsNull() && !config.VolumesSpec.IsUnknown() {
		request.VolumesSpec = config.VolumesSpec.ValueString()
	}
	if !config.ConfigFilePath.IsNull() && !config.ConfigFilePath.IsUnknown() {
		request.ConfigFilePath = config.ConfigFilePath.ValueString()
	}
	if !config.Volumes.IsNull() && !config.Volumes.IsUnknown() {
		var volumes []string
		diags.Append(config.Volumes.ElementsAs(ctx, &volumes, false)...)
		request.Volumes = volumes
	}
	return request, diags
}

func poolMessages(errorsList, warningsList []string) []string {
	messages := make([]string, 0, len(errorsList)+len(warningsList))
	messages = append(messages, errorsList...)
	messages = append(messages, warningsList...)
	return messages
}

func poolStringListValue(ctx context.Context, values []string) (types.List, diag.Diagnostics) {
	if values == nil {
		values = []string{}
	}
	return types.ListValueFrom(ctx, types.StringType, values)
}

func (d *PoolConfigCheckDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config PoolConfigCheckDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	request, diags := poolCandidateRequest(ctx, config.poolCandidateConfigModel)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	report, err := d.client.RustClient.CheckPoolConfig(ctx, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error checking pool configuration",
			"Could not check the candidate pool configuration: "+err.Error(),
		)
		return
	}

	messageValues := report.Messages
	if len(messageValues) == 0 {
		messageValues = poolMessages(report.Errors, report.Warnings)
	}
	messages, diags := poolStringListValue(ctx, messageValues)
	resp.Diagnostics.Append(diags...)
	errorsList, diags := poolStringListValue(ctx, report.Errors)
	resp.Diagnostics.Append(diags...)
	warningsList, diags := poolStringListValue(ctx, report.Warnings)
	resp.Diagnostics.Append(diags...)
	candidateVolumes, diags := poolStringListValue(ctx, report.CandidateVolumes)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	verdict := report.Verdict
	if verdict == "" {
		verdict = "invalid"
		if report.Valid {
			verdict = "valid"
		}
	}
	if report.Mode != nil && *report.Mode != "" {
		config.Mode = types.StringValue(*report.Mode)
	}
	if report.ConfigFilePath != nil && *report.ConfigFilePath != "" {
		config.ConfigFilePath = types.StringValue(*report.ConfigFilePath)
	}
	config.ID = types.StringValue("pool-config-check")
	config.Verdict = types.StringValue(verdict)
	config.Valid = types.BoolValue(report.Valid)
	config.Summary = types.StringValue(report.Summary)
	config.Messages = messages
	config.Errors = errorsList
	config.Warnings = warningsList
	config.TransitionKind = stringFromOptional(report.TransitionKind)
	config.CanExitMaintenance = types.BoolValue(report.CanExitMaintenance)
	config.CheckedAt = stringFromOptional(report.CheckedAt)
	config.Source = stringFromOptional(report.Source)
	config.ConfigSha256 = stringPtrValue(report.ConfigSha256)
	config.CandidateVolumes = candidateVolumes
	config.RawJSON = types.StringValue(report.RawJSON)
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func init() {
	registerDataSource(NewPoolConfigCheckDataSource)
}
