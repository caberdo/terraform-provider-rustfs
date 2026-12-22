// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func readS3TableBuckets(t *testing.T, d *S3TableBucketsDataSource, sch datasourceschema.Schema) *datasource.ReadResponse {
	t.Helper()

	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sch}}
	config := &S3TableBucketsDataSourceModel{
		TableBuckets: types.ListNull(types.ObjectType{AttrTypes: s3TableBucketListItemAttrTypes}),
	}
	d.Read(context.Background(), datasource.ReadRequest{
		Config: dataSourceConfig(t, sch, config),
	}, resp)
	return resp
}

func TestS3TableBucketsDataSourceSchema(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewS3TableBucketsDataSource())

	list, ok := sch.Attributes["table_buckets"].(datasourceschema.ListNestedAttribute)
	if !ok || !list.Computed {
		t.Fatalf("table_buckets must be a computed nested list: %#v", sch.Attributes["table_buckets"])
	}
	if list.GetDescription() == "" {
		t.Error("table_buckets has no description")
	}
	for _, want := range []string{"arn", "name", "owner_account_id", "created_at"} {
		attr, ok := list.NestedObject.Attributes[want]
		if !ok {
			t.Errorf("missing nested attribute %q", want)
			continue
		}
		if !attr.IsComputed() || attr.IsRequired() || attr.IsOptional() {
			t.Errorf("nested attribute %q must be computed only", want)
		}
		if attr.GetDescription() == "" {
			t.Errorf("nested attribute %q has no description", want)
		}
	}
	if len(list.NestedObject.Attributes) != 4 {
		t.Errorf("expected arn, name, owner_account_id and created_at, got %v", list.NestedObject.Attributes)
	}
}

func TestS3TableBucketsDataSourceMetadata(t *testing.T) {
	resp := &datasource.MetadataResponse{}
	NewS3TableBucketsDataSource().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_s3_table_buckets" {
		t.Errorf("TypeName = %q, want rustfs_s3_table_buckets", resp.TypeName)
	}
}

func TestS3TableBucketsDataSourceConfigure(t *testing.T) {
	t.Run("nil provider data", func(t *testing.T) {
		d := NewS3TableBucketsDataSource().(*S3TableBucketsDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client != nil {
			t.Error("client must stay nil without provider data")
		}
	})

	t.Run("unexpected provider data", func(t *testing.T) {
		d := NewS3TableBucketsDataSource().(*S3TableBucketsDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: "not-a-client"}, resp)
		assertDiagnosticSummary(t, resp.Diagnostics, "Unexpected Data Source Configure Type")
	})

	t.Run("all client", func(t *testing.T) {
		d := NewS3TableBucketsDataSource().(*S3TableBucketsDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: &AllClient{}}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client == nil {
			t.Error("client was not set")
		}
	})
}

