// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

const (
	featureVersion110 = "1.1.0"

	legacyReplicaQuery = "arn=arn%3Arustfs%3Areplication%3Aus-east-1%3Apeer%3Aphotos" +
		"&bucket=photos&key=uploads%2Fimage.jpg&versionId=4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b"

	legacyReplicaReportFixture = `{"source_version_id":"4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b",` +
		`"target_version_id":null,"version_identity":"source_version","tags":"repair_candidate",` +
		`"target_object_lock_active":null,"checksums":[]}`

	// ReplicaTagRepairRequest fixture as RustFS 1.1.0 expects on
	// POST /rustfs/admin/v3/replication/replica-tags/{bucket}.
	replicaTagRepairBodyFixture = `{"key":"uploads/image.jpg",` +
		`"version_id":"4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b","etag":"\"abc\"",` +
		`"tagging_timestamp":"2026-10-19T06:31:51Z",` +
		`"tags":[{"key":"env","value":"prod"}]}`

	// LegacyReplicaRepairEvidence fixture as RustFS 1.1.0 expects on
	// POST /rustfs/admin/v3/replication/replica-metadata/{bucket} and optionally
	// on POST /rustfs/admin/v3/replication/legacy-metadata.
	legacyReplicaEvidenceFixture = `{"key":"uploads/image.jpg","source_release":"1.0.5",` +
		`"source":{"bucket":"photos","bucket_incarnation_id":"11111111-1111-4111-8111-111111111111",` +
		`"version_id":"4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b","data_dir":"22222222-2222-4222-8222-222222222222",` +
		`"etag":"\"abc\"","object_mtime":"2026-10-19T06:30:00Z","user_metadata":{},` +
		`"tags":[{"key":"env","value":"prod"}]},` +
		`"target":{"bucket":"dest","bucket_incarnation_id":"33333333-3333-4333-8333-333333333333",` +
		`"version_id":"55555555-5555-4555-8555-555555555555","data_dir":"44444444-4444-4444-8444-444444444444",` +
		`"etag":"\"abc\"","object_mtime":"2026-10-19T06:30:01Z","user_metadata":{},` +
		`"tags":[{"key":"env","value":"prod"}]},"body_size":123,"body_sha256":"deadbeef",` +
		`"source_target_receipt_id":"receipt-src","target_receipt_id":"receipt-tgt",` +
		`"target_last_category_write_id":"cat-1",` +
		`"repair":{"kind":"tags","source_tag_request_id":"tag-req-1",` +
		`"source_tagging_timestamp":"2026-10-19T06:31:51Z"}}`

	replicaTagVersionID = "66666666-6666-4666-8666-666666666666"
)

func sha256Hex(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func legacyQueryFixture() rustfs.ReplicationMetadataRepairRequest {
	return rustfs.ReplicationMetadataRepairRequest{
		Bucket:    "photos",
		Key:       "uploads/image.jpg",
		ARN:       "arn:rustfs:replication:us-east-1:peer:photos",
		VersionID: "4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b",
	}
}

func assertEvidenceSignature(t *testing.T, call featureRecordedRequest, body string) {
	t.Helper()
	if got := call.Header.Get(rustfs.ReplicationEvidenceSHA256Header); got != sha256Hex(body) {
		t.Errorf("%s = %q, want %q", rustfs.ReplicationEvidenceSHA256Header, got, sha256Hex(body))
	}
	authorization := call.Header.Get("Authorization")
	if authorization == "" {
		t.Fatal("Authorization header is missing")
	}
	lower := strings.ToLower(authorization)
	if !strings.Contains(lower, rustfs.ReplicationEvidenceSHA256Header) {
		t.Errorf("Authorization SignedHeaders do not cover %s: %s", rustfs.ReplicationEvidenceSHA256Header, authorization)
	}
	if !strings.Contains(authorization, "/us-east-01/s3/aws4_request") {
		t.Errorf("admin repair request scope = %q, want us-east-01/s3", authorization)
	}
}

func TestGetLegacyReplicationMetadata(t *testing.T) {
	var query, method string
	server := newFeatureRouteServer(t, featureVersion110, func(w http.ResponseWriter, r *http.Request) {
		method, query = r.Method, r.URL.RawQuery
		if r.URL.Path != "/rustfs/admin/v3/replication/legacy-metadata" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, legacyReplicaReportFixture)
	})
	result, err := server.client.GetLegacyReplicationMetadata(context.Background(), legacyQueryFixture())
	if err != nil {
		t.Fatalf("GetLegacyReplicationMetadata: %v", err)
	}
	if method != http.MethodGet || query != legacyReplicaQuery {
		t.Errorf("request = %s ?%s, want GET ?%s", method, query, legacyReplicaQuery)
	}
	if result.RawJSON != legacyReplicaReportFixture {
		t.Errorf("RawJSON = %q", result.RawJSON)
	}
}

