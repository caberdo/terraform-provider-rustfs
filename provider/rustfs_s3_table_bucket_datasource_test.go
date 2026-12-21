// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type s3TablesProviderRequest struct {
	Method      string
	Path        string
	EscapedPath string
	RawQuery    string
}

// s3TablesProviderHandler serves the RustFS healthinfo version probe and
// delegates every bucket request to serve, recording each request.
type s3TablesProviderHandler struct {
	t     *testing.T
	mu    sync.Mutex
	seen  []s3TablesProviderRequest
	serve func(w http.ResponseWriter, r *http.Request)
}

func (h *s3TablesProviderHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.seen = append(h.seen, s3TablesProviderRequest{
		Method:      r.Method,
		Path:        r.URL.Path,
		EscapedPath: r.URL.EscapedPath(),
		RawQuery:    r.URL.RawQuery,
	})
	h.mu.Unlock()

	if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
		writeS3TableJSON(w, http.StatusOK, s3TableHealthBody)
		return
	}
	h.serve(w, r)
}

func (h *s3TablesProviderHandler) requests() []s3TablesProviderRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]s3TablesProviderRequest(nil), h.seen...)
}

func (h *s3TablesProviderHandler) bucketRequests() []s3TablesProviderRequest {
	var out []s3TablesProviderRequest
	for _, request := range h.requests() {
		if request.Path == "/rustfs/admin/v3/healthinfo" {
			continue
		}
		out = append(out, request)
	}
	return out
}

func writeS3TableJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func readS3TableBucket(
	t *testing.T,
	d *S3TableBucketDataSource,
	sch datasourceschema.Schema,
	name string,
) *datasource.ReadResponse {
	t.Helper()

	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sch}}
	config := &S3TableBucketDataSourceModel{
		Name:           types.StringValue(name),
		ARN:            types.StringNull(),
		CreatedAt:      types.StringNull(),
		OwnerAccountID: types.StringNull(),
	}
	d.Read(context.Background(), datasource.ReadRequest{
		Config: dataSourceConfig(t, sch, config),
	}, resp)
	return resp
}

func TestS3TableBucketDataSourceSchema(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewS3TableBucketDataSource())

	for _, want := range []string{"name", "arn", "created_at", "owner_account_id"} {
		attr, ok := sch.Attributes[want]
		if !ok {
			t.Errorf("missing attribute %q", want)
			continue
		}
		if attr.GetDescription() == "" {
			t.Errorf("attribute %q has no description", want)
		}
	}
	name, ok := sch.Attributes["name"].(datasourceschema.StringAttribute)
	if !ok || !name.Required {
		t.Fatalf("name must be a required string: %#v", sch.Attributes["name"])
	}
	for _, computed := range []string{"arn", "created_at", "owner_account_id"} {
		attr, ok := sch.Attributes[computed].(datasourceschema.StringAttribute)
		if !ok || !attr.Computed {
			t.Errorf("%s must be a computed string: %#v", computed, sch.Attributes[computed])
		}
	}
}

func TestS3TableBucketDataSourceMetadata(t *testing.T) {
	resp := &datasource.MetadataResponse{}
	NewS3TableBucketDataSource().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "rustfs"}, resp)
	if resp.TypeName != "rustfs_s3_table_bucket" {
		t.Errorf("TypeName = %q, want rustfs_s3_table_bucket", resp.TypeName)
	}
}

func TestS3TableBucketDataSourceConfigure(t *testing.T) {
	t.Run("nil provider data", func(t *testing.T) {
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client != nil {
			t.Error("client must stay nil without provider data")
		}
	})

	t.Run("unexpected provider data", func(t *testing.T) {
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: "not-a-client"}, resp)
		assertDiagnosticSummary(t, resp.Diagnostics, "Unexpected Data Source Configure Type")
	})

	t.Run("all client", func(t *testing.T) {
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		resp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: &AllClient{}}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		if d.client == nil {
			t.Error("client was not set")
		}
	})
}

