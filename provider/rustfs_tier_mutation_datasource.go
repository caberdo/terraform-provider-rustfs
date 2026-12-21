// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &TierMutationDataSource{}

// TierMutationDataSource reads the status of one tier mutation: the latest
// active mutation for a tier, or one exact mutation when mutation_id is set.
// The routes are read-only and require RustFS 1.1.0 or later and
// admin:ListTierAction.
type TierMutationDataSource struct {
	client *AllClient
}

type TierMutationDataSourceModel struct {
	ID          types.String `tfsdk:"id"`
	Tier        types.String `tfsdk:"tier"`
	MutationID  types.String `tfsdk:"mutation_id"`
	Kind        types.String `tfsdk:"kind"`
	State       types.String `tfsdk:"state"`
	ProgressSeq types.Int64  `tfsdk:"progress_seq"`
	IdleMillis  types.Int64  `tfsdk:"idle_millis"`
	RawJSON     types.String `tfsdk:"raw_json"`
}

func NewTierMutationDataSource() datasource.DataSource {
	return &TierMutationDataSource{}
}

func (d *TierMutationDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_tier_mutation"
}

func (d *TierMutationDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	description := "Read the status of a RustFS tier mutation (GET /rustfs/admin/v3/tier/{tier}/mutation " +
		"or GET /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}).\n\n" +
		"RustFS 1.1.0 or later is required and the caller needs `admin:ListTierAction`. The read is a " +
		"point-in-time observation: the provider never polls or waits for the mutation to finish. Leave " +
		"`mutation_id` unset to read the latest active mutation for the tier, or set it to read one exact " +
		"mutation. A missing mutation is reported as a clear diagnostic instead of fabricated zero values, " +
		"and a server that implements the route but returns an empty document leaves the typed fields null. " +
		"`raw_json` keeps the unmodified response."
	resp.Schema = schema.Schema{
		Description:         "Read the status of a RustFS tier mutation",
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Data source identifier, `<tier>/<mutation_id>` when a mutation was returned.",
			},
			"tier": schema.StringAttribute{
				Required:    true,
				Description: "Name of the tier whose mutation is read.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"mutation_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Mutation identifier to read. Leave unset to read the latest active mutation for " +
					"the tier; the server then reports the mutation id in this attribute. When set, the " +
					"by-id route is used and a missing mutation is an error.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"kind": schema.StringAttribute{
				Computed: true,
				Description: "Kind of tier mutation the server reports, for example `add`, `edit`, `remove` or " +
					"`clear`. Null when the server did not report it.",
			},
			"state": schema.StringAttribute{
				Computed: true,
				Description: "State of the tier mutation as the server reports it, for example `scanning`, " +
					"`cancelling`, `committed` or `aborted`. Null when the server did not report it.",
			},
			"progress_seq": schema.Int64Attribute{
				Computed: true,
				Description: "Progress sequence the server reports for the mutation. Null when the server did not " +
					"report it; an explicit server zero stays zero.",
			},
			"idle_millis": schema.Int64Attribute{
				Computed: true,
				Description: "Idle time in milliseconds the server reports for the mutation. Null when the " +
					"server did not report it; an explicit server zero stays zero.",
			},
			"raw_json": schema.StringAttribute{
				Computed: true,
				Description: "Raw JSON response as returned by the tier mutation route. Preserves fields a " +
					"newer server adds.",
			},
		},
	}
}

func (d *TierMutationDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *TierMutationDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config TierMutationDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tier := config.Tier.ValueString()
	requestedID := ""
	if !config.MutationID.IsNull() && !config.MutationID.IsUnknown() {
		requestedID = config.MutationID.ValueString()
	}

	var (
		mutation rustfs.TierMutation
		err      error
	)
	if requestedID != "" {
		mutation, err = d.client.RustClient.GetTierMutationByID(ctx, tier, requestedID)
	} else {
		mutation, err = d.client.RustClient.GetTierMutation(ctx, tier)
	}
	if err != nil {
		handleTierMutationReadError(tier, requestedID, err, &resp.Diagnostics)
		return
	}

	if !tierMutationHasDocument(mutation) {
		if requestedID != "" {
			resp.Diagnostics.AddError(
				"Tier mutation not found",
				fmt.Sprintf("RustFS returned no tier mutation document for tier %q and mutation id %q "+
					"(requires admin:ListTierAction).", tier, requestedID),
			)
			return
		}
		// The route answered 2xx with no current mutation document: keep every
		// typed field null instead of fabricating zeros.
		config.ID = types.StringValue(tier + "/latest")
		config.MutationID = types.StringNull()
		config.Kind = types.StringNull()
		config.State = types.StringNull()
		config.ProgressSeq = types.Int64Null()
		config.IdleMillis = types.Int64Null()
		config.RawJSON = types.StringValue(mutation.RawJSON)
		resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
		return
	}

	config.ID = types.StringValue(tier + "/" + mutation.MutationID)
	config.MutationID = types.StringValue(mutation.MutationID)
	config.Kind = optionalNonEmptyString(mutation.Kind)
	config.State = optionalNonEmptyString(mutation.State)
	config.ProgressSeq = int64PointerValue(mutation.ProgressSeq)
	config.IdleMillis = int64PointerValue(mutation.IdleMillis)
	config.RawJSON = types.StringValue(mutation.RawJSON)
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func handleTierMutationReadError(tier, requestedID string, err error, diagnostics *diag.Diagnostics) {
	var unsupported *rustfs.UnsupportedFeatureError
	if errors.As(err, &unsupported) {
		diagnostics.AddError(
			"Tier mutation status is not available on this RustFS server",
			unsupported.Error()+". Upgrade RustFS to a release that implements the route, or remove the "+
				"rustfs_tier_mutation data source from the configuration.",
		)
		return
	}
	if isTierMutationNotFound(err) {
		subject := fmt.Sprintf("tier %q", tier)
		if requestedID != "" {
			subject += fmt.Sprintf(" and mutation id %q", requestedID)
		}
		diagnostics.AddError(
			"Tier mutation not found",
			"RustFS reported no matching tier mutation for "+subject+" (requires admin:ListTierAction): "+err.Error(),
		)
		return
	}
	route := "GET /rustfs/admin/v3/tier/{tier}/mutation"
	if requestedID != "" {
		route = "GET /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}"
	}
	diagnostics.AddError(
		"Error reading tier mutation",
		"Could not read the tier mutation for "+fmt.Sprintf("tier %q", tier)+
			" ("+route+"; requires admin:ListTierAction): "+err.Error(),
	)
}

func tierMutationHasDocument(mutation rustfs.TierMutation) bool {
	return mutation.MutationID != "" || mutation.Kind != "" || mutation.State != ""
}

func isTierMutationNotFound(err error) bool {
	if rustfs.IsAPIErrorCode(err, "TierMutationNotFound", "NoSuchTierMutation", "MutationNotFound", "NoSuchKey") {
		return true
	}
	var apiErr *rustfs.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

func optionalNonEmptyString(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

func init() {
	registerDataSource(NewTierMutationDataSource)
}
