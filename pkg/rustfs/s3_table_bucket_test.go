// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

const (
	testTableBucketARN     = "arn:aws:s3tables:us-east-1:123456789012:bucket/my-table"
	testTableBucketARNPath = "/buckets/arn%3Aaws%3As3tables%3Aus-east-1%3A123456789012%3Abucket%2Fmy-table"
	testTableBucketSummary = `{"arn":"arn:aws:s3tables:us-east-1:123456789012:bucket/my-table",` +
		`"name":"my-table","ownerAccountId":"123456789012","createdAt":"2026-11-02T10:15:30Z"}`
)

type s3TablesRequest struct {
	method    string
	escaped   string
	path      string
	rawQuery  string
	body      string
	auth      string
	userAgent string
}

type s3TablesFixture struct {
	mu       sync.Mutex
	requests []s3TablesRequest
	route    func(w http.ResponseWriter, r *http.Request)
}

func newS3TablesFixture(t *testing.T, route func(w http.ResponseWriter, r *http.Request)) (*rustfs.RustfsAdmin, *s3TablesFixture) {
	t.Helper()
	fixture := &s3TablesFixture{route: route}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fixture.mu.Lock()
		fixture.requests = append(fixture.requests, s3TablesRequest{
			method:    r.Method,
			escaped:   r.URL.EscapedPath(),
			path:      r.URL.Path,
			rawQuery:  r.URL.RawQuery,
			body:      string(body),
			auth:      r.Header.Get("Authorization"),
			userAgent: r.Header.Get("User-Agent"),
		})
		fixture.mu.Unlock()

		if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"1.1.0"}`)
			return
		}
		fixture.route(w, r)
	}))
	t.Cleanup(srv.Close)

	admin := rustfs.New(&rustfs.RustfsAdminConfig{
		AccessKey:        "unit-test-access-key",
		AccessSecret:     "unit-test-secret-key",
		Endpoint:         endpointOf(srv),
		RetryMaxAttempts: 1,
	})
	return &admin, fixture
}

func (f *s3TablesFixture) snapshot() []s3TablesRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]s3TablesRequest(nil), f.requests...)
}

func (f *s3TablesFixture) bucketRequests() []s3TablesRequest {
	var out []s3TablesRequest
	for _, request := range f.snapshot() {
		if strings.HasPrefix(request.path, "/rustfs/admin/v3/healthinfo") {
			continue
		}
		out = append(out, request)
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestFeatureS3TablesControlPlaneRegistration(t *testing.T) {
	if got, want := rustfs.FeatureS3TablesControlPlane.Route(), "PUT/GET/DELETE /buckets"; got != want {
		t.Errorf("FeatureS3TablesControlPlane.Route() = %q, want %q", got, want)
	}
}

func TestValidateTableBucketName(t *testing.T) {
	valid := []string{"abc", "my-table", "a-b-c", "0-table-1", strings.Repeat("a", 63)}
	for _, name := range valid {
		if err := rustfs.ValidateTableBucketName(name); err != nil {
			t.Errorf("ValidateTableBucketName(%q) = %v, want nil", name, err)
		}
	}

	cases := []struct {
		name string
		want string
	}{
		{name: "", want: "required"},
		{name: "ab", want: "3 to 63"},
		{name: strings.Repeat("a", 64), want: "3 to 63"},
		{name: "My-Table", want: "lowercase letters, digits and hyphens"},
		{name: "my_table", want: "lowercase letters, digits and hyphens"},
		{name: "my-table-", want: "start and end with a letter or digit"},
		{name: "-my-table", want: "start and end with a letter or digit"},
		{name: "rustfs", want: "reserved"},
		{name: "rustfs-v-123", want: "reserved"},
	}
	for _, tc := range cases {
		err := rustfs.ValidateTableBucketName(tc.name)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ValidateTableBucketName(%q) = %v, want error containing %q", tc.name, err, tc.want)
		}
	}
}

func TestParseTableBucketARN(t *testing.T) {
	parsed, err := rustfs.ParseTableBucketARN(testTableBucketARN)
	if err != nil {
		t.Fatalf("ParseTableBucketARN: %v", err)
	}
	if parsed.Partition != "aws" || parsed.Region != "us-east-1" || parsed.AccountID != "123456789012" || parsed.Name != "my-table" {
		t.Errorf("parsed = %+v", parsed)
	}

	for _, partition := range []string{"aws", "aws-cn", "aws-us-gov"} {
		raw := "arn:" + partition + ":s3tables:us-east-1:123456789012:bucket/my-table"
		parsed, err := rustfs.ParseTableBucketARN(raw)
		if err != nil {
			t.Errorf("ParseTableBucketARN(%q): %v", raw, err)
			continue
		}
		if parsed.Partition != partition {
			t.Errorf("partition = %q, want %q", parsed.Partition, partition)
		}
	}

	// The server owns the ARN shape; an empty account segment is accepted so a
	// create response in that form is not rejected after the bucket exists.
	emptyAccount, err := rustfs.ParseTableBucketARN("arn:aws:s3tables:us-east-1::bucket/my-table")
	if err != nil {
		t.Errorf("empty account segment should parse: %v", err)
	} else if emptyAccount.AccountID != "" {
		t.Errorf("empty account AccountID = %q, want empty", emptyAccount.AccountID)
	}

	invalid := []struct {
		raw  string
		want string
	}{
		{raw: "my-table", want: "invalid table bucket ARN"},
		{raw: "arn:aws:s3tables:us-east-1:123:bucket", want: "bucket/<name>"},
		{raw: "arn:aws:s3tables:us-east-1:123:table/my-table", want: "bucket/<name>"},
		{raw: "arn:aws:s3tables:us-east-1:123:bucket/a/b", want: "bucket/<name>"},
		{raw: "arn::s3tables:us-east-1:123:bucket/my-table", want: "missing partition"},
		{raw: "arn:gcp:s3tables:us-east-1:123:bucket/my-table", want: "invalid partition"},
		{raw: "arn:awss:s3tables:us-east-1:123:bucket/my-table", want: "invalid partition"},
		{raw: "arn:aws-:s3tables:us-east-1:123:bucket/my-table", want: "invalid partition"},
		{raw: "arn:aws:s3:us-east-1:123:bucket/my-table", want: `service must be "s3tables"`},
		{raw: "arn:aws:s3tables::123:bucket/my-table", want: "missing region"},
		{raw: "arn:aws:s3tables:us-east-1:abc:bucket/my-table", want: "only digits"},
		{raw: "arn:aws:s3tables:us-east-1:12x:bucket/my-table", want: "only digits"},
		{raw: "arn:aws:s3tables:us-east-1:123:bucket/AB", want: "invalid table bucket ARN"},
	}
	for _, tc := range invalid {
		if _, err := rustfs.ParseTableBucketARN(tc.raw); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ParseTableBucketARN(%q) = %v, want error containing %q", tc.raw, err, tc.want)
		}
	}

	if _, err := rustfs.ParseTableBucketARNForRegion(testTableBucketARN, "eu-west-1"); err == nil || !strings.Contains(err.Error(), "signing region to match") {
		t.Errorf("region mismatch error = %v, want signing-region mismatch", err)
	}
	if _, err := rustfs.ParseTableBucketARNForRegion(testTableBucketARN, "us-east-1"); err != nil {
		t.Errorf("matching region should parse: %v", err)
	}
}

func TestS3TablesClientSigningScopeAndRegion(t *testing.T) {
	admin, fixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, `{"tableBuckets":[]}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})

	ctx := context.Background()
	defaultClient := admin.S3Tables()
	if defaultClient.Service() != "s3tables" {
		t.Errorf("Service() = %q, want s3tables", defaultClient.Service())
	}
	if defaultClient.SigningRegion() != "us-east-1" {
		t.Errorf("SigningRegion() = %q, want us-east-1", defaultClient.SigningRegion())
	}
	if _, err := defaultClient.ListTableBuckets(ctx, rustfs.TableBucketListOptions{}); err != nil {
		t.Fatalf("default ListTableBuckets: %v", err)
	}

	euClient := admin.S3Tables(rustfs.WithSigningRegion("eu-west-1"))
	if euClient.SigningRegion() != "eu-west-1" {
		t.Fatalf("custom SigningRegion() = %q, want eu-west-1", euClient.SigningRegion())
	}
	euARN := "arn:aws:s3tables:eu-west-1:123456789012:bucket/my-table"
	if _, err := euClient.GetTableBucket(ctx, euARN); err != nil {
		t.Fatalf("eu GetTableBucket: %v", err)
	}

	requests := fixture.bucketRequests()
	if len(requests) != 2 {
		t.Fatalf("observed %d bucket requests, want 2: %+v", len(requests), requests)
	}
	if !strings.Contains(requests[0].auth, "/us-east-1/s3tables/aws4_request") {
		t.Errorf("default request Authorization %q lacks us-east-1/s3tables scope", requests[0].auth)
	}
	if !strings.Contains(requests[1].auth, "/eu-west-1/s3tables/aws4_request") {
		t.Errorf("eu request Authorization %q lacks eu-west-1/s3tables scope", requests[1].auth)
	}
	if requests[1].escaped != "/buckets/arn%3Aaws%3As3tables%3Aeu-west-1%3A123456789012%3Abucket%2Fmy-table" {
		t.Errorf("escaped path = %q", requests[1].escaped)
	}

	// A mismatched ARN region is rejected before any request is sent.
	mismatchAdmin, mismatchFixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request for a mismatched ARN region: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	if _, err := mismatchAdmin.S3Tables().GetTableBucket(ctx, euARN); err == nil ||
		!strings.Contains(err.Error(), "eu-west-1") || !strings.Contains(err.Error(), "us-east-1") {
		t.Errorf("region mismatch error = %v, want clear region diagnostic naming both regions", err)
	}
	if got := mismatchFixture.bucketRequests(); len(got) != 0 {
		t.Errorf("mismatched ARN sent %d requests, want 0", len(got))
	}
}

