// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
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
	ID           types.String `tfsdk:"id"`
	Operation    types.String `tfsdk:"operation"`
	Bucket       types.String `tfsdk:"bucket"`
	Key          types.String `tfsdk:"key"`
	ARN          types.String `tfsdk:"arn"`
	VersionID    types.String `tfsdk:"version_id"`
	EvidenceJSON types.String `tfsdk:"evidence_json"`
	Confirm      types.String `tfsdk:"confirm"`
	Triggers     types.Map    `tfsdk:"triggers"`
	JobID        types.String `tfsdk:"job_id"`
	Status       types.String `tfsdk:"status"`
	Outcome      types.String `tfsdk:"outcome"`
	RawJSON      types.String `tfsdk:"raw_json"`
}

func NewReplicationMetadataRepairResource() resource.Resource {
	return &ReplicationMetadataRepairResource{}
}

func (r *ReplicationMetadataRepairResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_replication_metadata_repair"
}

func (r *ReplicationMetadataRepairResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Run one RustFS replication metadata repair.\n\n" +
		"RustFS 1.1.0 or later is required. The operations are destructive: they rewrite replica metadata " +
		"or tags on the replication target. `confirm` must repeat the safety target (`legacy_metadata` for the " +
		"legacy operation, or the exact `bucket` for `replica_tags` and `replica_metadata`); a missing, empty " +
		"or mismatched `confirm` fails validation and sends no request.\n\n" +
		"Routes on RustFS 1.1.0:\n\n" +
		"`legacy_metadata` calls `POST /rustfs/admin/v3/replication/legacy-metadata` with required query " +
		"`bucket`, `key`, `arn` and `versionId` (from `version_id`). `evidence_json` is an optional " +
		"operator-supplied `LegacyReplicaRepairEvidence` JSON object; when omitted the request carries no body " +
		"(the legacy repair without audited evidence).\n\n" +
		"`replica_tags` calls `POST /rustfs/admin/v3/replication/replica-tags/{bucket}` with required " +
		"operator-supplied `ReplicaTagRepairRequest` JSON in `evidence_json`.\n\n" +
		"`replica_metadata` calls `POST /rustfs/admin/v3/replication/replica-metadata/{bucket}` with required " +
		"operator-supplied `LegacyReplicaRepairEvidence` JSON in `evidence_json`.\n\n" +
		"When `evidence_json` is sent the provider forwards the exact bytes, computes " +
		"`x-rustfs-replication-evidence-sha256` from those bytes, and signs the request so the SigV4 " +
		"SignedHeaders cover that digest header. The provider never fabricates evidence or signatures and " +
		"never retries, polls or loops. `version_id` reports the target version returned in the " +
		"`x-amz-version-id` response header for the signed replica routes.\n\n" +
		"The resource is a one-shot action, not managed state: Read only echoes the recorded result, Delete " +
		"does nothing on the server, and every configurable attribute forces replacement. Change `triggers` " +
		"to deliberately run the same repair once more."
	resp.Schema = schema.Schema{
		Description:         "Run one RustFS replication metadata repair",
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Resource identifier, `<operation>/<bucket>`.",
			},
			"operation": schema.StringAttribute{
				Required: true,
				Description: "Repair operation to run: `legacy_metadata` (legacy replica metadata repair with " +
					"query-addressed object), `replica_tags` (signed replica tag repair for `bucket`) or " +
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
				Required: true,
				Description: "Bucket the repair targets. Required for every operation: the legacy route takes it " +
					"as the `bucket` query parameter and the signed routes take it as a path segment.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"key": schema.StringAttribute{
				Optional: true,
				Description: "Object key for the `legacy_metadata` query. Required and non-empty for " +
					"`legacy_metadata`; must be omitted for `replica_tags` and `replica_metadata`, whose object " +
					"facts live in `evidence_json`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"arn": schema.StringAttribute{
				Optional: true,
				Description: "Replication target ARN for the `legacy_metadata` query. Required and non-empty for " +
					"`legacy_metadata`; must be omitted for `replica_tags` and `replica_metadata`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"version_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Source object version id for the `legacy_metadata` query (`versionId` on the wire). " +
					"Required and non-empty for `legacy_metadata`; must be omitted for `replica_tags` and " +
					"`replica_metadata`, where it is computed from the `x-amz-version-id` response header when " +
					"the server reports one.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"evidence_json": schema.StringAttribute{
				Optional: true,
				Description: "Operator-supplied JSON evidence or repair document forwarded byte-for-byte as the " +
					"POST body. Required for `replica_tags` (`ReplicaTagRepairRequest`) and `replica_metadata` " +
					"(`LegacyReplicaRepairEvidence`); optional for `legacy_metadata` (omit to send no body). Must " +
					"be a JSON object when set. The provider computes the evidence SHA-256 header and signs it; " +
					"it never fabricates evidence or signatures.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"confirm": schema.StringAttribute{
				Required: true,
				Description: "Safety interlock: must repeat `legacy_metadata` for the legacy operation, or the " +
					"exact `bucket` for `replica_tags` and `replica_metadata`. A null, empty or mismatched value " +
					"fails validation and sends no request.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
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
	validateReplicationMetadataRepairPlan(&config, &resp.Diagnostics, true)
}

// validateReplicationMetadataRepairPlan enforces the confirmation interlock,
// operation-specific query/evidence rules and JSON evidence shape. Only
// unknown values are deferred; null, empty and mismatched values are reported
// as attribute errors so a configuration cannot bypass `confirm`.
//
// configuredOnly is true during ValidateConfig, where key/arn/version_id are
// still configuration values and a signed operation must reject them. During
// Create/Update plan validation it is false: version_id is Optional+Computed
// and a replacement plan legitimately carries the prior response's computed
// version_id, which runRepair ignores and overwrites from the new response.
func validateReplicationMetadataRepairPlan(plan *ReplicationMetadataRepairResourceModel, diagnostics *diag.Diagnostics, configuredOnly bool) {
	confirmPresent := false
	if !plan.Confirm.IsUnknown() {
		if plan.Confirm.IsNull() || strings.TrimSpace(plan.Confirm.ValueString()) == "" {
			diagnostics.AddAttributeError(
				path.Root("confirm"),
				"Invalid replication metadata repair confirmation",
				"confirm is required and must be non-empty: repeat `legacy_metadata` for the legacy operation "+
					"or the exact `bucket` for replica_tags and replica_metadata.",
			)
		} else {
			confirmPresent = true
		}
	}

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
	bucketValid := false
	if bucketKnown {
		bucket = plan.Bucket.ValueString()
		if bucket == "" {
			diagnostics.AddAttributeError(
				path.Root("bucket"),
				"Invalid replication metadata repair configuration",
				fmt.Sprintf("bucket must be non-empty for %s.", operation),
			)
		} else {
			bucketValid = true
		}
	} else if plan.Bucket.IsNull() {
		diagnostics.AddAttributeError(
			path.Root("bucket"),
			"Invalid replication metadata repair configuration",
			fmt.Sprintf("bucket is required for %s.", operation),
		)
	}

	wantConfirm := ""
	if operation == replicationRepairOperationLegacyMetadata {
		wantConfirm = replicationRepairOperationLegacyMetadata
		requireNonEmptyRepairField(plan.Key, "key", "key must be non-empty for legacy_metadata.", diagnostics)
		requireNonEmptyRepairField(plan.ARN, "arn", "arn must be non-empty for legacy_metadata.", diagnostics)
		requireNonEmptyRepairField(plan.VersionID, "version_id", "version_id must be non-empty for legacy_metadata.", diagnostics)
		validateReplicationEvidenceJSON(plan.EvidenceJSON, false, diagnostics)
	} else {
		if bucketValid {
			wantConfirm = bucket
		}
		rejectRepairField(plan.Key, "key", operation, diagnostics)
		rejectRepairField(plan.ARN, "arn", operation, diagnostics)
		if configuredOnly {
			rejectRepairField(plan.VersionID, "version_id", operation, diagnostics)
		}
		validateReplicationEvidenceJSON(plan.EvidenceJSON, true, diagnostics)
	}

	if confirmPresent && !plan.Confirm.IsUnknown() && wantConfirm != "" && plan.Confirm.ValueString() != wantConfirm {
		diagnostics.AddAttributeError(
			path.Root("confirm"),
			"Invalid replication metadata repair confirmation",
			fmt.Sprintf("confirm must repeat %q for operation %q. A repair rewrites replica metadata or tags "+
				"on the replication target and cannot be undone.", wantConfirm, operation),
		)
	}
}

func requireNonEmptyRepairField(attr types.String, name, message string, diagnostics *diag.Diagnostics) {
	if attr.IsUnknown() {
		return
	}
	if attr.IsNull() || attr.ValueString() == "" {
		diagnostics.AddAttributeError(
			path.Root(name),
			"Invalid replication metadata repair configuration",
			message,
		)
	}
}

func rejectRepairField(attr types.String, name, operation string, diagnostics *diag.Diagnostics) {
	if attr.IsUnknown() || attr.IsNull() || attr.ValueString() == "" {
		return
	}
	diagnostics.AddAttributeError(
		path.Root(name),
		"Invalid replication metadata repair configuration",
		fmt.Sprintf("%s must be omitted for %s: it is a query parameter used only by legacy_metadata (the "+
			"signed replica routes carry their object facts in evidence_json).", name, operation),
	)
}

func validateReplicationEvidenceJSON(attr types.String, required bool, diagnostics *diag.Diagnostics) {
	if attr.IsUnknown() {
		return
	}
	if attr.IsNull() || attr.ValueString() == "" {
		if required {
			diagnostics.AddAttributeError(
				path.Root("evidence_json"),
				"Invalid replication metadata repair configuration",
				"evidence_json is required for replica_tags and replica_metadata: supply the operator's JSON "+
					"evidence or repair object.",
			)
		}
		return
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(attr.ValueString()), &object); err != nil || object == nil {
		detail := "evidence_json must be a valid JSON object."
		if err != nil {
			detail += " " + err.Error()
		}
		diagnostics.AddAttributeError(
			path.Root("evidence_json"),
			"Invalid replication metadata repair evidence",
			detail,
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
	validateReplicationMetadataRepairPlan(plan, diagnostics, false)
	if diagnostics.HasError() {
		return false
	}
	if plan.Confirm.IsNull() || plan.Confirm.IsUnknown() || strings.TrimSpace(plan.Confirm.ValueString()) == "" {
		diagnostics.AddAttributeError(
			path.Root("confirm"),
			"Invalid replication metadata repair confirmation",
			"confirm is required and must be non-empty before any repair request is sent.",
		)
		return false
	}

	operation := plan.Operation.ValueString()
	bucket := plan.Bucket.ValueString()
	input := rustfs.ReplicationMetadataRepairRequest{
		Bucket: bucket,
		Key:    plan.Key.ValueString(),
		ARN:    plan.ARN.ValueString(),
	}
	if operation == replicationRepairOperationLegacyMetadata {
		input.VersionID = plan.VersionID.ValueString()
	}
	if !plan.EvidenceJSON.IsNull() && !plan.EvidenceJSON.IsUnknown() && plan.EvidenceJSON.ValueString() != "" {
		input.Body = []byte(plan.EvidenceJSON.ValueString())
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

	plan.ID = types.StringValue(operation + "/" + bucket)
	plan.JobID = optionalNonEmptyString(result.JobID)
	plan.Status = optionalNonEmptyString(result.Status)
	plan.Outcome = optionalNonEmptyString(result.Outcome)
	if operation != replicationRepairOperationLegacyMetadata {
		// Signed replica routes return the repaired target version in the
		// x-amz-version-id header and own this computed attribute. The legacy
		// route's version_id is a required input query parameter; a response
		// header must not overwrite it.
		if result.VersionID != "" {
			plan.VersionID = types.StringValue(result.VersionID)
		} else {
			plan.VersionID = types.StringNull()
		}
	}
	plan.RawJSON = types.StringValue(result.RawJSON)
	return true
}

func init() {
	registerResource(NewReplicationMetadataRepairResource)
}
