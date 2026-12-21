// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &vectorIndexesDataSource{}

// NewVectorIndexesDataSource lists every S3 Vectors index in one vector bucket.
func NewVectorIndexesDataSource() datasource.DataSource {
	return &vectorIndexesDataSource{}
}

type vectorIndexesDataSource struct {
	client *AllClient
}

type vectorIndexesDataSourceModel struct {
	VectorBucket types.String `tfsdk:"vector_bucket"`
	Prefix       types.String `tfsdk:"prefix"`
	Indexes      types.List   `tfsdk:"indexes"`
}

type vectorIndexSummaryModel struct {
	IndexName        types.String `tfsdk:"index_name"`
	IndexARN         types.String `tfsdk:"index_arn"`
	VectorBucketName types.String `tfsdk:"vector_bucket_name"`
	CreationTime     types.String `tfsdk:"creation_time"`
}

var vectorIndexSummaryAttrTypes = map[string]attr.Type{
	"index_name":         types.StringType,
	"index_arn":          types.StringType,
	"vector_bucket_name": types.StringType,
	"creation_time":      types.StringType,
}

func (d *vectorIndexesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vector_indexes"
}

func (d *vectorIndexesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "List S3 Vectors indexes in a RustFS vector bucket",
		MarkdownDescription: "List every S3 Vectors index in one vector bucket of a RustFS 1.1.0 " +
			"deployment, sorted by index name. The provider follows `nextToken` across every page so " +
			"the result never depends on server list ordering.\n\n" +
			"Index calls are signed with the `s3vectors` service and the deployment region (default " +
			"`us-east-1`, overridable with `RUSTFS_REGION`). Reading requires RustFS 1.1.0 or later; an " +
			"older server fails with a version-aware diagnostic before any request is sent.",
		Attributes: map[string]schema.Attribute{
			"vector_bucket": schema.StringAttribute{
				Required:    true,
				Description: "Name of the vector bucket whose indexes are listed.",
			},
			"prefix": schema.StringAttribute{
				Optional: true,
				Description: "Optional plain index-name prefix filter (1 to 63 characters). Only indexes " +
					"whose name starts with this prefix are returned.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 63),
				},
			},
			"indexes": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Indexes in the vector bucket sorted by index name.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"index_name": schema.StringAttribute{
							Computed:    true,
							Description: "Name of the index.",
						},
						"index_arn": schema.StringAttribute{
							Computed:    true,
							Description: "ARN of the index in the form `arn:aws:s3vectors:<region>::bucket/<vector_bucket>/index/<name>`.",
						},
						"vector_bucket_name": schema.StringAttribute{
							Computed:    true,
							Description: "Name of the vector bucket that holds the index.",
						},
						"creation_time": schema.StringAttribute{
							Computed:    true,
							Description: "Creation time the server reports for the index (UTC RFC3339).",
						},
					},
				},
			},
		},
	}
}

func (d *vectorIndexesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *vectorIndexesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config vectorIndexesDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bucket := config.VectorBucket.ValueString()
	prefix := ""
	if !config.Prefix.IsNull() && !config.Prefix.IsUnknown() {
		prefix = config.Prefix.ValueString()
	}

	service := vectorServiceClient(d.client)
	var indexes []vectorIndexSummaryModel
	nextToken := ""
	seenTokens := map[string]struct{}{}
	for {
		page, err := service.ListVectorIndexes(ctx, bucket, nextToken, prefix)
		if err != nil {
			resp.Diagnostics.AddError(
				"Error listing vector indexes",
				vectorErrorDetail("Could not list indexes in vector bucket "+bucket+": ", err),
			)
			return
		}
		for _, index := range page.Indexes {
			indexes = append(indexes, vectorIndexSummaryModel{
				IndexName:        types.StringValue(index.Name),
				IndexARN:         types.StringValue(index.ARN),
				VectorBucketName: types.StringValue(index.VectorBucketName),
				CreationTime:     types.StringValue(index.CreatedAt()),
			})
		}
		if page.NextToken == "" {
			break
		}
		if _, repeat := seenTokens[page.NextToken]; repeat {
			resp.Diagnostics.AddError(
				"Error listing vector indexes",
				"RustFS returned the same nextToken twice; refusing to loop on a non-advancing pagination cursor.",
			)
			return
		}
		seenTokens[page.NextToken] = struct{}{}
		nextToken = page.NextToken
	}

	sort.Slice(indexes, func(i, j int) bool {
		return indexes[i].IndexName.ValueString() < indexes[j].IndexName.ValueString()
	})

	list, diags := types.ListValueFrom(ctx, types.ObjectType{AttrTypes: vectorIndexSummaryAttrTypes}, indexes)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.Indexes = list
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func init() {
	registerDataSource(NewVectorIndexesDataSource)
}
