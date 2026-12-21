// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuotaMetadataReloadDecoding(t *testing.T) {
	t.Run("object report becomes status string", func(t *testing.T) {
		var quota Quota
		if err := json.Unmarshal([]byte(`{"bucket":"b","quota":100,"quota_type":"HARD","metadata_reload":{"status":"complete","unconfirmed_peers":[]}}`), &quota); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if quota.MetadataReload != "complete" || quota.Quota != 100 || quota.Bucket != "b" {
			t.Errorf("quota = %+v", quota)
		}
	})

	t.Run("string and absent forms", func(t *testing.T) {
		var plain Quota
		if err := json.Unmarshal([]byte(`{"bucket":"b","metadata_reload":"incomplete"}`), &plain); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if plain.MetadataReload != "incomplete" {
			t.Errorf("metadata_reload = %q", plain.MetadataReload)
		}
		var absent Quota
		if err := json.Unmarshal([]byte(`{"bucket":"b","quota":5,"quota_type":"HARD"}`), &absent); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if absent.MetadataReload != "" {
			t.Errorf("metadata_reload = %q, want empty", absent.MetadataReload)
		}
	})

	t.Run("set response carries metadata_reload and request omits it", func(t *testing.T) {
		var requestBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut && r.URL.Path == "/rustfs/admin/v3/quota/b" {
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &requestBody)
				v110WriteJSON(w, http.StatusOK, `{"bucket":"b","quota":100,"quota_type":"HARD","metadata_reload":{"status":"incomplete","unconfirmed_peers":["peer2"]}}`)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()
		client := New(&RustfsAdminConfig{Endpoint: strings.TrimPrefix(srv.URL, "http://"), AccessKey: "a", AccessSecret: "s"})
		got, err := client.SetQuota(context.Background(), Quota{Bucket: "b", Quota: 100, MetadataReload: "complete"})
		if err != nil {
			t.Fatalf("set: %v", err)
		}
		if got.MetadataReload != "incomplete" {
			t.Errorf("metadata_reload = %q", got.MetadataReload)
		}
		if _, present := requestBody["metadata_reload"]; present {
			t.Errorf("request body must not send metadata_reload: %v", requestBody)
		}
		encoded, err := json.Marshal(Quota{Bucket: "b", Quota: 100, MetadataReload: "complete"})
		if err != nil {
			t.Fatalf("marshal populated quota: %v", err)
		}
		if strings.Contains(string(encoded), "metadata_reload") {
			t.Errorf("marshaled quota leaked read-only metadata_reload: %s", encoded)
		}
	})

	t.Run("delete captures metadata_reload and tolerates empty 204", func(t *testing.T) {
		status := http.StatusOK
		body := `{"bucket":"b","quota":null,"quota_type":"HARD","metadata_reload":{"status":"unknown","unconfirmed_peers":null}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete {
				t.Errorf("method = %s", r.Method)
			}
			w.WriteHeader(status)
			if body != "" {
				_, _ = io.WriteString(w, body)
			}
		}))
		defer srv.Close()
		client := New(&RustfsAdminConfig{Endpoint: strings.TrimPrefix(srv.URL, "http://"), AccessKey: "a", AccessSecret: "s"})

		got, err := client.DeleteQuota(context.Background(), "b")
		if err != nil {
			t.Fatalf("delete: %v", err)
		}
		if got.MetadataReload != "unknown" {
			t.Errorf("metadata_reload = %q", got.MetadataReload)
		}

		status, body = http.StatusNoContent, ""
		if _, err := client.DeleteQuota(context.Background(), "b"); err != nil {
			t.Fatalf("delete empty: %v", err)
		}
		if err := client.DeletQuota(context.Background(), "b"); err != nil {
			t.Fatalf("legacy delete: %v", err)
		}
	})
}

func TestScannerDeleteRecoveryStatusDecoding(t *testing.T) {
	payload := `{"enabled":true,"metrics":{"current_cycle":1},"delete_recovery_status":{"pending_keys":4,"in_flight":1,"missing_quorum_waiters":2,"blocked":1,"corrupt":0,"failed":1,"rescan_pending":true,"future":1}}`
	clientFor := func(t *testing.T, body string) RustfsAdmin {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(srv.Close)
		return New(&RustfsAdminConfig{Endpoint: strings.TrimPrefix(srv.URL, "http://"), AccessKey: "a", AccessSecret: "s"})
	}
	client := clientFor(t, payload)
	status, err := client.GetScannerStatus(context.Background())
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	block := status.DeleteRecoveryStatus
	if block == nil {
		t.Fatal("delete_recovery_status was not decoded")
	}
	if block.PendingKeys != 4 || block.InFlight != 1 || block.MissingQuorumWaiters != 2 ||
		block.Blocked != 1 || block.Corrupt != 0 || block.Failed != 1 || !block.RescanPending {
		t.Errorf("block = %+v", block)
	}

	// The 1.0.x payload omits the block and must decode to nil.
	legacy := clientFor(t, `{"enabled":true,"metrics":{"current_cycle":1}}`)
	old, err := legacy.GetScannerStatus(context.Background())
	if err != nil {
		t.Fatalf("legacy status: %v", err)
	}
	if old.DeleteRecoveryStatus != nil {
		t.Errorf("delete recovery = %+v, want nil", old.DeleteRecoveryStatus)
	}
}

func TestV110FeatureSpecs(t *testing.T) {
	cases := map[Feature]struct {
		route   string
		version string
	}{
		FeatureBucketETagAlgorithm:         {"GET/PUT/DELETE /rustfs/admin/v3/bucket-etag/{bucket}", "v3"},
		FeatureStorageUnits:                {"GET/PUT /rustfs/admin/v3/storage-units", "v3"},
		FeatureBucketLifecycleHourly:       {"GET/PUT /rustfs/admin/v4/buckets/{bucket}/lifecycle/hourly", "v4"},
		FeatureBucketsListParameters:       {"GET / (S3 ListBuckets prefix/max-buckets/continuation-token/bucket-region)", "v3"},
		FeatureQuotaMetadataReload:         {"PUT/DELETE /rustfs/admin/v3/quota/{bucket}", "v3"},
		FeatureScannerDeleteRecoveryStatus: {"GET /rustfs/admin/v3/scanner/status", "v3"},
	}
	for feature, want := range cases {
		spec := featureSpecFor(feature)
		if spec.route != want.route || spec.apiVersion() != want.version {
			t.Errorf("%s spec = %+v, want route %q version %q", feature, spec, want.route, want.version)
		}
		if spec.minVersion == nil || spec.minVersion.String() != "1.1.0" {
			t.Errorf("%s minVersion = %v, want 1.1.0", feature, spec.minVersion)
		}
	}
}

func TestQuotaMetadataReloadErrorBranches(t *testing.T) {
	var quota Quota
	if err := quota.UnmarshalJSON([]byte("not-json")); err == nil {
		t.Error("expected invalid JSON unmarshal error")
	}
	if err := quota.UnmarshalJSON([]byte(`{"metadata_reload":123}`)); err == nil {
		t.Error("expected malformed metadata_reload unmarshal error")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_, _ = io.WriteString(w, `{`)
		case http.MethodPut:
			_, _ = io.WriteString(w, `{`)
		case http.MethodDelete:
			_, _ = io.WriteString(w, `{`)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	client := New(&RustfsAdminConfig{Endpoint: strings.TrimPrefix(srv.URL, "http://"), AccessKey: "a", AccessSecret: "s"})
	if _, err := client.ReadQuota(context.Background(), "b"); err == nil {
		t.Error("expected ReadQuota decode error")
	}
	if _, err := client.SetQuota(context.Background(), Quota{Bucket: "b", Quota: 1}); err == nil {
		t.Error("expected SetQuota decode error")
	}
	if _, err := client.DeleteQuota(context.Background(), "b"); err == nil {
		t.Error("expected DeleteQuota decode error")
	}

	emptyBucketSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"quota":null,"quota_type":"HARD","metadata_reload":{"status":"complete"}}`)
	}))
	defer emptyBucketSrv.Close()
	client = New(&RustfsAdminConfig{Endpoint: strings.TrimPrefix(emptyBucketSrv.URL, "http://"), AccessKey: "a", AccessSecret: "s"})
	got, err := client.DeleteQuota(context.Background(), "b")
	if err != nil || got.Bucket != "b" || got.MetadataReload != "complete" {
		t.Errorf("delete = %+v err=%v", got, err)
	}
}

