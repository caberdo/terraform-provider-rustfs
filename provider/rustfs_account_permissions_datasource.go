// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource                   = &AccountPermissionsDataSource{}
	_ datasource.DataSourceWithValidateConfig = &AccountPermissionsDataSource{}
)

const (
	// accountPermissionsMaxChecks is the server-side limit on the checks array
	// of POST /rustfs/admin/v4/account/permissions.
	accountPermissionsMaxChecks = 128
	// accountPermissionsMaxBodyBytes is the server-side limit on the JSON
	// request body of POST /rustfs/admin/v4/account/permissions.
	accountPermissionsMaxBodyBytes = 64 * 1024
)

// AccountPermissionsDataSource asks RustFS what the signing credentials may do
// for each requested check (POST /rustfs/admin/v4/account/permissions). The
// route is semantically a read: POST carries the checks, it never mutates the
// cluster, and the answer is scoped to the credentials that sign the request.
type AccountPermissionsDataSource struct {
	client *AllClient
}

type AccountPermissionsDataSourceModel struct {
	ID      types.String `tfsdk:"id"`
	Checks  types.List   `tfsdk:"checks"`
	Results types.List   `tfsdk:"results"`
	RawJSON types.String `tfsdk:"raw_json"`
}

type accountPermissionResultModel struct {
	Check         types.String `tfsdk:"check"`
	Decision      types.String `tfsdk:"decision"`
	Potential     types.Bool   `tfsdk:"potential"`
	PotentialJSON types.String `tfsdk:"potential_json"`
}

var accountPermissionResultObjectType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"check":          types.StringType,
		"decision":       types.StringType,
		"potential":      types.BoolType,
		"potential_json": types.StringType,
	},
}

func NewAccountPermissionsDataSource() datasource.DataSource {
	return &AccountPermissionsDataSource{}
}

func (d *AccountPermissionsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_account_permissions"
}

func (d *AccountPermissionsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	description := "Evaluate advisory permission checks for the credentials that sign the request " +
		"(POST /rustfs/admin/v4/account/permissions).\n\n" +
		"RustFS 1.1.0 or later is required. The route is semantically a read: it uses POST only because the " +
		"checks are carried in the request body, it changes nothing, and its answers are scoped to the " +
		"signing credentials and never authorize a later operation. Decisions are `allowed`, `denied` or " +
		"`unknown`; `unknown` usually means a dependency or target fact could not be evaluated. " +
		"RustFS 1.1.0 reports `potential` as an optional boolean; when a server reports another JSON shape " +
		"the boolean `potential` stays null, `potential_json` carries the raw JSON value, and `raw_json` " +
		"preserves the entire response.\n\n" +
		"The server accepts at most 128 checks and a JSON request body of at most 64 KiB (65536 bytes); " +
		"the provider rejects larger configurations at plan time and also before sending the read."
	resp.Schema = schema.Schema{
		Description:         "Evaluate advisory account permission checks",
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Data source identifier, always `account-permissions`.",
			},
			"checks": schema.ListAttribute{
				Required:    true,
				ElementType: types.StringType,
				Description: "Permission checks to evaluate, as non-empty strings. RustFS 1.1.0 accepts 1 to 128 " +
					"checks per request and a JSON body of at most 64 KiB.",
				Validators: []validator.List{
					listvalidator.SizeAtLeast(1),
					listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"results": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Per-check verdicts in the order the server returned them.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"check": schema.StringAttribute{
							Computed:    true,
							Description: "Check name the server reported for this verdict.",
						},
						"decision": schema.StringAttribute{
							Computed: true,
							Description: "Server verdict: `allowed`, `denied` or `unknown`. The server defines " +
								"the values, so this stays a string.",
						},
						"potential": schema.BoolAttribute{
							Computed: true,
							Description: "Optional advisory boolean potential reported for an unknown target. " +
								"Null when the server did not report it or reported a non-boolean shape; " +
								"`potential_json` carries the raw value.",
						},
						"potential_json": schema.StringAttribute{
							Computed: true,
							Description: "Raw JSON value of the server's optional `potential` field, when the " +
								"server reported one (for example `true` or an object). Null when absent.",
						},
					},
				},
			},
			"raw_json": schema.StringAttribute{
				Computed: true,
				Description: "Raw JSON response as returned by the account permissions route, including any " +
					"verdict field the nested results do not model.",
			},
		},
	}
}

