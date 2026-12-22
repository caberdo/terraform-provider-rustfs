// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

const (
	testVectorBucketARN = "arn:aws:s3vectors:us-east-1::bucket/vectors-a"
	testTagsWirePath    = "/tags/arn%3Aaws%3As3vectors%3Aus-east-1%3A%3Abucket%2Fvectors-a"
)

func TestFormatVectorCreationTime(t *testing.T) {
	cases := []struct {
		name    string
		seconds float64
		want    string
	}{
		{name: "epoch seconds convert to UTC RFC3339", seconds: 1700000000, want: "2023-11-14T22:13:20Z"},
		{name: "fractional seconds truncate to whole seconds", seconds: 1700000000.75, want: "2023-11-14T22:13:20Z"},
		{name: "zero is empty", seconds: 0, want: ""},
		{name: "negative is empty", seconds: -1, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rustfs.FormatVectorCreationTime(tc.seconds); got != tc.want {
				t.Errorf("FormatVectorCreationTime(%v) = %q, want %q", tc.seconds, got, tc.want)
			}
			if got := (rustfs.VectorBucket{CreationTime: tc.seconds}).CreatedAt(); got != tc.want {
				t.Errorf("VectorBucket.CreatedAt() = %q, want %q", got, tc.want)
			}
			if got := (rustfs.VectorBucketSummary{CreationTime: tc.seconds}).CreatedAt(); got != tc.want {
				t.Errorf("VectorBucketSummary.CreatedAt() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVectorBucketARN(t *testing.T) {
	if got, want := rustfs.VectorBucketARN("", "vectors-a"), testVectorBucketARN; got != want {
		t.Errorf("VectorBucketARN with empty region = %q, want %q", got, want)
	}
	if got, want := rustfs.VectorBucketARN("eu-west-1", "vectors-a"), "arn:aws:s3vectors:eu-west-1::bucket/vectors-a"; got != want {
		t.Errorf("VectorBucketARN with region = %q, want %q", got, want)
	}
}

func TestVectorBucketCreateGetDelete(t *testing.T) {
	var createBody, getBody, deleteBody string
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/CreateVectorBucket":
			createBody = lastRequestBody(r)
			writeVectorJSON(w, `{"vectorBucketArn":"`+testVectorBucketARN+`"}`)
		case "/GetVectorBucket":
			getBody = lastRequestBody(r)
			writeVectorJSON(w, `{"vectorBucket":{"vectorBucketName":"vectors-a","vectorBucketArn":"`+
				testVectorBucketARN+`","creationTime":1700000000.0,"defaultIndexMode":"ENHANCED"}}`)
		case "/DeleteVectorBucket":
			deleteBody = lastRequestBody(r)
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	service := env.service()
	ctx := context.Background()

	created, err := service.CreateVectorBucket(ctx, "vectors-a")
	if err != nil {
		t.Fatalf("CreateVectorBucket: %v", err)
	}
	if created.Name != "vectors-a" || created.ARN != testVectorBucketARN {
		t.Errorf("CreateVectorBucket = %+v", created)
	}
	if createBody != `{"vectorBucketName":"vectors-a"}` {
		t.Errorf("CreateVectorBucket body = %q", createBody)
	}

	got, err := service.GetVectorBucket(ctx, "vectors-a")
	if err != nil {
		t.Fatalf("GetVectorBucket: %v", err)
	}
	if got.Name != "vectors-a" || got.ARN != testVectorBucketARN || got.CreatedAt() != "2023-11-14T22:13:20Z" {
		t.Errorf("GetVectorBucket = %+v (created %q)", got, got.CreatedAt())
	}
	if getBody != `{"vectorBucketName":"vectors-a"}` {
		t.Errorf("GetVectorBucket body = %q", getBody)
	}

	// The API also accepts the bucket ARN; the selector must switch fields.
	if _, err := service.GetVectorBucket(ctx, testVectorBucketARN); err != nil {
		t.Fatalf("GetVectorBucket by ARN: %v", err)
	}
	requests := env.operationRequests()
	if len(requests) != 3 {
		t.Fatalf("expected 3 operation requests, got %d: %+v", len(requests), requests)
	}
	if requests[2].Body != `{"vectorBucketArn":"`+testVectorBucketARN+`"}` {
		t.Errorf("GetVectorBucket by ARN body = %q", requests[2].Body)
	}
	for _, request := range requests {
		if request.Method != http.MethodPost {
			t.Errorf("%s used method %s, want POST", request.Path, request.Method)
		}
		if !strings.Contains(request.Authorization, "/us-east-1/s3vectors/aws4_request") {
			t.Errorf("%s Authorization %q does not carry the s3vectors us-east-1 scope", request.Path, request.Authorization)
		}
		if request.ContentType != "application/json" || request.Accept != "application/json" {
			t.Errorf("%s content-type/accept = %q/%q", request.Path, request.ContentType, request.Accept)
		}
	}

	if err := service.DeleteVectorBucket(ctx, "vectors-a"); err != nil {
		t.Fatalf("DeleteVectorBucket: %v", err)
	}
	if deleteBody != `{"vectorBucketName":"vectors-a"}` {
		t.Errorf("DeleteVectorBucket body = %q", deleteBody)
	}
	if err := service.DeleteVectorBucket(ctx, testVectorBucketARN); err != nil {
		t.Fatalf("DeleteVectorBucket by ARN: %v", err)
	}
	last := env.operationRequests()[len(env.operationRequests())-1]
	if last.Body != `{"vectorBucketArn":"`+testVectorBucketARN+`"}` {
		t.Errorf("DeleteVectorBucket by ARN body = %q", last.Body)
	}
}

// lastRequestBody reads a request body the test handler has not consumed yet,
// including chunked bodies whose ContentLength is -1.
func lastRequestBody(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return ""
	}
	return string(body)
}

func TestLastRequestBody(t *testing.T) {
	if got := lastRequestBody(&http.Request{}); got != "" {
		t.Errorf("lastRequestBody with nil body = %q, want empty", got)
	}
	// A chunked request has ContentLength -1; an unset-length body must still
	// be read to EOF rather than trusting ContentLength.
	req := &http.Request{Body: io.NopCloser(strings.NewReader(`{"a":1}`)), ContentLength: -1}
	if got := lastRequestBody(req); got != `{"a":1}` {
		t.Errorf("lastRequestBody chunked body = %q, want JSON body", got)
	}
}

func TestVectorBucketServerErrors(t *testing.T) {
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/CreateVectorBucket":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(vectorJSONError("ValidationException", "Invalid resource name")))
		case "/GetVectorBucket":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(vectorJSONError("AccessDeniedException", "Access denied")))
		case "/ListVectorBuckets":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(vectorJSONError("InternalServerException", "Vector operation failed")))
		}
	})
	service := env.service()
	ctx := context.Background()

	if _, err := service.CreateVectorBucket(ctx, "Bad_Name"); err == nil ||
		!rustfs.IsServiceErrorCode(err, "ValidationException") || !strings.Contains(err.Error(), "Invalid resource name") {
		t.Errorf("CreateVectorBucket server error = %v", err)
	}
	if _, err := service.GetVectorBucket(ctx, "vectors-a"); err == nil ||
		!rustfs.IsServiceErrorCode(err, "AccessDeniedException") {
		t.Errorf("GetVectorBucket server error = %v", err)
	}
	if _, err := service.ListVectorBuckets(ctx, ""); err == nil ||
		!rustfs.IsServiceErrorCode(err, "InternalServerException") {
		t.Errorf("ListVectorBuckets server error = %v", err)
	}
}

