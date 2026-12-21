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
	"sync/atomic"
	"testing"
	"time"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

func newVersionedTestAdmin(t *testing.T, handler http.HandlerFunc) (*rustfs.RustfsAdmin, *atomic.Int32) {
	t.Helper()
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	client := rustfs.New(&rustfs.RustfsAdminConfig{
		AccessKey:        "unit-test-access-key",
		AccessSecret:     "unit-test-secret-key",
		Endpoint:         endpointOf(srv),
		RetryMaxAttempts: 1,
	})
	return &client, &count
}

func versionJSON(version string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"version":"`+version+`"}`)
	}
}

func TestCheckFeatureVersionGate(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		wantErr     bool
		wantServer  string
		wantMessage string
	}{
		{name: "older release", raw: "refs/tags/1.0.7", wantErr: true, wantServer: "1.0.7", wantMessage: "RustFS 1.0.7"},
		{name: "prerelease before minimum", raw: "refs/tags/1.1.0-rc.1", wantErr: true, wantServer: "1.1.0-rc.1", wantMessage: "RustFS 1.1.0-rc.1"},
		{name: "equal release", raw: "refs/tags/1.1.0"},
		{name: "newer patch", raw: "1.1.1"},
		{name: "newer minor", raw: "1.2.0"},
		{name: "unparseable version makes no claim", raw: "nightly"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, count := newVersionedTestAdmin(t, versionJSON(tc.raw))
			err := client.CheckFeature(context.Background(), rustfs.FeatureBucketDurabilityFileSync)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("CheckFeature = %v, want nil", err)
				}
				if count.Load() != 1 {
					t.Errorf("healthinfo requests = %d, want 1", count.Load())
				}
				return
			}

			if err == nil {
				t.Fatal("expected an unsupported-feature error")
			}
			var unsupported *rustfs.UnsupportedFeatureError
			if !errors.As(err, &unsupported) {
				t.Fatalf("expected *UnsupportedFeatureError, got %T: %v", err, err)
			}
			if unsupported.Feature != rustfs.FeatureBucketDurabilityFileSync {
				t.Errorf("feature = %q", unsupported.Feature)
			}
			if want := "PUT /rustfs/admin/v3/bucket-durability/{bucket}"; unsupported.Route != want {
				t.Errorf("route = %q, want %q", unsupported.Route, want)
			}
			if unsupported.APIVersion != "v3" {
				t.Errorf("API version = %q, want v3", unsupported.APIVersion)
			}
			if unsupported.ServerVersion != tc.wantServer {
				t.Errorf("server version = %q, want %q", unsupported.ServerVersion, tc.wantServer)
			}
			if unsupported.MinVersion == nil || unsupported.MinVersion.String() != "1.1.0" {
				t.Errorf("minimum version = %v, want 1.1.0", unsupported.MinVersion)
			}
			if unsupported.UpgradeRequired {
				t.Error("a version gate must not report UpgradeRequired")
			}
			message := err.Error()
			for _, want := range []string{tc.wantMessage, "PUT /rustfs/admin/v3/bucket-durability/{bucket}", "requires RustFS 1.1.0 or later"} {
				if !strings.Contains(message, want) {
					t.Errorf("message %q does not contain %q", message, want)
				}
			}
			if count.Load() != 1 {
				t.Errorf("healthinfo requests = %d, want 1", count.Load())
			}
		})
	}
}

func TestCheckFeatureNilMinVersionMakesNoRequest(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		count.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	client := rustfs.New(&rustfs.RustfsAdminConfig{Endpoint: endpointOf(srv), RetryMaxAttempts: 1})

	// FeatureMetrics registers no minVersion: the check cannot make a claim.
	if err := client.CheckFeature(context.Background(), rustfs.FeatureMetrics); err != nil {
		t.Fatalf("CheckFeature(FeatureMetrics) = %v, want nil", err)
	}
	if count.Load() != 0 {
		t.Errorf("healthinfo requests = %d, want 0", count.Load())
	}
}

func TestCheckFeatureAdminV4Version(t *testing.T) {
	client, _ := newVersionedTestAdmin(t, versionJSON("refs/tags/1.0.2"))
	err := client.CheckFeature(context.Background(), rustfs.FeatureRuntimeCapabilities)
	var unsupported *rustfs.UnsupportedFeatureError
	if !errors.As(err, &unsupported) {
		t.Fatalf("expected *UnsupportedFeatureError, got %v", err)
	}
	if unsupported.APIVersion != "v4" {
		t.Errorf("API version = %q, want v4", unsupported.APIVersion)
	}
	if unsupported.Route != "GET /rustfs/admin/v4/runtime/capabilities" {
		t.Errorf("route = %q", unsupported.Route)
	}
	if unsupported.MinVersion == nil || unsupported.MinVersion.String() != "1.0.3" {
		t.Errorf("minimum version = %v, want 1.0.3", unsupported.MinVersion)
	}
	if unsupported.ServerVersion != "1.0.2" {
		t.Errorf("server version = %q, want 1.0.2", unsupported.ServerVersion)
	}

	okClient, _ := newVersionedTestAdmin(t, versionJSON("refs/tags/1.0.3"))
	if err := okClient.CheckFeature(context.Background(), rustfs.FeatureRuntimeCapabilities); err != nil {
		t.Errorf("CheckFeature on 1.0.3 = %v, want nil", err)
	}
}

func TestCheckFeatureCachesConcurrentCopies(t *testing.T) {
	client, count := newVersionedTestAdmin(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(5 * time.Millisecond)
		versionJSON("refs/tags/1.0.7")(w, nil)
	})

	// Copy the value client before any call: copies must share one cache.
	copies := make([]rustfs.RustfsAdmin, 8)
	for i := range copies {
		copies[i] = *client
	}

	const goroutines = 24
	var wg sync.WaitGroup
	failures := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			copied := copies[i%len(copies)]
			if i%2 == 0 {
				err := copied.CheckFeature(context.Background(), rustfs.FeatureBucketDurabilityFileSync)
				var unsupported *rustfs.UnsupportedFeatureError
				if !errors.As(err, &unsupported) || unsupported.ServerVersion != "1.0.7" {
					failures <- err
				}
				return
			}
			version, raw, err := copied.ServerVersion(context.Background())
			if err != nil || raw != "refs/tags/1.0.7" || version.String() != "1.0.7" {
				failures <- err
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Errorf("concurrent call failed: %v", err)
	}
	if count.Load() != 1 {
		t.Errorf("healthinfo requests across copied clients = %d, want 1", count.Load())
	}

	// A separately constructed client owns its own cache.
	other := rustfs.New(&rustfs.RustfsAdminConfig{
		Endpoint:         client.Endpoint(),
		AccessKey:        "unit-test-access-key",
		AccessSecret:     "unit-test-secret-key",
		RetryMaxAttempts: 1,
	})
	if err := other.CheckFeature(context.Background(), rustfs.FeatureBucketDurabilityFileSync); err == nil {
		t.Error("expected a version error from the second client")
	}
	if count.Load() != 2 {
		t.Errorf("healthinfo requests after a second client = %d, want 2", count.Load())
	}
}

func TestCheckFeatureDoesNotCacheHealthinfoFailure(t *testing.T) {
	var attempts atomic.Int32
	client, _ := newVersionedTestAdmin(t, func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `<Error><Code>InternalError</Code><Message>boom</Message></Error>`)
			return
		}
		versionJSON("refs/tags/1.0.7")(w, nil)
	})

	// The first read fails: CheckFeature makes no proactive claim.
	if err := client.CheckFeature(context.Background(), rustfs.FeatureBucketDurabilityFileSync); err != nil {
		t.Fatalf("CheckFeature after a failed healthinfo read = %v, want nil", err)
	}
	// The next call retries the read and now sees the old server.
	if err := client.CheckFeature(context.Background(), rustfs.FeatureBucketDurabilityFileSync); !rustfs.IsUnsupportedFeature(err) {
		t.Fatalf("CheckFeature after recovery = %v, want UnsupportedFeatureError", err)
	}
	// The successful result is cached.
	if err := client.CheckFeature(context.Background(), rustfs.FeatureBucketDurabilityFileSync); !rustfs.IsUnsupportedFeature(err) {
		t.Fatalf("cached CheckFeature = %v, want UnsupportedFeatureError", err)
	}
	if attempts.Load() != 2 {
		t.Errorf("healthinfo attempts = %d, want 2 (failure retried once, then cached)", attempts.Load())
	}
}

func TestServerVersionCachesUnparseableRaw(t *testing.T) {
	client, count := newVersionedTestAdmin(t, versionJSON("nightly"))
	for i := 0; i < 2; i++ {
		version, raw, err := client.ServerVersion(context.Background())
		if err == nil {
			t.Error("expected a parse error")
		}
		if raw != "nightly" {
			t.Errorf("call %d raw = %q, want nightly", i, raw)
		}
		if version.String() != "0.0.0" {
			t.Errorf("call %d version = %s, want zero version", i, version)
		}
	}
	if count.Load() != 1 {
		t.Errorf("healthinfo requests = %d, want 1", count.Load())
	}
}