func TestS3TablesClientCreateTableBucket(t *testing.T) {
	admin, fixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/buckets" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, `{"arn":"`+testTableBucketARN+`"}`)
	})

	arn, err := admin.S3Tables().CreateTableBucket(context.Background(), "my-table")
	if err != nil {
		t.Fatalf("CreateTableBucket: %v", err)
	}
	if arn != testTableBucketARN {
		t.Errorf("arn = %q, want %q", arn, testTableBucketARN)
	}
	requests := fixture.bucketRequests()
	if len(requests) != 1 {
		t.Fatalf("observed %d bucket requests, want 1: %+v", len(requests), requests)
	}
	if requests[0].method != http.MethodPut || requests[0].path != "/buckets" {
		t.Errorf("request = %s %s, want PUT /buckets", requests[0].method, requests[0].path)
	}
	if requests[0].body != `{"name":"my-table"}` {
		t.Errorf("body = %q, want only the name field", requests[0].body)
	}
	if !strings.Contains(requests[0].auth, "/us-east-1/s3tables/aws4_request") {
		t.Errorf("Authorization %q lacks s3tables scope", requests[0].auth)
	}
	if !strings.HasPrefix(requests[0].userAgent, "terraform-provider-rustfs/") {
		t.Errorf("User-Agent = %q, want provider identity", requests[0].userAgent)
	}

	// An empty account segment in the returned ARN must be accepted and usable
	// for the follow-up GET; rejecting it here would orphan the created bucket.
	emptyARN := "arn:aws:s3tables:us-east-1::bucket/my-table"
	adminEmpty, emptyFixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			writeJSON(w, http.StatusOK, `{"arn":"`+emptyARN+`"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"arn":"`+emptyARN+`","name":"my-table","ownerAccountId":"123456789012","createdAt":"2026-11-02T10:15:30Z"}`)
	})
	gotARN, err := adminEmpty.S3Tables().CreateTableBucket(context.Background(), "my-table")
	if err != nil {
		t.Fatalf("CreateTableBucket with empty-account ARN: %v", err)
	}
	if gotARN != emptyARN {
		t.Errorf("arn = %q, want %q", gotARN, emptyARN)
	}
	if _, err := adminEmpty.S3Tables().GetTableBucket(context.Background(), gotARN); err != nil {
		t.Fatalf("GetTableBucket with empty-account ARN: %v", err)
	}
	if got := emptyFixture.bucketRequests(); len(got) != 2 {
		t.Errorf("empty-account ARN requests = %d, want PUT then GET", len(got))
	}
}

