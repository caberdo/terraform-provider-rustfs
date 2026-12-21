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

func TestRepairLegacyReplicationMetadata(t *testing.T) {
	const payload = `{"status":"completed","outcome":"repaired","future":true}`
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/replication/legacy-metadata" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, payload)
	})
	dryRun := true
	result, err := server.client.RepairLegacyReplicationMetadata(context.Background(), rustfs.ReplicationMetadataRepairRequest{
		DryRun: &dryRun,
		Prefix: "logs/",
	})
	if err != nil {
		t.Fatalf("RepairLegacyReplicationMetadata: %v", err)
	}
	calls := server.callsTo(http.MethodPost, "/rustfs/admin/v3/replication/legacy-metadata")
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if calls[0].Body != `{"dry_run":true,"prefix":"logs/"}` {
		t.Errorf("body = %s", calls[0].Body)
	}
	if result.Status != "completed" || result.Outcome != "repaired" || result.RawJSON != payload {
		t.Errorf("result = %+v", result)
	}
}

func TestRepairReplicaTagsAndMetadata(t *testing.T) {
	const versionID = "4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b"
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rustfs/admin/v3/replication/replica-tags/photos":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{}` {
				t.Errorf("unset optional fields must be omitted, body = %s", body)
			}
			w.Header().Set("X-Amz-Version-Id", versionID)
			w.WriteHeader(http.StatusOK)
		case "/rustfs/admin/v3/replication/replica-metadata/my photos":
			w.Header().Set("X-Amz-Version-Id", versionID)
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected path %s", r.URL.EscapedPath())
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	result, err := server.client.RepairReplicaTags(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{})
	if err != nil {
		t.Fatalf("RepairReplicaTags: %v", err)
	}
	if result.RawJSON != "" || result.VersionID != versionID {
		t.Errorf("tags result = %+v", result)
	}
	result, err = server.client.RepairReplicaMetadata(context.Background(), "my photos", rustfs.ReplicationMetadataRepairRequest{})
	if err != nil {
		t.Fatalf("RepairReplicaMetadata returned: %v", err)
	}
	if result.VersionID != versionID {
		t.Errorf("metadata result = %+v", result)
	}

	// Failed body-marshal-like path is covered by encoding safety; check the
	// snake_case / camelCase result decoder directly through a JSON response.
	jobServer := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"jobId":"job-1","state":"queued","result":"accepted"}`)
	})
	job, err := jobServer.client.RepairReplicaTags(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{})
	if err != nil {
		t.Fatalf("RepairReplicaTags job: %v", err)
	}
	if job.JobID != "job-1" || job.Status != "queued" || job.Outcome != "accepted" {
		t.Errorf("job result = %+v", job)
	}
}

func TestGetLegacyReplicationMetadata(t *testing.T) {
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/rustfs/admin/v3/replication/legacy-metadata" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"source_version_id":"v1","version_identity":"source_version"}`)
	})
	result, err := server.client.GetLegacyReplicationMetadata(context.Background())
	if err != nil {
		t.Fatalf("GetLegacyReplicationMetadata: %v", err)
	}
	if result.RawJSON == "" {
		t.Error("RawJSON was not preserved")
	}
}

func TestReplicationMetadataRepairErrors(t *testing.T) {
	t.Run("501 is version-aware unsupported", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = io.WriteString(w, notImplementedBody)
		})
		_, err := server.client.RepairReplicaMetadata(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{})
		var unsupported *rustfs.UnsupportedFeatureError
		if !errors.As(err, &unsupported) || unsupported.Feature != rustfs.FeatureReplicationReplicaMetadataRepair {
			t.Fatalf("err = %v, want unsupported replica metadata repair", err)
		}
		if unsupported.Route != "POST /rustfs/admin/v3/replication/replica-metadata/{bucket}" {
			t.Errorf("route = %q", unsupported.Route)
		}
	})

	t.Run("structured errors preserved", func(t *testing.T) {
		for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusInternalServerError} {
			server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, s3XML("StructuredError", "detail"))
			})
			_, err := server.client.RepairReplicaTags(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{})
			var apiErr *rustfs.APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != status || apiErr.Code != "StructuredError" {
				t.Fatalf("status %d: err = %v", status, err)
			}
			if rustfs.IsUnsupportedFeature(err) {
				t.Errorf("status %d must stay structured", status)
			}
		}
	})

	t.Run("decoded malformed success body errors", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{not json`)
		})
		if _, err := server.client.RepairLegacyReplicationMetadata(context.Background(), rustfs.ReplicationMetadataRepairRequest{}); err == nil {
			t.Fatal("expected decode error")
		}
	})

	t.Run("1.0.x gated before the request", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.0.5", func(w http.ResponseWriter, r *http.Request) {
			t.Error("repair route must not be called on 1.0.5")
			w.WriteHeader(http.StatusInternalServerError)
		})
		_, err := server.client.RepairLegacyReplicationMetadata(context.Background(), rustfs.ReplicationMetadataRepairRequest{})
		if !rustfs.IsUnsupportedFeature(err) {
			t.Fatalf("err = %v, want version-gated unsupported error", err)
		}
		if len(server.callsTo(http.MethodPost, "/rustfs/admin/v3/replication/legacy-metadata")) != 0 {
			t.Error("route was called despite version gate")
		}
	})

	t.Run("prefix and dry_run false forwarded only when set", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"dry_run":false}` {
				t.Errorf("body = %s, want explicit false", body)
			}
			w.WriteHeader(http.StatusOK)
		})
		dryRun := false
		if _, err := server.client.RepairLegacyReplicationMetadata(context.Background(), rustfs.ReplicationMetadataRepairRequest{DryRun: &dryRun}); err != nil {
			t.Fatalf("RepairLegacyReplicationMetadata: %v", err)
		}
	})

	t.Run("prefix-only body omits dry_run", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"prefix":"a/"}` {
				t.Errorf("body = %s", body)
			}
			w.WriteHeader(http.StatusOK)
		})
		if _, err := server.client.RepairLegacyReplicationMetadata(context.Background(), rustfs.ReplicationMetadataRepairRequest{Prefix: "a/"}); err != nil {
			t.Fatalf("RepairLegacyReplicationMetadata: %v", err)
		}
	})
}

func TestReplicationMetadataRepairFeatureSpecs(t *testing.T) {
	cases := map[rustfs.Feature]string{
		rustfs.FeatureReplicationLegacyMetadataPreview: "GET /rustfs/admin/v3/replication/legacy-metadata",
		rustfs.FeatureReplicationLegacyMetadataRepair:  "POST /rustfs/admin/v3/replication/legacy-metadata",
		rustfs.FeatureReplicationReplicaTagsRepair:     "POST /rustfs/admin/v3/replication/replica-tags/{bucket}",
		rustfs.FeatureReplicationReplicaMetadataRepair: "POST /rustfs/admin/v3/replication/replica-metadata/{bucket}",
	}
	for feature, want := range cases {
		if got := feature.Route(); got != want {
			t.Errorf("%s route = %q, want %q", feature, got, want)
		}
	}
}

func TestRepairReplicaTagsEscapesBucket(t *testing.T) {
	var escaped string
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		escaped = r.URL.EscapedPath()
		w.WriteHeader(http.StatusOK)
	})
	if _, err := server.client.RepairReplicaTags(context.Background(), "a b", rustfs.ReplicationMetadataRepairRequest{}); err != nil {
		t.Fatalf("RepairReplicaTags: %v", err)
	}
	if !strings.Contains(escaped, "/replica-tags/a%20b") {
		t.Errorf("escaped path = %q", escaped)
	}
}
