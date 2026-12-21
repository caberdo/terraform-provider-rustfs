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

func TestDeleteBucketNotificationConfig(t *testing.T) {
	var request string
	var authorization string
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		request = r.Method + " " + r.URL.EscapedPath() + "?" + r.URL.RawQuery
		authorization = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusNoContent)
	})
	if err := server.client.DeleteBucketNotificationConfig(context.Background(), "my bucket"); err != nil {
		t.Fatalf("DeleteBucketNotificationConfig: %v", err)
	}
	if want := "DELETE /my%20bucket?notification="; request != want {
		t.Errorf("request = %q, want %q", request, want)
	}
	if got := server.callsTo(http.MethodDelete, "/my bucket"); len(got) != 1 {
		t.Errorf("want one delete to /my bucket, saw %+v", got)
	}
	// Bucket-configuration deletes are S3 data plane operations: SigV4 scope
	// must be s3/us-east-1 rather than the admin client's us-east-01 scope.
	if !strings.Contains(authorization, "/us-east-1/s3/aws4_request") {
		t.Errorf("Authorization scope = %q, want us-east-1/s3/aws4_request", authorization)
	}
	if strings.Contains(authorization, "us-east-01") {
		t.Errorf("Authorization must not use the admin signing region: %q", authorization)
	}
}

func TestDeleteBucketNotificationConfigExpectedBucketOwner(t *testing.T) {
	var gotOwner string
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		gotOwner = r.Header.Get("X-Amz-Expected-Bucket-Owner")
		w.WriteHeader(http.StatusNoContent)
	})
	if err := server.client.DeleteBucketNotificationConfig(context.Background(), "photos", "123456789012"); err != nil {
		t.Fatalf("DeleteBucketNotificationConfig: %v", err)
	}
	if gotOwner != "123456789012" {
		t.Errorf("x-amz-expected-bucket-owner = %q, want 123456789012", gotOwner)
	}
	call := server.callsTo(http.MethodDelete, "/photos")
	if len(call) != 1 {
		t.Fatalf("calls = %+v", call)
	}
	authorization := call[0].Header.Get("Authorization")
	lower := strings.ToLower(authorization)
	if !strings.Contains(lower, "x-amz-expected-bucket-owner") {
		t.Errorf("expected owner header was not part of SignedHeaders: %s", authorization)
	}
}

func TestDeleteBucketLoggingConfig(t *testing.T) {
	var request string
	var authorization string
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		request = r.Method + " " + r.URL.EscapedPath() + "?" + r.URL.RawQuery
		authorization = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	})
	if err := server.client.DeleteBucketLoggingConfig(context.Background(), "photos"); err != nil {
		t.Fatalf("DeleteBucketLoggingConfig: %v", err)
	}
	if want := "DELETE /photos?logging="; request != want {
		t.Errorf("request = %q, want %q", request, want)
	}
	if !strings.Contains(authorization, "/us-east-1/s3/aws4_request") {
		t.Errorf("Authorization scope = %q, want us-east-1/s3/aws4_request", authorization)
	}
}

func TestDeleteBucketConfigErrors(t *testing.T) {
	t.Run("missing bucket preserves structured NoSuchBucket", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, s3XML("NoSuchBucket", "The specified bucket does not exist"))
		})
		err := server.client.DeleteBucketNotificationConfig(context.Background(), "gone")
		if !rustfs.IsAPIErrorCode(err, "NoSuchBucket") {
			t.Fatalf("err = %v, want NoSuchBucket", err)
		}
		if rustfs.IsUnsupportedFeature(err) {
			t.Error("NoSuchBucket must not be reported as unsupported")
		}
	})

	t.Run("501 is version-aware unsupported", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = io.WriteString(w, notImplementedBody)
		})
		err := server.client.DeleteBucketLoggingConfig(context.Background(), "photos")
		var unsupported *rustfs.UnsupportedFeatureError
		if !errors.As(err, &unsupported) || unsupported.Feature != rustfs.FeatureBucketLoggingDelete {
			t.Fatalf("err = %v, want unsupported bucket logging delete", err)
		}
		if unsupported.Route != "DELETE /{bucket}?logging" {
			t.Errorf("route = %q", unsupported.Route)
		}
	})

	t.Run("1.0.x gated before the request", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.0.5", func(w http.ResponseWriter, r *http.Request) {
			t.Error("bucket config delete must not be called on 1.0.5")
			w.WriteHeader(http.StatusInternalServerError)
		})
		if err := server.client.DeleteBucketNotificationConfig(context.Background(), "photos"); !rustfs.IsUnsupportedFeature(err) {
			t.Fatalf("err = %v, want version gate", err)
		}
	})
}

func TestFeatureAvailableSharedHelper(t *testing.T) {
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		t.Error("FeatureAvailable must not issue a feature request")
		w.WriteHeader(http.StatusInternalServerError)
	})
	if !server.client.FeatureAvailable(context.Background(), rustfs.FeatureBucketNotificationDelete) {
		t.Error("FeatureAvailable(1.1.0) = false, want true")
	}
	old := newFeatureRouteServer(t, "1.0.5", func(w http.ResponseWriter, r *http.Request) {
		t.Error("FeatureAvailable must not issue a feature request")
		w.WriteHeader(http.StatusInternalServerError)
	})
	if old.client.FeatureAvailable(context.Background(), rustfs.FeatureBucketNotificationDelete) {
		t.Error("FeatureAvailable(1.0.5) = true, want false")
	}
	unknown := newFeatureRouteServer(t, "nightly", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	if unknown.client.FeatureAvailable(context.Background(), rustfs.FeatureBucketNotificationDelete) {
		t.Error("FeatureAvailable(unparseable version) = true, want false")
	}
}

func TestBucketConfigDeleteFeatureSpecs(t *testing.T) {
	if got, want := rustfs.FeatureBucketNotificationDelete.Route(), "DELETE /{bucket}?notification"; got != want {
		t.Errorf("notification feature route = %q, want %q", got, want)
	}
	if got, want := rustfs.FeatureBucketLoggingDelete.Route(), "DELETE /{bucket}?logging"; got != want {
		t.Errorf("logging feature route = %q, want %q", got, want)
	}
	if got, want := rustfs.FeatureNotificationTargetDelete.Route(), "DELETE /rustfs/admin/v3/target/{target_type}/{target_name}"; got != want {
		t.Errorf("target feature route = %q, want %q", got, want)
	}
}
