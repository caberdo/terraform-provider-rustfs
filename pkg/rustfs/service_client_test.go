// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

func newServiceTestAdmin(t *testing.T, endpoint string, configure func(*rustfs.RustfsAdminConfig)) *rustfs.RustfsAdmin {
	t.Helper()
	config := &rustfs.RustfsAdminConfig{
		AccessKey:    "unit-test-access-key",
		AccessSecret: "unit-test-secret-key",
		Endpoint:     endpoint,
	}
	if configure != nil {
		configure(config)
	}
	client := rustfs.New(config)
	return &client
}

func endpointOf(srv *httptest.Server) string {
	return strings.TrimPrefix(srv.URL, "http://")
}

// serviceReadErrorBody fails every Read so the JSON helper body read branch can
// be exercised without a real network truncation.
type serviceReadErrorBody struct{}

func (serviceReadErrorBody) Read([]byte) (int, error) {
	return 0, errors.New("response body read failed")
}
func (serviceReadErrorBody) Close() error { return nil }

// serviceReadErrorTransport adapts a function to an http.RoundTripper.
type serviceReadErrorTransport func(*http.Request) (*http.Response, error)

func (f serviceReadErrorTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// TestServiceClientSigningScopes pins the SigV4 credential scope of the admin
// client and of ServiceClient instances. The admin scope never changes; a
// ServiceClient defaults to us-east-1 (never us-east-01) and honours
// WithSigningRegion. It also proves the credentials, session token and user
// agent are reused.
func TestServiceClientSigningScopes(t *testing.T) {
	type observed struct {
		method string
		path   string
		auth   string
		token  string
		agent  string
	}
	var (
		mu   sync.Mutex
		seen []observed
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, observed{
			method: r.Method,
			path:   r.URL.Path,
			auth:   r.Header.Get("Authorization"),
			token:  r.Header.Get("X-Amz-Security-Token"),
			agent:  r.Header.Get("User-Agent"),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)

	admin := newServiceTestAdmin(t, endpointOf(srv), func(c *rustfs.RustfsAdminConfig) {
		c.SessionToken = "session-token"
	})

	ctx := context.Background()
	if _, err := admin.ServerInfo(ctx); err != nil {
		t.Fatalf("admin ServerInfo: %v", err)
	}

	vectors := admin.ForService(rustfs.ServiceS3Vectors)
	if got, want := vectors.Service(), "s3vectors"; got != want {
		t.Errorf("vectors.Service() = %q, want %q", got, want)
	}
	if got, want := vectors.SigningRegion(), "us-east-1"; got != want {
		t.Errorf("vectors.SigningRegion() = %q, want %q", got, want)
	}
	if err := vectors.GetJSON(ctx, "vectors/probe", nil, nil); err != nil {
		t.Fatalf("vectors GetJSON: %v", err)
	}

	tables := admin.ForService(rustfs.ServiceS3Tables)
	if err := tables.GetJSON(ctx, "tables/probe", nil, nil); err != nil {
		t.Fatalf("tables GetJSON: %v", err)
	}

	eu := admin.ForService("s3vectors", rustfs.WithSigningRegion("eu-west-1"))
	if got, want := eu.SigningRegion(), "eu-west-1"; got != want {
		t.Errorf("eu.SigningRegion() = %q, want %q", got, want)
	}
	if err := eu.GetJSON(ctx, "eu/probe", nil, nil); err != nil {
		t.Fatalf("eu GetJSON: %v", err)
	}

	emptyRegion := admin.ForService("s3tables", rustfs.WithSigningRegion(""))
	if got, want := emptyRegion.SigningRegion(), rustfs.DefaultServiceSigningRegion; got != want {
		t.Errorf("empty-region SigningRegion() = %q, want default %q", got, want)
	}
	if err := emptyRegion.GetJSON(ctx, "empty/probe", nil, nil); err != nil {
		t.Fatalf("empty-region GetJSON: %v", err)
	}

	wantScopes := []string{
		"/us-east-01/s3/aws4_request",
		"/us-east-1/s3vectors/aws4_request",
		"/us-east-1/s3tables/aws4_request",
		"/eu-west-1/s3vectors/aws4_request",
		"/us-east-1/s3tables/aws4_request",
	}
	wantPaths := []string{
		"/rustfs/admin/v3/info",
		"/vectors/probe",
		"/tables/probe",
		"/eu/probe",
		"/empty/probe",
	}
	if len(seen) != len(wantScopes) {
		t.Fatalf("observed %d requests, want %d: %+v", len(seen), len(wantScopes), seen)
	}
	for i, observation := range seen {
		if !strings.HasPrefix(observation.auth, "AWS4-HMAC-SHA256 ") {
			t.Errorf("request %d Authorization = %q, want AWS4-HMAC-SHA256", i, observation.auth)
		}
		if !strings.Contains(observation.auth, wantScopes[i]) {
			t.Errorf("request %d Authorization %q does not carry scope %q", i, observation.auth, wantScopes[i])
		}
		if observation.path != wantPaths[i] {
			t.Errorf("request %d path = %q, want %q", i, observation.path, wantPaths[i])
		}
		if observation.token != "session-token" {
			t.Errorf("request %d session token = %q, want reused session-token", i, observation.token)
		}
		if !strings.HasPrefix(observation.agent, "terraform-provider-rustfs/") {
			t.Errorf("request %d User-Agent = %q, want provider identity", i, observation.agent)
		}
	}
}

func TestServiceClientJSONHelpers(t *testing.T) {
	type observed struct {
		method      string
		path        string
		rawQuery    string
		body        string
		accept      string
		contentType string
	}
	var (
		mu   sync.Mutex
		seen []observed
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, observed{
			method:      r.Method,
			path:        r.URL.Path,
			rawQuery:    r.URL.RawQuery,
			body:        string(body),
			accept:      r.Header.Get("Accept"),
			contentType: r.Header.Get("Content-Type"),
		})
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/GetThing":
			_, _ = io.WriteString(w, `{"value":"ok","count":2}`)
		case "/PostThing":
			_, _ = io.WriteString(w, `{"echo":"posted"}`)
		case "/PutThing":
			_, _ = io.WriteString(w, `{"updated":true}`)
		case "/DeleteThing":
			_, _ = io.WriteString(w, `{"deleted":true}`)
		case "/NoContent":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`)
		}
	}))
	t.Cleanup(srv.Close)

	admin := newServiceTestAdmin(t, endpointOf(srv), nil)
	client := admin.ForService(rustfs.ServiceS3Vectors)
	ctx := context.Background()

	last := func(t *testing.T) observed {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(seen) == 0 {
			t.Fatal("no request observed")
		}
		return seen[len(seen)-1]
	}

	var get struct {
		Value string `json:"value"`
		Count int    `json:"count"`
	}
	if err := client.GetJSON(ctx, "GetThing", url.Values{
		"prefix":  {"a b"},
		"tagKeys": {"k1", "k2"},
	}, &get); err != nil {
		t.Fatalf("GetJSON: %v", err)
	}
	if get.Value != "ok" || get.Count != 2 {
		t.Errorf("GetJSON decoded %+v, want value=ok count=2", get)
	}
	req := last(t)
	if req.method != http.MethodGet || req.path != "/GetThing" {
		t.Errorf("GetJSON sent %s %s", req.method, req.path)
	}
	if want := "prefix=a%20b&tagKeys=k1&tagKeys=k2"; req.rawQuery != want {
		t.Errorf("GetJSON query = %q, want %q", req.rawQuery, want)
	}
	if req.accept != "application/json" || req.contentType != "" || req.body != "" {
		t.Errorf("GetJSON headers/body = accept %q content-type %q body %q", req.accept, req.contentType, req.body)
	}

	var post struct {
		Echo string `json:"echo"`
	}
	if err := client.PostJSON(ctx, "PostThing", nil, map[string]any{"name": "x"}, &post); err != nil {
		t.Fatalf("PostJSON: %v", err)
	}
	if post.Echo != "posted" {
		t.Errorf("PostJSON decoded %+v", post)
	}
	req = last(t)
	if req.method != http.MethodPost || req.path != "/PostThing" || req.body != `{"name":"x"}` {
		t.Errorf("PostJSON sent %s %s body %q", req.method, req.path, req.body)
	}
	if req.accept != "application/json" || req.contentType != "application/json" {
		t.Errorf("PostJSON headers = accept %q content-type %q", req.accept, req.contentType)
	}

	var put struct {
		Updated bool `json:"updated"`
	}
	if err := client.PutJSON(ctx, "PutThing", url.Values{"q": {"1"}}, map[string]any{"value": "y"}, &put); err != nil {
		t.Fatalf("PutJSON: %v", err)
	}
	if !put.Updated {
		t.Error("PutJSON did not decode updated=true")
	}
	req = last(t)
	if req.method != http.MethodPut || req.path != "/PutThing" || req.rawQuery != "q=1" || req.body != `{"value":"y"}` {
		t.Errorf("PutJSON sent %s %s?%s body %q", req.method, req.path, req.rawQuery, req.body)
	}

	var del struct {
		Deleted bool `json:"deleted"`
	}
	if err := client.DeleteJSON(ctx, "DeleteThing", url.Values{"tagKeys": {"a", "b"}}, nil, &del); err != nil {
		t.Fatalf("DeleteJSON: %v", err)
	}
	if !del.Deleted {
		t.Error("DeleteJSON did not decode deleted=true")
	}
	req = last(t)
	if req.method != http.MethodDelete || req.path != "/DeleteThing" || req.rawQuery != "tagKeys=a&tagKeys=b" || req.body != "" {
		t.Errorf("DeleteJSON sent %s %s?%s body %q", req.method, req.path, req.rawQuery, req.body)
	}
	if req.contentType != "" {
		t.Errorf("DeleteJSON without a body sent Content-Type %q", req.contentType)
	}

	if err := client.GetJSON(ctx, "NoContent", nil, nil); err != nil {
		t.Fatalf("GetJSON with nil out on 204: %v", err)
	}
	var ignored struct {
		Value string `json:"value"`
	}
	if err := client.GetJSON(ctx, "NoContent", nil, &ignored); err != nil {
		t.Fatalf("GetJSON with out on empty 204 body: %v", err)
	}
	if ignored.Value != "" {
		t.Errorf("204 body mutated out: %+v", ignored)
	}
}

func TestServiceClientJSONHelperErrors(t *testing.T) {
	t.Run("non-2xx is an APIError", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts.Add(1)
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>nope</Message></Error>`)
		}))
		t.Cleanup(srv.Close)

		client := newServiceTestAdmin(t, endpointOf(srv), nil).ForService(rustfs.ServiceS3Vectors)
		var out struct{}
		err := client.GetJSON(context.Background(), "denied", nil, &out)
		if err == nil {
			t.Fatal("expected an error")
		}
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *APIError, got %T: %v", err, err)
		}
		if apiErr.StatusCode != http.StatusForbidden || apiErr.Code != "AccessDenied" {
			t.Errorf("APIError = %+v, want 403 AccessDenied", apiErr)
		}
		if !strings.Contains(err.Error(), "AccessDenied") {
			t.Errorf("error %q does not carry the raw payload", err)
		}
		if attempts.Load() != 1 {
			t.Errorf("403 was attempted %d times, want 1", attempts.Load())
		}
	})

	t.Run("decode error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `not-json`)
		}))
		t.Cleanup(srv.Close)

		client := newServiceTestAdmin(t, endpointOf(srv), nil).ForService(rustfs.ServiceS3Vectors)
		var out struct{}
		err := client.GetJSON(context.Background(), "decode", nil, &out)
		if err == nil || !strings.Contains(err.Error(), "decode response for GET decode") {
			t.Fatalf("expected a decode error, got %v", err)
		}
	})

	t.Run("response body read error", func(t *testing.T) {
		admin := newServiceTestAdmin(t, "example.invalid:9000", func(c *rustfs.RustfsAdminConfig) {
			c.HTTPClient = &http.Client{Transport: serviceReadErrorTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       serviceReadErrorBody{},
				}, nil
			})}
		})

		client := admin.ForService(rustfs.ServiceS3Vectors)
		var out struct{}
		err := client.GetJSON(context.Background(), "vectors", nil, &out)
		if err == nil ||
			!strings.Contains(err.Error(), "read response body for GET vectors") ||
			!strings.Contains(err.Error(), "response body read failed") {
			t.Fatalf("expected a body read error, got %v", err)
		}
	})

	t.Run("encode error sends no request", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts.Add(1)
			_, _ = io.WriteString(w, `{}`)
		}))
		t.Cleanup(srv.Close)

		client := newServiceTestAdmin(t, endpointOf(srv), nil).ForService(rustfs.ServiceS3Vectors)
		err := client.PostJSON(context.Background(), "encode", nil, make(chan int), nil)
		if err == nil || !strings.Contains(err.Error(), "encode request body") {
			t.Fatalf("expected an encode error, got %v", err)
		}
		if attempts.Load() != 0 {
			t.Errorf("encode failure still sent %d requests", attempts.Load())
		}
	})
}

