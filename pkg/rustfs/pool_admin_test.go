// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"net/http"
	"testing"
)

const poolMaintenanceStatusFixture = `{
  "epoch": 2,
  "active": true,
  "mode": "expand",
  "enteredAt": "2026-11-11T08:12:05Z",
  "enteredBy": "root",
  "reason": "add pool",
  "configLocked": true,
  "configFilePath": "/etc/default/rustfs",
  "configFileChanged": false,
  "canExitMaintenance": true,
  "readyForHotReload": true,
  "activePoolCount": 1,
  "activePools": [
    {"poolIndex": 0, "cmdLine": "/data"}
  ]
}`

func TestPoolAdminClientStatus(t *testing.T) {
	t.Run("decodes upstream camelCase status and derives per-pool state", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/rustfs/admin/v3/pools/maintenance/status" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			v110WriteJSON(w, http.StatusOK, poolMaintenanceStatusFixture)
		})
		status, err := client.GetPoolMaintenanceStatus(context.Background())
		if err != nil {
			t.Fatalf("status: %v", err)
		}
		if !status.Active || status.Mode != "expand" || !status.CanExitMaintenance || !status.ReadyForHotReload {
			t.Errorf("decoded status = %+v", status)
		}
		if len(status.Pools) != 1 || status.Pools[0].Name != "/data" || status.Pools[0].State != "maintenance" {
			t.Errorf("pools = %+v", status.Pools)
		}
		if status.RawJSON == "" {
			t.Error("raw json missing")
		}
	})

	t.Run("accepts explicit per-pool shape", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteJSON(w, http.StatusOK, `{"active":false,"pools":[{"name":"/data","state":"normal"}]}`)
		})
		status, err := client.GetPoolMaintenanceStatus(context.Background())
		if err != nil {
			t.Fatalf("status: %v", err)
		}
		if len(status.Pools) != 1 || status.Pools[0].Name != "/data" || status.Pools[0].State != "normal" {
			t.Errorf("pools = %+v", status.Pools)
		}
	})

	t.Run("unsupported route and old version", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "nightly", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusNotImplemented, "NotImplemented", "not implemented")
		})
		_, err := client.GetPoolMaintenanceStatus(context.Background())
		v110AssertUnsupportedRoute(t, err, "GET /rustfs/admin/v3/pools/maintenance/status")

		old, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		if _, err := old.GetPoolMaintenanceStatus(context.Background()); err == nil {
			t.Fatal("expected unsupported feature")
		}
		if routed.Load() != 0 {
			t.Errorf("route called on old server")
		}
	})
}

func TestPoolAdminClientMutations(t *testing.T) {
	t.Run("enter sends mode and decodes status", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/pools/maintenance/enter" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			body := v110DecodeJSONBody(t, r)
			if body["mode"] != "expand" || body["pool"] != "/data" {
				t.Errorf("body = %v", body)
			}
			v110WriteJSON(w, http.StatusOK, poolMaintenanceStatusFixture)
		})
		status, err := client.EnterPoolMaintenance(context.Background(), PoolMaintenanceEnterRequest{Pool: "/data", Mode: "expand"})
		if err != nil {
			t.Fatalf("enter: %v", err)
		}
		if !status.Active {
			t.Error("expected active status")
		}
	})

	t.Run("exit decodes hot reload response", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/pools/maintenance/exit" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			body := v110DecodeJSONBody(t, r)
			if body["pool"] != "/data" {
				t.Errorf("body = %v", body)
			}
			v110WriteJSON(w, http.StatusOK, `{"reloaded":true,"aborted":false,"maintenanceExited":true,"zeroDowntime":true,"previousGeneration":4,"newGeneration":5,"message":"ok","completedAt":"2026-11-11T08:20:00Z"}`)
		})
		result, err := client.ExitPoolMaintenance(context.Background(), PoolMaintenanceExitRequest{Pool: "/data"})
		if err != nil {
			t.Fatalf("exit: %v", err)
		}
		if !result.Reloaded || !result.MaintenanceExited || result.NewGeneration != 5 || result.Message != "ok" {
			t.Errorf("result = %+v", result)
		}
	})

	t.Run("reload omits absent fields and decodes", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/pools/reload" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			body := v110DecodeJSONBody(t, r)
			if len(body) != 0 {
				t.Errorf("body = %v, want empty object", body)
			}
			v110WriteJSON(w, http.StatusOK, `{"reloaded":true,"maintenanceExited":true,"newGeneration":7,"rawField":1}`)
		})
		result, err := client.ReloadPools(context.Background(), PoolReloadRequest{})
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		if !result.Reloaded || result.NewGeneration != 7 {
			t.Errorf("result = %+v", result)
		}
		if result.RawJSON == "" {
			t.Error("raw json missing")
		}
	})

	t.Run("structured conflict is preserved", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusConflict, "OperationAborted", "cluster is already in pool maintenance mode")
		})
		_, err := client.EnterPoolMaintenance(context.Background(), PoolMaintenanceEnterRequest{Mode: "expand"})
		if err == nil || IsUnsupportedFeature(err) || !IsAPIErrorCode(err, "OperationAborted") {
			t.Fatalf("expected OperationAborted APIError, got %v", err)
		}
	})
}

