// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

func TestCustomUnmarshalRejectsInvalidJSON(t *testing.T) {
	t.Run("AccountPermissionResult", func(t *testing.T) {
		var result rustfs.AccountPermissionResult
		if err := result.UnmarshalJSON([]byte("{")); err == nil {
			t.Fatal("expected an error for invalid result JSON")
		}
	})
	t.Run("AccountPermissions", func(t *testing.T) {
		var permissions rustfs.AccountPermissions
		if err := permissions.UnmarshalJSON([]byte("{")); err == nil {
			t.Fatal("expected an error for invalid permissions JSON")
		}
	})
	t.Run("TierMutation", func(t *testing.T) {
		var mutation rustfs.TierMutation
		if err := mutation.UnmarshalJSON([]byte("{")); err == nil {
			t.Fatal("expected an error for invalid mutation JSON")
		}
	})
	t.Run("ReplicationMetadataRepairResult", func(t *testing.T) {
		var result rustfs.ReplicationMetadataRepairResult
		if err := result.UnmarshalJSON([]byte("{")); err == nil {
			t.Fatal("expected an error for invalid repair JSON")
		}
	})
}

func TestFeatureAvailableNilMinVersionMakesNoRequest(t *testing.T) {
	server := newFeatureRouteServer(t, "1.0.5", func(w http.ResponseWriter, r *http.Request) {
		t.Error("FeatureAvailable with no minimum version must not send a request")
		w.WriteHeader(http.StatusInternalServerError)
	})
	if !server.client.FeatureAvailable(context.Background(), rustfs.FeatureMetrics) {
		t.Error("FeatureAvailable(FeatureMetrics) = false, want true")
	}
	if len(server.calls()) != 0 {
		t.Errorf("requests = %+v, want none", server.calls())
	}
}

func TestGetLegacyReplicationMetadataFeatureGateAndRequestError(t *testing.T) {
	t.Run("old server is gated before the route", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.0.5", func(w http.ResponseWriter, r *http.Request) {
			t.Error("legacy metadata route must not be called on 1.0.5")
			w.WriteHeader(http.StatusInternalServerError)
		})
		_, err := server.client.GetLegacyReplicationMetadata(context.Background(), legacyQueryFixture())
		var unsupported *rustfs.UnsupportedFeatureError
		if !errors.As(err, &unsupported) || unsupported.Feature != rustfs.FeatureReplicationLegacyMetadataPreview {
			t.Fatalf("err = %v, want version-gated preview error", err)
		}
	})
	t.Run("request error is mapped", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, s3XML("AccessDenied", "no preview"))
		})
		_, err := server.client.GetLegacyReplicationMetadata(context.Background(), legacyQueryFixture())
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "AccessDenied" {
			t.Fatalf("err = %v, want structured AccessDenied", err)
		}
	})
}

func TestRepairLegacyReplicationMetadataRequestError(t *testing.T) {
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, s3XML("AccessDenied", "no repair"))
	})
	_, err := server.client.RepairLegacyReplicationMetadata(context.Background(), legacyQueryFixture())
	var apiErr *rustfs.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "AccessDenied" {
		t.Fatalf("err = %v, want structured AccessDenied", err)
	}
}

func TestRepairSignedRoutesAreVersionGated(t *testing.T) {
	server := newFeatureRouteServer(t, "1.0.5", func(w http.ResponseWriter, r *http.Request) {
		t.Error("signed repair route must not be called on 1.0.5")
		w.WriteHeader(http.StatusInternalServerError)
	})
	body := rustfs.ReplicationMetadataRepairRequest{Body: []byte(`{"key":"k"}`)}
	if _, err := server.client.RepairReplicaTags(context.Background(), "photos", body); !rustfs.IsUnsupportedFeature(err) {
		t.Fatalf("RepairReplicaTags err = %v, want version gate", err)
	}
	if _, err := server.client.RepairReplicaMetadata(context.Background(), "photos", body); !rustfs.IsUnsupportedFeature(err) {
		t.Fatalf("RepairReplicaMetadata err = %v, want version gate", err)
	}
}

type failingReadCloser struct{}

func (failingReadCloser) Read([]byte) (int, error) { return 0, errors.New("synthetic read failure") }
func (failingReadCloser) Close() error             { return nil }

type syntheticRoundTripper func(*http.Request) (*http.Response, error)

func (f syntheticRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// newBodyReadFailureClient returns an admin client whose healthinfo response is
// valid 1.1.0 JSON while the next route's response body fails on Read.
func newBodyReadFailureClient() *rustfs.RustfsAdmin {
	httpClient := &http.Client{Transport: syntheticRoundTripper(func(req *http.Request) (*http.Response, error) {
		header := http.Header{}
		if req.URL.Path == "/rustfs/admin/v3/healthinfo" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     header,
				Body:       io.NopCloser(strings.NewReader(`{"version":"refs/tags/1.1.1"}`)),
				Request:    req,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     header,
			Body:       failingReadCloser{},
			Request:    req,
		}, nil
	})}
	client := rustfs.New(&rustfs.RustfsAdminConfig{
		Endpoint:         "unit-test.invalid",
		AccessKey:        "unit-test-access-key",
		AccessSecret:     "unit-test-secret-key",
		HTTPClient:       httpClient,
		RetryMaxAttempts: 1,
	})
	return &client
}

func TestResponseBodyReadErrors(t *testing.T) {
	client := newBodyReadFailureClient()
	t.Run("version check", func(t *testing.T) {
		if _, err := client.GetVersionCheck(context.Background()); err == nil || !strings.Contains(err.Error(), "synthetic read failure") {
			t.Fatalf("err = %v, want body read failure", err)
		}
	})
	t.Run("tier mutation", func(t *testing.T) {
		if _, err := client.GetTierMutation(context.Background(), "COLD"); err == nil || !strings.Contains(err.Error(), "synthetic read failure") {
			t.Fatalf("err = %v, want body read failure", err)
		}
	})
	t.Run("replication repair", func(t *testing.T) {
		_, err := client.RepairReplicaTags(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{Body: []byte(`{"key":"k"}`)})
		if err == nil || !strings.Contains(err.Error(), "synthetic read failure") {
			t.Fatalf("err = %v, want body read failure", err)
		}
	})
}
