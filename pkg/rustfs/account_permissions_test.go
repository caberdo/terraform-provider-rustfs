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

func TestGetAccountPermissions(t *testing.T) {
	const payload = `{"results":[` +
		`{"id":"s3:ListBucket","decision":"allowed"},` +
		`{"id":"put","decision":"unknown","potential":true},` +
		`{"id":"delete","decision":"denied","potential":false},` +
		`{"check":"legacy-check","decision":"unknown","potential":"object-not-bool","future":1},` +
		`{"name":"object-check","decision":"unknown","potential":{"would":"allow"}}` +
		`],"future_top":true}`
	var gotBody string
	var gotHeader http.Header
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v4/account/permissions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		gotHeader = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, payload)
	})

	perms, err := server.client.GetAccountPermissions(context.Background(), []string{"s3:ListBucket", "put", "delete", "legacy", "object"})
	if err != nil {
		t.Fatalf("GetAccountPermissions: %v", err)
	}
	if gotBody != `{"checks":["s3:ListBucket","put","delete","legacy","object"]}` {
		t.Errorf("request body = %s", gotBody)
	}
	if gotHeader.Get("Content-Type") != "application/json" {
		t.Errorf("Content-Type = %q", gotHeader.Get("Content-Type"))
	}
	if perms.RawJSON != payload {
		t.Errorf("RawJSON does not carry the verbatim body")
	}
	if len(perms.Results) != 5 {
		t.Fatalf("results = %d, want 5", len(perms.Results))
	}
	if perms.Results[0].Check != "s3:ListBucket" || perms.Results[0].Decision != "allowed" ||
		perms.Results[0].Potential != nil || perms.Results[0].PotentialJSON != "" {
		t.Errorf("result[0] = %+v", perms.Results[0])
	}
	if perms.Results[1].Check != "put" || perms.Results[1].Decision != "unknown" ||
		perms.Results[1].Potential == nil || !*perms.Results[1].Potential || perms.Results[1].PotentialJSON != "true" {
		t.Errorf("result[1] = %+v", perms.Results[1])
	}
	if perms.Results[2].Potential == nil || *perms.Results[2].Potential || perms.Results[2].PotentialJSON != "false" {
		t.Errorf("result[2] = %+v", perms.Results[2])
	}
	// Upstream 1.1.0 reports potential as an optional boolean. Non-boolean
	// shapes stay in PotentialJSON instead of being silently dropped.
	if perms.Results[3].Check != "legacy-check" || perms.Results[3].Decision != "unknown" ||
		perms.Results[3].Potential != nil || perms.Results[3].PotentialJSON != `"object-not-bool"` {
		t.Errorf("result[3] = %+v", perms.Results[3])
	}
	if perms.Results[4].Check != "object-check" || perms.Results[4].Potential != nil ||
		perms.Results[4].PotentialJSON != `{"would":"allow"}` {
		t.Errorf("result[4] = %+v", perms.Results[4])
	}
}

func TestGetAccountPermissionsEmptyResults(t *testing.T) {
	const payload = `{"results":[]}`
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	})
	perms, err := server.client.GetAccountPermissions(context.Background(), nil)
	if err != nil {
		t.Fatalf("GetAccountPermissions: %v", err)
	}
	if len(perms.Results) != 0 || perms.RawJSON != payload {
		t.Errorf("perms = %+v", perms)
	}
	call := server.callsTo(http.MethodPost, "/rustfs/admin/v4/account/permissions")
	if len(call) != 1 || call[0].Body != `{"checks":[]}` {
		t.Errorf("request = %+v, want empty checks array body", call)
	}
}

func TestGetAccountPermissionsMissingResults(t *testing.T) {
	for _, payload := range []string{`{}`, `{"checks":[]}`, `{"results":null}`, `{"results":{}}`} {
		t.Run(payload, func(t *testing.T) {
			server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, payload)
			})
			if _, err := server.client.GetAccountPermissions(context.Background(), []string{"s3:ListBucket"}); err == nil {
				t.Fatalf("payload %s: expected a decode error for missing/invalid results", payload)
			}
		})
	}
}

func TestGetAccountPermissionsUnsupported(t *testing.T) {
	t.Run("511 Upgrade Required names v4 and 1.1.0", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUpgradeRequired)
		})
		_, err := server.client.GetAccountPermissions(context.Background(), []string{"s3:ListBucket"})
		var unsupported *rustfs.UnsupportedFeatureError
		if !errors.As(err, &unsupported) {
			t.Fatalf("err = %v (%T), want *UnsupportedFeatureError", err, err)
		}
		if !unsupported.UpgradeRequired || unsupported.APIVersion != "v4" || unsupported.Route != "POST /rustfs/admin/v4/account/permissions" {
			t.Errorf("unsupported = %+v", unsupported)
		}
		message := err.Error()
		for _, want := range []string{"v4", "RustFS 1.1.0", "POST /rustfs/admin/v4/account/permissions"} {
			if !strings.Contains(message, want) {
				t.Errorf("message %q does not contain %q", message, want)
			}
		}
	})

	t.Run("501 NotImplemented names the route and minimum version", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = io.WriteString(w, notImplementedBody)
		})
		_, err := server.client.GetAccountPermissions(context.Background(), []string{"s3:ListBucket"})
		var unsupported *rustfs.UnsupportedFeatureError
		if !errors.As(err, &unsupported) || unsupported.MinVersion == nil || unsupported.MinVersion.String() != "1.1.0" {
			t.Fatalf("err = %v, want version-aware UnsupportedFeatureError", err)
		}
	})

	t.Run("403 AccessDenied stays structured", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, s3XML("AccessDenied", "credential lacks permission"))
		})
		_, err := server.client.GetAccountPermissions(context.Background(), []string{"s3:ListBucket"})
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "AccessDenied" || apiErr.StatusCode != http.StatusForbidden {
			t.Fatalf("err = %v, want structured AccessDenied", err)
		}
		if rustfs.IsUnsupportedFeature(err) {
			t.Error("403 must not be reported as unsupported")
		}
	})

	t.Run("version gate skips the request on 1.0.3", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.0.3", func(w http.ResponseWriter, r *http.Request) {
			t.Error("v4 route must not be called on 1.0.3")
			w.WriteHeader(http.StatusInternalServerError)
		})
		_, err := server.client.GetAccountPermissions(context.Background(), []string{"s3:ListBucket"})
		var unsupported *rustfs.UnsupportedFeatureError
		if !errors.As(err, &unsupported) || unsupported.ServerVersion != "1.0.3" || unsupported.APIVersion != "v4" {
			t.Fatalf("err = %v, want v4 version-gated error", err)
		}
		if len(server.callsTo(http.MethodPost, "/rustfs/admin/v4/account/permissions")) != 0 {
			t.Error("POST route was called despite the version gate")
		}
	})
}

func TestGetAccountPermissionsDecodeError(t *testing.T) {
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{not json`)
	})
	if _, err := server.client.GetAccountPermissions(context.Background(), []string{"s3:ListBucket"}); err == nil {
		t.Fatal("expected a decode error")
	}
}

func TestFeatureAccountPermissionsSpec(t *testing.T) {
	if got, want := rustfs.FeatureAccountPermissions.Route(), "POST /rustfs/admin/v4/account/permissions"; got != want {
		t.Errorf("route = %q, want %q", got, want)
	}
}