func TestS3TableBucketsDataSourceRead(t *testing.T) {
	t.Parallel()

	t.Run("follows continuation tokens and sorts by name", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/buckets" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				writeS3TableJSON(w, http.StatusInternalServerError, `{"message":"unexpected"}`)
				return
			}
			if r.URL.Query().Get("type") != "customer" {
				t.Errorf("list query = %q, want type=customer", r.URL.RawQuery)
			}
			if r.URL.Query().Get("continuationToken") == "" {
				writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[`+
					`{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/zeta","name":"zeta","ownerAccountId":"123","createdAt":"2026-01-03T00:00:00Z"},`+
					`{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/beta","name":"beta","ownerAccountId":"123","createdAt":"2026-01-02T00:00:00Z"}`+
					`],"continuationToken":"page-2"}`)
				return
			}
			if r.URL.Query().Get("continuationToken") != "page-2" {
				t.Errorf("continuationToken = %q, want page-2", r.URL.Query().Get("continuationToken"))
			}
			writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[`+
				`{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/alpha","name":"alpha","ownerAccountId":"123"}`+
				`]}`)
		}}
		d := NewS3TableBucketsDataSource().(*S3TableBucketsDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBuckets(t, d, sch)
		requireNoDiagnostics(t, resp.Diagnostics)

		var got S3TableBucketsDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("reading state: %v", diags)
		}
		var items []s3TableBucketListItemModel
		if diags := got.TableBuckets.ElementsAs(context.Background(), &items, false); diags.HasError() {
			t.Fatalf("reading table_buckets: %v", diags)
		}
		if len(items) != 3 {
			t.Fatalf("table_buckets = %+v, want 3", items)
		}
		for i, want := range []string{"alpha", "beta", "zeta"} {
			if items[i].Name.ValueString() != want {
				t.Errorf("item %d name = %q, want %q", i, items[i].Name.ValueString(), want)
			}
			if wantARN := "arn:aws:s3tables:us-east-1:123456789012:bucket/" + want; items[i].ARN.ValueString() != wantARN {
				t.Errorf("item %d arn = %q, want %q", i, items[i].ARN.ValueString(), wantARN)
			}
			if items[i].OwnerAccountID.ValueString() != "123" {
				t.Errorf("item %d owner_account_id = %q, want 123", i, items[i].OwnerAccountID.ValueString())
			}
		}
		if !items[0].CreatedAt.IsNull() {
			t.Errorf("alpha created_at = %v, want null when the server reports none", items[0].CreatedAt)
		}
		if items[2].CreatedAt.ValueString() != "2026-01-03T00:00:00Z" {
			t.Errorf("zeta created_at = %q", items[2].CreatedAt.ValueString())
		}

		bucketRequests := handler.bucketRequests()
		if len(bucketRequests) != 2 {
			t.Fatalf("bucket requests = %+v, want 2 pages", bucketRequests)
		}
		if bucketRequests[0].RawQuery != "type=customer" {
			t.Errorf("first query = %q, want type=customer", bucketRequests[0].RawQuery)
		}
		if bucketRequests[1].RawQuery != "continuationToken=page-2&type=customer" {
			t.Errorf("second query = %q, want continuationToken=page-2&type=customer", bucketRequests[1].RawQuery)
		}
	})

	t.Run("ties on name sort by ARN and an omitted owner is null", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[`+
				`{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/zeta-b","name":"zeta"},`+
				`{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/zeta-a","name":"zeta"}]}`)
		}}
		d := NewS3TableBucketsDataSource().(*S3TableBucketsDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBuckets(t, d, sch)
		requireNoDiagnostics(t, resp.Diagnostics)

		var got S3TableBucketsDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("reading state: %v", diags)
		}
		var items []s3TableBucketListItemModel
		if diags := got.TableBuckets.ElementsAs(context.Background(), &items, false); diags.HasError() {
			t.Fatalf("reading table_buckets: %v", diags)
		}
		if len(items) != 2 {
			t.Fatalf("table_buckets = %+v, want 2", items)
		}
		if !strings.HasSuffix(items[0].ARN.ValueString(), "/zeta-a") || !strings.HasSuffix(items[1].ARN.ValueString(), "/zeta-b") {
			t.Errorf("same-name order = %q then %q, want zeta-a then zeta-b", items[0].ARN.ValueString(), items[1].ARN.ValueString())
		}
		if !items[0].OwnerAccountID.IsNull() {
			t.Errorf("owner_account_id = %v, want null when omitted", items[0].OwnerAccountID)
		}
	})

	t.Run("empty list is an empty table_buckets list", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[]}`)
		}}
		d := NewS3TableBucketsDataSource().(*S3TableBucketsDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBuckets(t, d, sch)
		requireNoDiagnostics(t, resp.Diagnostics)

		var got S3TableBucketsDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("reading state: %v", diags)
		}
		if elements := got.TableBuckets.Elements(); len(elements) != 0 {
			t.Errorf("table_buckets = %v, want empty", elements)
		}
	})

	t.Run("list error is surfaced", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			writeS3TableJSON(w, http.StatusForbidden, `{"__type":"AccessDeniedException","message":"not authorized"}`)
		}}
		d := NewS3TableBucketsDataSource().(*S3TableBucketsDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBuckets(t, d, sch)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error listing S3 table buckets", "not authorized")
	})

	t.Run("repeated continuation token stops paging", func(t *testing.T) {
		listCalls := 0
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			listCalls++
			writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[],"continuationToken":"same"}`)
		}}
		d := NewS3TableBucketsDataSource().(*S3TableBucketsDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBuckets(t, d, sch)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error listing S3 table buckets", "server repeated continuation token")
		if listCalls != 2 {
			t.Errorf("list calls = %d, want 2 before the repeat stops paging", listCalls)
		}
	})

	t.Run("version-gated server fails before listing", func(t *testing.T) {
		var paths []string
		client := httptestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.Method+" "+r.URL.Path)
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				writeS3TableJSON(w, http.StatusOK, `{"version":"1.0.5"}`)
				return
			}
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}))
		d := NewS3TableBucketsDataSource().(*S3TableBucketsDataSource)
		d.client = client
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBuckets(t, d, sch)
		assertErrorDiagnostic(t, resp.Diagnostics, "Error listing S3 table buckets", "RustFS 1.1.0")
		if len(paths) != 1 {
			t.Errorf("requests = %v, want only healthinfo", paths)
		}
	})
}
