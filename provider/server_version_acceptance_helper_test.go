// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

func isolateAcceptanceServerVersionCache(t *testing.T) {
	t.Helper()
	resetAcceptanceServerVersionCache()
	t.Cleanup(resetAcceptanceServerVersionCache)
}

func TestAcceptanceServerVersionSkipReason(t *testing.T) {
	want := rustfs.Version{Major: 1, Minor: 1, Patch: 0}
	cases := []struct {
		name       string
		version    rustfs.Version
		raw        string
		err        error
		wantEmpty  bool
		wantDetail []string
	}{
		{
			name:       "older release skips with raw version quoted",
			version:    rustfs.Version{Major: 1, Minor: 0, Patch: 7},
			raw:        "refs/tags/1.0.7",
			wantDetail: []string{"RustFS server reports 1.0.7", `"refs/tags/1.0.7"`, "requires RustFS 1.1.0 or later"},
		},
		{
			name:       "prerelease before minimum skips",
			version:    rustfs.Version{Major: 1, Minor: 1, Patch: 0, Prerelease: "rc.1"},
			raw:        "refs/tags/1.1.0-rc.1",
			wantDetail: []string{"1.1.0-rc.1", `"refs/tags/1.1.0-rc.1"`, "requires RustFS 1.1.0 or later"},
		},
		{
			name:      "equal version runs",
			version:   rustfs.Version{Major: 1, Minor: 1, Patch: 0},
			raw:       "refs/tags/1.1.0",
			wantEmpty: true,
		},
		{
			name:      "newer version runs",
			version:   rustfs.Version{Major: 1, Minor: 2, Patch: 0},
			raw:       "1.2.0",
			wantEmpty: true,
		},
		{
			name:       "unparseable version skips with parse error and raw value",
			raw:        "nightly",
			err:        errors.New("unparseable server version"),
			wantDetail: []string{"unparseable version", `"nightly"`, "unparseable server version", "requires RustFS 1.1.0 or later"},
		},
		{
			name:       "failed version read skips with the read error",
			err:        errors.New("connection refused"),
			wantDetail: []string{"could not be determined", "connection refused", "requires RustFS 1.1.0 or later"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reason := acceptanceServerVersionSkipReason(tc.version, tc.raw, tc.err, want)
			if tc.wantEmpty {
				if reason != "" {
					t.Fatalf("skip reason = %q, want empty", reason)
				}
				return
			}
			if reason == "" {
				t.Fatal("expected a skip reason")
			}
			for _, detail := range tc.wantDetail {
				if !strings.Contains(reason, detail) {
					t.Errorf("skip reason %q does not contain %q", reason, detail)
				}
			}
			if tc.err != nil && strings.Contains(reason, `reported "":`) {
				t.Errorf("failed read reason %q uses the old misleading reported-empty wording", reason)
			}
		})
	}
}

func TestAcceptanceServerVersionHelperCachesVersion(t *testing.T) {
	isolateAcceptanceServerVersionCache(t)

	var healthChecks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rustfs/admin/v3/healthinfo" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		healthChecks.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"version":"refs/tags/1.1.0"}`)
	}))
	t.Cleanup(srv.Close)

	t.Setenv("TF_ACC", "1")
	t.Setenv("RUSTFS_ENDPOINT", strings.TrimPrefix(srv.URL, "http://"))
	t.Setenv("RUSTFS_USER", "test-user")
	t.Setenv("RUSTFS_SECRET", "test-secret")

	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 0, Patch: 0})
	if healthChecks.Load() != 1 {
		t.Fatalf("healthinfo requests = %d, want 1 across repeated helper calls", healthChecks.Load())
	}
	version, raw, err := cachedAcceptanceServerVersion()
	if err != nil || version.String() != "1.1.0" || raw != "refs/tags/1.1.0" {
		t.Errorf("cached version/raw/err = %s/%q/%v", version, raw, err)
	}
	if healthChecks.Load() != 1 {
		t.Errorf("healthinfo requests after cache read = %d, want 1", healthChecks.Load())
	}
}

func TestCachedAcceptanceServerVersionRetriesFailedReadAndCachesParseError(t *testing.T) {
	t.Run("failed read is not cached", func(t *testing.T) {
		isolateAcceptanceServerVersionCache(t)

		var healthChecks atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if healthChecks.Add(1) == 1 {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>probe denied</Message></Error>`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"refs/tags/1.1.0"}`)
		}))
		t.Cleanup(srv.Close)

		t.Setenv("TF_ACC", "1")
		t.Setenv("RUSTFS_ENDPOINT", strings.TrimPrefix(srv.URL, "http://"))
		t.Setenv("RUSTFS_USER", "test-user")
		t.Setenv("RUSTFS_SECRET", "test-secret")

		_, raw, err := cachedAcceptanceServerVersion()
		if err == nil || raw != "" || !strings.Contains(err.Error(), "AccessDenied") {
			t.Fatalf("first read = raw %q err %v, want AccessDenied with empty raw", raw, err)
		}
		version, raw, err := cachedAcceptanceServerVersion()
		if err != nil || version.String() != "1.1.0" || raw != "refs/tags/1.1.0" {
			t.Fatalf("second read = %s/%q/%v, want 1.1.0/refs/tags/1.1.0/nil", version, raw, err)
		}
		if _, _, err := cachedAcceptanceServerVersion(); err != nil {
			t.Fatalf("third read = %v", err)
		}
		if healthChecks.Load() != 2 {
			t.Errorf("healthinfo requests = %d, want 2 (failed read retried, successful read cached)", healthChecks.Load())
		}
	})

	t.Run("unparseable raw version is cached", func(t *testing.T) {
		isolateAcceptanceServerVersionCache(t)

		var healthChecks atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			healthChecks.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"nightly"}`)
		}))
		t.Cleanup(srv.Close)

		t.Setenv("TF_ACC", "1")
		t.Setenv("RUSTFS_ENDPOINT", strings.TrimPrefix(srv.URL, "http://"))
		t.Setenv("RUSTFS_USER", "test-user")
		t.Setenv("RUSTFS_SECRET", "test-secret")

		for i := 0; i < 2; i++ {
			_, raw, err := cachedAcceptanceServerVersion()
			if err == nil || raw != "nightly" {
				t.Fatalf("call %d = raw %q err %v, want nightly and a parse error", i, raw, err)
			}
		}
		if healthChecks.Load() != 1 {
			t.Errorf("healthinfo requests = %d, want 1 (parse error result cached)", healthChecks.Load())
		}
	})
}
