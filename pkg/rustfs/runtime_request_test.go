// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newInternalV4TestClient(t *testing.T, handler http.HandlerFunc) *RustfsAdmin {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := New(&RustfsAdminConfig{
		AccessKey:        "admin",
		AccessSecret:     "secret",
		Endpoint:         strings.TrimPrefix(srv.URL, "http://"),
		RetryMaxAttempts: 1,
	})
	return &client
}

func TestAdminV4RequestReturnsStatusHeadersAndBody(t *testing.T) {
	var (
		gotMethod  string
		gotPath    string
		gotBody    string
		gotIfMatch string
		gotIfNone  string
		gotAuth    string
	)
	client := newInternalV4TestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotIfMatch = r.Header.Get("If-Match")
		gotIfNone = r.Header.Get("If-None-Match")
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)

		w.Header().Set("ETag", `"rev-2"`)
		w.Header().Set("X-Admin", "yes")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})

	status, headers, body, err := client.adminV4Request(
		context.Background(),
		http.MethodPut,
		"runtime/capabilities",
		[]byte(`{"document":true}`),
		http.Header{
			"If-Match":      {`"rev-1"`},
			"If-None-Match": {"*"},
		},
		FeatureRuntimeCapabilities,
	)
	if err != nil {
		t.Fatalf("adminV4Request: %v", err)
	}
	if status != http.StatusOK {
		t.Errorf("status = %d, want 200", status)
	}
	if headers.Get("ETag") != `"rev-2"` || headers.Get("X-Admin") != "yes" {
		t.Errorf("response headers = %v, want ETag and X-Admin", headers)
	}
	if string(body) != `{"status":"ok"}` {
		t.Errorf("body = %q", body)
	}
	if gotMethod != http.MethodPut || gotPath != "/rustfs/admin/v4/runtime/capabilities" {
		t.Errorf("request sent %s %s", gotMethod, gotPath)
	}
	if gotIfMatch != `"rev-1"` || gotIfNone != "*" {
		t.Errorf("request headers If-Match=%q If-None-Match=%q", gotIfMatch, gotIfNone)
	}
	if gotBody != `{"document":true}` {
		t.Errorf("request body = %q", gotBody)
	}
	if !strings.Contains(gotAuth, "/us-east-01/s3/aws4_request") {
		t.Errorf("v4 admin request changed the admin signing scope: %q", gotAuth)
	}
}

func TestAdminV4RequestErrorConversion(t *testing.T) {
	cases := []struct {
		name            string
		status          int
		body            string
		wantUnsupported bool
		wantUpgrade     bool
		wantAPIStatus   int
		wantCode        string
	}{
		{
			name:            "501 NotImplemented becomes unsupported feature",
			status:          http.StatusNotImplemented,
			body:            `<Error><Code>NotImplemented</Code><Message>not implemented</Message></Error>`,
			wantUnsupported: true,
			wantAPIStatus:   0,
		},
		{
			name:            "511 Upgrade Required becomes unsupported feature",
			status:          http.StatusUpgradeRequired,
			body:            "",
			wantUnsupported: true,
			wantUpgrade:     true,
			wantAPIStatus:   0,
		},
		{
			name:          "structured 404 keeps its API error code",
			status:        http.StatusNotFound,
			body:          `<Error><Code>NoSuchBucket</Code><Message>gone</Message></Error>`,
			wantAPIStatus: http.StatusNotFound,
			wantCode:      "NoSuchBucket",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newInternalV4TestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/healthinfo") {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"version":"refs/tags/1.0.2"}`)
					return
				}
				w.Header().Set("X-Marker", "seen")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})

			status, headers, body, err := client.adminV4Request(
				context.Background(), http.MethodGet, "runtime/capabilities", nil, nil, FeatureRuntimeCapabilities,
			)
			if status != tc.status {
				t.Errorf("status = %d, want %d", status, tc.status)
			}
			if headers.Get("X-Marker") != "seen" {
				t.Errorf("headers = %v, want X-Marker", headers)
			}
			if body != nil {
				t.Errorf("body = %q, want nil on error", body)
			}
			if err == nil {
				t.Fatal("expected an error")
			}

			if tc.wantUnsupported {
				var unsupported *UnsupportedFeatureError
				if !errors.As(err, &unsupported) {
					t.Fatalf("expected *UnsupportedFeatureError, got %T: %v", err, err)
				}
				if unsupported.UpgradeRequired != tc.wantUpgrade {
					t.Errorf("UpgradeRequired = %v, want %v", unsupported.UpgradeRequired, tc.wantUpgrade)
				}
				if unsupported.Route != "GET /rustfs/admin/v4/runtime/capabilities" {
					t.Errorf("route = %q", unsupported.Route)
				}
				if unsupported.ServerVersion != "1.0.2" {
					t.Errorf("server version = %q, want 1.0.2", unsupported.ServerVersion)
				}
				return
			}

			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected *APIError, got %T: %v", err, err)
			}
			if apiErr.StatusCode != tc.wantAPIStatus || apiErr.Code != tc.wantCode {
				t.Errorf("APIError = %+v, want status %d code %q", apiErr, tc.wantAPIStatus, tc.wantCode)
			}
			if IsUnsupportedFeature(err) {
				t.Errorf("a structured %d must not be reported as a capability gap", tc.wantAPIStatus)
			}
		})
	}
}

func TestAdminV4RequestMutationIsNotRetried(t *testing.T) {
	var attempts atomic.Int32
	client := newInternalV4TestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `<Error><Code>InternalError</Code><Message>boom</Message></Error>`)
	})
	client.retryMaxAttempts = 4
	client.retryBaseDelay = time.Millisecond

	_, _, _, err := client.adminV4Request(
		context.Background(),
		http.MethodPut,
		"buckets/example/lifecycle/hourly",
		[]byte(`{"rules":[]}`),
		nil,
		FeatureRuntimeCapabilities,
	)
	if err == nil {
		t.Fatal("expected an error")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected 500 APIError, got %v", err)
	}
	if attempts.Load() != 1 {
		t.Errorf("mutation attempts = %d, want 1 (not retried)", attempts.Load())
	}
}

func TestAdminV4RequestBodyReadErrorKeepsStatusAndHeaders(t *testing.T) {
	client := New(&RustfsAdminConfig{
		AccessKey:    "admin",
		AccessSecret: "secret",
		Endpoint:     "example.invalid:9000",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"X-Marker": {"seen"}},
				Body:       errReadCloser{},
			}, nil
		})},
	})

	status, headers, body, err := client.adminV4Request(
		context.Background(), http.MethodGet, "runtime/capabilities", nil, nil, FeatureRuntimeCapabilities,
	)
	if err == nil || !strings.Contains(err.Error(), "transport read failed") {
		t.Fatalf("error = %v, want the body read error", err)
	}
	if status != http.StatusOK {
		t.Errorf("status = %d, want 200", status)
	}
	if headers.Get("X-Marker") != "seen" {
		t.Errorf("headers = %v, want X-Marker", headers)
	}
	if body != nil {
		t.Errorf("body = %q, want nil on read error", body)
	}
}
