// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
)

const hourlyLifecycleResponse = `{"version":1,"revision":"11111111-1111-4111-8111-111111111111","rules":[{"id":"cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}`

func TestBucketLifecycleHourlyClientGet(t *testing.T) {
	var gotPath string
	client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.Method != http.MethodGet {
			t.Errorf("method = %s", r.Method)
		}
		w.Header().Set("ETag", `"11111111-1111-4111-8111-111111111111"`)
		v110WriteJSON(w, http.StatusOK, hourlyLifecycleResponse)
	})
	got, err := client.GetBucketLifecycleHourly(context.Background(), "bfx")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if want := "/rustfs/admin/v4/buckets/bfx/lifecycle/hourly"; gotPath != want {
		t.Errorf("path = %q, want %q", gotPath, want)
	}
	if got.Revision != "11111111-1111-4111-8111-111111111111" {
		t.Errorf("revision = %q", got.Revision)
	}
	if got.Document != `{"version":1,"rules":[{"id":"cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}` {
		t.Errorf("document = %q", got.Document)
	}
	if got.RawJSON != hourlyLifecycleResponse {
		t.Error("raw json not preserved")
	}
}

func TestBucketLifecycleHourlyClientPut(t *testing.T) {
	document := `{"version":1,"rules":[{"id":"cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}`
	sum := sha256.Sum256([]byte(document))
	wantHash := hex.EncodeToString(sum[:])

	var gotMethod, gotPath, gotIfMatch, gotHash, gotContentType string
	client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		gotIfMatch = r.Header.Get("If-Match")
		gotHash = r.Header.Get("X-Amz-Content-Sha256")
		gotContentType = r.Header.Get("Content-Type")
		w.Header().Set("ETag", `"22222222-2222-4222-8222-222222222222"`)
		v110WriteJSON(w, http.StatusOK, `{"version":1,"revision":"22222222-2222-4222-8222-222222222222","rules":[{"id":"cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}`)
	})
	got, err := client.PutBucketLifecycleHourly(context.Background(), "bfx", "11111111-1111-4111-8111-111111111111", document)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if gotMethod != http.MethodPut || gotPath != "/rustfs/admin/v4/buckets/bfx/lifecycle/hourly" {
		t.Errorf("request = %s %s", gotMethod, gotPath)
	}
	if gotIfMatch != `"11111111-1111-4111-8111-111111111111"` {
		t.Errorf("If-Match = %q", gotIfMatch)
	}
	if gotHash != wantHash {
		t.Errorf("x-amz-content-sha256 = %q, want %q", gotHash, wantHash)
	}
	if gotContentType != "application/json" {
		t.Errorf("Content-Type = %q", gotContentType)
	}
	if got.Revision != "22222222-2222-4222-8222-222222222222" {
		t.Errorf("revision = %q", got.Revision)
	}
}

func TestBucketLifecycleHourlyClientConflictsAndErrors(t *testing.T) {
	doc := `{"version":1,"rules":[]}`
	t.Run("412 is preserved as structured APIError", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusPreconditionFailed, "PreconditionFailed", "stale revision")
		})
		_, err := client.PutBucketLifecycleHourly(context.Background(), "b", "old", doc)
		if err == nil || IsUnsupportedFeature(err) || !IsAPIErrorCode(err, "PreconditionFailed") {
			t.Fatalf("expected PreconditionFailed APIError, got %v", err)
		}
	})

	t.Run("409 HourlyLifecycleUnavailable is preserved", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusConflict, "HourlyLifecycleUnavailable", "peer lacks support")
		})
		_, err := client.PutBucketLifecycleHourly(context.Background(), "b", "rev", doc)
		if err == nil || IsUnsupportedFeature(err) || !IsAPIErrorCode(err, "HourlyLifecycleUnavailable") {
			t.Fatalf("expected HourlyLifecycleUnavailable, got %v", err)
		}
	})

	t.Run("Missing bucket is preserved", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusNotFound, "NoSuchBucket", "gone")
		})
		_, err := client.GetBucketLifecycleHourly(context.Background(), "b")
		if !IsAPIErrorCode(err, "NoSuchBucket") || IsUnsupportedFeature(err) {
			t.Fatalf("expected NoSuchBucket, got %v", err)
		}
	})

	t.Run("501 becomes unsupported feature", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusNotImplemented, "NotImplemented", "no")
		})
		_, err := client.GetBucketLifecycleHourly(context.Background(), "b")
		v110AssertUnsupportedRoute(t, err, "GET/PUT /rustfs/admin/v4/buckets/{bucket}/lifecycle/hourly")
	})

	t.Run("511 becomes unsupported feature naming v4", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUpgradeRequired)
		})
		_, err := client.GetBucketLifecycleHourly(context.Background(), "b")
		var unsupported *UnsupportedFeatureError
		if !asUnsupported(err, &unsupported) || !unsupported.UpgradeRequired || unsupported.APIVersion != "v4" {
			t.Fatalf("expected v4 UpgradeRequired error, got %v", err)
		}
	})

	t.Run("old server is rejected before route", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		_, err := client.GetBucketLifecycleHourly(context.Background(), "b")
		var unsupported *UnsupportedFeatureError
		if !asUnsupported(err, &unsupported) || unsupported.APIVersion != "v4" {
			t.Fatalf("expected unsupported v4 feature, got %v", err)
		}
		if routed.Load() != 0 {
			t.Errorf("route called on old server")
		}
	})

	t.Run("invalid document rejected before request", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.1.0", nil)
		_, err := client.PutBucketLifecycleHourly(context.Background(), "b", "rev", `{"version":1,"rules":[],"extra":true}`)
		if err == nil || !strings.Contains(err.Error(), "unsupported field") {
			t.Fatalf("expected unsupported field error, got %v", err)
		}
		if routed.Load() != 0 {
			t.Errorf("route called for invalid document")
		}
	})
}

func TestNormalizeBucketLifecycleHourlyDocument(t *testing.T) {
	t.Run("strips revision and canonicalizes", func(t *testing.T) {
		got, err := NormalizeBucketLifecycleHourlyDocument(`{"revision":"r","rules":[],"version":1}`)
		if err != nil {
			t.Fatalf("normalize: %v", err)
		}
		if got != `{"version":1,"rules":[]}` {
			t.Errorf("got = %q", got)
		}
	})
	for name, input := range map[string]string{
		"empty":         "",
		"not json":      "not-json",
		"array":         "[]",
		"missing rules": `{"version":1}`,
		"missing ver":   `{"rules":[]}`,
	} {
		if _, err := NormalizeBucketLifecycleHourlyDocument(input); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