func TestRepairLegacyReplicationMetadata(t *testing.T) {
	t.Run("without evidence sends query and empty body", func(t *testing.T) {
		var query, method string
		server := newFeatureRouteServer(t, featureVersion110, func(w http.ResponseWriter, r *http.Request) {
			method, query = r.Method, r.URL.RawQuery
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, legacyReplicaReportFixture)
		})
		result, err := server.client.RepairLegacyReplicationMetadata(context.Background(), legacyQueryFixture())
		if err != nil {
			t.Fatalf("RepairLegacyReplicationMetadata: %v", err)
		}
		calls := server.callsTo(http.MethodPost, "/rustfs/admin/v3/replication/legacy-metadata")
		if len(calls) != 1 || method != http.MethodPost || query != legacyReplicaQuery {
			t.Fatalf("request = %s ?%s, want POST ?%s", method, query, legacyReplicaQuery)
		}
		if calls[0].Body != "" {
			t.Errorf("body = %q, want empty", calls[0].Body)
		}
		if got := calls[0].Header.Get(rustfs.ReplicationEvidenceSHA256Header); got != "" {
			t.Errorf("empty body must not send evidence digest header, got %q", got)
		}
		if result.RawJSON != legacyReplicaReportFixture {
			t.Errorf("RawJSON = %q", result.RawJSON)
		}
	})

	t.Run("with evidence forwards bytes digest and signed header", func(t *testing.T) {
		server := newFeatureRouteServer(t, featureVersion110, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, legacyReplicaReportFixture)
		})
		input := legacyQueryFixture()
		input.Body = []byte(legacyReplicaEvidenceFixture)
		result, err := server.client.RepairLegacyReplicationMetadata(context.Background(), input)
		if err != nil {
			t.Fatalf("RepairLegacyReplicationMetadata: %v", err)
		}
		calls := server.callsTo(http.MethodPost, "/rustfs/admin/v3/replication/legacy-metadata")
		if len(calls) != 1 {
			t.Fatalf("calls = %d, want 1", len(calls))
		}
		if calls[0].Query != legacyReplicaQuery {
			t.Errorf("query = %q, want %q", calls[0].Query, legacyReplicaQuery)
		}
		if calls[0].Body != legacyReplicaEvidenceFixture {
			t.Errorf("body was altered: %s", calls[0].Body)
		}
		assertEvidenceSignature(t, calls[0], legacyReplicaEvidenceFixture)
		if result.RawJSON != legacyReplicaReportFixture {
			t.Errorf("RawJSON = %q", result.RawJSON)
		}
	})
}

func TestRepairReplicaTagsFixture(t *testing.T) {
	var path string
	server := newFeatureRouteServer(t, featureVersion110, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		w.Header().Set("X-Amz-Version-Id", replicaTagVersionID)
		w.WriteHeader(http.StatusOK)
	})
	result, err := server.client.RepairReplicaTags(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{
		Body: []byte(replicaTagRepairBodyFixture),
	})
	if err != nil {
		t.Fatalf("RepairReplicaTags: %v", err)
	}
	calls := server.callsTo(http.MethodPost, "/rustfs/admin/v3/replication/replica-tags/photos")
	if len(calls) != 1 || path != "/rustfs/admin/v3/replication/replica-tags/photos" {
		t.Fatalf("request path = %q, calls = %d", path, len(calls))
	}
	if calls[0].Body != replicaTagRepairBodyFixture {
		t.Errorf("body was altered: %s", calls[0].Body)
	}
	assertEvidenceSignature(t, calls[0], replicaTagRepairBodyFixture)
	if result.RawJSON != "" || result.VersionID != replicaTagVersionID {
		t.Errorf("result = %+v", result)
	}
}

