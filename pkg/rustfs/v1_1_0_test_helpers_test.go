// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// newVersionedAdmin serves a fixed healthinfo version and delegates every other
// request to handler. It returns the client and a count of non-healthinfo
// requests so a version-gated test can prove the route was never called.
func v110NewVersionedAdmin(t *testing.T, version string, handler http.HandlerFunc) (RustfsAdmin, *atomic.Int32) {
	t.Helper()
	var routed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/rustfs/admin/v3/healthinfo") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"`+version+`"}`)
			return
		}
		routed.Add(1)
		if handler != nil {
			handler(w, r)
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	client := New(&RustfsAdminConfig{
		AccessKey:        "unit-test-access-key",
		AccessSecret:     "unit-test-secret-key",
		Endpoint:         strings.TrimPrefix(srv.URL, "http://"),
		RetryMaxAttempts: 1,
	})
	return client, &routed
}

func v110WriteJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func v110WriteAdminError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<Error><Code>`+code+`</Code><Message>`+message+`</Message></Error>`)
}

func v110AssertUnsupportedRoute(t *testing.T, err error, route string) {
	t.Helper()
	var unsupported *UnsupportedFeatureError
	if !asUnsupported(err, &unsupported) {
		t.Fatalf("expected *UnsupportedFeatureError, got %T: %v", err, err)
	}
	if unsupported.Route != route {
		t.Errorf("route = %q, want %q", unsupported.Route, route)
	}
	if unsupported.MinVersion == nil || unsupported.MinVersion.String() != "1.1.0" {
		t.Errorf("min version = %v, want 1.1.0", unsupported.MinVersion)
	}
	if !strings.Contains(err.Error(), "1.1.0") {
		t.Errorf("diagnostic %q does not name 1.1.0", err.Error())
	}
}

func asUnsupported(err error, target **UnsupportedFeatureError) bool {
	return errors.As(err, target)
}

func v110DecodeJSONBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode body %q: %v", raw, err)
	}
	return body
}

func TestV110HelpersCompile(t *testing.T) {
	client, routed := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s", r.Method)
		}
		_, _ = io.WriteString(w, `{}`)
	})
	if err := client.CheckFeature(context.Background(), FeatureStorageUnits); err != nil {
		t.Fatalf("CheckFeature: %v", err)
	}
	if routed.Load() != 0 {
		t.Errorf("routed = %d, want 0", routed.Load())
	}
}
