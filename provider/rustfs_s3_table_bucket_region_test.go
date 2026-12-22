// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestS3TablesSigningRegion(t *testing.T) {
	cases := []struct {
		name    string
		env     string
		want    string
		wantErr string
	}{
		{name: "empty defaults to us-east-1", env: "", want: "us-east-1"},
		{name: "eu-west-1 selected", env: "eu-west-1", want: "eu-west-1"},
		{name: "comma separated list takes first trimmed entry", env: " eu-west-1 , us-east-1 ", want: "eu-west-1"},
		{name: "blank first entry falls back to default", env: " , eu-west-1", want: "us-east-1"},
		{name: "space in region rejected", env: "eu west 1", wantErr: "invalid RUSTFS_REGION"},
		{name: "slash in region rejected", env: "eu/region", wantErr: "invalid RUSTFS_REGION"},
		{name: "leading hyphen rejected", env: "-eu-west-1", wantErr: "invalid RUSTFS_REGION"},
		{name: "quote in region rejected", env: `eu"west`, wantErr: "invalid RUSTFS_REGION"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RUSTFS_REGION", tc.env)
			got, err := s3TablesSigningRegion()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("s3TablesSigningRegion() = %q, %v; want error containing %q", got, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("s3TablesSigningRegion() unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("s3TablesSigningRegion() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestS3TableBucketProviderSigningRegion(t *testing.T) {
	t.Run("default client uses us-east-1 and rejects a foreign ARN region", func(t *testing.T) {
		t.Setenv("RUSTFS_REGION", "")
		client, _ := routedClient(t)
		tables, err := newS3TablesClient(client)
		if err != nil {
			t.Fatalf("newS3TablesClient: %v", err)
		}
		if tables.SigningRegion() != "us-east-1" {
			t.Fatalf("SigningRegion() = %q, want us-east-1", tables.SigningRegion())
		}

		var auth string
		client = httptestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				writeS3TableJSON(w, http.StatusOK, s3TableHealthBody)
				return
			}
			auth = r.Header.Get("Authorization")
			writeS3TableJSON(w, http.StatusOK, s3TableTestSummary)
		}))
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		resp := h.read(s3TableLifecycleModel())
		requireNoDiagnostics(t, resp.Diagnostics)
		if !strings.Contains(auth, "/us-east-1/s3tables/aws4_request") {
			t.Errorf("Authorization %q lacks us-east-1/s3tables scope", auth)
		}

		mismatchClient, rec := routedClient(t)
		mismatchHarness := newCRUDHarness(t, NewS3TableBucketResource(), mismatchClient)
		state := s3TableLifecycleModel()
		state.ARN = types.StringValue("arn:aws:s3tables:eu-west-1:123456789012:bucket/my-table")
		mismatchResp := mismatchHarness.read(state)
		assertErrorDiagnostic(t, mismatchResp.Diagnostics, "Error reading S3 table bucket", "eu-west-1")
		assertDiagnosticDetail(t, mismatchResp.Diagnostics, "us-east-1")
		if got := rec.snapshot(); len(got) != 0 {
			t.Errorf("mismatched ARN sent requests: %v", got)
		}
	})

	t.Run("RUSTFS_REGION selects eu-west-1 for resource and data source", func(t *testing.T) {
		t.Setenv("RUSTFS_REGION", "eu-west-1,us-east-1")
		euARN := "arn:aws:s3tables:eu-west-1:123456789012:bucket/my-table"
		euSummary := `{"arn":"` + euARN + `","name":"my-table","ownerAccountId":"123456789012","createdAt":"2026-11-02T10:15:30Z"}`

		var auths []string
		client := httptestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
				writeS3TableJSON(w, http.StatusOK, s3TableHealthBody)
				return
			}
			auths = append(auths, r.Header.Get("Authorization"))
			if r.URL.Path == "/buckets" {
				writeS3TableJSON(w, http.StatusOK, `{"tableBuckets":[`+euSummary+`]}`)
				return
			}
			writeS3TableJSON(w, http.StatusOK, euSummary)
		}))

		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		state := s3TableLifecycleModel()
		state.ARN = types.StringValue(euARN)
		resp := h.read(state)
		requireNoDiagnostics(t, resp.Diagnostics)

		source := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		source.client = client
		sourceSch := dataSourceSchemaOf(t, source)
		sourceResp := readS3TableBucket(t, source, sourceSch, "my-table")
		requireNoDiagnostics(t, sourceResp.Diagnostics)
		assertStateString(t, sourceResp.State, path.Root("arn"), euARN)

		if len(auths) < 3 {
			t.Fatalf("observed %d authenticated bucket requests, want resource read, data source list and detail: %v", len(auths), auths)
		}
		for i, auth := range auths {
			if !strings.Contains(auth, "/eu-west-1/s3tables/aws4_request") {
				t.Errorf("request %d Authorization %q lacks eu-west-1/s3tables scope", i, auth)
			}
		}

		mismatchClient, rec := routedClient(t)
		mismatchHarness := newCRUDHarness(t, NewS3TableBucketResource(), mismatchClient)
		mismatchResp := mismatchHarness.read(s3TableLifecycleModel())
		assertErrorDiagnostic(t, mismatchResp.Diagnostics, "Error reading S3 table bucket", "eu-west-1")
		assertDiagnosticDetail(t, mismatchResp.Diagnostics, "us-east-1")
		if got := rec.snapshot(); len(got) != 0 {
			t.Errorf("mismatched ARN under eu-west-1 sent requests: %v", got)
		}
	})

	t.Run("invalid RUSTFS_REGION surfaces a diagnostic without a request", func(t *testing.T) {
		t.Setenv("RUSTFS_REGION", "eu/region")
		client, rec := routedClient(t)
		h := newCRUDHarness(t, NewS3TableBucketResource(), client)
		resp := h.read(s3TableLifecycleModel())
		assertErrorDiagnostic(t, resp.Diagnostics, "Error reading S3 table bucket", "Could not select the s3tables signing region")
		assertDiagnosticDetail(t, resp.Diagnostics, "invalid RUSTFS_REGION")

		source := NewS3TableBucketDataSource().(*S3TableBucketDataSource)
		source.client = client
		sourceSch := dataSourceSchemaOf(t, source)
		sourceResp := readS3TableBucket(t, source, sourceSch, "my-table")
		assertErrorDiagnostic(t, sourceResp.Diagnostics, "Error looking up S3 table bucket", "Could not select the s3tables signing region")

		if got := rec.snapshot(); len(got) != 0 {
			t.Errorf("invalid RUSTFS_REGION sent requests: %v", got)
		}
	})
}
