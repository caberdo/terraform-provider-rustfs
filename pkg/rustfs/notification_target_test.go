// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newNotificationTargetTestServer(t *testing.T, handler http.HandlerFunc) *RustfsAdmin {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := New(&RustfsAdminConfig{
		AccessKey:        "admin",
		AccessSecret:     "secret",
		Endpoint:         strings.TrimPrefix(srv.URL, "http://"),
		RetryMaxAttempts: 1,
	})
	return &c
}

func TestListNotificationTargets(t *testing.T) {
	client := newNotificationTargetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/rustfs/admin/v3/target/list" {
			t.Errorf("wrong path: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"notify_enabled":true,"notification_endpoints":[{"account_id":"primary","service":"amqp","status":"online","health_state":"online","health_reason":"reachable","source":"persisted"}]}`))
	})
	targets, err := client.ListNotificationTargets(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(targets) != 1 {
		t.Fatalf("expected 1 target, got %d", len(targets))
	}
	target := targets[0]
	if target.AccountID != "primary" || target.Service != "amqp" {
		t.Errorf("wrong target: %+v", target)
	}
	if target.Status != "online" || target.HealthState != "online" {
		t.Errorf("wrong target metadata: %+v", target)
	}
	if target.HealthReason != "reachable" || target.Source != "persisted" {
		t.Errorf("wrong target metadata: %+v", target)
	}
}

func TestSetNotificationTarget(t *testing.T) {
	client := newNotificationTargetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("expected PUT, got %s", r.Method)
		}
		if r.URL.Path != "/rustfs/admin/v3/target/amqp/primary" {
			t.Errorf("wrong path: %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		want := `{"key_values":[{"key":"url","value":"amqps://mq:5671/"},{"key":"enable","value":"on"}]}`
		if string(body) != want {
			t.Errorf("wrong body: %s", string(body))
		}
		w.WriteHeader(http.StatusOK)
	})
	err := client.SetNotificationTarget(context.Background(), "amqp", "primary", []TargetKeyValue{
		{Key: "url", Value: "amqps://mq:5671/"},
		{Key: "enable", Value: "on"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestResetNotificationTarget(t *testing.T) {
	var paths []string
	client := newNotificationTargetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rustfs/admin/v3/healthinfo":
			_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rustfs/admin/v3/target/amqp/primary":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	if err := client.ResetNotificationTarget(context.Background(), "amqp", "primary"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(paths) != 2 || !strings.Contains(paths[1], "DELETE /rustfs/admin/v3/target/amqp/primary") {
		t.Fatalf("requests = %v, want health probe then canonical target delete", paths)
	}
}

func TestResetNotificationTargetLegacyFallback(t *testing.T) {
	var paths []string
	client := newNotificationTargetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rustfs/admin/v3/healthinfo":
			_, _ = w.Write([]byte(`{"version":"refs/tags/1.0.5"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rustfs/admin/v3/target/amqp/primary/reset":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	if err := client.ResetNotificationTarget(context.Background(), "amqp", "primary"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(paths) != 2 || !strings.HasSuffix(paths[1], "/reset") {
		t.Fatalf("requests = %v, want health probe then legacy reset", paths)
	}
}

func TestResetNotificationTargetUnknownVersionFallsBack(t *testing.T) {
	var paths []string
	client := newNotificationTargetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rustfs/admin/v3/healthinfo":
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodDelete && r.URL.Path == "/rustfs/admin/v3/target/amqp/primary/reset":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	if err := client.ResetNotificationTarget(context.Background(), "amqp", "primary"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(paths) == 0 || !strings.HasSuffix(paths[len(paths)-1], "/reset") {
		t.Fatalf("requests = %v, want legacy reset without a canonical attempt", paths)
	}
	for _, req := range paths {
		if strings.HasSuffix(req, "DELETE /rustfs/admin/v3/target/amqp/primary") {
			t.Errorf("canonical delete was attempted despite an unknown version: %v", paths)
		}
	}
}

func TestResetNotificationTargetCanonicalUnsupportedFallsBack(t *testing.T) {
	var paths []string
	client := newNotificationTargetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rustfs/admin/v3/healthinfo":
			_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rustfs/admin/v3/target/amqp/primary":
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = w.Write([]byte(`<Error><Code>NotImplemented</Code><Message>not implemented</Message></Error>`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rustfs/admin/v3/target/amqp/primary/reset":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	if err := client.ResetNotificationTarget(context.Background(), "amqp", "primary"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(paths) != 3 || !strings.HasSuffix(paths[2], "/reset") {
		t.Fatalf("requests = %v, want canonical 501 then legacy reset", paths)
	}
}

func TestResetNotificationTargetCanonicalErrorNotHidden(t *testing.T) {
	client := newNotificationTargetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/rustfs/admin/v3/healthinfo" {
			_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`<Error><Code>InvalidRequest</Code><Message>notify module is disabled</Message></Error>`))
	})
	err := client.ResetNotificationTarget(context.Background(), "amqp", "primary")
	if err == nil || !strings.Contains(err.Error(), "notify module is disabled") {
		t.Fatalf("err = %v, want the structured server error", err)
	}
}

func TestResetNotificationTargetMissingTargetNotFoundIsIdempotent(t *testing.T) {
	for _, code := range []string{"NoSuchTarget", "TargetNotFound", "NoSuchNotificationTarget"} {
		t.Run(code, func(t *testing.T) {
			client := newNotificationTargetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/rustfs/admin/v3/healthinfo" {
					_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
					return
				}
				if strings.HasSuffix(r.URL.Path, "/reset") {
					t.Error("canonical missing-target NotFound must not fall back to /reset")
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`<Error><Code>` + code + `</Code><Message>target not found</Message></Error>`))
			})
			if err := client.ResetNotificationTarget(context.Background(), "amqp", "gone"); err != nil {
				t.Fatalf("ResetNotificationTarget(%s) = %v, want nil", code, err)
			}
		})
	}
}

func TestResetNotificationTargetOtherNotFoundIsReported(t *testing.T) {
	client := newNotificationTargetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/rustfs/admin/v3/healthinfo" {
			_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`<Error><Code>AccessDenied</Code><Message>no access</Message></Error>`))
	})
	if err := client.ResetNotificationTarget(context.Background(), "amqp", "primary"); !strings.Contains(errString(err), "no access") {
		t.Fatalf("err = %v, want structured non-missing NotFound error", err)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestResetNotificationTargetEscapesSegments(t *testing.T) {
	var requestPath string
	client := newNotificationTargetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/healthinfo") {
			_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
			return
		}
		requestPath = r.URL.EscapedPath()
		w.WriteHeader(http.StatusOK)
	})
	if err := client.ResetNotificationTarget(context.Background(), "notify webhook", "my target"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(requestPath, "notify%20webhook/my%20target") {
		t.Errorf("escaped path = %q", requestPath)
	}
}
