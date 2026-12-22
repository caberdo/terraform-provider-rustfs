// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestVectorBucketsDataSourceSchema(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewVectorBucketsDataSource())
	attrs := sch.GetAttributes()
	if len(attrs) != 1 {
		t.Errorf("expected 1 attribute, got %d: %v", len(attrs), attrs)
	}
	buckets, ok := attrs["buckets"].(datasourceschema.ListNestedAttribute)
	if !ok || !buckets.Computed {
		t.Fatalf("buckets must be a computed ListNestedAttribute")
	}
	if buckets.GetDescription() == "" {
		t.Error("buckets has no description")
	}
	for _, name := range []string{"name", "arn", "created_at"} {
		attr, ok := buckets.NestedObject.Attributes[name]
		if !ok {
			t.Errorf("missing nested attribute %q", name)
			continue
		}
		if attr.GetDescription() == "" {
			t.Errorf("nested attribute %q has no description", name)
		}
	}
}

func TestVectorBucketsDataSourceMetadata(t *testing.T) {
	resp := &datasource.MetadataResponse{}
	NewVectorBucketsDataSource().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_vector_buckets" {
		t.Errorf("expected rustfs_vector_buckets, got %s", resp.TypeName)
	}
}

func TestVectorBucketsDataSourceConfigure(t *testing.T) {
	t.Run("nil provider data leaves client unset", func(t *testing.T) {
		d := NewVectorBucketsDataSource().(*vectorBucketsDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client != nil {
			t.Error("client must stay nil without provider data")
		}
	})
	t.Run("foreign provider data is rejected", func(t *testing.T) {
		d := NewVectorBucketsDataSource().(*vectorBucketsDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: "not-a-client"}, resp)
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Data Source Configure Type", "Expected *AllClient, got: string.")
	})
}

func readVectorBucketsDataSource(t *testing.T, server http.Handler) *datasource.ReadResponse {
	t.Helper()
	d := NewVectorBucketsDataSource().(*vectorBucketsDataSource)
	d.client = httptestClient(t, server)
	sch := dataSourceSchemaOf(t, d)
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sch}}
	model := vectorBucketsDataSourceModel{
		Buckets: types.ListNull(types.ObjectType{AttrTypes: vectorBucketSummaryAttrTypes}),
	}
	d.Read(context.Background(), datasource.ReadRequest{
		Config: dataSourceConfig(t, sch, model),
	}, resp)
	return resp
}

func TestVectorBucketsDataSourceRead(t *testing.T) {
	t.Run("paginates and sorts by name", func(t *testing.T) {
		var bodies []map[string]any
		// Payload shape captured from a live RustFS 1.1.0 ListVectorBuckets
		// response: {"vectorBuckets":[{"vectorBucketName":...,"vectorBucketArn":...,
		// "creationTime":<epoch seconds>}],"nextToken":...}.
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"version":"refs/tags/1.1.0"}`)
				return
			}
			body, _ := io.ReadAll(r.Body)
			var decoded map[string]any
			_ = json.Unmarshal(body, &decoded)
			bodies = append(bodies, decoded)
			w.Header().Set("Content-Type", "application/json")
			if _, hasToken := decoded["nextToken"]; hasToken {
				_, _ = io.WriteString(w, `{"vectorBuckets":[{"vectorBucketName":"beta","vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/beta","creationTime":1700000100}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"vectorBuckets":[{"vectorBucketName":"zeta","vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/zeta","creationTime":1700000000},{"vectorBucketName":"alpha","vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/alpha","creationTime":1700000050.5}],"nextToken":"page-2"}`)
		})

		resp := readVectorBucketsDataSource(t, handler)
		requireNoDiagnostics(t, resp.Diagnostics)

		var got vectorBucketsDataSourceModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		var buckets []vectorBucketSummaryModel
		requireNoDiagnostics(t, got.Buckets.ElementsAs(context.Background(), &buckets, false))
		if len(buckets) != 3 {
			t.Fatalf("expected 3 buckets, got %d: %+v", len(buckets), buckets)
		}
		for i, want := range []string{"alpha", "beta", "zeta"} {
			if buckets[i].Name.ValueString() != want {
				t.Errorf("bucket[%d] = %q, want %q", i, buckets[i].Name.ValueString(), want)
			}
			if buckets[i].ARN.ValueString() == "" || buckets[i].CreatedAt.ValueString() == "" {
				t.Errorf("bucket[%d] missing arn/created_at: %+v", i, buckets[i])
			}
		}
		if buckets[0].CreatedAt.ValueString() != "2023-11-14T22:14:10Z" {
			t.Errorf("alpha created_at = %q", buckets[0].CreatedAt.ValueString())
		}
		if len(bodies) != 2 {
			t.Fatalf("expected 2 ListVectorBuckets requests, got %d", len(bodies))
		}
		if len(bodies[0]) != 0 {
			t.Errorf("first page body = %v, want empty object", bodies[0])
		}
		if bodies[1]["nextToken"] != "page-2" {
			t.Errorf("second page body = %v", bodies[1])
		}
	})

	t.Run("old server is refused", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"refs/tags/1.0.7"}`)
		})
		resp := readVectorBucketsDataSource(t, handler)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error listing vector buckets", "requires RustFS 1.1.0 or later")
		assertDiagnosticDetail(t, resp.Diagnostics, "1.0.7")
	})

	t.Run("server error is reported with the 503 hint", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"version":"refs/tags/1.1.0"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, vectorErrorBody("ServiceUnavailableException", "Vector service is unavailable"))
		})
		resp := readVectorBucketsDataSource(t, handler)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error listing vector buckets", "Could not list vector buckets: ")
		assertDiagnosticDetail(t, resp.Diagnostics, "ServiceUnavailableException")
		assertDiagnosticDetail(t, resp.Diagnostics, "RUSTFS_S3VECTORS_ENABLE")
	})

	t.Run("repeated nextToken is rejected instead of looping", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"version":"refs/tags/1.1.0"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"vectorBuckets":[],"nextToken":"same-token"}`)
		})
		resp := readVectorBucketsDataSource(t, handler)

		assertErrorDiagnostic(t, resp.Diagnostics, "Error listing vector buckets", "same nextToken twice")
	})
}