func TestPoolAdminClientReports(t *testing.T) {
	checkPayload := `{
	  "valid": true,
	  "canExitMaintenance": true,
	  "checkedAt": "2026-11-11T08:12:05Z",
	  "source": "request",
	  "mode": "expand",
	  "transitionKind": "expand",
	  "candidateVolumes": ["/data", "/data2"],
	  "errors": [],
	  "warnings": ["warn"],
	  "summary": "valid"
	}`
	t.Run("config check decodes report", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/pools/config/check" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			body := v110DecodeJSONBody(t, r)
			if body["volumesSpec"] != "/data" {
				t.Errorf("body = %v", body)
			}
			v110WriteJSON(w, http.StatusOK, checkPayload)
		})
		report, err := client.CheckPoolConfig(context.Background(), PoolConfigCheckRequest{VolumesSpec: "/data"})
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if !report.Valid || !report.CanExitMaintenance || report.TransitionKind != "expand" || report.Summary != "valid" {
			t.Errorf("report = %+v", report)
		}
		if len(report.CandidateVolumes) != 2 || len(report.Warnings) != 1 {
			t.Errorf("report lists = %+v", report)
		}
	})

	t.Run("preflight decodes nested config check", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/pools/preflight" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			v110WriteJSON(w, http.StatusOK, `{"ready":true,"canExitMaintenance":true,"readyForHotReload":true,"checkedAt":"2026-11-11T08:12:05Z","maintenanceActive":true,"configCheck":`+checkPayload+`,"errors":[],"warnings":[],"summary":"ready"}`)
		})
		report, err := client.PreflightPoolReload(context.Background(), PoolConfigCheckRequest{})
		if err != nil {
			t.Fatalf("preflight: %v", err)
		}
		if !report.Ready || !report.ReadyForHotReload || !report.MaintenanceActive || report.ConfigCheckValid == nil || !*report.ConfigCheckValid {
			t.Errorf("report = %+v", report)
		}
	})

	t.Run("unsupported config check route", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "nightly", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusNotImplemented, "NotImplemented", "not implemented")
		})
		_, err := client.CheckPoolConfig(context.Background(), PoolConfigCheckRequest{})
		v110AssertUnsupportedRoute(t, err, "POST /rustfs/admin/v3/pools/config/check")
	})

	t.Run("old server rejects reload", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		_, err := client.ReloadPools(context.Background(), PoolReloadRequest{})
		v110AssertUnsupportedRoute(t, err, "POST /rustfs/admin/v3/pools/reload")
		if routed.Load() != 0 {
			t.Errorf("route called on old server")
		}
	})
}

func TestPoolAdminFeatureSpecs(t *testing.T) {
	specs := map[Feature]string{
		FeaturePoolMaintenanceStatus: "GET /rustfs/admin/v3/pools/maintenance/status",
		FeaturePoolMaintenanceEnter:  "POST /rustfs/admin/v3/pools/maintenance/enter",
		FeaturePoolMaintenanceExit:   "POST /rustfs/admin/v3/pools/maintenance/exit",
		FeaturePoolConfigCheck:       "POST /rustfs/admin/v3/pools/config/check",
		FeaturePoolPreflight:         "POST /rustfs/admin/v3/pools/preflight",
		FeaturePoolsReload:           "POST /rustfs/admin/v3/pools/reload",
	}
	for feature, route := range specs {
		if got := feature.Route(); got != route {
			t.Errorf("%s route = %q, want %q", feature, got, route)
		}
		spec := featureSpecFor(feature)
		if spec.minVersion == nil || spec.minVersion.String() != "1.1.0" || spec.apiVersion() != "v3" {
			t.Errorf("%s spec = %+v", feature, spec)
		}
	}
}
