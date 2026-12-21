// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &bucketsDataSource{}

// NewBucketsDataSource lists every bucket the deployment holds.
func NewBucketsDataSource() datasource.DataSource {
	return &bucketsDataSource{}
}

type bucketsDataSource struct {
	client *AllClient
}

type bucketsDataSourceModel struct {
	Prefix            types.String `tfsdk:"prefix"`
	MaxBuckets        types.Int64  `tfsdk:"max_buckets"`
	ContinuationToken types.String `tfsdk:"continuation_token"`
	BucketRegion      types.String `tfsdk:"bucket_region"`
	IsTruncated       types.Bool   `tfsdk:"is_truncated"`
	Buckets           types.List   `tfsdk:"buckets"`
}

type bucketSummaryModel struct {
	Name         types.String `tfsdk:"name"`
	CreationDate types.String `tfsdk:"creation_date"`
	Region       types.String `tfsdk:"region"`
}

var bucketSummaryAttrTypes = map[string]attr.Type{
	"name":          types.StringType,
	"creation_date": types.StringType,
	"region":        types.StringType,
}

func (d *bucketsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_buckets"
}

func (d *bucketsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	description := "List S3 buckets in rustfs. Without optional inputs this issues the same plain " +
		"ListBuckets request as earlier releases and returns the name, creation time and null region. " +
		"On RustFS 1.1.0 or later, `prefix`, `max_buckets`, `continuation_token` and `bucket_region` " +
		"select the parameterized ListBuckets page; the response reports the next `continuation_token`, " +
		"`is_truncated`, and each bucket's `region`. Results are sorted by name per page."
	resp.Schema = schema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"prefix": schema.StringAttribute{
				Optional:    true,
				Description: "Return only buckets whose names begin with this prefix. Requires RustFS 1.1.0 or later.",
			},
			"max_buckets": schema.Int64Attribute{
				Optional: true,
				Description: "Maximum number of buckets to return in this page (1 to 10000). Requires RustFS " +
					"1.1.0 or later.",
				Validators: []validator.Int64{
					int64validator.Between(1, 10000),
				},
			},
			"continuation_token": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Dual input/output continuation token. Configure it to request the next page from a " +
					"previous response; after Read it holds the response's next-page token (or null when the " +
					"listing is complete), so the computed output replaces a configured input value in state. " +
					"Sending it requires RustFS 1.1.0 or later.",
			},
			"bucket_region": schema.StringAttribute{
				Optional:    true,
				Description: "Restrict the listing to buckets in this deployment region; must match the server endpoint region. Requires RustFS 1.1.0 or later.",
			},
			"is_truncated": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the server returned a continuation token for another page. False when the listing is complete or on servers before RustFS 1.1.0.",
			},
			"buckets": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Buckets sorted by name (per page when paginated).",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Name of the bucket.",
						},
						"creation_date": schema.StringAttribute{
							Computed:    true,
							Description: "Creation time the server reports for the bucket (RFC3339).",
						},
						"region": schema.StringAttribute{
							Computed:    true,
							Description: "Region the server reports for the bucket. Null when the request was not parameterized or the server predates RustFS 1.1.0.",
						},
					},
				},
			},
		},
	}
}

func (d *bucketsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *bucketsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config bucketsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	input := &s3.ListBucketsInput{}
	parameterized := false
	if !config.Prefix.IsNull() && !config.Prefix.IsUnknown() {
		input.Prefix = aws.String(config.Prefix.ValueString())
		parameterized = true
	}
	if !config.MaxBuckets.IsNull() && !config.MaxBuckets.IsUnknown() {
		value := config.MaxBuckets.ValueInt64()
		if value < 1 || value > 10000 {
			resp.Diagnostics.AddAttributeError(
				path.Root("max_buckets"),
				"Invalid max_buckets",
				"max_buckets must be between 1 and 10000.",
			)
			return
		}
		input.MaxBuckets = aws.Int32(int32(value)) // #nosec G115 -- bounded above
		parameterized = true
	}
	if !config.ContinuationToken.IsNull() && !config.ContinuationToken.IsUnknown() {
		input.ContinuationToken = aws.String(config.ContinuationToken.ValueString())
		parameterized = true
	}
	if !config.BucketRegion.IsNull() && !config.BucketRegion.IsUnknown() {
		input.BucketRegion = aws.String(config.BucketRegion.ValueString())
		parameterized = true
	}

	if parameterized {
		if err := d.client.RustClient.CheckFeature(ctx, rustfs.FeatureBucketsListParameters); err != nil {
			resp.Diagnostics.AddError(
				"Bucket list parameters are not available on this RustFS server",
				err.Error(),
			)
			return
		}
	}

	out, err := d.client.S3.ListBuckets(ctx, input)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error listing buckets",
			"Could not list buckets: "+err.Error()+
				". The credentials need s3:ListAllMyBuckets (or equivalent); an empty list is never returned for a "+
				"failed authorization.",
		)
		return
	}

	buckets := make([]bucketSummaryModel, 0, len(out.Buckets))
	for _, bucket := range out.Buckets {
		creationDate := types.StringNull()
		if bucket.CreationDate != nil {
			creationDate = types.StringValue(bucket.CreationDate.UTC().Format(time.RFC3339))
		}
		buckets = append(buckets, bucketSummaryModel{
			Name:         types.StringValue(aws.ToString(bucket.Name)),
			CreationDate: creationDate,
			Region:       nullableStringPointer(bucket.BucketRegion),
		})
	}

	// Sort in the provider, not in the server's order: a plan diff must mean a
	// real change. When paginated this orders the page the server returned.
	sort.Slice(buckets, func(i, j int) bool {
		return buckets[i].Name.ValueString() < buckets[j].Name.ValueString()
	})

	list, diags := types.ListValueFrom(ctx, types.ObjectType{AttrTypes: bucketSummaryAttrTypes}, buckets)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.Buckets = list

	config.ContinuationToken = types.StringNull()
	config.IsTruncated = types.BoolValue(false)
	if out.ContinuationToken != nil && *out.ContinuationToken != "" {
		config.ContinuationToken = types.StringValue(*out.ContinuationToken)
		config.IsTruncated = types.BoolValue(true)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func init() {
	registerDataSource(NewBucketsDataSource)
}
