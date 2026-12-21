// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &vectorBucketsDataSource{}

// NewVectorBucketsDataSource lists every S3 Vectors vector bucket the
// deployment holds.
func NewVectorBucketsDataSource() datasource.DataSource {
	return &vectorBucketsDataSource{}
}

type vectorBucketsDataSource struct {
	client *AllClient
}

type vectorBucketsDataSourceModel struct {
	Buckets types.List `tfsdk:"buckets"`
}

type vectorBucketSummaryModel struct {
	Name      types.String `tfsdk:"name"`
	ARN       types.String `tfsdk:"arn"`
	CreatedAt types.String `tfsdk:"created_at"`
}

var vectorBucketSummaryAttrTypes = map[string]attr.Type{
	"name":       types.StringType,
	"arn":        types.StringType,
	"created_at": types.StringType,
}

func (d *vectorBucketsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vector_buckets"
}

func (d *vectorBucketsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "List S3 Vectors vector buckets in RustFS",
		MarkdownDescription: "List every S3 Vectors vector bucket the RustFS 1.1.0 deployment reports, " +
			"sorted by name. The provider follows `nextToken` across every page; results are sorted in " +
			"the provider so a plan diff means a real change.\n\n" +
			"Vector bucket calls are signed with the `s3vectors` service and the deployment region " +
			"(default `us-east-1`, overridable with `RUSTFS_REGION`). Reading requires RustFS 1.1.0 or " +
			"later; an older server fails with a version-aware diagnostic before any request is sent.",
		Attributes: map[string]schema.Attribute{
			"buckets": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Vector buckets sorted by name.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Name of the vector bucket.",
						},
						"arn": schema.StringAttribute{
							Computed:    true,
							Description: "ARN of the vector bucket in the form `arn:aws:s3vectors:<region>::bucket/<name>`.",
						},
						"created_at": schema.StringAttribute{
							Computed:    true,
							Description: "Creation time the server reports for the vector bucket (UTC RFC3339).",
						},
					},
				},
			},
		},
	}
}

func (d *vectorBucketsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *vectorBucketsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config vectorBucketsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	service := vectorServiceClient(d.client)
	var buckets []vectorBucketSummaryModel
	nextToken := ""
	seenTokens := map[string]struct{}{}
	for {
		page, err := service.ListVectorBuckets(ctx, nextToken)
		if err != nil {
			resp.Diagnostics.AddError(
				"Error listing vector buckets",
				vectorErrorDetail("Could not list vector buckets: ", err),
			)
			return
		}
		for _, bucket := range page.Buckets {
			buckets = append(buckets, vectorBucketSummaryModel{
				Name:      types.StringValue(bucket.Name),
				ARN:       types.StringValue(bucket.ARN),
				CreatedAt: types.StringValue(bucket.CreatedAt()),
			})
		}
		if page.NextToken == "" {
			break
		}
		if _, repeat := seenTokens[page.NextToken]; repeat {
			resp.Diagnostics.AddError(
				"Error listing vector buckets",
				"RustFS returned the same nextToken twice; refusing to loop on a non-advancing pagination cursor.",
			)
			return
		}
		seenTokens[page.NextToken] = struct{}{}
		nextToken = page.NextToken
	}

	sort.Slice(buckets, func(i, j int) bool {
		return buckets[i].Name.ValueString() < buckets[j].Name.ValueString()
	})

	list, diags := types.ListValueFrom(ctx, types.ObjectType{AttrTypes: vectorBucketSummaryAttrTypes}, buckets)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.Buckets = list
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func init() {
	registerDataSource(NewVectorBucketsDataSource)
}