func TestVectorBucketResponseContractErrors(t *testing.T) {
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeVectorJSON(w, `{}`)
	})
	service := env.service()
	ctx := context.Background()

	if _, err := service.CreateVectorBucket(ctx, "vectors-a"); err == nil ||
		!strings.Contains(err.Error(), "did not include vectorBucketArn") {
		t.Errorf("CreateVectorBucket with empty response = %v", err)
	}
	if _, err := service.GetVectorBucket(ctx, "vectors-a"); err == nil ||
		!strings.Contains(err.Error(), "did not include vectorBucket") {
		t.Errorf("GetVectorBucket with empty response = %v", err)
	}
}

func TestVectorBucketListPagination(t *testing.T) {
	var bodies []string
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := lastRequestBody(r)
		bodies = append(bodies, body)
		if strings.Contains(body, `"nextToken":"page-2"`) {
			writeVectorJSON(w, `{"vectorBuckets":[{"vectorBucketName":"beta","vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/beta","creationTime":1700000100}]}`)
			return
		}
		writeVectorJSON(w, `{"vectorBuckets":[{"vectorBucketName":"zeta","vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/zeta","creationTime":1700000000},{"vectorBucketName":"alpha","vectorBucketArn":"arn:aws:s3vectors:us-east-1::bucket/alpha","creationTime":1700000050.5}],"nextToken":"page-2"}`)
	})
	service := env.service()
	ctx := context.Background()

	first, err := service.ListVectorBuckets(ctx, "")
	if err != nil {
		t.Fatalf("ListVectorBuckets first page: %v", err)
	}
	if first.NextToken != "page-2" || len(first.Buckets) != 2 {
		t.Fatalf("first page = %+v", first)
	}
	if first.Buckets[0].Name != "zeta" || first.Buckets[0].CreatedAt() != "2023-11-14T22:13:20Z" {
		t.Errorf("first bucket = %+v", first.Buckets[0])
	}
	if first.Buckets[1].CreatedAt() != "2023-11-14T22:14:10Z" {
		t.Errorf("second bucket created_at = %q", first.Buckets[1].CreatedAt())
	}

	second, err := service.ListVectorBuckets(ctx, "page-2")
	if err != nil {
		t.Fatalf("ListVectorBuckets second page: %v", err)
	}
	if second.NextToken != "" || len(second.Buckets) != 1 || second.Buckets[0].Name != "beta" {
		t.Fatalf("second page = %+v", second)
	}
	if len(bodies) != 2 || bodies[0] != `{}` || bodies[1] != `{"nextToken":"page-2"}` {
		t.Errorf("ListVectorBuckets bodies = %q", bodies)
	}
}