func TestS3TablesClientCreateTableBucketValidation(t *testing.T) {
	admin, fixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request for invalid name: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})

	for _, name := range []string{"rustfs", "rustfs-v-1", "Bad_Name"} {
		if _, err := admin.S3Tables().CreateTableBucket(context.Background(), name); err == nil {
			t.Errorf("CreateTableBucket(%q) succeeded, want validation error", name)
		}
	}
	if got := fixture.snapshot(); len(got) != 0 {
		t.Errorf("invalid names sent %d requests, want 0: %+v", len(got), got)
	}
}

func TestS3TablesClientCreateTableBucketErrors(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantCode   string
		wantDetail string
	}{
		{name: "conflict", status: http.StatusConflict, body: `{"__type":"com.amazonaws.s3tables#ConflictException","message":"table bucket already exists"}`, wantCode: "ConflictException", wantDetail: "table bucket already exists"},
		{name: "bad request", status: http.StatusBadRequest, body: `{"__type":"BadRequestException","message":"invalid table bucket name"}`, wantCode: "BadRequestException", wantDetail: "invalid table bucket name"},
		{name: "access denied", status: http.StatusForbidden, body: `{"__type":"AccessDeniedException","message":"not authorized"}`, wantCode: "AccessDeniedException", wantDetail: "not authorized"},
		{name: "empty arn", status: http.StatusOK, body: `{"arn":""}`, wantDetail: "returned no ARN"},
		{name: "invalid arn", status: http.StatusOK, body: `{"arn":"not-an-arn"}`, wantDetail: "invalid table bucket ARN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			admin, _ := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, tc.status, tc.body)
			})
			_, err := admin.S3Tables().CreateTableBucket(context.Background(), "my-table")
			if err == nil || !strings.Contains(err.Error(), tc.wantDetail) {
				t.Fatalf("CreateTableBucket error = %v, want containing %q", err, tc.wantDetail)
			}
			if tc.wantCode == "" {
				return
			}
			var apiErr *rustfs.APIError
			if !errors.As(err, &apiErr) || apiErr.Code != tc.wantCode {
				t.Errorf("error = %v, want structured %s APIError", err, tc.wantCode)
			}
		})
	}
}