func TestQuotaRoutesEscapeBucketNames(t *testing.T) {
	hostile := "team/a?b"
	escaped := "team%2Fa%3Fb"
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.RequestURI)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"bucket":"team/a?b","quota":1,"quota_type":"HARD","allowed":true}`)
	}))
	defer srv.Close()
	client := New(&RustfsAdminConfig{Endpoint: strings.TrimPrefix(srv.URL, "http://"), AccessKey: "a", AccessSecret: "s"})
	ctx := context.Background()
	if _, err := client.ReadQuota(ctx, hostile); err != nil {
		t.Fatalf("ReadQuota: %v", err)
	}
	if _, err := client.SetQuota(ctx, Quota{Bucket: hostile, Quota: 1}); err != nil {
		t.Fatalf("SetQuota: %v", err)
	}
	if _, err := client.DeleteQuota(ctx, hostile); err != nil {
		t.Fatalf("DeleteQuota: %v", err)
	}
	if _, err := client.GetQuotaStats(ctx, hostile); err != nil {
		t.Fatalf("GetQuotaStats: %v", err)
	}
	if _, err := client.CheckQuota(ctx, hostile, "PUT", 1); err != nil {
		t.Fatalf("CheckQuota: %v", err)
	}
	want := []string{
		"GET /rustfs/admin/v3/quota/" + escaped,
		"PUT /rustfs/admin/v3/quota/" + escaped,
		"DELETE /rustfs/admin/v3/quota/" + escaped,
		"GET /rustfs/admin/v3/quota-stats/" + escaped,
		"POST /rustfs/admin/v3/quota-check/" + escaped,
	}
	if strings.Join(requests, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests = %v, want %v", requests, want)
	}
}

func TestQuotaStatsAndCheckDecodeErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{`)
	}))
	defer srv.Close()
	client := New(&RustfsAdminConfig{Endpoint: strings.TrimPrefix(srv.URL, "http://"), AccessKey: "a", AccessSecret: "s"})
	if _, err := client.GetQuotaStats(context.Background(), "b"); err == nil {
		t.Error("expected GetQuotaStats decode error")
	}
	if _, err := client.CheckQuota(context.Background(), "b", "PUT", 1); err == nil {
		t.Error("expected CheckQuota decode error")
	}
}