func TestRepairReplicaMetadataFixture(t *testing.T) {
	var path string
	server := newFeatureRouteServer(t, featureVersion110, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		w.Header().Set("X-Amz-Version-Id", replicaTagVersionID)
		w.WriteHeader(http.StatusOK)
	})
	result, err := server.client.RepairReplicaMetadata(context.Background(), "my photos", rustfs.ReplicationMetadataRepairRequest{
		Body: []byte(legacyReplicaEvidenceFixture),
	})
	if err != nil {
		t.Fatalf("RepairReplicaMetadata: %v", err)
	}
	calls := server.callsTo(http.MethodPost, "/rustfs/admin/v3/replication/replica-metadata/my photos")
	if len(calls) != 1 || path != "/rustfs/admin/v3/replication/replica-metadata/my%20photos" {
		t.Fatalf("escaped path = %q, calls = %d", path, len(calls))
	}
	if calls[0].Body != legacyReplicaEvidenceFixture {
		t.Errorf("body was altered: %s", calls[0].Body)
	}
	assertEvidenceSignature(t, calls[0], legacyReplicaEvidenceFixture)
	if result.RawJSON != "" || result.VersionID != replicaTagVersionID {
		t.Errorf("result = %+v", result)
	}
}

func TestReplicationMetadataRepairResultDecoder(t *testing.T) {
	server := newFeatureRouteServer(t, featureVersion110, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"jobId":"job-1","state":"queued","result":"accepted"}`)
	})
	result, err := server.client.RepairReplicaTags(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{
		Body: []byte(replicaTagRepairBodyFixture),
	})
	if err != nil {
		t.Fatalf("RepairReplicaTags: %v", err)
	}
	if result.JobID != "job-1" || result.Status != "queued" || result.Outcome != "accepted" {
		t.Errorf("result = %+v", result)
	}
}

func TestReplicationMetadataRepairInputErrors(t *testing.T) {
	server := newFeatureRouteServer(t, featureVersion110, func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid input must not send a request")
		w.WriteHeader(http.StatusInternalServerError)
	})
	cases := []struct {
		name string
		call func() error
	}{
		{"legacy missing query fields", func() error {
			_, err := server.client.GetLegacyReplicationMetadata(context.Background(), rustfs.ReplicationMetadataRepairRequest{Bucket: "photos"})
			return err
		}},
		{"legacy repair missing query fields", func() error {
			_, err := server.client.RepairLegacyReplicationMetadata(context.Background(), rustfs.ReplicationMetadataRepairRequest{})
			return err
		}},
		{"replica tags empty bucket", func() error {
			_, err := server.client.RepairReplicaTags(context.Background(), " ", rustfs.ReplicationMetadataRepairRequest{Body: []byte(`{}`)})
			return err
		}},
		{"replica tags missing body", func() error {
			_, err := server.client.RepairReplicaTags(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{})
			return err
		}},
		{"replica metadata empty bucket", func() error {
			_, err := server.client.RepairReplicaMetadata(context.Background(), "", rustfs.ReplicationMetadataRepairRequest{Body: []byte(`{}`)})
			return err
		}},
		{"replica metadata missing body", func() error {
			_, err := server.client.RepairReplicaMetadata(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); err == nil {
				t.Fatal("expected an input validation error")
			}
		})
	}
	if len(server.callsTo(http.MethodPost, "/rustfs/admin/v3/replication/legacy-metadata")) != 0 {
		t.Error("invalid input sent a request")
	}
}

func TestReplicationMetadataRepairErrors(t *testing.T) {
	t.Run("501 is version-aware unsupported", func(t *testing.T) {
		server := newFeatureRouteServer(t, featureVersion110, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = io.WriteString(w, notImplementedBody)
		})
		_, err := server.client.RepairReplicaMetadata(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{
			Body: []byte(legacyReplicaEvidenceFixture),
		})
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
			server := newFeatureRouteServer(t, featureVersion110, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, s3XML("StructuredError", "detail"))
			})
			_, err := server.client.RepairReplicaTags(context.Background(), "photos", rustfs.ReplicationMetadataRepairRequest{
				Body: []byte(replicaTagRepairBodyFixture),
			})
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
		server := newFeatureRouteServer(t, featureVersion110, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{not json`)
		})
		if _, err := server.client.RepairLegacyReplicationMetadata(context.Background(), legacyQueryFixture()); err == nil {
			t.Fatal("expected decode error")
		}
	})

	t.Run("1.0.x gated before the request", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.0.5", func(w http.ResponseWriter, r *http.Request) {
			t.Error("repair route must not be called on 1.0.5")
			w.WriteHeader(http.StatusInternalServerError)
		})
		_, err := server.client.RepairLegacyReplicationMetadata(context.Background(), legacyQueryFixture())
		if !rustfs.IsUnsupportedFeature(err) {
			t.Fatalf("err = %v, want version-gated unsupported error", err)
		}
		if len(server.callsTo(http.MethodPost, "/rustfs/admin/v3/replication/legacy-metadata")) != 0 {
			t.Error("route was called despite version gate")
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
