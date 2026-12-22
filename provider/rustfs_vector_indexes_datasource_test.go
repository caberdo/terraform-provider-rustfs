// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestVectorIndexesDataSourceSchema(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewVectorIndexesDataSource())
	attrs := sch.GetAttributes()
	if len(attrs) != 3 {
		t.Errorf("expected 3 attributes, got %d: %v", len(attrs), attrs)
	}
	bucket, ok := attrs["vector_bucket"].(datasourceschema.StringAttribute)
	if !ok || !bucket.Required {
		t.Error("vector_bucket must be a required string attribute")
	}
	prefix, ok := attrs["prefix"].(datasourceschema.StringAttribute)
	if !ok || !prefix.Optional {
		t.Error("prefix must be an optional string attribute")
	}
	if !ok || len(prefix.Validators) == 0 {
		t.Fatal("prefix must carry a length validator")
	}
	rejected := func(value string) bool {
		var resp validator.StringResponse
		for _, v := range prefix.Validators {
			v.ValidateString(context.Background(), validator.StringRequest{
				Path:        path.Root("prefix"),
				ConfigValue: types.StringValue(value),
			}, &resp)
		}
		return resp.Diagnostics.HasError()
	}
	if rejected("pre") {
		t.Error("prefix validator rejected a valid prefix")
	}
	if !rejected("") {
		t.Error("prefix validator accepted an empty prefix")
	}
	if !rejected(strings.Repeat("p", 64)) {
		t.Error("prefix validator accepted a 64-character prefix")
	}
	indexes, ok := attrs["indexes"].(datasourceschema.ListNestedAttribute)
	if !ok || !indexes.Computed {
		t.Fatal("indexes must be a computed ListNestedAttribute")
	}
	for name, attr := range attrs {
		if attr.GetDescription() == "" {
			t.Errorf("attribute %q has no description", name)
		}
	}
	for _, name := range []string{"index_name", "index_arn", "vector_bucket_name", "creation_time"} {
		attr, ok := indexes.NestedObject.Attributes[name]
		if !ok {
			t.Errorf("missing nested attribute %q", name)
			continue
		}
		if attr.GetDescription() == "" {
			t.Errorf("nested attribute %q has no description", name)
		}
	}
}

func TestVectorIndexesDataSourceMetadata(t *testing.T) {
	resp := &datasource.MetadataResponse{}
	NewVectorIndexesDataSource().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_vector_indexes" {
		t.Errorf("expected rustfs_vector_indexes, got %s", resp.TypeName)
	}
}

func TestVectorIndexesDataSourceConfigure(t *testing.T) {
	t.Run("nil provider data leaves client unset", func(t *testing.T) {
		d := NewVectorIndexesDataSource().(*vectorIndexesDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client != nil {
			t.Error("client must stay nil without provider data")
		}
	})
	t.Run("foreign provider data is rejected", func(t *testing.T) {
		d := NewVectorIndexesDataSource().(*vectorIndexesDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: "not-a-client"}, resp)
		assertErrorDiagnostic(t, resp.Diagnostics, "Unexpected Data Source Configure Type", "Expected *AllClient, got: string.")
	})
}

func readVectorIndexesDataSource(t *testing.T, server http.Handler, model vectorIndexesDataSourceModel) *datasource.ReadResponse {
	t.Helper()
	d := NewVectorIndexesDataSource().(*vectorIndexesDataSource)
	d.client = httptestClient(t, server)
	sch := dataSourceSchemaOf(t, d)
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sch}}
	d.Read(context.Background(), datasource.ReadRequest{
		Config: dataSourceConfig(t, sch, model),
	}, resp)
	return resp
}

func vectorIndexesConfigModel(prefix types.String) vectorIndexesDataSourceModel {
	return vectorIndexesDataSourceModel{
		VectorBucket: types.StringValue("vectors-a"),
		Prefix:       prefix,
		Indexes:      types.ListNull(types.ObjectType{AttrTypes: vectorIndexSummaryAttrTypes}),
	}
}