func (d *AccountPermissionsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

// ValidateConfig enforces the server's count and request-body limits at plan
// time. Unknown values are deferred to apply, where Terraform guarantees they
// are known.
func (d *AccountPermissionsDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var config AccountPermissionsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Checks.IsNull() || config.Checks.IsUnknown() {
		return
	}

	checks := accountPermissionChecksAsStrings(config.Checks)
	if checks == nil {
		return
	}
	validateAccountPermissionChecks(checks, &resp.Diagnostics)
}

// accountPermissionChecksAsStrings extracts the configured check list. It
// returns nil when an element is not yet known so plan-time validation can
// defer to apply instead of rejecting an incomplete configuration.
func accountPermissionChecksAsStrings(list types.List) []string {
	values := list.Elements()
	checks := make([]string, 0, len(values))
	for _, value := range values {
		stringValue, ok := value.(types.String)
		if !ok || stringValue.IsUnknown() || stringValue.IsNull() {
			return nil
		}
		checks = append(checks, stringValue.ValueString())
	}
	return checks
}

// accountPermissionsRequestBody centralizes request-body encoding for the
// plan-time size check and the Read-side guard.
func accountPermissionsRequestBody(checks []string) ([]byte, error) {
	return json.Marshal(struct {
		Checks []string `json:"checks"`
	}{Checks: checks})
}

// validateAccountPermissionChecks enforces the 128-check and 64 KiB body
// limits shared by ValidateConfig and Read. It returns true when the request
// fits the server limits.
func validateAccountPermissionChecks(checks []string, diagnostics *diag.Diagnostics) bool {
	if len(checks) > accountPermissionsMaxChecks {
		diagnostics.AddAttributeError(
			path.Root("checks"),
			"Too many account permission checks",
			fmt.Sprintf("RustFS accepts at most %d permission checks per request; got %d. Split the checks "+
				"across smaller rustfs_account_permissions data sources.", accountPermissionsMaxChecks, len(checks)),
		)
		return false
	}
	body, err := accountPermissionsRequestBody(checks)
	if err != nil {
		diagnostics.AddAttributeError(
			path.Root("checks"),
			"Invalid account permission checks",
			"Could not encode the permission check request: "+err.Error(),
		)
		return false
	}
	if len(body) > accountPermissionsMaxBodyBytes {
		diagnostics.AddAttributeError(
			path.Root("checks"),
			"Account permission request body is too large",
			fmt.Sprintf("RustFS accepts a JSON request body of at most 64 KiB (%d bytes); the marshaled "+
				"checks are %d bytes. Shorten the check strings or split them across data sources.",
				accountPermissionsMaxBodyBytes, len(body)),
		)
		return false
	}
	return true
}

func (d *AccountPermissionsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config AccountPermissionsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	checks := accountPermissionChecksAsStrings(config.Checks)
	if checks == nil {
		checks = []string{}
	}
	if !validateAccountPermissionChecks(checks, &resp.Diagnostics) {
		return
	}

	permissions, err := d.client.RustClient.GetAccountPermissions(ctx, checks)
	if err != nil {
		var unsupported *rustfs.UnsupportedFeatureError
		if errors.As(err, &unsupported) {
			resp.Diagnostics.AddError(
				"Account permissions check is not available on this RustFS server",
				unsupported.Error()+". This route requires RustFS 1.1.0 or later. Upgrade RustFS to a release "+
					"that implements the v4 route, or remove the rustfs_account_permissions data source from "+
					"the configuration.",
			)
			return
		}
		resp.Diagnostics.AddError(
			"Error checking account permissions",
			"Could not evaluate account permissions: "+err.Error(),
		)
		return
	}

	results := make([]accountPermissionResultModel, 0, len(permissions.Results))
	for _, result := range permissions.Results {
		model := accountPermissionResultModel{
			Check:         types.StringValue(result.Check),
			Decision:      types.StringValue(result.Decision),
			Potential:     types.BoolNull(),
			PotentialJSON: optionalNonEmptyString(result.PotentialJSON),
		}
		if result.Potential != nil {
			model.Potential = types.BoolValue(*result.Potential)
		}
		results = append(results, model)
	}
	resultList, diags := types.ListValueFrom(ctx, accountPermissionResultObjectType, results)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	config.ID = types.StringValue("account-permissions")
	config.Results = resultList
	config.RawJSON = types.StringValue(permissions.RawJSON)
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func init() {
	registerDataSource(NewAccountPermissionsDataSource)
}