// TestServiceClientRawPathAndQuery proves a caller-escaped path (including
// double-encoded segments such as S3 Vectors /tags/{resourceArn}) and query
// values reach the wire unmodified.
func TestServiceClientRawPathAndQuery(t *testing.T) {
	var (
		gotMethod  string
		gotURI     string
		gotEscaped string
		gotPath    string
		gotRawPath string
		gotQuery   string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotURI = r.RequestURI
		gotEscaped = r.URL.EscapedPath()
		gotPath = r.URL.Path
		gotRawPath = r.URL.RawPath
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)

	admin := newServiceTestAdmin(t, endpointOf(srv), nil)
	client := admin.ForService(rustfs.ServiceS3Vectors)

	relPath := "tags/arn%3Aaws%3As3vectors%3Aus-east-1%3A123456789012%3Abucket%2Fvectors%252Findex"
	query := url.Values{"tagKeys": {"a b", "c/d"}}
	var out struct {
		OK bool `json:"ok"`
	}
	if err := client.GetJSON(context.Background(), relPath, query, &out); err != nil {
		t.Fatalf("GetJSON: %v", err)
	}
	if !out.OK {
		t.Error("response was not decoded")
	}

	wantEscaped := "/" + relPath
	if gotEscaped != wantEscaped {
		t.Errorf("server saw EscapedPath %q, want raw %q", gotEscaped, wantEscaped)
	}
	wantQuery := "tagKeys=a%20b&tagKeys=c%2Fd"
	if gotQuery != wantQuery {
		t.Errorf("server saw query %q, want %q", gotQuery, wantQuery)
	}
	if gotURI != wantEscaped+"?"+wantQuery {
		t.Errorf("server saw RequestURI %q, want %q", gotURI, wantEscaped+"?"+wantQuery)
	}
	if gotMethod != http.MethodGet || gotPath != "/tags/arn:aws:s3vectors:us-east-1:123456789012:bucket/vectors%2Findex" {
		t.Errorf("server saw %s path %q (RawPath %q)", gotMethod, gotPath, gotRawPath)
	}
}