func TestVectorBucketPolicyMethods(t *testing.T) {
	policy := "{\n  \"Version\": \"2012-10-17\",\n  \"Statement\": []\n}"
	var bodies []string
	var methods []string
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		bodies = append(bodies, lastRequestBody(r))
		methods = append(methods, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/PutVectorBucketPolicy", "/DeleteVectorBucketPolicy":
			w.WriteHeader(http.StatusOK)
		case "/GetVectorBucketPolicy":
			writeVectorJSON(w, `{"policy":"`+strings.ReplaceAll(strings.ReplaceAll(policy, "\n", `\n`), `"`, `\"`)+`"}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	service := env.service()
	ctx := context.Background()

	if err := service.PutVectorBucketPolicy(ctx, "vectors-a", policy); err != nil {
		t.Fatalf("PutVectorBucketPolicy: %v", err)
	}
	got, err := service.GetVectorBucketPolicy(ctx, "vectors-a")
	if err != nil {
		t.Fatalf("GetVectorBucketPolicy: %v", err)
	}
	if got != policy {
		t.Errorf("GetVectorBucketPolicy = %q, want exact document %q", got, policy)
	}
	if err := service.DeleteVectorBucketPolicy(ctx, "vectors-a"); err != nil {
		t.Fatalf("DeleteVectorBucketPolicy: %v", err)
	}
	if !slices.Equal(methods, []string{
		"POST /PutVectorBucketPolicy",
		"POST /GetVectorBucketPolicy",
		"POST /DeleteVectorBucketPolicy",
	}) {
		t.Errorf("policy requests = %v", methods)
	}
	put := decodeVectorBody(t, bodies[0])
	if put["vectorBucketName"] != "vectors-a" || put["policy"] != policy {
		t.Errorf("PutVectorBucketPolicy body = %v", put)
	}
	if decodeVectorBody(t, bodies[1])["vectorBucketName"] != "vectors-a" {
		t.Errorf("GetVectorBucketPolicy body = %s", bodies[1])
	}
	if decodeVectorBody(t, bodies[2])["vectorBucketName"] != "vectors-a" {
		t.Errorf("DeleteVectorBucketPolicy body = %s", bodies[2])
	}
}

func TestVectorBucketPolicyAbsent(t *testing.T) {
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(vectorJSONError("NotFoundException", "The vector bucket policy does not exist")))
	})
	service := env.service()
	ctx := context.Background()

	_, err := service.GetVectorBucketPolicy(ctx, "vectors-a")
	if err == nil {
		t.Fatal("expected an error for an absent policy")
	}
	if !rustfs.IsVectorNotFound(err) {
		t.Errorf("IsVectorNotFound(%v) = false, want true", err)
	}
	if !rustfs.IsServiceErrorCode(err, "NotFoundException", "ConflictException") {
		t.Errorf("IsServiceErrorCode did not match NotFoundException on %v", err)
	}
	if rustfs.IsServiceErrorCode(err, "ConflictException") {
		t.Errorf("IsServiceErrorCode matched an unrelated code on %v", err)
	}
	var apiErr *rustfs.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("expected *APIError 404, got %#v", err)
	}
	if !strings.Contains(err.Error(), "The vector bucket policy does not exist") {
		t.Errorf("error %q does not preserve the server message", err)
	}

	if err := service.DeleteVectorBucketPolicy(ctx, "vectors-a"); !rustfs.IsVectorNotFound(err) {
		t.Errorf("DeleteVectorBucketPolicy on a missing bucket = %v, want NotFoundException", err)
	}
}

func TestVectorBucketPolicyServerErrors(t *testing.T) {
	t.Run("validation field list is surfaced verbatim", func(t *testing.T) {
		env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(vectorJSONError("ValidationException", "Length must be between 1 and 20480",
				map[string]string{"path": "policy", "message": "Length must be between 1 and 20480"})))
		})
		err := env.service().PutVectorBucketPolicy(context.Background(), "vectors-a", "{}")
		if err == nil {
			t.Fatal("expected a validation error")
		}
		if !rustfs.IsServiceErrorCode(err, "ValidationException") {
			t.Errorf("expected ValidationException, got %v", err)
		}
		if !strings.Contains(err.Error(), `"path":"policy"`) {
			t.Errorf("error %q does not carry the fieldList", err)
		}
		if rustfs.IsVectorNotFound(err) {
			t.Error("a 400 ValidationException must not be classified as NotFound")
		}
	})

	t.Run("wildcard policy access denied", func(t *testing.T) {
		env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(vectorJSONError("AccessDeniedException", "Wildcard principals are not allowed")))
		})
		err := env.service().PutVectorBucketPolicy(context.Background(), "vectors-a", `{"Statement":[]}`)
		if err == nil || !rustfs.IsServiceErrorCode(err, "AccessDeniedException") {
			t.Fatalf("expected AccessDeniedException, got %v", err)
		}
		if !strings.Contains(err.Error(), "Wildcard principals") {
			t.Errorf("error %q lost the server message", err)
		}
		if rustfs.VectorServiceUnavailableHint(err) != "" {
			t.Error("AccessDeniedException must not produce a kill-switch hint")
		}
	})
}

func TestVectorBucketTagsMethods(t *testing.T) {
	arn := testVectorBucketARN
	var requests []vectorRecordedRequest
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		envRequest := vectorRecordedRequest{
			Method:        r.Method,
			EscapedPath:   r.URL.EscapedPath(),
			RequestURI:    r.RequestURI,
			RawQuery:      r.URL.RawQuery,
			Body:          lastRequestBody(r),
			Authorization: r.Header.Get("Authorization"),
			ContentType:   r.Header.Get("Content-Type"),
		}
		requests = append(requests, envRequest)
		if r.URL.Path != "/tags/arn:aws:s3vectors:us-east-1::bucket/vectors-a" {
			t.Errorf("server decoded tags path = %q", r.URL.Path)
		}
		if r.URL.EscapedPath() != testTagsWirePath {
			t.Errorf("wire path = %q, want %q", r.URL.EscapedPath(), testTagsWirePath)
		}
		switch r.Method {
		case http.MethodGet:
			writeVectorJSON(w, `{"tags":{"team":"vector","owner":"platform"}}`)
		case http.MethodPost, http.MethodDelete:
			w.WriteHeader(http.StatusOK)
		}
	})
	service := env.service()
	ctx := context.Background()

	tags, err := service.ListVectorTags(ctx, arn)
	if err != nil {
		t.Fatalf("ListVectorTags: %v", err)
	}
	if len(tags) != 2 || tags["team"] != "vector" || tags["owner"] != "platform" {
		t.Errorf("ListVectorTags = %#v", tags)
	}

	if err := service.TagVectorResource(ctx, arn, map[string]string{"team": "vectors"}); err != nil {
		t.Fatalf("TagVectorResource: %v", err)
	}
	if err := service.UntagVectorResource(ctx, arn, []string{"a b", "a/b"}); err != nil {
		t.Fatalf("UntagVectorResource: %v", err)
	}

	if len(requests) != 3 {
		t.Fatalf("expected 3 tag requests, got %d: %+v", len(requests), requests)
	}
	for _, request := range requests {
		if !strings.Contains(request.Authorization, "/us-east-1/s3vectors/aws4_request") {
			t.Errorf("%s %s Authorization %q lacks s3vectors scope", request.Method, request.EscapedPath, request.Authorization)
		}
	}
	t.Run("empty tagKeys is rejected without an operation request", func(t *testing.T) {
		before := len(env.operationRequests())
		err := service.UntagVectorResource(ctx, arn, nil)
		if err == nil || !strings.Contains(err.Error(), "at least one tag key") {
			t.Errorf("UntagVectorResource with no keys = %v, want a clear tagKeys error", err)
		}
		if got := len(env.operationRequests()); got != before {
			t.Errorf("UntagVectorResource with no keys sent %d operation request(s)", got-before)
		}
		if err := service.UntagVectorResource(ctx, arn, []string{}); err == nil ||
			!strings.Contains(err.Error(), "at least one tag key") {
			t.Errorf("UntagVectorResource with empty keys = %v, want a clear tagKeys error", err)
		}
		if got := len(env.operationRequests()); got != before {
			t.Errorf("UntagVectorResource with empty keys sent %d operation request(s)", got-before)
		}
	})
	if decodeVectorBody(t, requests[1].Body)["tags"].(map[string]any)["team"] != "vectors" {
		t.Errorf("TagVectorResource body = %s", requests[1].Body)
	}
	if requests[1].ContentType != "application/json" {
		t.Errorf("TagVectorResource content-type = %q", requests[1].ContentType)
	}
	wantQuery := "tagKeys=a%20b&tagKeys=a%2Fb"
	if requests[2].RawQuery != wantQuery {
		t.Errorf("UntagVectorResource query = %q, want %q", requests[2].RawQuery, wantQuery)
	}
	if requests[2].Body != "" || requests[2].ContentType != "" {
		t.Errorf("UntagVectorResource must send no body, got body %q content-type %q", requests[2].Body, requests[2].ContentType)
	}
	if requests[2].Method != http.MethodDelete {
		t.Errorf("UntagVectorResource method = %s", requests[2].Method)
	}
}

func TestVectorBucketTagsEmptyAndIndexARNPath(t *testing.T) {
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.EscapedPath(), "index") {
			want := "/tags/arn%3Aaws%3As3vectors%3Aus-east-1%3A%3Abucket%2Fvectors-a%2Findex%2Fidx-1"
			if r.URL.EscapedPath() != want {
				t.Errorf("index tags wire path = %q, want %q", r.URL.EscapedPath(), want)
			}
		}
		writeVectorJSON(w, `{}`)
	})
	service := env.service()
	ctx := context.Background()

	tags, err := service.ListVectorTags(ctx, "arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/idx-1")
	if err != nil {
		t.Fatalf("ListVectorTags index: %v", err)
	}
	if tags == nil || len(tags) != 0 {
		t.Errorf("missing tags member must decode to an empty map, got %#v", tags)
	}
}

func TestVectorBucketTagErrors(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		call     func(rustfs.ServiceClient) error
		wantCode string
	}{
		{
			name:   "list tags access denied",
			status: http.StatusForbidden,
			body:   vectorJSONError("AccessDeniedException", "Access denied"),
			call: func(s rustfs.ServiceClient) error {
				_, err := s.ListVectorTags(context.Background(), testVectorBucketARN)
				return err
			},
			wantCode: "AccessDeniedException",
		},
		{
			name:   "tag validation failure",
			status: http.StatusBadRequest,
			body:   vectorJSONError("ValidationException", "too many tags"),
			call: func(s rustfs.ServiceClient) error {
				return s.TagVectorResource(context.Background(), testVectorBucketARN, map[string]string{"k": "v"})
			},
			wantCode: "ValidationException",
		},
		{
			name:   "untag missing resource",
			status: http.StatusNotFound,
			body:   vectorJSONError("NotFoundException", "Vector bucket does not exist"),
			call: func(s rustfs.ServiceClient) error {
				return s.UntagVectorResource(context.Background(), testVectorBucketARN, []string{"k"})
			},
			wantCode: "NotFoundException",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			err := tc.call(env.service())
			if err == nil {
				t.Fatal("expected an error")
			}
			if !rustfs.IsServiceErrorCode(err, tc.wantCode) {
				t.Errorf("expected %s, got %v", tc.wantCode, err)
			}
		})
	}
}

func TestVectorBucketServiceUnavailableHint(t *testing.T) {
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(vectorJSONError("ServiceUnavailableException", "Vector service is unavailable")))
	})
	err := env.service().DeleteVectorBucket(context.Background(), "vectors-a")
	if err == nil {
		t.Fatal("expected a 503 error")
	}
	if !rustfs.IsServiceErrorCode(err, "ServiceUnavailableException") {
		t.Errorf("expected ServiceUnavailableException, got %v", err)
	}
	hint := rustfs.VectorServiceUnavailableHint(err)
	if !strings.Contains(hint, "RUSTFS_S3VECTORS_ENABLE") {
		t.Errorf("hint = %q, want RUSTFS_S3VECTORS_ENABLE guidance", hint)
	}
	if rustfs.VectorServiceUnavailableHint(nil) != "" {
		t.Error("nil error must not produce a hint")
	}
}

func TestVectorBucketSigningRegionOverride(t *testing.T) {
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeVectorJSON(w, `{"vectorBuckets":[]}`)
	})
	service := env.serviceInRegion("eu-west-1")
	if service.SigningRegion() != "eu-west-1" {
		t.Fatalf("SigningRegion() = %q, want eu-west-1", service.SigningRegion())
	}
	if _, err := service.ListVectorBuckets(context.Background(), ""); err != nil {
		t.Fatalf("ListVectorBuckets: %v", err)
	}
	request := env.onlyOperationRequest(t)
	if !strings.Contains(request.Authorization, "/eu-west-1/s3vectors/aws4_request") {
		t.Errorf("Authorization %q does not carry the eu-west-1/s3vectors scope", request.Authorization)
	}
}

func TestVectorBucketVersionGate(t *testing.T) {
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("operation request must not be sent to a 1.0.7 server: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	env.version = "refs/tags/1.0.7"
	service := env.service()
	ctx := context.Background()

	calls := map[string]func() error{
		"CreateVectorBucket": func() error { _, err := service.CreateVectorBucket(ctx, "vectors-a"); return err },
		"GetVectorBucket":    func() error { _, err := service.GetVectorBucket(ctx, "vectors-a"); return err },
		"DeleteVectorBucket": func() error { return service.DeleteVectorBucket(ctx, "vectors-a") },
		"ListVectorBuckets":  func() error { _, err := service.ListVectorBuckets(ctx, ""); return err },
		"PutPolicy": func() error {
			return service.PutVectorBucketPolicy(ctx, "vectors-a", "{}")
		},
		"GetPolicy": func() error {
			_, err := service.GetVectorBucketPolicy(ctx, "vectors-a")
			return err
		},
		"DeletePolicy": func() error { return service.DeleteVectorBucketPolicy(ctx, "vectors-a") },
		"ListTags": func() error {
			_, err := service.ListVectorTags(ctx, testVectorBucketARN)
			return err
		},
		"Tag": func() error {
			return service.TagVectorResource(ctx, testVectorBucketARN, map[string]string{"k": "v"})
		},
		"Untag": func() error { return service.UntagVectorResource(ctx, testVectorBucketARN, []string{"k"}) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			if err == nil {
				t.Fatal("expected a version-aware error")
			}
			var unsupported *rustfs.UnsupportedFeatureError
			if !errors.As(err, &unsupported) {
				t.Fatalf("expected *UnsupportedFeatureError, got %T: %v", err, err)
			}
			if unsupported.Feature != rustfs.FeatureS3Vectors {
				t.Errorf("feature = %q", unsupported.Feature)
			}
			if unsupported.Route != "POST /CreateVectorBucket" {
				t.Errorf("route = %q", unsupported.Route)
			}
			if unsupported.MinVersion == nil || unsupported.MinVersion.String() != "1.1.0" {
				t.Errorf("minimum version = %v", unsupported.MinVersion)
			}
			if unsupported.ServerVersion != "1.0.7" {
				t.Errorf("server version = %q", unsupported.ServerVersion)
			}
			if !strings.Contains(err.Error(), "requires RustFS 1.1.0 or later") {
				t.Errorf("error %q does not name the minimum version", err)
			}
		})
	}
	if len(env.operationRequests()) != 0 {
		t.Errorf("gated calls sent operation requests: %+v", env.operationRequests())
	}

	// An unparseable healthinfo answer cannot prove the server is old, so the
	// gate makes no claim and lets the operation attempt proceed.
	env.reset()
	env.version = "nightly"
	env.healthStatus = 0
	allowEnv := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeVectorJSON(w, `{"vectorBuckets":[]}`)
	})
	allowEnv.version = "nightly"
	if _, err := allowEnv.service().ListVectorBuckets(ctx, ""); err != nil {
		t.Errorf("unparseable version must not block the request: %v", err)
	}
	if len(allowEnv.operationRequests()) != 1 {
		t.Errorf("expected the operation to be attempted, got %+v", allowEnv.operationRequests())
	}
}

func TestVectorServiceZeroValueRejected(t *testing.T) {
	var service rustfs.ServiceClient
	ctx := context.Background()
	calls := map[string]func() error{
		"CreateVectorBucket": func() error { _, err := service.CreateVectorBucket(ctx, "vectors-a"); return err },
		"GetVectorBucket":    func() error { _, err := service.GetVectorBucket(ctx, "vectors-a"); return err },
		"DeleteVectorBucket": func() error { return service.DeleteVectorBucket(ctx, "vectors-a") },
		"ListVectorBuckets":  func() error { _, err := service.ListVectorBuckets(ctx, ""); return err },
		"PutPolicy":          func() error { return service.PutVectorBucketPolicy(ctx, "vectors-a", "{}") },
		"GetPolicy":          func() error { _, err := service.GetVectorBucketPolicy(ctx, "vectors-a"); return err },
		"DeletePolicy":       func() error { return service.DeleteVectorBucketPolicy(ctx, "vectors-a") },
		"ListTags":           func() error { _, err := service.ListVectorTags(ctx, testVectorBucketARN); return err },
		"Tag":                func() error { return service.TagVectorResource(ctx, testVectorBucketARN, nil) },
		"Untag":              func() error { return service.UntagVectorResource(ctx, testVectorBucketARN, []string{"k"}) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			if err == nil || !strings.Contains(err.Error(), "ServiceClient was not built with RustfsAdmin.ForService") {
				t.Errorf("zero ServiceClient %s error = %v", name, err)
			}
		})
	}
}

func TestVectorTagDelta(t *testing.T) {
	cases := []struct {
		name       string
		current    map[string]string
		desired    map[string]string
		wantSet    map[string]string
		wantRemove []string
	}{
		{
			name:    "no changes",
			current: map[string]string{"a": "1"},
			desired: map[string]string{"a": "1"},
			wantSet: map[string]string{},
		},
		{
			name:    "add new keys",
			current: map[string]string{"a": "1"},
			desired: map[string]string{"a": "1", "b": "2"},
			wantSet: map[string]string{"b": "2"},
		},
		{
			name:    "changed value is retagged",
			current: map[string]string{"a": "1"},
			desired: map[string]string{"a": "2"},
			wantSet: map[string]string{"a": "2"},
		},
		{
			name:       "removed keys are sorted",
			current:    map[string]string{"z": "1", "a": "2", "m": "3"},
			desired:    map[string]string{"m": "3"},
			wantSet:    map[string]string{},
			wantRemove: []string{"a", "z"},
		},
		{
			name:       "nil desired removes everything",
			current:    map[string]string{"a": "1"},
			wantSet:    map[string]string{},
			wantRemove: []string{"a"},
		},
		{
			name:    "nil current sets everything",
			desired: map[string]string{"a": "1"},
			wantSet: map[string]string{"a": "1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set, remove := rustfs.VectorTagDelta(tc.current, tc.desired)
			if len(set) != len(tc.wantSet) {
				t.Fatalf("set = %v, want %v", set, tc.wantSet)
			}
			for key, want := range tc.wantSet {
				if set[key] != want {
					t.Errorf("set[%q] = %q, want %q", key, set[key], want)
				}
			}
			if len(remove) != len(tc.wantRemove) {
				t.Fatalf("remove = %v, want %v", remove, tc.wantRemove)
			}
			for i := range remove {
				if remove[i] != tc.wantRemove[i] {
					t.Errorf("remove = %v, want %v", remove, tc.wantRemove)
				}
			}
		})
	}
}

func TestServiceErrorCodeClassification(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		code       string
		wantCode   bool
		wantVector bool
	}{
		{
			name:     "APIError parsed code",
			err:      &rustfs.APIError{StatusCode: 403, Code: "AccessDenied", Raw: "denied"},
			code:     "AccessDenied",
			wantCode: true,
		},
		{
			name:       "REST JSON __type qualified",
			err:        &rustfs.APIError{StatusCode: 404, Raw: `{"__type":"com.amazonaws.s3vectors#NotFoundException","message":"gone"}`},
			code:       "NotFoundException",
			wantCode:   true,
			wantVector: true,
		},
		{
			name:     "REST JSON lowercase code fallback",
			err:      &rustfs.APIError{StatusCode: 400, Raw: `{"code":"ValidationException"}`},
			code:     "ValidationException",
			wantCode: true,
		},
		{
			name:     "REST JSON without code",
			err:      &rustfs.APIError{StatusCode: 400, Raw: `{"message":"no code"}`},
			code:     "ValidationException",
			wantCode: false,
		},
		{
			name:     "REST JSON message mentioning code is not matched",
			err:      &rustfs.APIError{StatusCode: 404, Raw: `{"message":"NotFoundException"}`},
			code:     "NotFoundException",
			wantCode: false,
		},
		{
			name:     "non-JSON raw body",
			err:      &rustfs.APIError{StatusCode: 404, Raw: "not json"},
			code:     "NotFoundException",
			wantCode: false,
		},
		{
			name:       "404 NotFoundException is narrow vector not found",
			err:        &rustfs.APIError{StatusCode: 404, Raw: `{"__type":"NotFoundException"}`},
			code:       "NotFoundException",
			wantCode:   true,
			wantVector: true,
		},
		{
			name:     "wrong status is not vector not found",
			err:      &rustfs.APIError{StatusCode: 400, Raw: `{"__type":"NotFoundException"}`},
			code:     "NotFoundException",
			wantCode: true,
		},
		{
			name:     "plain error is never matched",
			err:      errors.New("NotFoundException: something"),
			code:     "NotFoundException",
			wantCode: false,
		},
		{
			name:     "nil error",
			err:      nil,
			code:     "NotFoundException",
			wantCode: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rustfs.IsServiceErrorCode(tc.err, tc.code); got != tc.wantCode {
				t.Errorf("IsServiceErrorCode(%v, %q) = %v, want %v", tc.err, tc.code, got, tc.wantCode)
			}
			if got := rustfs.IsVectorNotFound(tc.err); got != tc.wantVector {
				t.Errorf("IsVectorNotFound(%v) = %v, want %v", tc.err, got, tc.wantVector)
			}
		})
	}
}
