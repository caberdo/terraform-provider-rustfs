// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &S3TableBucketsDataSource{}

// S3TableBucketsDataSource lists the customer table buckets the RustFS 1.1.0
// S3 Tables control plane reports.
type S3TableBucketsDataSource struct {
	client *AllClient
}

type S3TableBucketsDataSourceModel struct {
	TableBuckets types.List `tfsdk:"table_buckets"`
}

type s3TableBucketListItemModel struct {
	ARN            types.String `tfsdk:"arn"`
	Name           types.String `tfsdk:"name"`
	OwnerAccountID types.String `tfsdk:"owner_account_id"`
	CreatedAt      types.String `tfsdk:"created_at"`
}

var s3TableBucketListItemAttrTypes = map[string]attr.Type{
	"arn":              types.StringType,
	"name":             types.StringType,
	"owner_account_id": types.StringType,
	"created_at":       types.StringType,
}

func NewS3TableBucketsDataSource() datasource.DataSource {
	return &S3TableBucketsDataSource{}
}

func (d *S3TableBucketsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_s3_table_buckets"
}

func (d *S3TableBucketsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "List S3 Tables table buckets through the RustFS S3 Tables control plane",
		MarkdownDescription: "List every customer-owned S3 Tables table bucket the RustFS 1.1.0 S3 Tables " +
			"control plane reports (`GET /buckets?type=customer`), sorted by `name`. The data source follows " +
			"`continuationToken` until the server reports no further page, and signs with the `s3tables` service.\n\n" +
			"This lists control-plane table buckets created by `rustfs_s3_table_bucket`; it is unrelated to " +
			"`rustfs_table_bucket`, which toggles the Iceberg REST catalog on an ordinary S3 bucket.\n\n" +
			"Requires RustFS 1.1.0 or later. The `s3tables` client signs for the region selected from " +
			"`RUSTFS_REGION` (first comma-separated entry, trimmed; default `us-east-1`).",
		Attributes: map[string]schema.Attribute{
			"table_buckets": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Customer table buckets sorted by name.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"arn": schema.StringAttribute{
							Computed:    true,
							Description: "Table bucket ARN (`arn:aws:s3tables:<region>:<account>:bucket/<name>`).",
						},
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Table bucket name.",
						},
						"owner_account_id": schema.StringAttribute{
							Computed:    true,
							Description: "Account id the server reports as the table bucket owner.",
						},
						"created_at": schema.StringAttribute{
							Computed:    true,
							Description: "Creation time the server reports for the table bucket (RFC3339).",
						},
					},
				},
			},
		},
	}
}

func (d *S3TableBucketsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *S3TableBucketsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config S3TableBucketsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tables, err := newS3TablesClient(d.client)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error listing S3 table buckets",
			"Could not select the s3tables signing region: "+err.Error(),
		)
		return
	}
	buckets, err := listAllS3TableBuckets(ctx, tables, rustfs.TableBucketListOptions{
		Type: rustfs.TableBucketTypeCustomer,
	})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error listing S3 table buckets",
			"Could not list S3 table buckets: "+err.Error(),
		)
		return
	}

	// Sort in the provider, not in the server's order: a plan diff must mean a
	// real change.
	slices.SortFunc(buckets, func(a, b rustfs.TableBucketSummary) int {
		if byName := strings.Compare(a.Name, b.Name); byName != 0 {
			return byName
		}
		return strings.Compare(a.ARN, b.ARN)
	})

	items := make([]s3TableBucketListItemModel, 0, len(buckets))
	for _, bucket := range buckets {
		items = append(items, s3TableBucketListItemModel{
			ARN:            types.StringValue(bucket.ARN),
			Name:           types.StringValue(bucket.Name),
			OwnerAccountID: s3TableOptionalString(bucket.OwnerAccountID),
			CreatedAt:      nullableRFC3339(bucket.CreatedAt),
		})
	}

	listed, diags := types.ListValueFrom(ctx, types.ObjectType{AttrTypes: s3TableBucketListItemAttrTypes}, items)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.TableBuckets = listed
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func init() {
	registerDataSource(NewS3TableBucketsDataSource)
}