func TestServiceClientDo(t *testing.T) {
	var (
		gotMethod  string
		gotURI     string
		gotBody    string
		gotIfMatch string
		gotQuery   string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotURI = r.RequestURI
		gotQuery = r.URL.RawQuery
		gotIfMatch = r.Header.Get("If-Match")
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchBucket</Code><Message>gone</Message></Error>`)
			return
		}
		w.Header().Set("X-Result", "created")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `created`)
	}))
	t.Cleanup(srv.Close)

	client := newServiceTestAdmin(t, endpointOf(srv), nil).ForService(rustfs.ServiceS3Tables)
	ctx := context.Background()

	resp, err := client.Do(ctx, rustfs.RequestData{
		Method:        http.MethodPost,
		RelPath:       "buckets%2Fabc",
		QueryValues:   url.Values{"maxBuckets": {"5"}},
		Content:       []byte(`{"name":"x"}`),
		CustomHeaders: http.Header{"If-Match": {"etag-1"}},
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("status = %d, want 201", resp.StatusCode)
	}
	if resp.Header.Get("X-Result") != "created" || string(body) != "created" {
		t.Errorf("response header/body = %q/%q", resp.Header.Get("X-Result"), body)
	}
	if gotMethod != http.MethodPost || gotURI != "/buckets%2Fabc?maxBuckets=5" || gotBody != `{"name":"x"}` {
		t.Errorf("request = %s %q body %q", gotMethod, gotURI, gotBody)
	}
	if gotIfMatch != "etag-1" || gotQuery != "maxBuckets=5" {
		t.Errorf("custom header/query = %q/%q", gotIfMatch, gotQuery)
	}

	resp, err = client.Do(ctx, rustfs.RequestData{
		Method:  http.MethodGet,
		RelPath: "x",
		Version: "v4",
	})
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "does not take an admin API version") {
		t.Fatalf("expected ServiceClient.Do to reject a Version, got resp=%v err=%v", resp, err)
	}

	resp, err = client.Do(ctx, rustfs.RequestData{Method: http.MethodGet, RelPath: "fail"})
	if err == nil {
		t.Fatal("expected a non-2xx error")
	}
	var apiErr *rustfs.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound || apiErr.Code != "NoSuchBucket" {
		t.Errorf("expected 404 NoSuchBucket, got %v", err)
	}
	if resp != nil {
		resp.Body.Close()
	}
}

// awsEncodePathSegment percent-encodes every byte outside AWS's unreserved
// set in the same way the generic SigV4 signer and RustFS's
// UriPathCandidates::double_encoded canonicalise one path segment.
func awsEncodePathSegment(segment string) string {
	const hexDigits = "0123456789ABCDEF"
	var encoded strings.Builder
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' || c == '~' {
			encoded.WriteByte(c)
			continue
		}
		encoded.WriteByte('%')
		encoded.WriteByte(hexDigits[c>>4])
		encoded.WriteByte(hexDigits[c&0x0f])
	}
	return encoded.String()
}

// awsCanonicalPath returns the canonical URI path for rawPath. SigV4
// double-encodes the path for non-S3 services (s3vectors and s3tables verify
// this rule); S3-family services sign the single-encoded wire spelling.
func awsCanonicalPath(rawPath string, doubleEncode bool) string {
	if !doubleEncode {
		return rawPath
	}
	segments := strings.Split(rawPath, "/")
	for i := range segments {
		segments[i] = awsEncodePathSegment(segments[i])
	}
	return strings.Join(segments, "/")
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

// verifyServiceClientSignature independently reconstructs the SigV4 canonical
// request and expected signature for canonicalPath and compares it with the
// Authorization header the client sent. It does not use the AWS signer.
func verifyServiceClientSignature(r *http.Request, canonicalPath, secret, region, service string) error {
	authorization := r.Header.Get("Authorization")
	const prefix = "AWS4-HMAC-SHA256 "
	if !strings.HasPrefix(authorization, prefix) {
		return fmt.Errorf("Authorization header %q does not start with %q", authorization, prefix)
	}
	var credential, signedHeaders, signature string
	for _, field := range strings.Split(strings.TrimPrefix(authorization, prefix), ", ") {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			return fmt.Errorf("malformed Authorization field %q", field)
		}
		switch key {
		case "Credential":
			credential = value
		case "SignedHeaders":
			signedHeaders = value
		case "Signature":
			signature = value
		}
	}
	credentialParts := strings.Split(credential, "/")
	if len(credentialParts) != 5 {
		return fmt.Errorf("Credential %q does not have five parts", credential)
	}
	date, scopeRegion, scopeService := credentialParts[1], credentialParts[2], credentialParts[3]
	if scopeRegion != region || scopeService != service {
		return fmt.Errorf("credential scope region/service = %s/%s, want %s/%s", scopeRegion, scopeService, region, service)
	}
	amzDate := r.Header.Get("X-Amz-Date")
	if amzDate == "" {
		return errors.New("request has no X-Amz-Date header")
	}
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	if payloadHash == "" {
		return errors.New("request has no X-Amz-Content-Sha256 header")
	}

	var canonicalHeaders strings.Builder
	for _, name := range strings.Split(signedHeaders, ";") {
		var value string
		switch name {
		case "host":
			value = r.Host
		case "content-length":
			value = strings.TrimSpace(r.Header.Get("Content-Length"))
			if value == "" {
				value = fmt.Sprintf("%d", r.ContentLength)
			}
		default:
			values := r.Header.Values(name)
			value = strings.Join(values, ",")
		}
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(strings.Join(strings.Fields(value), " "))
		canonicalHeaders.WriteByte('\n')
	}

	canonicalRequest := r.Method + "\n" +
		canonicalPath + "\n" +
		"\n" +
		canonicalHeaders.String() + "\n" +
		signedHeaders + "\n" +
		payloadHash
	canonicalHash := sha256.Sum256([]byte(canonicalRequest))
	scope := date + "/" + region + "/" + service + "/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(canonicalHash[:])

	kDate := hmacSHA256([]byte("AWS4"+secret), date)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	kSigning := hmacSHA256(kService, "aws4_request")
	expected := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	if signature != expected {
		return fmt.Errorf("signature = %s, want %s (canonical path %q, canonical request:\n%s)",
			signature, expected, canonicalPath, canonicalRequest)
	}
	return nil
}

// TestServiceClientSigV4CanonicalPathContract pins how ServiceClient signs
// pre-escaped ARN/tag paths. RustFS 1.1.0 verifies s3vectors and s3tables with
// the generic double-encoded canonical URI, while S3 itself signs the
// single-encoded wire spelling.
func TestServiceClientSigV4CanonicalPathContract(t *testing.T) {
	const secret = "unit-test-secret-key"
	cases := []struct {
		name         string
		service      string
		region       string
		options      []rustfs.ServiceOption
		relPath      string
		doubleEncode bool
	}{
		{
			name:         "s3vectors double-encodes escaped tag ARN",
			service:      rustfs.ServiceS3Vectors,
			region:       "us-east-1",
			relPath:      "tags/arn%3Aaws%3As3vectors%3Aus-east-1%3A%3Abucket%2Fmy-bucket",
			doubleEncode: true,
		},
		{
			name:         "s3tables double-encodes escaped ARN in configured region",
			service:      rustfs.ServiceS3Tables,
			region:       "eu-west-1",
			options:      []rustfs.ServiceOption{rustfs.WithSigningRegion("eu-west-1")},
			relPath:      "buckets/arn%3Aaws%3As3tables%3Aeu-west-1%3A123456789012%3Abucket%2Ftables-01",
			doubleEncode: true,
		},
		{
			name:         "s3 service signs single-encoded path",
			service:      rustfs.ServiceS3,
			region:       "us-east-1",
			relPath:      "bucket/a%20b",
			doubleEncode: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				wirePath := "/" + tc.relPath
				if got := r.URL.EscapedPath(); got != wirePath {
					t.Errorf("wire EscapedPath = %q, want %q", got, wirePath)
				}
				if got := r.RequestURI; got != wirePath {
					t.Errorf("wire RequestURI = %q, want %q", got, wirePath)
				}
				if r.URL.RawQuery != "" {
					t.Errorf("unexpected query %q", r.URL.RawQuery)
				}
				canonicalPath := awsCanonicalPath(wirePath, tc.doubleEncode)
				if err := verifyServiceClientSignature(r, canonicalPath, secret, tc.region, tc.service); err != nil {
					t.Errorf("sigv4 contract failed: %v", err)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(srv.Close)

			admin := newServiceTestAdmin(t, endpointOf(srv), nil)
			client := admin.ForService(tc.service, tc.options...)
			if err := client.GetJSON(context.Background(), tc.relPath, nil, nil); err != nil {
				t.Fatalf("GetJSON: %v", err)
			}
		})
	}
}

func TestServiceClientReusesRetryPolicy(t *testing.T) {
	t.Run("GET retries transient 500 through the admin retry policy", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `<Error><Code>InternalError</Code><Message>retry me</Message></Error>`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true}`)
		}))
		t.Cleanup(srv.Close)

		admin := newServiceTestAdmin(t, endpointOf(srv), func(c *rustfs.RustfsAdminConfig) {
			c.RetryMaxAttempts = 2
			c.RetryBaseDelay = time.Millisecond
		})
		client := admin.ForService(rustfs.ServiceS3Vectors)
		var out struct {
			OK bool `json:"ok"`
		}
		if err := client.GetJSON(context.Background(), "probe", nil, &out); err != nil {
			t.Fatalf("GetJSON: %v", err)
		}
		if !out.OK || attempts.Load() != 2 {
			t.Errorf("out.OK=%v attempts=%d, want true and 2", out.OK, attempts.Load())
		}
	})

	mutations := []struct {
		name string
		call func(context.Context, rustfs.ServiceClient) error
	}{
		{
			name: "POST",
			call: func(ctx context.Context, client rustfs.ServiceClient) error {
				return client.PostJSON(ctx, "CreateVectorBucket", nil, map[string]string{"name": "x"}, nil)
			},
		},
		{
			name: "PUT",
			call: func(ctx context.Context, client rustfs.ServiceClient) error {
				return client.PutJSON(ctx, "buckets/example", nil, map[string]string{"name": "x"}, nil)
			},
		},
		{
			name: "DELETE",
			call: func(ctx context.Context, client rustfs.ServiceClient) error {
				return client.DeleteJSON(ctx, "tags/example", nil, nil, nil)
			},
		},
	}
	for _, mutation := range mutations {
		t.Run(mutation.name+" is not retried", func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempts.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `<Error><Code>InternalError</Code><Message>boom</Message></Error>`)
			}))
			t.Cleanup(srv.Close)

			admin := newServiceTestAdmin(t, endpointOf(srv), func(c *rustfs.RustfsAdminConfig) {
				c.RetryMaxAttempts = 4
				c.RetryBaseDelay = time.Millisecond
			})
			err := mutation.call(context.Background(), admin.ForService(rustfs.ServiceS3Tables))
			if err == nil {
				t.Fatal("expected an error")
			}
			var apiErr *rustfs.APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusInternalServerError {
				t.Errorf("expected 500 APIError, got %v", err)
			}
			if attempts.Load() != 1 {
				t.Errorf("attempts = %d, want 1 (mutation must not retry)", attempts.Load())
			}
		})
	}
}

