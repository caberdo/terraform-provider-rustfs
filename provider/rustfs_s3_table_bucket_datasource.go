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
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &S3TableBucketDataSource{}

// S3TableBucketDataSource looks up one S3 Tables table bucket by exact name in
// the RustFS 1.1.0 control plane.
type S3TableBucketDataSource struct {
	client *AllClient
}

type S3TableBucketDataSourceModel struct {
	Name           types.String `tfsdk:"name"`
	ARN            types.String `tfsdk:"arn"`
	CreatedAt      types.String `tfsdk:"created_at"`
	OwnerAccountID types.String `tfsdk:"owner_account_id"`
}

func NewS3TableBucketDataSource() datasource.DataSource {
	return &S3TableBucketDataSource{}
}

func (d *S3TableBucketDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_s3_table_bucket"
}

func (d *S3TableBucketDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Look up one S3 Tables table bucket through the RustFS S3 Tables control plane",
		MarkdownDescription: "Look up one S3 Tables table bucket by exact `name` through the RustFS 1.1.0 " +
			"S3 Tables control plane (`GET /buckets`, then `GET /buckets/{percent-encoded arn}`), signed " +
			"with the `s3tables` service.\n\n" +
			"This reads the control-plane table bucket created by `rustfs_s3_table_bucket`; it is not " +
			"`rustfs_table_bucket`, which toggles the Iceberg REST catalog on an ordinary S3 bucket. " +
			"The lookup lists table buckets with `prefix = name`, requires an exact name match, and then " +
			"reads the bucket by its ARN. A missing or ambiguous name fails the read with a diagnostic " +
			"rather than returning an empty result.\n\n" +
			"Requires RustFS 1.1.0 or later. The `s3tables` client signs for the region selected from " +
			"`RUSTFS_REGION` (first comma-separated entry, trimmed; default `us-east-1`), and the table " +
			"bucket ARN region must match.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Exact name of the table bucket to look up.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"arn": schema.StringAttribute{
				Computed:    true,
				Description: "Table bucket ARN (`arn:aws:s3tables:<region>:<account>:bucket/<name>`).",
			},
			"created_at": schema.StringAttribute{
				Computed:    true,
				Description: "Creation time the server reports for the table bucket (RFC3339).",
			},
			"owner_account_id": schema.StringAttribute{
				Computed:    true,
				Description: "Account id the server reports as the table bucket owner.",
			},
		},
	}
}

func (d *S3TableBucketDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *S3TableBucketDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config S3TableBucketDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := config.Name.ValueString()
	tables, err := newS3TablesClient(d.client)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error looking up S3 table bucket",
			"Could not select the s3tables signing region: "+err.Error(),
		)
		return
	}
	listed, err := listAllS3TableBuckets(ctx, tables, rustfs.TableBucketListOptions{Prefix: name})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error looking up S3 table bucket",
			"Could not list S3 table buckets with prefix "+fmt.Sprintf("%q", name)+": "+err.Error(),
		)
		return
	}

	var matches []rustfs.TableBucketSummary
	for _, bucket := range listed {
		if bucket.Name == name {
			matches = append(matches, bucket)
		}
	}
	switch len(matches) {
	case 0:
		resp.Diagnostics.AddError(
			"S3 table bucket not found",
			"No S3 table bucket named "+fmt.Sprintf("%q", name)+" exists in the s3tables control plane.",
		)
		return
	case 1:
	default:
		resp.Diagnostics.AddError(
			"Multiple S3 table buckets found",
			fmt.Sprintf("Found %d S3 table buckets named %q; the server returned more than one matching ARN.", len(matches), name),
		)
		return
	}

	summary := matches[0]
	if summary.ARN == "" {
		resp.Diagnostics.AddError(
			"Error reading S3 table bucket",
			"The server listed S3 table bucket "+fmt.Sprintf("%q", name)+" without an ARN, so it cannot be read.",
		)
		return
	}
	detail, err := tables.GetTableBucket(ctx, summary.ARN)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading S3 table bucket",
			"Could not read S3 table bucket "+summary.ARN+": "+err.Error(),
		)
		return
	}

	if detail.CreatedAt == "" {
		detail.CreatedAt = summary.CreatedAt
	}
	if detail.OwnerAccountID == "" {
		detail.OwnerAccountID = summary.OwnerAccountID
	}

	config.Name = types.StringValue(name)
	config.ARN = types.StringValue(detail.ARN)
	config.CreatedAt = nullableRFC3339(detail.CreatedAt)
	config.OwnerAccountID = s3TableOptionalString(detail.OwnerAccountID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

// listAllS3TableBuckets follows continuation tokens until the server reports
// no next page. It guards against a server repeating a token so a refresh
// cannot loop forever.
func listAllS3TableBuckets(ctx context.Context, tables rustfs.S3TablesClient, options rustfs.TableBucketListOptions) ([]rustfs.TableBucketSummary, error) {
	var buckets []rustfs.TableBucketSummary
	seenTokens := map[string]struct{}{options.ContinuationToken: {}}
	for {
		page, err := tables.ListTableBuckets(ctx, options)
		if err != nil {
			return nil, err
		}
		buckets = append(buckets, page.TableBuckets...)

		token := page.ContinuationToken
		if token == "" {
			return buckets, nil
		}
		if _, repeated := seenTokens[token]; repeated {
			return nil, fmt.Errorf("server repeated continuation token %q", token)
		}
		seenTokens[token] = struct{}{}
		options.ContinuationToken = token
	}
}

func init() {
	registerDataSource(NewS3TableBucketDataSource)
}