func TestS3TablesClientVersionGate(t *testing.T) {
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
			writeJSON(w, http.StatusOK, `{"version":"1.0.5"}`)
			return
		}
		t.Errorf("unexpected request after version gate: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	admin := rustfs.New(&rustfs.RustfsAdminConfig{
		AccessKey:        "unit-test-access-key",
		AccessSecret:     "unit-test-secret-key",
		Endpoint:         endpointOf(srv),
		RetryMaxAttempts: 1,
	})

	_, err := admin.S3Tables().CreateTableBucket(context.Background(), "my-table")
	if err == nil || !rustfs.IsUnsupportedFeature(err) {
		t.Fatalf("CreateTableBucket on 1.0.5 = %v, want UnsupportedFeatureError", err)
	}
	var unsupported *rustfs.UnsupportedFeatureError
	if !errors.As(err, &unsupported) {
		t.Fatalf("error %v is not *UnsupportedFeatureError", err)
	}
	if unsupported.Feature != rustfs.FeatureS3TablesControlPlane {
		t.Errorf("feature = %q, want %q", unsupported.Feature, rustfs.FeatureS3TablesControlPlane)
	}
	if unsupported.MinVersion == nil || unsupported.MinVersion.String() != "1.1.0" {
		t.Errorf("MinVersion = %v, want 1.1.0", unsupported.MinVersion)
	}
	for _, want := range []string{"RustFS 1.0.5", "PUT/GET/DELETE /buckets", "RustFS 1.1.0"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("version error %q lacks %q", err.Error(), want)
		}
	}
	if len(requests) != 1 || requests[0] != "GET /rustfs/admin/v3/healthinfo" {
		t.Errorf("requests = %v, want only the healthinfo check", requests)
	}

	// Read, list and delete also check the version before sending anything.
	if _, err := admin.S3Tables().GetTableBucket(context.Background(), testTableBucketARN); !rustfs.IsUnsupportedFeature(err) {
		t.Errorf("GetTableBucket on 1.0.5 = %v, want UnsupportedFeatureError", err)
	}
	if _, err := admin.S3Tables().ListTableBuckets(context.Background(), rustfs.TableBucketListOptions{}); !rustfs.IsUnsupportedFeature(err) {
		t.Errorf("ListTableBuckets on 1.0.5 = %v, want UnsupportedFeatureError", err)
	}
	if err := admin.S3Tables().DeleteTableBucket(context.Background(), testTableBucketARN); !rustfs.IsUnsupportedFeature(err) {
		t.Errorf("DeleteTableBucket on 1.0.5 = %v, want UnsupportedFeatureError", err)
	}
	if len(requests) != 1 {
		t.Errorf("version-gated operations sent extra requests: %v", requests)
	}
}