func TestServiceClientAPIErrorParsingAcrossHelpers(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		wantCode    string
		wantMessage string
		call        func(context.Context, rustfs.ServiceClient) error
	}{
		{
			name:        "GetJSON JSON error",
			status:      http.StatusConflict,
			body:        `{"code":"ConflictException","message":"already exists"}`,
			wantCode:    "ConflictException",
			wantMessage: "already exists",
			call: func(ctx context.Context, client rustfs.ServiceClient) error {
				return client.GetJSON(ctx, "GetVectorBucket", nil, nil)
			},
		},
		{
			name:        "PostJSON XML error",
			status:      http.StatusBadRequest,
			body:        `<Error><Code>InvalidRequest</Code><Message>bad input</Message></Error>`,
			wantCode:    "InvalidRequest",
			wantMessage: "bad input",
			call: func(ctx context.Context, client rustfs.ServiceClient) error {
				return client.PostJSON(ctx, "CreateVectorBucket", nil, map[string]string{"name": "x"}, nil)
			},
		},
		{
			name:        "PutJSON JSON error",
			status:      http.StatusForbidden,
			body:        `{"code":"AccessDeniedException","message":"denied"}`,
			wantCode:    "AccessDeniedException",
			wantMessage: "denied",
			call: func(ctx context.Context, client rustfs.ServiceClient) error {
				return client.PutJSON(ctx, "buckets/example", nil, map[string]string{"name": "x"}, nil)
			},
		},
		{
			name:        "DeleteJSON XML error",
			status:      http.StatusNotFound,
			body:        `<Error><Code>NotFoundException</Code><Message>missing</Message></Error>`,
			wantCode:    "NotFoundException",
			wantMessage: "missing",
			call: func(ctx context.Context, client rustfs.ServiceClient) error {
				return client.DeleteJSON(ctx, "tags/example", nil, nil, nil)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)

			admin := newServiceTestAdmin(t, endpointOf(srv), func(c *rustfs.RustfsAdminConfig) {
				c.RetryMaxAttempts = 1
			})
			err := tc.call(context.Background(), admin.ForService(rustfs.ServiceS3Vectors))
			if err == nil {
				t.Fatal("expected an error")
			}
			var apiErr *rustfs.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected *APIError, got %T: %v", err, err)
			}
			if apiErr.StatusCode != tc.status || apiErr.Code != tc.wantCode || apiErr.Message != tc.wantMessage {
				t.Errorf("APIError = %+v, want status %d code %q message %q", apiErr, tc.status, tc.wantCode, tc.wantMessage)
			}
			if apiErr.Raw != tc.body || err.Error() != tc.body {
				t.Errorf("raw payload = %q / %q, want %q", apiErr.Raw, err.Error(), tc.body)
			}
			if !rustfs.IsAPIErrorCode(err, tc.wantCode) {
				t.Errorf("IsAPIErrorCode(%q) = false", tc.wantCode)
			}
		})
	}
}