func TestS3TableBucketDataSourceRead(t *testing.T) {
	t.Parallel()

	t.Run("resolves the exact name, then reads the ARN", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/buckets":
				if r.URL.Query().Get("prefix") != "my-table" {
					t.Errorf("list query prefix = %q, want my-table", r.URL.RawQuery)
				}
				writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[`+
					`{"arn":"`+s3TableTestARN+`","name":"my-table","ownerAccountId":"123456789012","createdAt":"2026-11-02T10:15:30Z"},`+
					`{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/my-table-2","name":"my-table-2"}]}`)
			case "/buckets/arn:aws:s3tables:us-east-1:123456789012:bucket/my-table":
				writeS3TableJSON(w, http.StatusOK, `{"arn":"`+s3TableTestARN+`","name":"my-table"}`)
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				writeS3TableJSON(w, http.StatusInternalServerError, `{"message":"unexpected"}`)
			}
		}}
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBucket(t, d, sch, "my-table")
		requireNoDiagnostics(t, resp.Diagnostics)

		var got S3TableBucketDataSourceModel
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("reading state: %v", diags)
		}
		if got.Name.ValueString() != "my-table" || got.ARN.ValueString() != s3TableTestARN {
			t.Errorf("state name/arn = %q/%q", got.Name.ValueString(), got.ARN.ValueString())
		}
		// The detail read returned no created_at/owner_account_id, so the list
		// summary fills them in.
		if got.CreatedAt.ValueString() != "2026-11-02T10:15:30Z" || got.OwnerAccountID.ValueString() != "123456789012" {
			t.Errorf("state createdAt/owner = %q/%q", got.CreatedAt.ValueString(), got.OwnerAccountID.ValueString())
		}

		bucketRequests := handler.bucketRequests()
		if len(bucketRequests) != 2 {
			t.Fatalf("bucket requests = %+v, want list then get", bucketRequests)
		}
		if bucketRequests[0].Method != http.MethodGet || bucketRequests[0].Path != "/buckets" {
			t.Errorf("first request = %+v", bucketRequests[0])
		}
		if bucketRequests[1].EscapedPath != "/buckets/arn%3Aaws%3As3tables%3Aus-east-1%3A123456789012%3Abucket%2Fmy-table" {
			t.Errorf("detail EscapedPath = %q, want percent-encoded ARN segment", bucketRequests[1].EscapedPath)
		}
	})

	t.Run("pages through prefix matches until the exact name appears", func(t *testing.T) {
		listCalls := 0
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/buckets":
				listCalls++
				if r.URL.Query().Get("continuationToken") == "" {
					writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/my-table-2","name":"my-table-2"}],"continuationToken":"next"}`)
					return
				}
				if r.URL.Query().Get("continuationToken") != "next" {
					t.Errorf("continuationToken = %q, want next", r.URL.Query().Get("continuationToken"))
				}
				writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[`+s3TableTestSummary+`]}`)
			case "/buckets/arn:aws:s3tables:us-east-1:123456789012:bucket/my-table":
				writeS3TableJSON(w, http.StatusOK, s3TableTestSummary)
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				writeS3TableJSON(w, http.StatusInternalServerError, `{"message":"unexpected"}`)
			}
		}}
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBucket(t, d, sch, "my-table")
		requireNoDiagnostics(t, resp.Diagnostics)
		if listCalls != 2 {
			t.Errorf("list calls = %d, want 2", listCalls)
		}
	})

	t.Run("missing exact match fails clearly", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/buckets" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/my-table-2","name":"my-table-2"}]}`)
		}}
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBucket(t, d, sch, "my-table")
		assertErrorDiagnostic(t, resp.Diagnostics, "S3 table bucket not found", "my-table")
	})

	t.Run("ambiguous exact matches fail clearly", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[`+
				`{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/my-table","name":"my-table"},`+
				`{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/my-table","name":"my-table"}]}`)
		}}
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBucket(t, d, sch, "my-table")
		assertErrorDiagnostic(t, resp.Diagnostics, "Multiple S3 table buckets found", "my-table")
	})

	t.Run("a listed entry without an ARN cannot be read", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[{"name":"my-table"}]}`)
		}}
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBucket(t, d, sch, "my-table")
		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading S3 table bucket", "without an ARN")
	})

	t.Run("list error is surfaced", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			writeS3TableJSON(w, http.StatusForbidden, `{"__type":"AccessDeniedException","message":"not authorized"}`)
		}}
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBucket(t, d, sch, "my-table")
		assertErrorDiagnostic(t, resp.Diagnostics, "Error looking up S3 table bucket", "not authorized")
		assertDiagnosticDetail(t, resp.Diagnostics, `"my-table"`)
	})

	t.Run("detail read error is surfaced", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/buckets":
				writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[`+s3TableTestSummary+`]}`)
			default:
				writeS3TableJSON(w, http.StatusNotFound, `{"__type":"NotFoundException","message":"table bucket not found"}`)
			}
		}}
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBucket(t, d, sch, "my-table")
		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading S3 table bucket", "table bucket not found")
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
			writeS3TableJSON(w, http.StatusNotFound, "")
		}))
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		d.client = client
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBucket(t, d, sch, "my-table")
		assertErrorDiagnostic(t, resp.Diagnostics, "Error looking up S3 table bucket", "RustFS 1.1.0")
		if len(paths) != 1 || !strings.HasPrefix(paths[0], "GET /rustfs/admin/v3/healthinfo") {
			t.Errorf("requests = %v, want only healthinfo", paths)
		}
	})

	t.Run("repeated continuation token stops paging", func(t *testing.T) {
		listCalls := 0
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/buckets" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			listCalls++
			writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[],"continuationToken":"same"}`)
		}}
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBucket(t, d, sch, "my-table")
		assertErrorDiagnostic(t, resp.Diagnostics, "Error looking up S3 table bucket", "server repeated continuation token")
		if listCalls != 2 {
			t.Errorf("list calls = %d, want 2 before the repeat stops paging", listCalls)
		}
	})

	t.Run("state name stays the configured name", func(t *testing.T) {
		handler := &s3TablesProviderHandler{t: t, serve: func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/buckets":
				writeS3TableJSON(w, http.StatusOK, fmt.Sprintf(`{"tableBuckets":[%s]}`, s3TableTestSummary))
			default:
				writeS3TableJSON(w, http.StatusOK, s3TableTestSummary)
			}
		}}
		d := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		d.client = httptestClient(t, handler)
		sch := dataSourceSchemaOf(t, d)

		resp := readS3TableBucket(t, d, sch, "my-table")
		requireNoDiagnostics(t, resp.Diagnostics)
		assertStateString(t, resp.State, path.Root("name"), "my-table")
	})
}