func TestS3TablesClientGetTableBucket(t *testing.T) {
	admin, fixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		writeJSON(w, http.StatusOK, testTableBucketSummary)
	})

	summary, err := admin.S3Tables().GetTableBucket(context.Background(), testTableBucketARN)
	if err != nil {
		t.Fatalf("GetTableBucket: %v", err)
	}
	if summary.ARN != testTableBucketARN || summary.Name != "my-table" ||
		summary.OwnerAccountID != "123456789012" || summary.CreatedAt != "2026-11-02T10:15:30Z" {
		t.Errorf("summary = %+v", summary)
	}
	requests := fixture.bucketRequests()
	if len(requests) != 1 {
		t.Fatalf("observed %d bucket requests, want 1", len(requests))
	}
	if requests[0].escaped != testTableBucketARNPath {
		t.Errorf("EscapedPath = %q, want %q", requests[0].escaped, testTableBucketARNPath)
	}
	if requests[0].path != "/buckets/arn:aws:s3tables:us-east-1:123456789012:bucket/my-table" {
		t.Errorf("decoded path = %q", requests[0].path)
	}

	// A response that omits the ARN still yields the addressed ARN.
	adminNoARN, _ := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"name":"my-table","ownerAccountId":"123"}`)
	})
	fallback, err := adminNoARN.S3Tables().GetTableBucket(context.Background(), testTableBucketARN)
	if err != nil {
		t.Fatalf("GetTableBucket without returned ARN: %v", err)
	}
	if fallback.ARN != testTableBucketARN {
		t.Errorf("fallback ARN = %q, want %q", fallback.ARN, testTableBucketARN)
	}
}

func TestS3TablesClientGetTableBucketErrors(t *testing.T) {
	t.Run("bad ARN makes no request", func(t *testing.T) {
		admin, fixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request for bad ARN: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		})
		if _, err := admin.S3Tables().GetTableBucket(context.Background(), "my-table"); err == nil || !strings.Contains(err.Error(), "invalid table bucket ARN") {
			t.Errorf("error = %v, want invalid ARN", err)
		}
		if got := fixture.snapshot(); len(got) != 0 {
			t.Errorf("bad ARN sent %d requests, want 0", len(got))
		}
	})

	t.Run("NotFoundException is preserved", func(t *testing.T) {
		admin, _ := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusNotFound, `{"__type":"com.amazonaws.s3tables#NotFoundException","message":"table bucket not found"}`)
		})
		_, err := admin.S3Tables().GetTableBucket(context.Background(), testTableBucketARN)
		if !rustfs.IsS3TableBucketNotFound(err) {
			t.Fatalf("error = %v, want NotFoundException recognised", err)
		}
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "NotFoundException" || apiErr.Message != "table bucket not found" {
			t.Errorf("APIError = %+v, want code NotFoundException message table bucket not found", apiErr)
		}
	})

	t.Run("other API error is preserved", func(t *testing.T) {
		admin, _ := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusConflict, `{"code":"ConflictException","message":"bucket is in use"}`)
		})
		_, err := admin.S3Tables().GetTableBucket(context.Background(), testTableBucketARN)
		if rustfs.IsS3TableBucketNotFound(err) {
			t.Fatalf("conflict must not be reported as NotFoundException")
		}
		if !rustfs.IsAPIErrorCode(err, "ConflictException") || !strings.Contains(err.Error(), "bucket is in use") {
			t.Errorf("error = %v, want ConflictException preserved", err)
		}
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "ConflictException" || apiErr.StatusCode != http.StatusConflict {
			t.Errorf("APIError = %+v, want 409 ConflictException", apiErr)
		}
	})

	t.Run("bare 404 becomes unsupported feature", func(t *testing.T) {
		admin, _ := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		})
		_, err := admin.S3Tables().GetTableBucket(context.Background(), testTableBucketARN)
		if !rustfs.IsUnsupportedFeature(err) {
			t.Fatalf("error = %v, want UnsupportedFeatureError for an unimplemented route", err)
		}
		if rustfs.IsS3TableBucketNotFound(err) {
			t.Errorf("an unimplemented route must not be treated as NotFoundException")
		}
	})

	t.Run("NotImplemented becomes unsupported feature", func(t *testing.T) {
		admin, _ := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = io.WriteString(w, `<Error><Code>NotImplemented</Code><Message>not implemented</Message></Error>`)
		})
		_, err := admin.S3Tables().GetTableBucket(context.Background(), testTableBucketARN)
		if !rustfs.IsUnsupportedFeature(err) {
			t.Fatalf("error = %v, want UnsupportedFeatureError", err)
		}
	})
}

func TestS3TablesClientListTableBuckets(t *testing.T) {
	admin, fixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/buckets" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		writeJSON(w, http.StatusOK, `{"tableBuckets":[`+testTableBucketSummary+`],"continuationToken":"next-page"}`)
	})

	list, err := admin.S3Tables().ListTableBuckets(context.Background(), rustfs.TableBucketListOptions{
		Prefix:            "pre fix",
		ContinuationToken: "prev",
		MaxBuckets:        5,
		Type:              rustfs.TableBucketTypeCustomer,
	})
	if err != nil {
		t.Fatalf("ListTableBuckets: %v", err)
	}
	if len(list.TableBuckets) != 1 || list.TableBuckets[0].Name != "my-table" || list.ContinuationToken != "next-page" {
		t.Errorf("list = %+v", list)
	}
	requests := fixture.bucketRequests()
	if len(requests) != 1 {
		t.Fatalf("observed %d bucket requests, want 1", len(requests))
	}
	wantQuery := "continuationToken=prev&maxBuckets=5&prefix=pre%20fix&type=customer"
	if requests[0].rawQuery != wantQuery {
		t.Errorf("query = %q, want %q", requests[0].rawQuery, wantQuery)
	}

	// Zero options send no query parameters.
	adminEmpty, emptyFixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"tableBuckets":[]}`)
	})
	if _, err := adminEmpty.S3Tables().ListTableBuckets(context.Background(), rustfs.TableBucketListOptions{}); err != nil {
		t.Fatalf("empty ListTableBuckets: %v", err)
	}
	emptyRequests := emptyFixture.bucketRequests()
	if len(emptyRequests) != 1 || emptyRequests[0].rawQuery != "" {
		t.Errorf("empty options query = %q, want empty", emptyRequests[0].rawQuery)
	}

	// An error is surfaced with its structured code.
	adminErr, _ := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusForbidden, `{"__type":"AccessDeniedException","message":"denied"}`)
	})
	if _, err := adminErr.S3Tables().ListTableBuckets(context.Background(), rustfs.TableBucketListOptions{}); !rustfs.IsAPIErrorCode(err, "AccessDeniedException") {
		t.Errorf("list error = %v, want AccessDeniedException preserved", err)
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "AccessDeniedException" || apiErr.StatusCode != http.StatusForbidden {
			t.Errorf("APIError = %+v, want 403 AccessDeniedException", apiErr)
		}
	}
}

