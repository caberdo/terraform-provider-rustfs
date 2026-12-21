// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = &ReplicationMetadataRepairResource{}
	_ resource.ResourceWithConfigure      = &ReplicationMetadataRepairResource{}
	_ resource.ResourceWithValidateConfig = &ReplicationMetadataRepairResource{}
)

const (
	replicationRepairOperationLegacyMetadata  = "legacy_metadata"
	replicationRepairOperationReplicaTags     = "replica_tags"
	replicationRepairOperationReplicaMetadata = "replica_metadata"

	replicationRepairRouteLegacyMetadata  = "POST /rustfs/admin/v3/replication/legacy-metadata"
	replicationRepairRouteReplicaTags     = "POST /rustfs/admin/v3/replication/replica-tags/{bucket}"
	replicationRepairRouteReplicaMetadata = "POST /rustfs/admin/v3/replication/replica-metadata/{bucket}"
)

// ReplicationMetadataRepairResource runs one RustFS replication metadata
// repair. The operations are destructive (they rewrite replica metadata or
// tags on the peer) and evidence-signed on RustFS 1.1.0, so creating this
// resource is deliberate and explicitly confirmed. It runs exactly one request
// per apply and never retries, polls or loops; Read echoes the recorded result
// and Delete is a no-op because a repair cannot be undone.
type ReplicationMetadataRepairResource struct {
	client *AllClient
}

type ReplicationMetadataRepairResourceModel struct {
	ID        types.String `tfsdk:"id"`
	Operation types.String `tfsdk:"operation"`
	Bucket    types.String `tfsdk:"bucket"`
	DryRun    types.Bool   `tfsdk:"dry_run"`
	Prefix    types.String `tfsdk:"prefix"`
	Confirm   types.String `tfsdk:"confirm"`
	Triggers  types.Map    `tfsdk:"triggers"`
	JobID     types.String `tfsdk:"job_id"`
	Status    types.String `tfsdk:"status"`
	Outcome   types.String `tfsdk:"outcome"`
	RawJSON   types.String `tfsdk:"raw_json"`
}

func NewReplicationMetadataRepairResource() resource.Resource {
	return &ReplicationMetadataRepairResource{}
}

func (r *ReplicationMetadataRepairResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_replication_metadata_repair"
}

func (r *ReplicationMetadataRepairResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Run one RustFS replication metadata repair.\n\n" +
		"RustFS 1.1.0 or later is required (`POST /rustfs/admin/v3/replication/legacy-metadata`, " +
		"`POST /rustfs/admin/v3/replication/replica-tags/{bucket}` or " +
		"`POST /rustfs/admin/v3/replication/replica-metadata/{bucket}`). The operations are destructive: " +
		"they rewrite replica metadata or tags on the replication target. `confirm` must repeat the target " +
		"of the operation (`legacy_metadata`, or the `bucket` for the bucket-scoped operations) and a " +
		"mismatch sends no request.\n\n" +
		"The resource is a one-shot action, not managed state. Create sends the repair once and records " +
		"the server's answer; it does not wait for an asynchronous job or poll. Read only echoes the " +
		"recorded result and never sends a repair request. Delete does nothing on the server because a " +
		"repair cannot be undone. Every configurable attribute forces replacement, and changing `triggers` " +
		"runs the same repair once more only when deliberately changed. The request is not retried " +
		"automatically. Evidence-based routes need evidence signed by the operator's own records; the " +
		"provider never fabricates signatures and forwards only the fields that are set."
	resp.Schema = schema.Schema{
		Description:         "Run one RustFS replication metadata repair",
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Resource identifier derived from the operation and bucket or `legacy_metadata`.",
			},
			"operation": schema.StringAttribute{
				Required: true,
				Description: "Repair operation to run: `legacy_metadata` (legacy replica metadata repair, not " +
					"bucket-scoped), `replica_tags` (signed replica tag repair for `bucket`) or " +
					"`replica_metadata` (signed audited replica metadata repair for `bucket`).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.OneOf(
						replicationRepairOperationLegacyMetadata,
						replicationRepairOperationReplicaTags,
						replicationRepairOperationReplicaMetadata,
					),
				},
			},
			"bucket": schema.StringAttribute{
				Optional: true,
				Description: "Bucket the repair targets. Required for `replica_tags` and `replica_metadata`; must " +
					"be omitted for `legacy_metadata`, which is not bucket-scoped.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"dry_run": schema.BoolAttribute{
				Optional: true,
				Description: "When set, ask the server for a dry run instead of applying the repair where the " +
					"route supports it. Omitted when unset. Server support must be confirmed by a probe before " +
					"relying on it; the server may reject the field with InvalidRequest.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.RequiresReplace(),
				},
			},
			"prefix": schema.StringAttribute{
				Optional: true,
				Description: "Optional key prefix to narrow the repair. Omitted when unset. Server support must " +
					"be confirmed by a probe before relying on it.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"confirm": schema.StringAttribute{
				Required: true,
				Description: "Safety interlock: must repeat `legacy_metadata` for the legacy operation, or the " +
					"exact `bucket` for `replica_tags` and `replica_metadata`. A mismatch fails validation and " +
					"sends no request.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"triggers": schema.MapAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Description: "Arbitrary values that are not sent to the server. Change one to run the same repair " +
					"once more; without a change Terraform does not repeat it.",
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.RequiresReplace(),
				},
			},
			"job_id": schema.StringAttribute{
				Computed:    true,
				Description: "Job or operation identifier the server returned, when it reported one. Null when the server returned no identifier; the request is not polled.",
			},
			"status": schema.StringAttribute{
				Computed:    true,
				Description: "Status the server reported for the repair, when present. Null when the server returned no status.",
			},
			"outcome": schema.StringAttribute{
				Computed:    true,
				Description: "Outcome or result the server reported for the repair, when present. Null when the server returned no outcome.",
			},
			"raw_json": schema.StringAttribute{
				Computed:    true,
				Description: "Raw response body the repair route returned, including fields the provider does not model. Empty when the server returned no body.",
			},
		},
	}
}

func (r *ReplicationMetadataRepairResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*AllClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *AllClient, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}
	r.client = client
}

func (r *ReplicationMetadataRepairResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config ReplicationMetadataRepairResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateReplicationMetadataRepairPlan(&config, &resp.Diagnostics)
}

// validateReplicationMetadataRepairPlan enforces the bucket rules and the
// confirmation interlock. Unknown values are tolerated at plan time and
// enforced once known; Create calls it again defensively.
func validateReplicationMetadataRepairPlan(plan *ReplicationMetadataRepairResourceModel, diagnostics *diag.Diagnostics) {
	if plan.Operation.IsNull() || plan.Operation.IsUnknown() {
		return
	}
	operation := plan.Operation.ValueString()
	if operation != replicationRepairOperationLegacyMetadata &&
		operation != replicationRepairOperationReplicaTags &&
		operation != replicationRepairOperationReplicaMetadata {
		return
	}

	bucketKnown := !plan.Bucket.IsNull() && !plan.Bucket.IsUnknown()
	bucket := ""
	if bucketKnown {
		bucket = plan.Bucket.ValueString()
	}

	wantConfirm := ""
	switch operation {
	case replicationRepairOperationLegacyMetadata:
		if bucketKnown && bucket != "" {
			diagnostics.AddAttributeError(
				path.Root("bucket"),
				"Invalid replication metadata repair configuration",
				"bucket must be omitted for legacy_metadata: the legacy route is not bucket-scoped. Set "+
					"operation to replica_tags or replica_metadata to target a bucket.",
			)
		}
		wantConfirm = replicationRepairOperationLegacyMetadata
	case replicationRepairOperationReplicaTags, replicationRepairOperationReplicaMetadata:
		if !bucketKnown {
			if !plan.Bucket.IsNull() {
				// Unknown: defer the requirement and the confirmation check.
				return
			}
			diagnostics.AddAttributeError(
				path.Root("bucket"),
				"Invalid replication metadata repair configuration",
				fmt.Sprintf("bucket is required for %s.", operation),
			)
			return
		}
		if bucket == "" {
			diagnostics.AddAttributeError(
				path.Root("bucket"),
				"Invalid replication metadata repair configuration",
				fmt.Sprintf("bucket must be non-empty for %s.", operation),
			)
			return
		}
		wantConfirm = bucket
	}

	if plan.Confirm.IsNull() || plan.Confirm.IsUnknown() || plan.Confirm.ValueString() == "" {
		return
	}
	if plan.Confirm.ValueString() != wantConfirm {
		diagnostics.AddAttributeError(
			path.Root("confirm"),
			"Invalid replication metadata repair confirmation",
			fmt.Sprintf("confirm must repeat %q for operation %q. A repair rewrites replica metadata or tags "+
				"on the replication target and cannot be undone.", wantConfirm, operation),
		)
	}
}

func (r *ReplicationMetadataRepairResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan ReplicationMetadataRepairResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !r.runRepair(ctx, &plan, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *ReplicationMetadataRepairResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state ReplicationMetadataRepairResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A repair is a one-shot mutation with no read-back or undo route. Echo
	// the recorded result and never resend the repair.
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ReplicationMetadataRepairResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan ReplicationMetadataRepairResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !r.runRepair(ctx, &plan, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *ReplicationMetadataRepairResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
	// A repair cannot be undone and there is nothing to remove on the server.
}

func (r *ReplicationMetadataRepairResource) runRepair(ctx context.Context, plan *ReplicationMetadataRepairResourceModel, diagnostics *diag.Diagnostics) bool {
	validateReplicationMetadataRepairPlan(plan, diagnostics)
	if diagnostics.HasError() {
		return false
	}

	operation := plan.Operation.ValueString()
	bucket := plan.Bucket.ValueString()
	input := rustfs.ReplicationMetadataRepairRequest{}
	if !plan.DryRun.IsNull() && !plan.DryRun.IsUnknown() {
		dryRun := plan.DryRun.ValueBool()
		input.DryRun = &dryRun
	}
	if !plan.Prefix.IsNull() && !plan.Prefix.IsUnknown() {
		input.Prefix = plan.Prefix.ValueString()
	}

	var (
		result rustfs.ReplicationMetadataRepairResult
		err    error
		route  string
	)
	switch operation {
	case replicationRepairOperationLegacyMetadata:
		route = replicationRepairRouteLegacyMetadata
		result, err = r.client.RustClient.RepairLegacyReplicationMetadata(ctx, input)
	case replicationRepairOperationReplicaTags:
		route = replicationRepairRouteReplicaTags
		result, err = r.client.RustClient.RepairReplicaTags(ctx, bucket, input)
	case replicationRepairOperationReplicaMetadata:
		route = replicationRepairRouteReplicaMetadata
		result, err = r.client.RustClient.RepairReplicaMetadata(ctx, bucket, input)
	default:
		diagnostics.AddAttributeError(
			path.Root("operation"),
			"Invalid replication metadata repair operation",
			fmt.Sprintf("operation must be one of legacy_metadata, replica_tags or replica_metadata; got %q.", operation),
		)
		return false
	}

	if err != nil {
		var unsupported *rustfs.UnsupportedFeatureError
		if errors.As(err, &unsupported) {
			diagnostics.AddError(
				"Replication metadata repair is not available on this RustFS server",
				unsupported.Error()+". Upgrade RustFS to 1.1.0 or later; repair routes require "+
					"admin:RepairReplicationMetadata (and GET legacy-metadata uses the replication read "+
					"permission). The repair was not started and no state was recorded.",
			)
			return false
		}
		diagnostics.AddError(
			"Error repairing replication metadata",
			fmt.Sprintf("Could not run replication metadata repair %q for bucket %q (%s; requires "+
				"admin:RepairReplicationMetadata and the target-side repair permissions): %s",
				operation, bucket, route, err),
		)
		return false
	}

	id := operation
	if operation != replicationRepairOperationLegacyMetadata {
		id = operation + "/" + bucket
	}
	plan.ID = types.StringValue(id)
	plan.JobID = optionalNonEmptyString(result.JobID)
	plan.Status = optionalNonEmptyString(result.Status)
	plan.Outcome = optionalNonEmptyString(result.Outcome)
	plan.RawJSON = types.StringValue(result.RawJSON)
	return true
}

func init() {
	registerResource(NewReplicationMetadataRepairResource)
}
