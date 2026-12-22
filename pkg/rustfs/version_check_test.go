// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

func TestGetVersionCheck(t *testing.T) {
	const payload = `{"current_version":"1.1.0","latest_version":"1.1.1","update_available":true,"future":{"notes":"kept"}}`
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, payload)
	})

	check, err := server.client.GetVersionCheck(context.Background())
	if err != nil {
		t.Fatalf("GetVersionCheck: %v", err)
	}
	calls := server.callsTo(http.MethodGet, "/rustfs/admin/v3/version-check")
	if len(calls) != 1 {
		t.Fatalf("version-check calls = %d, want 1", len(calls))
	}
	if check.CurrentVersion == nil || *check.CurrentVersion != "1.1.0" ||
		check.LatestVersion == nil || *check.LatestVersion != "1.1.1" ||
		check.UpdateAvailable == nil || !*check.UpdateAvailable {
		t.Errorf("check = %+v", check)
	}
	if check.RawJSON != payload {
		t.Errorf("RawJSON = %q, want the verbatim body", check.RawJSON)
	}
}

func TestGetVersionCheckOptionalOmissions(t *testing.T) {
	cases := []struct {
		name    string
		payload string
	}{
		{name: "null latest", payload: `{"current_version":"1.1.0","latest_version":null,"update_available":false}`},
		{name: "missing latest", payload: `{"current_version":"1.1.0","update_available":false}`},
		{name: "omitted update_available", payload: `{"current_version":"1.1.0","latest_version":"1.2.0"}`},
		{name: "omitted current_version", payload: `{"latest_version":"1.2.0","update_available":false}`},
		{name: "empty object", payload: `{}`},
		{name: "explicit nulls", payload: `{"current_version":null,"latest_version":null,"update_available":null}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, tc.payload)
			})
			check, err := server.client.GetVersionCheck(context.Background())
			if err != nil {
				t.Fatalf("GetVersionCheck: %v", err)
			}
			if check.RawJSON != tc.payload {
				t.Errorf("RawJSON = %q", check.RawJSON)
			}
			switch tc.name {
			case "null latest", "missing latest":
				if check.LatestVersion != nil {
					t.Errorf("LatestVersion = %q, want nil", *check.LatestVersion)
				}
				if check.UpdateAvailable == nil || *check.UpdateAvailable {
					t.Errorf("UpdateAvailable = %v, want false", check.UpdateAvailable)
				}
			case "omitted update_available":
				if check.UpdateAvailable != nil {
					t.Errorf("UpdateAvailable = %v, want nil for omitted field", *check.UpdateAvailable)
				}
			case "omitted current_version":
				if check.CurrentVersion != nil {
					t.Errorf("CurrentVersion = %q, want nil for omitted field", *check.CurrentVersion)
				}
			case "empty object", "explicit nulls":
				if check.CurrentVersion != nil || check.LatestVersion != nil || check.UpdateAvailable != nil {
					t.Errorf("check = %+v, want all nil", check)
				}
			}
		})
	}
}

func TestGetVersionCheckUnsupported(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "501 not implemented", status: http.StatusNotImplemented, body: notImplementedBody},
		{name: "bare 404", status: http.StatusNotFound, body: "not here"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			_, err := server.client.GetVersionCheck(context.Background())
			var unsupported *rustfs.UnsupportedFeatureError
			if !errors.As(err, &unsupported) {
				t.Fatalf("err = %v (%T), want *UnsupportedFeatureError", err, err)
			}
			if unsupported.Feature != rustfs.FeatureVersionCheck || unsupported.Route != "GET /rustfs/admin/v3/version-check" {
				t.Errorf("unsupported = %+v", unsupported)
			}
			if unsupported.MinVersion == nil || unsupported.MinVersion.String() != "1.1.0" || unsupported.ServerVersion != "1.1.0" {
				t.Errorf("unsupported version = %+v", unsupported)
			}
		})
	}
}

func TestGetVersionCheckStructuredErrorPreserved(t *testing.T) {
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, s3XML("AccessDenied", "admin:ServerInfo required"))
	})
	_, err := server.client.GetVersionCheck(context.Background())
	var apiErr *rustfs.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden || apiErr.Code != "AccessDenied" {
		t.Fatalf("err = %v, want structured 403 AccessDenied", err)
	}
	if rustfs.IsUnsupportedFeature(err) {
		t.Error("a 403 must not be reported as an unsupported feature")
	}
}

func TestGetVersionCheckDecodeError(t *testing.T) {
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{not json`)
	})
	if _, err := server.client.GetVersionCheck(context.Background()); err == nil {
		t.Fatal("expected a decode error")
	}
}

func TestGetVersionCheckRequires110(t *testing.T) {
	server := newFeatureRouteServer(t, "1.0.5", func(w http.ResponseWriter, r *http.Request) {
		t.Error("the version-check route must not be called on 1.0.5")
		w.WriteHeader(http.StatusInternalServerError)
	})
	_, err := server.client.GetVersionCheck(context.Background())
	var unsupported *rustfs.UnsupportedFeatureError
	if !errors.As(err, &unsupported) || unsupported.Feature != rustfs.FeatureVersionCheck {
		t.Fatalf("err = %v, want version-gated UnsupportedFeatureError", err)
	}
	if len(server.callsTo(http.MethodGet, "/rustfs/admin/v3/version-check")) != 0 {
		t.Error("version-check route was called despite the version gate")
	}
}

func TestFeatureVersionCheckSpec(t *testing.T) {
	if got, want := rustfs.FeatureVersionCheck.Route(), "GET /rustfs/admin/v3/version-check"; got != want {
		t.Errorf("route = %q, want %q", got, want)
	}
}

func s3XML(code, message string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><Error><Code>` + code + `</Code><Message>` + message + `</Message></Error>`
}