func TestS3TablesClientDeleteTableBucket(t *testing.T) {
	t.Run("success accepts 204", func(t *testing.T) {
		admin, fixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete {
				t.Errorf("method = %s, want DELETE", r.Method)
			}
			w.WriteHeader(http.StatusNoContent)
		})
		if err := admin.S3Tables().DeleteTableBucket(context.Background(), testTableBucketARN); err != nil {
			t.Fatalf("DeleteTableBucket: %v", err)
		}
		requests := fixture.bucketRequests()
		if len(requests) != 1 {
			t.Fatalf("observed %d bucket requests, want 1", len(requests))
		}
		if requests[0].escaped != testTableBucketARNPath {
			t.Errorf("EscapedPath = %q, want %q", requests[0].escaped, testTableBucketARNPath)
		}
		if requests[0].method != http.MethodDelete {
			t.Errorf("method = %s, want DELETE", requests[0].method)
		}
	})

	t.Run("bad ARN makes no request", func(t *testing.T) {
		admin, fixture := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request for bad ARN: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		})
		if err := admin.S3Tables().DeleteTableBucket(context.Background(), "bad"); err == nil {
			t.Fatal("expected invalid ARN error")
		}
		if got := fixture.snapshot(); len(got) != 0 {
			t.Errorf("bad ARN sent %d requests, want 0", len(got))
		}
	})

	t.Run("NotFoundException is preserved", func(t *testing.T) {
		admin, _ := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusNotFound, `{"__type":"NotFoundException","message":"table bucket not found"}`)
		})
		err := admin.S3Tables().DeleteTableBucket(context.Background(), testTableBucketARN)
		if !rustfs.IsS3TableBucketNotFound(err) {
			t.Fatalf("error = %v, want NotFoundException preserved", err)
		}
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "NotFoundException" || apiErr.StatusCode != http.StatusNotFound {
			t.Errorf("APIError = %+v, want 404 NotFoundException", apiErr)
		}
	})

	t.Run("conflict is preserved", func(t *testing.T) {
		admin, _ := newS3TablesFixture(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusConflict, `{"__type":"ConflictException","message":"table bucket not empty"}`)
		})
		err := admin.S3Tables().DeleteTableBucket(context.Background(), testTableBucketARN)
		if !rustfs.IsAPIErrorCode(err, "ConflictException") || !strings.Contains(err.Error(), "table bucket not empty") {
			t.Errorf("error = %v, want ConflictException preserved", err)
		}
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "ConflictException" || apiErr.StatusCode != http.StatusConflict {
			t.Errorf("APIError = %+v, want 409 ConflictException", apiErr)
		}
	})
}
