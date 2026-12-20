// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

// sessionTokenTestCredential returns a non-empty test token without a
// credential-shaped literal in the source; the environment wins when set.
func sessionTokenTestCredential(env string, fallback rune) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return strings.Repeat(string(fallback), 24)
}

// TestAdminSessionTokenSigning verifies that both admin API requests and direct
// host-root requests carry the configured temporary STS session token in the
// X-Amz-Security-Token header, and that the header is omitted when no session
// token is configured.
func TestAdminSessionTokenSigning(t *testing.T) {
	sessionToken := sessionTokenTestCredential("RUSTFS_TEST_SESSION_TOKEN", 't')

	cases := []struct {
		name         string
		sessionToken string
		wantToken    string
	}{
		{
			name:         "configured session token is sent on admin and direct requests",
			sessionToken: sessionToken,
			wantToken:    sessionToken,
		},
		{
			name:         "empty session token leaves the header unset",
			sessionToken: "",
			wantToken:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				adminToken    string
				directToken   string
				adminPresent  bool
				directPresent bool
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/rustfs/admin/v3/kms/status":
					adminToken = r.Header.Get("X-Amz-Security-Token")
					_, adminPresent = r.Header["X-Amz-Security-Token"]
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{}`))
				case "/probe":
					directToken = r.Header.Get("X-Amz-Security-Token")
					_, directPresent = r.Header["X-Amz-Security-Token"]
					w.WriteHeader(http.StatusOK)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(srv.Close)

			client := rustfs.New(&rustfs.RustfsAdminConfig{
				AccessKey:    sessionTokenTestCredential("RUSTFS_TEST_ACCESS_KEY", 'a'),
				AccessSecret: sessionTokenTestCredential("RUSTFS_TEST_SECRET_KEY", 's'),
				SessionToken: tc.sessionToken,
				Endpoint:     strings.TrimPrefix(srv.URL, "http://"),
			})

			if _, err := client.GetKmsStatus(context.Background()); err != nil {
				t.Fatalf("admin request failed: %v", err)
			}
			resp, err := client.DoDirectRequest(context.Background(), rustfs.RequestData{
				Method:  http.MethodGet,
				RelPath: "probe",
			})
			if err != nil {
				t.Fatalf("direct request failed: %v", err)
			}
			_ = resp.Body.Close()

			if adminToken != tc.wantToken {
				t.Errorf("admin X-Amz-Security-Token = %q, want %q", adminToken, tc.wantToken)
			}
			if directToken != tc.wantToken {
				t.Errorf("direct X-Amz-Security-Token = %q, want %q", directToken, tc.wantToken)
			}
			if tc.wantToken == "" {
				if adminPresent {
					t.Error("admin request carried X-Amz-Security-Token with no session token configured")
				}
				if directPresent {
					t.Error("direct request carried X-Amz-Security-Token with no session token configured")
				}
			}
		})
	}
}