func TestVectorIndexesDataSourceRead(t *testing.T) {
	t.Run("paginates, forwards prefix and sorts by index name", func(t *testing.T) {
		var bodies []map[string]any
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
				_, _ = io.WriteString(w, `{"indexes":[{"vectorBucketName":"vectors-a","indexName":"beta","indexArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/beta","creationTime":1700000100}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"indexes":[{"vectorBucketName":"vectors-a","indexName":"zeta","indexArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/zeta","creationTime":1700000000},{"vectorBucketName":"vectors-a","indexName":"alpha","indexArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/alpha","creationTime":1700000050}],"nextToken":"page-2"}`)
		})

		resp := readVectorIndexesDataSource(t, handler, vectorIndexesConfigModel(types.StringValue("pre")))
		requireNoDiagnostics(t, resp.Diagnostics)

		var got vectorIndexesDataSourceModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		if got.VectorBucket.ValueString() != "vectors-a" || got.Prefix.ValueString() != "pre" {
			t.Errorf("config echoed = bucket %q prefix %q", got.VectorBucket.ValueString(), got.Prefix.ValueString())
		}
		var indexes []vectorIndexSummaryModel
		requireNoDiagnostics(t, got.Indexes.ElementsAs(context.Background(), &indexes, false))
		if len(indexes) != 3 {
			t.Fatalf("expected 3 indexes, got %d: %+v", len(indexes), indexes)
		}
		for i, want := range []string{"alpha", "beta", "zeta"} {
			if indexes[i].IndexName.ValueString() != want {
				t.Errorf("index[%d] = %q, want %q", i, indexes[i].IndexName.ValueString(), want)
			}
			if indexes[i].IndexARN.ValueString() == "" || indexes[i].VectorBucketName.ValueString() != "vectors-a" ||
				indexes[i].CreationTime.ValueString() == "" {
				t.Errorf("index[%d] incomplete: %+v", i, indexes[i])
			}
		}
		if indexes[0].CreationTime.ValueString() != "2023-11-14T22:14:10Z" {
			t.Errorf("alpha creation_time = %q", indexes[0].CreationTime.ValueString())
		}
		if len(bodies) != 2 {
			t.Fatalf("expected 2 ListIndexes requests, got %d", len(bodies))
		}
		if bodies[0]["vectorBucketName"] != "vectors-a" || bodies[0]["prefix"] != "pre" {
			t.Errorf("first page body = %v", bodies[0])
		}
		if _, hasToken := bodies[0]["nextToken"]; hasToken {
			t.Errorf("first page must not send nextToken: %v", bodies[0])
		}
		if bodies[1]["nextToken"] != "page-2" || bodies[1]["prefix"] != "pre" {
			t.Errorf("second page body = %v", bodies[1])
		}
	})

	t.Run("omits prefix when unset", func(t *testing.T) {
		var body map[string]any
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"version":"refs/tags/1.1.0"}`)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"indexes":[]}`)
		})
		resp := readVectorIndexesDataSource(t, handler, vectorIndexesConfigModel(types.StringNull()))
		requireNoDiagnostics(t, resp.Diagnostics)
		if _, present := body["prefix"]; present {
			t.Errorf("prefix must be omitted when unset, got %v", body)
		}
	})

	t.Run("old server is refused", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"refs/tags/1.0.7"}`)
		})
		resp := readVectorIndexesDataSource(t, handler, vectorIndexesConfigModel(types.StringNull()))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error listing vector indexes", "requires RustFS 1.1.0 or later")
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
		resp := readVectorIndexesDataSource(t, handler, vectorIndexesConfigModel(types.StringNull()))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error listing vector indexes", "Could not list indexes in vector bucket vectors-a: ")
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
			_, _ = io.WriteString(w, `{"indexes":[],"nextToken":"same-token"}`)
		})
		resp := readVectorIndexesDataSource(t, handler, vectorIndexesConfigModel(types.StringNull()))
		assertErrorDiagnostic(t, resp.Diagnostics, "Error listing vector indexes", "same nextToken twice")
	})
}
