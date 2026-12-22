// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &PoolPreflightDataSource{}

func NewPoolPreflightDataSource() datasource.DataSource {
	return &PoolPreflightDataSource{}
}

type PoolPreflightDataSource struct {
	client *AllClient
}

type PoolPreflightDataSourceModel struct {
	poolCandidateConfigModel

	ID                 types.String `tfsdk:"id"`
	Ready              types.Bool   `tfsdk:"ready"`
	CanExitMaintenance types.Bool   `tfsdk:"can_exit_maintenance"`
	ReadyForHotReload  types.Bool   `tfsdk:"ready_for_hot_reload"`
	MaintenanceActive  types.Bool   `tfsdk:"maintenance_active"`
	Summary            types.String `tfsdk:"summary"`
	Messages           types.List   `tfsdk:"messages"`
	Errors             types.List   `tfsdk:"errors"`
	Warnings           types.List   `tfsdk:"warnings"`
	CheckedAt          types.String `tfsdk:"checked_at"`
	ConfigCheckValid   types.Bool   `tfsdk:"config_check_valid"`
	RawJSON            types.String `tfsdk:"raw_json"`
}

func (d *PoolPreflightDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pool_preflight"
}

func (d *PoolPreflightDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	description := "Run a pool reload preflight in RustFS 1.1.0 or later (POST /rustfs/admin/v3/pools/preflight). " +
		"Preflight evaluates the candidate configuration and probes every node and candidate disk, " +
		"reporting readiness without applying changes. It subsumes the side-effect-free config check in " +
		"`config_check_valid` and returns the full report in `raw_json`. Requires `admin:Decommission`."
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
			"ready": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the preflight passed and the deployment is ready for the transition.",
			},
			"can_exit_maintenance": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the candidate configuration is valid enough to exit maintenance mode.",
			},
			"ready_for_hot_reload": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the deployment can perform a zero-downtime hot reload right now.",
			},
			"maintenance_active": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether maintenance mode is active while preflight runs.",
			},
			"summary": schema.StringAttribute{
				Computed:    true,
				Description: "Human-readable preflight summary the server returned.",
			},
			"messages": schema.ListAttribute{
				Computed:    true,
				ElementType: types.StringType,
				Description: "Combined preflight errors followed by warnings.",
			},
			"errors": schema.ListAttribute{
				Computed:    true,
				ElementType: types.StringType,
				Description: "Preflight errors the server reported.",
			},
			"warnings": schema.ListAttribute{
				Computed:    true,
				ElementType: types.StringType,
				Description: "Preflight warnings the server reported.",
			},
			"checked_at": schema.StringAttribute{
				Computed:    true,
				Description: "When the server ran preflight (RFC3339).",
			},
			"config_check_valid": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the nested configuration check passed, when the server reports it.",
			},
			"raw_json": schema.StringAttribute{
				Computed:    true,
				Description: "Raw JSON preflight report as returned by the server.",
			},
		},
	}
}

func (d *PoolPreflightDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *PoolPreflightDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config PoolPreflightDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	request, diags := poolCandidateRequest(ctx, config.poolCandidateConfigModel)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	report, err := d.client.RustClient.PreflightPoolReload(ctx, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error running pool preflight",
			"Could not run pool preflight: "+err.Error(),
		)
		return
	}

	messages, diags := poolStringListValue(ctx, poolMessages(report.Errors, report.Warnings))
	resp.Diagnostics.Append(diags...)
	errorsList, diags := poolStringListValue(ctx, report.Errors)
	resp.Diagnostics.Append(diags...)
	warningsList, diags := poolStringListValue(ctx, report.Warnings)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if report.ConfigCheck != nil && report.ConfigCheck.Mode != nil && *report.ConfigCheck.Mode != "" {
		config.Mode = types.StringValue(*report.ConfigCheck.Mode)
	}
	if report.ConfigCheck != nil && report.ConfigCheck.ConfigFilePath != nil && *report.ConfigCheck.ConfigFilePath != "" {
		config.ConfigFilePath = types.StringValue(*report.ConfigCheck.ConfigFilePath)
	}
	config.ID = types.StringValue("pool-preflight")
	config.Ready = types.BoolValue(report.Ready)
	config.CanExitMaintenance = types.BoolValue(report.CanExitMaintenance)
	config.ReadyForHotReload = types.BoolValue(report.ReadyForHotReload)
	config.MaintenanceActive = types.BoolValue(report.MaintenanceActive)
	config.Summary = types.StringValue(report.Summary)
	config.Messages = messages
	config.Errors = errorsList
	config.Warnings = warningsList
	config.CheckedAt = stringFromOptional(report.CheckedAt)
	if report.ConfigCheckValid != nil {
		config.ConfigCheckValid = types.BoolValue(*report.ConfigCheckValid)
	} else {
		config.ConfigCheckValid = types.BoolNull()
	}
	config.RawJSON = types.StringValue(report.RawJSON)
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func init() {
	registerDataSource(NewPoolPreflightDataSource)
}
